// Package events publishes per-run execution state transitions to a Redis
// pub/sub channel so the gateway can fan them out to live-view WebSocket
// rooms (Sprint 10 / ADR-028).
//
// The engine's store layer (internal/store) calls a Sink after every
// node_run / run status write. The redis-backed Sink marshals a JSON
// envelope and PUBLISHes it on ChannelRunEvents. The gateway runs a single
// subscriber and re-emits each envelope into the Socket.io room for its
// run_id.
//
// Best-effort by design: a redis blip is logged and dropped, never surfaced
// back into the DB transition. The persisted node_runs / runs rows remain
// the source of truth, and the gateway replays a snapshot when a client
// subscribes — so a dropped event self-heals on the next transition or
// reconnect. This mirrors the run-cancel pub/sub pattern in
// internal/worker/subscriber.go (ADR-020).
package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// ChannelRunEvents is the Redis pub/sub channel carrying execution events.
//
// Stability: this string is part of the Gateway↔Engine contract. Renaming
// it requires a coordinated deploy (the gateway subscribes to the same
// literal).
const ChannelRunEvents = "helmsman:run:events"

// publishTimeout caps a single best-effort PUBLISH so a hung redis can't
// stall the worker's hot path after a DB write has already committed.
const publishTimeout = 2 * time.Second

// NodeEvent is emitted on every node_run status transition (pending is the
// only status never emitted from here — node skeletons are created by the
// gateway/engine before any sink is attached, and the subscribe-time
// snapshot carries that initial state).
type NodeEvent struct {
	Kind       string  `json:"kind"` // always "node"
	RunID      string  `json:"run_id"`
	NodeID     string  `json:"node_id"`
	NodeType   string  `json:"node_type"`
	Status     string  `json:"status"`
	Attempt    int     `json:"attempt"`
	StartedAt  *string `json:"started_at"`  // RFC3339, or null
	FinishedAt *string `json:"finished_at"` // RFC3339, or null
	Error      string  `json:"error,omitempty"`
	ErrorClass string  `json:"error_class,omitempty"`
	TS         string  `json:"ts"` // emit time, RFC3339
}

// RunEvent is emitted when a run reaches a terminal status
// (success/failed/cancelled) via store.FinishRun.
type RunEvent struct {
	Kind       string  `json:"kind"` // always "run"
	RunID      string  `json:"run_id"`
	Status     string  `json:"status"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
	Error      string  `json:"error,omitempty"`
	TS         string  `json:"ts"`
}

// Sink receives execution events from the store layer. Implementations MUST
// be safe for concurrent use (the worker fleet calls from many goroutines)
// and MUST NOT block the caller for longer than a short bounded time.
type Sink interface {
	PublishNode(ctx context.Context, e NodeEvent)
	PublishRun(ctx context.Context, e RunEvent)
}

// RedisSink publishes events to ChannelRunEvents. Construct with NewRedisSink.
type RedisSink struct {
	rdb    *redis.Client
	logger *slog.Logger
}

// NewRedisSink builds a redis-backed Sink. A nil logger falls back to the
// slog default.
func NewRedisSink(rdb *redis.Client, logger *slog.Logger) *RedisSink {
	if logger == nil {
		logger = slog.Default()
	}
	return &RedisSink{rdb: rdb, logger: logger}
}

// PublishNode marshals + publishes a NodeEvent (best-effort).
func (s *RedisSink) PublishNode(ctx context.Context, e NodeEvent) {
	e.Kind = "node"
	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339Nano)
	}
	s.publish(ctx, e.RunID, e)
}

// PublishRun marshals + publishes a RunEvent (best-effort).
func (s *RedisSink) PublishRun(ctx context.Context, e RunEvent) {
	e.Kind = "run"
	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339Nano)
	}
	s.publish(ctx, e.RunID, e)
}

func (s *RedisSink) publish(ctx context.Context, runID string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		// A marshal failure is a programming error, not a runtime one —
		// log loudly but never panic the worker.
		s.logger.Error("events: marshal failed", "run_id", runID, "error", err.Error())
		return
	}
	// Detach from the caller's cancellation: a run being cancelled must
	// still emit its terminal node/run events. Keep request-scoped values
	// (trace ids) but bound the publish with its own timeout.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publishTimeout)
	defer cancel()
	if err := s.rdb.Publish(pctx, ChannelRunEvents, b).Err(); err != nil {
		s.logger.Warn("events: publish failed (dropped; snapshot will reconcile)",
			"run_id", runID, "error", err.Error())
	}
}

// Helper used by the store to render a nullable timestamp into the
// RFC3339 / null shape the envelope carries.

// FormatTime renders t as an RFC3339Nano string pointer, or nil when t is nil.
func FormatTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339Nano)
	return &s
}
