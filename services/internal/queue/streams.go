// Package queue is the Redis-Streams job queue the engine + worker share.
// One stream (`helmsman:jobs`) carries every node job; one consumer group
// (`helmsman:workers`) fans those jobs out across the worker fleet with
// at-least-once delivery. A dead-letter stream (`helmsman:jobs:dlq`)
// receives messages that exceed max attempts so they can be inspected
// without polluting the live queue. See ADR-014.
package queue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/telemetry"
)

// Stream + consumer-group names. Stable across deployments — workers,
// dispatchers, and ops tools all need to agree on these strings.
const (
	StreamJobs    = "helmsman:jobs"
	StreamDLQ     = "helmsman:jobs:dlq"
	GroupWorkers  = "helmsman:workers"
	// StreamDelayed is the sorted set that holds future-ready jobs.
	// score = Unix ms when the job becomes ready; member = the same
	// marshaled jobs.Job bytes the main stream would carry. Drained
	// into StreamJobs by Scheduler (S06-02 / ADR-018).
	StreamDelayed = "helmsman:jobs:delayed"
	// RunsPendingList is the LIST that triggered run skeletons get
	// RPUSHed onto. Gateway-side: src/hooks/routes.ts and (Sprint 7
	// S07-04) src/schedules/routes.ts. Engine-side: the dispatcher
	// consumer in cmd/engine/serve.go (S07-03) BLPOPs from this
	// list and calls dispatcher.Start against each run skeleton.
	// Stable string — part of the gateway↔engine contract.
	RunsPendingList = "helmsman:runs:pending"
)

// Field name under which the JSON-encoded jobs.Job rides. Redis Streams
// messages are flat field/value maps; we use a single "job" field.
const fieldJob = "job"

// Default consumer settings. Override via env.
const (
	defaultBlockMs           = 5_000  // XREADGROUP block timeout
	defaultClaimMinIdleMs    = 60_000 // XAUTOCLAIM idle threshold
	defaultClaimBatchSize    = 32
	defaultMaxBatchPerNext   = 1
)

// Env variable names — quoted here so callers can reference them in
// error messages without re-typing string literals.
const (
	EnvRedisURL        = "REDIS_URL"
	EnvConsumerID      = "WORKER_CONSUMER_ID"
	EnvReclaimAfterMs  = "JOB_RECLAIM_AFTER_MS"
)

// ─── Open / close ────────────────────────────────────────────────────────────

// Open returns a connected *redis.Client. Reads REDIS_URL when dsn is
// empty. Performs a 3-second PING to validate the connection.
func Open(ctx context.Context, dsn string) (*redis.Client, error) {
	if dsn == "" {
		dsn = os.Getenv(EnvRedisURL)
	}
	if dsn == "" {
		return nil, fmt.Errorf("queue: empty DSN — set %s", EnvRedisURL)
	}
	opt, err := redis.ParseURL(dsn)
	if err != nil {
		return nil, fmt.Errorf("queue: parse %s: %w", EnvRedisURL, err)
	}
	rdb := redis.NewClient(opt)
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("queue: ping: %w", err)
	}
	return rdb, nil
}

// EnsureGroup creates the consumer group if it doesn't exist, swallowing
// BUSYGROUP so multiple workers starting simultaneously don't race. The
// MKSTREAM option lets the call succeed before any producer has
// enqueued a first message.
func EnsureGroup(ctx context.Context, rdb *redis.Client) error {
	err := rdb.XGroupCreateMkStream(ctx, StreamJobs, GroupWorkers, "$").Err()
	if err != nil && !isBusyGroup(err) {
		return fmt.Errorf("queue: XGROUP CREATE %s/%s: %w", StreamJobs, GroupWorkers, err)
	}
	// The DLQ is a plain stream — no consumer group. Touch it to ensure it
	// exists so XPENDING-style inspection tooling works on a fresh deploy.
	if err := rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: StreamDLQ,
		MaxLen: 0,
		Values: map[string]any{"init": "1"},
	}).Err(); err == nil {
		// Trim the init record back out so the stream is empty.
		_ = rdb.XTrimMaxLen(ctx, StreamDLQ, 0).Err()
	}
	return nil
}

func isBusyGroup(err error) bool {
	return err != nil && (err.Error() == "BUSYGROUP Consumer Group name already exists" ||
		errors.Is(err, redis.Nil))
}

// ─── Producer ────────────────────────────────────────────────────────────────

// Producer enqueues jobs onto the main stream.
type Producer struct {
	rdb *redis.Client
}

// NewProducer wraps an open *redis.Client.
func NewProducer(rdb *redis.Client) *Producer { return &Producer{rdb: rdb} }

// stampTraceParent injects the caller ctx's active span as a W3C `traceparent`
// onto the job so the worker's execute span joins the trace across the Redis
// hop (Sprint 11 / S11-05, ADR-031). Single choke point — every enqueue path
// (initial dispatch, child fan-out, retry re-enqueue) propagates for free. A
// no-op when tracing is off or the field is already set (e.g. a reclaim that
// carries the original traceparent forward).
func stampTraceParent(ctx context.Context, j *jobs.Job) {
	if j.TraceParent == "" {
		j.TraceParent = telemetry.TraceParentFromContext(ctx)
	}
}

// EnqueuePendingRun RPUSHes a run id onto the RunsPendingList for the
// engine dispatcher consumer (Sprint 7 / S07-03 cmd/engine/serve.go)
// to BLPOP. Both webhook-triggered runs (gateway src/hooks/routes.ts)
// and scheduled fires (internal/cron Scheduler) use this same list →
// single dispatch path. Returns the post-push list length.
func (p *Producer) EnqueuePendingRun(ctx context.Context, runID string) (int64, error) {
	return p.rdb.RPush(ctx, RunsPendingList, runID).Result()
}

// Enqueue serializes j and XADDs it to StreamJobs. Returns the
// generated message ID.
func (p *Producer) Enqueue(ctx context.Context, j jobs.Job) (string, error) {
	stampTraceParent(ctx, &j)
	raw, err := j.Marshal()
	if err != nil {
		return "", err
	}
	return p.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: StreamJobs,
		Values: map[string]any{fieldJob: raw},
	}).Result()
}

// EnqueueAfter schedules j for delivery after delay has elapsed. The
// job lands in the delayed-jobs ZSET keyed by `now + delay`; the
// Scheduler drains it into the main stream when the score is due.
//
// delay <= 0 is identical to Enqueue (immediate delivery).
//
// Returns a synthetic identifier suitable for log correlation:
//
//	"delayed:<ready_at_unix_ms>:<run_id>:<node_id>:<attempt>"
//
// (the real stream message ID is generated later, when the Scheduler
// XADDs the job).
func (p *Producer) EnqueueAfter(ctx context.Context, j jobs.Job, delay time.Duration) (string, error) {
	if delay <= 0 {
		return p.Enqueue(ctx, j)
	}
	stampTraceParent(ctx, &j)
	raw, err := j.Marshal()
	if err != nil {
		return "", err
	}
	readyAtMs := time.Now().Add(delay).UnixMilli()
	if err := p.rdb.ZAdd(ctx, StreamDelayed, redis.Z{
		Score:  float64(readyAtMs),
		Member: string(raw),
	}).Err(); err != nil {
		return "", fmt.Errorf("producer: ZADD %s: %w", StreamDelayed, err)
	}
	return fmt.Sprintf("delayed:%d:%s:%s:%d", readyAtMs, j.RunID, j.NodeID, j.Attempt), nil
}

// EnqueueDLQ writes a payload directly to the dead-letter stream.
// reason is stored alongside the job bytes for debuggability.
func (p *Producer) EnqueueDLQ(ctx context.Context, raw []byte, reason string) (string, error) {
	return p.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: StreamDLQ,
		Values: map[string]any{
			fieldJob: raw,
			"reason": reason,
			"ts":     time.Now().UTC().Format(time.RFC3339Nano),
		},
	}).Result()
}

// ─── Consumer ────────────────────────────────────────────────────────────────

// ConsumerOpts configures a Consumer.
type ConsumerOpts struct {
	// ConsumerID identifies this worker inside the consumer group. Must
	// be stable across restarts so PEL recovery can reattribute.
	ConsumerID string
	// BlockMs is the XREADGROUP block timeout. Default 5_000.
	BlockMs int
	// ReclaimAfterMs is the XAUTOCLAIM idle threshold. Default 60_000.
	ReclaimAfterMs int
}

// Consumer pulls deliveries from the worker consumer group.
type Consumer struct {
	rdb  *redis.Client
	opts ConsumerOpts
}

// NewConsumer constructs a Consumer using the supplied client + opts.
// Empty ConsumerID falls back to WORKER_CONSUMER_ID env, then to hostname.
func NewConsumer(rdb *redis.Client, opts ConsumerOpts) (*Consumer, error) {
	if opts.ConsumerID == "" {
		opts.ConsumerID = os.Getenv(EnvConsumerID)
	}
	if opts.ConsumerID == "" {
		host, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("queue: resolve consumer id (set %s): %w", EnvConsumerID, err)
		}
		opts.ConsumerID = host
	}
	if opts.BlockMs <= 0 {
		opts.BlockMs = defaultBlockMs
	}
	if opts.ReclaimAfterMs <= 0 {
		opts.ReclaimAfterMs = defaultClaimMinIdleMs
	}
	return &Consumer{rdb: rdb, opts: opts}, nil
}

// Delivery is one message pulled from the group. Workers MUST call
// either Ack (success / permanently-failed-and-DLQ'd) or leave it for
// future reclaim (transient — re-attempt later).
type Delivery struct {
	MsgID string
	Job   jobs.Job
	Raw   []byte // for DLQ
	ack   func(context.Context) error
}

// Ack removes this delivery from the consumer group's pending list.
func (d *Delivery) Ack(ctx context.Context) error {
	if d.ack == nil {
		return nil
	}
	return d.ack(ctx)
}

// NewDeliveryForTest builds a Delivery with a caller-supplied ack
// callback. Lets the worker package's processor tests (and any future
// test that wants to drive Process without a real Redis) construct
// deliveries that record acks instead of issuing XACK.
//
// Production callers should use Consumer.Next + Consumer.Reclaim.
func NewDeliveryForTest(msgID string, job jobs.Job, raw []byte, ack func(context.Context) error) *Delivery {
	return &Delivery{MsgID: msgID, Job: job, Raw: raw, ack: ack}
}

// Next blocks until a message is available (or BlockMs elapses) and
// returns the next Delivery. Returns nil + nil on idle timeout —
// caller's normal pattern is a for-loop.
//
// Pulls one message at a time: each worker goroutine processes
// one job to completion before reading the next. Concurrency comes
// from running multiple Consumer goroutines, not from batching reads.
func (c *Consumer) Next(ctx context.Context) (*Delivery, error) {
	res, err := c.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group:    GroupWorkers,
		Consumer: c.opts.ConsumerID,
		Streams:  []string{StreamJobs, ">"},
		Count:    defaultMaxBatchPerNext,
		Block:    time.Duration(c.opts.BlockMs) * time.Millisecond,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil // idle timeout — caller's loop continues
	}
	if err != nil {
		return nil, fmt.Errorf("queue: XREADGROUP: %w", err)
	}
	if len(res) == 0 || len(res[0].Messages) == 0 {
		return nil, nil
	}
	m := res[0].Messages[0]
	return decodeDelivery(c.rdb, m)
}

// Reclaim runs one XAUTOCLAIM pass to take ownership of messages whose
// pending-entries-list (PEL) idle time exceeds ReclaimAfterMs. Returns
// the reclaimed deliveries — worker should process them like fresh
// Next() results.
//
// Workers should call Reclaim periodically (e.g., every 30s) to recover
// jobs left in PEL by a crashed peer.
func (c *Consumer) Reclaim(ctx context.Context) ([]*Delivery, error) {
	res, _, err := c.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream:   StreamJobs,
		Group:    GroupWorkers,
		MinIdle:  time.Duration(c.opts.ReclaimAfterMs) * time.Millisecond,
		Start:    "0",
		Consumer: c.opts.ConsumerID,
		Count:    defaultClaimBatchSize,
	}).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("queue: XAUTOCLAIM: %w", err)
	}
	out := make([]*Delivery, 0, len(res))
	for _, m := range res {
		d, derr := decodeDelivery(c.rdb, m)
		if derr != nil {
			// Bad message — ack it so it's out of the PEL; the caller will
			// see it in the DLQ via the worker's processor path.
			_ = c.rdb.XAck(ctx, StreamJobs, GroupWorkers, m.ID).Err()
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

// PendingCount returns the number of unacked messages this consumer
// owns. Useful for tests + graceful-shutdown sanity checks.
func (c *Consumer) PendingCount(ctx context.Context) (int64, error) {
	res, err := c.rdb.XPending(ctx, StreamJobs, GroupWorkers).Result()
	if err != nil {
		return 0, err
	}
	if res == nil {
		return 0, nil
	}
	if owned, ok := res.Consumers[c.opts.ConsumerID]; ok {
		return owned, nil
	}
	return 0, nil
}

// decodeDelivery is the shared shim that turns an XMessage into a
// typed Delivery — used by both Next and Reclaim.
func decodeDelivery(rdb *redis.Client, m redis.XMessage) (*Delivery, error) {
	rawAny, ok := m.Values[fieldJob]
	if !ok {
		return nil, fmt.Errorf("queue: message %s missing %q field", m.ID, fieldJob)
	}
	raw := []byte(fmt.Sprint(rawAny))
	j, err := jobs.Unmarshal(raw)
	if err != nil && !errors.Is(err, jobs.ErrUnknownVersion) {
		return nil, fmt.Errorf("queue: decode message %s: %w", m.ID, err)
	}
	msgID := m.ID
	return &Delivery{
		MsgID: msgID,
		Job:   j,
		Raw:   raw,
		ack: func(ctx context.Context) error {
			return rdb.XAck(ctx, StreamJobs, GroupWorkers, msgID).Err()
		},
	}, nil
}
