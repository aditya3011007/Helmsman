package runner

import (
	"context"
	"encoding/json"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/store"
)

// DispatcherStorer narrows store.Store to the operations the dispatcher
// performs. Production callers pass *store.Store; tests pass fakes.
type DispatcherStorer interface {
	Storer // UpdateNodeRun + FinishRun (Sprint 4)
	LoadNodeRuns(ctx context.Context, runID uuid.UUID) ([]*store.NodeRun, error)
	LoadRun(ctx context.Context, runID uuid.UUID) (*store.Run, error)
}

// JobProducer is the queue.Producer subset the dispatcher uses.
// Defined here as an interface so tests can supply a recording fake
// without spinning up Redis.
type JobProducer interface {
	Enqueue(ctx context.Context, j jobs.Job) (string, error)
}

// Dispatcher coordinates a distributed workflow run: it initializes a
// per-run pending-parent counter in Redis (ADR-015), enqueues every
// node whose pending count is 0 to the job stream, and exposes
// OnNodeSuccess/OnNodeFailure for workers to call after they finish a
// node so newly-ready children get enqueued and run terminal state is
// kept consistent.
//
// Dispatcher is stateless — safe to construct one per process (engine
// CLI) or one per worker (S05-05) and share concurrent goroutines.
type Dispatcher struct {
	store    DispatcherStorer
	producer JobProducer
	rdb      *redis.Client

	// pendingCounterScript is loaded at construction time so each call
	// uses Eval-with-cached-SHA semantics.
	pendingCounterScript *redis.Script
}

//go:embed lua/decr_parents.lua
var decrParentsLua string

// NewDispatcher returns a Dispatcher backed by the supplied store + producer
// + Redis client. The Redis client is needed in addition to the producer
// because the dispatcher also touches the per-run pending HASH.
func NewDispatcher(s DispatcherStorer, p JobProducer, rdb *redis.Client) *Dispatcher {
	return &Dispatcher{
		store:                s,
		producer:             p,
		rdb:                  rdb,
		pendingCounterScript: redis.NewScript(decrParentsLua),
	}
}

// pendingKey returns the Redis HASH key carrying remaining-parent
// counts for one run.
func pendingKey(runID uuid.UUID) string {
	return "helmsman:run:" + runID.String() + ":pending"
}

// Start initializes the per-run pending counter and enqueues every
// root node (pending = 0). Returns immediately; the worker pool
// drives the rest of the run.
//
// Idempotency: re-calling Start for a run whose pending hash already
// exists is a no-op for the counter (HSETNX), but root nodes get
// re-enqueued — the worker's per-node_run-terminal-status idempotency
// check (S05-05) catches the duplicate and acks.
func (d *Dispatcher) Start(ctx context.Context, run *store.Run, dg *dag.Dag, nodeRuns []*store.NodeRun) error {
	if d.rdb == nil {
		return errors.New("dispatcher: nil redis client")
	}
	// Index node_runs by NodeID to find each one's Postgres ID when enqueuing.
	nrByID := make(map[string]*store.NodeRun, len(nodeRuns))
	for _, nr := range nodeRuns {
		nrByID[nr.NodeID] = nr
	}

	// Build parents map (target → []source) so we can count each node's
	// pending parents.
	parentCounts := make(map[string]int, len(dg.Nodes))
	for _, n := range dg.Nodes {
		parentCounts[n.ID] = 0
	}
	for _, e := range dg.Edges {
		if _, ok := parentCounts[e.Target]; ok {
			parentCounts[e.Target]++
		}
	}

	// Seed the pending hash. HSETNX so a Start re-invocation doesn't
	// re-add already-decremented entries.
	key := pendingKey(run.ID)
	pipe := d.rdb.Pipeline()
	for nodeID, n := range parentCounts {
		pipe.HSetNX(ctx, key, nodeID, n)
	}
	pipe.Expire(ctx, key, runStateTTL) // safety net so a crashed dispatcher doesn't leak Redis keys
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("dispatcher: init pending counter: %w", err)
	}

	// Enqueue all nodes whose parent count is 0.
	for nodeID, n := range parentCounts {
		if n != 0 {
			continue
		}
		nr := nrByID[nodeID]
		if nr == nil {
			return fmt.Errorf("dispatcher: root node %q has no node_run row", nodeID)
		}
		if err := d.enqueue(ctx, run.ID, nodeID, nr.Attempt); err != nil {
			return err
		}
	}
	return nil
}

// OnNodeSuccess is called by a worker after a node's executor returned
// success and the worker has persisted the terminal node_run row. The
// dispatcher decrements each child's pending counter via the Lua
// script and enqueues children whose counter hit 0.
//
// dg is the DAG the worker is already holding (loaded once per run in
// S05-05's worker processor). Passing it through avoids a re-fetch.
func (d *Dispatcher) OnNodeSuccess(ctx context.Context, dg *dag.Dag, runID uuid.UUID, completedNodeID string) error {
	children := childrenOf(dg, completedNodeID)
	if len(children) == 0 {
		// Leaf node. If every other node is also terminal, finalize the
		// run as success. Cheap: load node_runs, check.
		return d.maybeFinalizeSuccess(ctx, runID)
	}

	// Run the Lua decrement. Returns the subset of children whose
	// counter is now ≤ 0.
	key := pendingKey(runID)
	args := make([]any, len(children))
	for i, c := range children {
		args[i] = c
	}
	ready, err := d.pendingCounterScript.Run(ctx, d.rdb, []string{key}, args...).StringSlice()
	if err != nil {
		return fmt.Errorf("dispatcher: decr-parents lua: %w", err)
	}

	if len(ready) > 0 {
		// Load all node_runs so we can grab each newly-ready row's attempt.
		nrs, err := d.store.LoadNodeRuns(ctx, runID)
		if err != nil {
			return fmt.Errorf("dispatcher: load node_runs: %w", err)
		}
		byID := make(map[string]*store.NodeRun, len(nrs))
		for _, nr := range nrs {
			byID[nr.NodeID] = nr
		}
		for _, nodeID := range ready {
			nr, ok := byID[nodeID]
			if !ok {
				return fmt.Errorf("dispatcher: ready node %q has no node_run row", nodeID)
			}
			if err := d.enqueue(ctx, runID, nodeID, nr.Attempt); err != nil {
				return err
			}
		}
	}

	// Newly-enqueued children aren't leaves; just return. The eventual
	// leaf success will trigger finalization.
	return d.maybeFinalizeSuccess(ctx, runID)
}

// OnNodeFailure is called by a worker after a node's executor returned
// an error and the worker has persisted the failed node_run row. The
// dispatcher marks every still-pending node as skipped, deletes the
// pending HASH (frees Redis state), and finalizes the run as failed.
func (d *Dispatcher) OnNodeFailure(ctx context.Context, runID uuid.UUID, failedNodeID string, cause error) error {
	nrs, err := d.store.LoadNodeRuns(ctx, runID)
	if err != nil {
		return fmt.Errorf("dispatcher: load node_runs: %w", err)
	}
	for _, nr := range nrs {
		if nr.Status != store.NodePending && nr.Status != store.NodeRunning {
			continue
		}
		if nr.NodeID == failedNodeID {
			continue
		}
		if err := d.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
			Status:        store.NodeSkipped,
			SetFinishedAt: true,
		}); err != nil {
			return fmt.Errorf("dispatcher: mark %s skipped: %w", nr.NodeID, err)
		}
	}

	// Delete the pending counter — nothing else will dispatch against it.
	if err := d.rdb.Del(ctx, pendingKey(runID)).Err(); err != nil {
		return fmt.Errorf("dispatcher: delete pending hash: %w", err)
	}

	msg := "unknown error"
	if cause != nil {
		msg = cause.Error()
	}
	return d.store.FinishRun(ctx, runID, store.RunFailed, msg)
}

// OnRunCancel handles a worker noticing that a run was cancelled (the
// gateway transitioned runs.status → 'cancelling' and published on
// helmsman:run:cancel; the worker's subscriber relayed it into the
// canceller; an in-flight executor returned via context.Canceled).
//
// Effect:
//   - Every pending/running/delayed node_run for this run gets marked
//     `cancelled` (the runner-cancelled row that triggered this call
//     is already `cancelled` and stays as-is).
//   - Pending-parent hash + any delayed-job ZSET entries for this
//     run are cleared from Redis so nothing else schedules.
//   - runs.status flips to `cancelled` with the cause string captured
//     in runs.error.
//
// Safe to call multiple times — second + third invocations across
// peers see runs.status == 'cancelled' and become no-ops. (Sprint 5's
// FinishRun is also idempotent at the SQL level for the same reason.)
func (d *Dispatcher) OnRunCancel(ctx context.Context, runID uuid.UUID, cause error) error {
	r, err := d.store.LoadRun(ctx, runID)
	if err != nil {
		return fmt.Errorf("dispatcher: load run for cancel: %w", err)
	}
	if r.Status == store.RunCancelled || r.Status == store.RunFailed || r.Status == store.RunSuccess {
		// Already terminal — nothing to do.
		return nil
	}

	nrs, err := d.store.LoadNodeRuns(ctx, runID)
	if err != nil {
		return fmt.Errorf("dispatcher: load node_runs for cancel: %w", err)
	}
	for _, nr := range nrs {
		if nr.Status != store.NodePending &&
			nr.Status != store.NodeRunning &&
			nr.Status != store.NodeDelayed {
			continue
		}
		if err := d.store.UpdateNodeRun(ctx, nr.ID, store.UpdateNodeRunParams{
			Status:        store.NodeCancelled,
			ErrorClass:    "cancelled",
			SetFinishedAt: true,
		}); err != nil {
			return fmt.Errorf("dispatcher: mark %s cancelled: %w", nr.NodeID, err)
		}
	}

	// Clear Redis state for this run: the pending-parent hash + any
	// delayed-job ZSET entries that would otherwise resurface later.
	if err := d.rdb.Del(ctx, pendingKey(runID)).Err(); err != nil {
		return fmt.Errorf("dispatcher: delete pending hash: %w", err)
	}
	if err := d.purgeDelayedForRun(ctx, runID); err != nil {
		return fmt.Errorf("dispatcher: purge delayed ZSET entries: %w", err)
	}

	msg := "run cancelled"
	if cause != nil {
		msg = cause.Error()
	}
	return d.store.FinishRun(ctx, runID, store.RunCancelled, msg)
}

// purgeDelayedForRun scrubs the delayed-jobs ZSET of any entries
// whose marshaled job carries this runID — cancellation should yank
// scheduled retries / action.delay re-deliveries that would
// otherwise wake up after the run is dead.
//
// ZSET is small (Sprint 6 is a single-host dev rig). Scan-and-filter
// is the dumb-and-correct approach; Sprint 11 can swap in a per-run
// secondary index if cardinality explodes.
func (d *Dispatcher) purgeDelayedForRun(ctx context.Context, runID uuid.UUID) error {
	members, err := d.rdb.ZRange(ctx, queue.StreamDelayed, 0, -1).Result()
	if err != nil {
		return err
	}
	needle := runID.String()
	var toRemove []any
	for _, m := range members {
		// The member is the marshaled jobs.Job JSON; check for the
		// run_id field. Cheap substring match avoids deserialising
		// every entry.
		if strings.Contains(m, needle) {
			toRemove = append(toRemove, m)
		}
	}
	if len(toRemove) == 0 {
		return nil
	}
	return d.rdb.ZRem(ctx, queue.StreamDelayed, toRemove...).Err()
}

// maybeFinalizeSuccess checks whether the LATEST attempt of every node
// is `success` and finalizes the run if so. Cheap query — runs every
// time a leaf node succeeds. A converged run (single leaf, no retries)
// hits this exactly once.
//
// Sprint 6 (S06-02 retries) introduces multiple node_runs rows per
// node_id when an executor flakes. Earlier attempts stay as `failed`
// rows; the highest-attempt row holds the canonical terminal status.
// Without the "latest attempt per node" reduction, a successful retry
// (e.g., attempt 3 = success after attempts 1 and 2 failed) would
// leave maybeFinalizeSuccess wedged because the early `failed` rows
// trip the all-success check.
func (d *Dispatcher) maybeFinalizeSuccess(ctx context.Context, runID uuid.UUID) error {
	nrs, err := d.store.LoadNodeRuns(ctx, runID)
	if err != nil {
		return fmt.Errorf("dispatcher: load node_runs for finalize: %w", err)
	}
	latestByNode := make(map[string]*store.NodeRun, len(nrs))
	for _, nr := range nrs {
		if cur, ok := latestByNode[nr.NodeID]; !ok || nr.Attempt > cur.Attempt {
			latestByNode[nr.NodeID] = nr
		}
	}
	for _, nr := range latestByNode {
		if nr.Status != store.NodeSuccess {
			return nil
		}
	}
	// Every node's latest attempt succeeded. Delete the pending hash +
	// finalize the run.
	if err := d.rdb.Del(ctx, pendingKey(runID)).Err(); err != nil {
		return fmt.Errorf("dispatcher: delete pending hash: %w", err)
	}
	return d.store.FinishRun(ctx, runID, store.RunSuccess, "")
}

// enqueue is the single-site producer call so logging + error context
// stay consistent.
func (d *Dispatcher) enqueue(ctx context.Context, runID uuid.UUID, nodeID string, attempt int) error {
	if _, err := d.producer.Enqueue(ctx, jobs.New(runID, nodeID, attempt)); err != nil {
		return fmt.Errorf("dispatcher: enqueue %s/%s: %w", runID, nodeID, err)
	}
	return nil
}

// childrenOf returns every nodeID that lists parentID as a source.
// O(E) per call; the engine's DAGs are small enough this is fine.
func childrenOf(dg *dag.Dag, parentID string) []string {
	var out []string
	for _, e := range dg.Edges {
		if e.Source == parentID {
			out = append(out, e.Target)
		}
	}
	return out
}

// runStateTTL bounds how long a pending-counter HASH can live in Redis
// if every other guard fails. A run shouldn't take this long; if it
// does, Sprint 6's cancellation + Sprint 11's monitoring should fire
// first.
//
// MUST be a time.Duration. Passing a bare integer to pipe.Expire would
// be reinterpreted as nanoseconds — that masked BUG-004, where
// `24*60*60` became 86.4µs and the redis client truncated to 1s,
// silently effectively-disabling the safety net.
const runStateTTL = 24 * time.Hour

// MarshalForLog is a tiny helper for slog calls that want the job's
// JSON encoding in a log field.
func MarshalForLog(j jobs.Job) string {
	b, _ := json.Marshal(j) //nolint:errchkjson // best-effort log formatting
	return string(b)
}

// QueueProducerAdapter wraps *queue.Producer so it satisfies the
// JobProducer interface above. Keeps the dispatcher importable by
// tests that don't pull in the queue package.
type QueueProducerAdapter struct{ P *queue.Producer }

// Enqueue forwards to the underlying *queue.Producer.
func (a QueueProducerAdapter) Enqueue(ctx context.Context, j jobs.Job) (string, error) {
	return a.P.Enqueue(ctx, j)
}
