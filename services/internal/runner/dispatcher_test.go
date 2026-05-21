package runner_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

// requireRedisDispatcher opens a Redis client + FLUSHDBs db=2 so
// dispatcher tests don't collide with queue tests on db=1 or app
// state on db=0.
func requireRedisDispatcher(t *testing.T) *redis.Client {
	t.Helper()
	dsn := "redis://localhost:6380/2"
	if v := os.Getenv("REDIS_URL_DISPATCHER_TEST"); v != "" {
		dsn = v
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rdb, err := queue.Open(ctx, dsn)
	if err != nil {
		t.Skipf("Redis unreachable at %s — skipping dispatcher integration: %v", dsn, err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		t.Fatalf("flushdb: %v", err)
	}
	return rdb
}

// recordingProducer captures every job that would have been enqueued.
type recordingProducer struct {
	mu  sync.Mutex
	got []jobs.Job
}

func (r *recordingProducer) Enqueue(_ context.Context, j jobs.Job) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, j)
	return "0-0", nil
}

func (r *recordingProducer) jobs() []jobs.Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]jobs.Job, len(r.got))
	copy(out, r.got)
	return out
}

// dispatcherStore extends fakeStore with LoadNodeRuns + LoadRun for
// dispatcher tests.
type dispatcherStore struct {
	*fakeStore
	nodeRuns []*store.NodeRun
	run      *store.Run // optional; nil → LoadRun returns ErrNotFound
}

func (d *dispatcherStore) LoadNodeRuns(_ context.Context, _ uuid.UUID) ([]*store.NodeRun, error) {
	out := make([]*store.NodeRun, len(d.nodeRuns))
	for i, nr := range d.nodeRuns {
		// Return a copy reflecting the latest stored status.
		copyNR := *nr
		if calls := d.updates[nr.ID]; len(calls) > 0 {
			copyNR.Status = calls[len(calls)-1].Status
		}
		out[i] = &copyNR
	}
	return out, nil
}

func (d *dispatcherStore) LoadRun(_ context.Context, _ uuid.UUID) (*store.Run, error) {
	if d.run == nil {
		return nil, store.ErrNotFound
	}
	r := *d.run
	return &r, nil
}

// ─── Dispatcher.Start: seeds counter + enqueues roots ────────────────────────

func TestDispatcher_StartEnqueuesRootsOnly(t *testing.T) {
	rdb := requireRedisDispatcher(t)
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("n1", "test.trig", nil),
			mkNode("n2", "test.act", nil),
		},
		Edges: []dag.Edge{{Source: "n1", Target: "n2"}},
	}
	run, nrs := newRunSkeleton(t, []string{"n1", "n2"})
	ds := &dispatcherStore{fakeStore: newFakeStore(), nodeRuns: nrs}
	prod := &recordingProducer{}

	disp := runner.NewDispatcher(ds, prod, rdb)
	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("start: %v", err)
	}

	enq := prod.jobs()
	if len(enq) != 1 {
		t.Fatalf("enqueued: got %d, want 1 (just n1)", len(enq))
	}
	if enq[0].NodeID != "n1" {
		t.Errorf("first job: got %s, want n1", enq[0].NodeID)
	}

	// n2's pending count in the Redis HASH should be 1.
	got, _ := rdb.HGet(context.Background(), "helmsman:run:"+run.ID.String()+":pending", "n2").Int()
	if got != 1 {
		t.Errorf("n2 pending count: got %d, want 1", got)
	}
}

// ─── Lua decrement: diamond DAG join semantics ───────────────────────────────

func TestDispatcher_OnNodeSuccess_DiamondJoin(t *testing.T) {
	rdb := requireRedisDispatcher(t)
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("a", "test.trig", nil),
			mkNode("b", "test.act", nil),
			mkNode("c", "test.act", nil),
			mkNode("d", "test.sink", nil),
		},
		Edges: []dag.Edge{
			{Source: "a", Target: "b"},
			{Source: "a", Target: "c"},
			{Source: "b", Target: "d"},
			{Source: "c", Target: "d"},
		},
	}
	run, nrs := newRunSkeleton(t, []string{"a", "b", "c", "d"})
	ds := &dispatcherStore{fakeStore: newFakeStore(), nodeRuns: nrs}
	prod := &recordingProducer{}

	disp := runner.NewDispatcher(ds, prod, rdb)
	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("start: %v", err)
	}

	// After Start: a should be enqueued; pending hash has b=1, c=1, d=2.
	if got := mustHGet(t, rdb, run.ID, "d"); got != 2 {
		t.Errorf("d pending after start: got %d, want 2", got)
	}

	// a completes → enqueue b + c. d's counter doesn't move.
	if err := disp.OnNodeSuccess(context.Background(), d, run.ID, "a"); err != nil {
		t.Fatalf("on a success: %v", err)
	}
	if got := mustHGet(t, rdb, run.ID, "d"); got != 2 {
		t.Errorf("d pending after a: got %d, want 2", got)
	}

	// b completes → d's counter drops to 1, still not ready.
	if err := disp.OnNodeSuccess(context.Background(), d, run.ID, "b"); err != nil {
		t.Fatalf("on b success: %v", err)
	}
	if got := mustHGet(t, rdb, run.ID, "d"); got != 1 {
		t.Errorf("d pending after b: got %d, want 1", got)
	}

	// c completes → d's counter drops to 0, d is enqueued.
	if err := disp.OnNodeSuccess(context.Background(), d, run.ID, "c"); err != nil {
		t.Fatalf("on c success: %v", err)
	}

	enq := prod.jobs()
	enqIDs := map[string]int{}
	for _, j := range enq {
		enqIDs[j.NodeID]++
	}
	if enqIDs["d"] != 1 {
		t.Errorf("d should be enqueued exactly once, got %d (all enqs: %v)", enqIDs["d"], enqIDs)
	}
}

func mustHGet(t *testing.T, rdb *redis.Client, runID uuid.UUID, field string) int {
	t.Helper()
	v, err := rdb.HGet(context.Background(), "helmsman:run:"+runID.String()+":pending", field).Int()
	if err != nil {
		t.Fatalf("hget %s: %v", field, err)
	}
	return v
}

// ─── Idempotency on re-delivered parent success ──────────────────────────────
//
// Per ADR-015, re-delivered parent success will decrement a child's
// counter below 0 → the child enqueues a second time. The worker's
// node_runs-terminal-status check (S05-05) handles the duplicate.
// This test pins that re-delivery does NOT silently lose a job —
// the duplicate-enqueue is observable to the caller (and the worker
// will ack+no-op it).

func TestDispatcher_OnNodeSuccess_ReDeliveryProducesDuplicate(t *testing.T) {
	rdb := requireRedisDispatcher(t)
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("p", "test.trig", nil),
			mkNode("c", "test.act", nil),
		},
		Edges: []dag.Edge{{Source: "p", Target: "c"}},
	}
	run, nrs := newRunSkeleton(t, []string{"p", "c"})
	ds := &dispatcherStore{fakeStore: newFakeStore(), nodeRuns: nrs}
	prod := &recordingProducer{}
	disp := runner.NewDispatcher(ds, prod, rdb)

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("start: %v", err)
	}
	// First parent success → c enqueued.
	if err := disp.OnNodeSuccess(context.Background(), d, run.ID, "p"); err != nil {
		t.Fatalf("on p success: %v", err)
	}
	// Re-delivered parent success → c enqueued AGAIN (acceptable; worker idempotency).
	if err := disp.OnNodeSuccess(context.Background(), d, run.ID, "p"); err != nil {
		t.Fatalf("on p success (re-delivery): %v", err)
	}
	counts := map[string]int{}
	for _, j := range prod.jobs() {
		counts[j.NodeID]++
	}
	if counts["c"] != 2 {
		t.Errorf("c enqueue count under re-delivery: got %d, want 2 (ADR-015 documented)", counts["c"])
	}
	// p was the root — enqueued once at Start, not by OnNodeSuccess.
	if counts["p"] != 1 {
		t.Errorf("p enqueue count: got %d, want 1", counts["p"])
	}
}

// ─── OnNodeFailure: marks skipped + finalizes ────────────────────────────────

func TestDispatcher_OnNodeFailure_SkipsRemainingAndFinalizes(t *testing.T) {
	rdb := requireRedisDispatcher(t)
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("a", "test.trig", nil),
			mkNode("b", "test.boom", nil),
			mkNode("c", "test.act", nil),
		},
		Edges: []dag.Edge{
			{Source: "a", Target: "b"},
			{Source: "b", Target: "c"},
		},
	}
	run, nrs := newRunSkeleton(t, []string{"a", "b", "c"})
	ds := &dispatcherStore{fakeStore: newFakeStore(), nodeRuns: nrs}
	prod := &recordingProducer{}

	disp := runner.NewDispatcher(ds, prod, rdb)
	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("start: %v", err)
	}
	// Simulate a + b processed (b fails).
	boom := errors.New("ka-boom")
	if err := disp.OnNodeFailure(context.Background(), run.ID, "b", boom); err != nil {
		t.Fatalf("on b failure: %v", err)
	}

	// c (pending) should be marked skipped.
	if got := ds.finalStatus(nrs[2].ID); got != store.NodeSkipped {
		t.Errorf("c status: got %q, want skipped", got)
	}

	// Run finalized as failed with boom's message.
	if ds.finish == nil || ds.finish.Status != store.RunFailed {
		t.Fatalf("finish: %+v", ds.finish)
	}
	if ds.finish.Error != "ka-boom" {
		t.Errorf("finish.Error: got %q, want ka-boom", ds.finish.Error)
	}

	// Pending hash should be cleared.
	exists, _ := rdb.Exists(context.Background(), "helmsman:run:"+run.ID.String()+":pending").Result()
	if exists != 0 {
		t.Error("pending hash should be deleted after failure")
	}
}

// ─── Leaf success → run finalized success ────────────────────────────────────

func TestDispatcher_OnNodeSuccess_LeafFinalizesRun(t *testing.T) {
	rdb := requireRedisDispatcher(t)
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("only", "test.trig", nil),
		},
	}
	run, nrs := newRunSkeleton(t, []string{"only"})
	// Pre-mark the only node as success in the fake store so
	// maybeFinalizeSuccess sees all-terminal.
	ds := &dispatcherStore{fakeStore: newFakeStore(), nodeRuns: nrs}
	ds.updates[nrs[0].ID] = []store.UpdateNodeRunParams{{Status: store.NodeSuccess}}

	prod := &recordingProducer{}
	disp := runner.NewDispatcher(ds, prod, rdb)
	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := disp.OnNodeSuccess(context.Background(), d, run.ID, "only"); err != nil {
		t.Fatalf("on success: %v", err)
	}
	if ds.finish == nil || ds.finish.Status != store.RunSuccess {
		t.Errorf("finish: %+v", ds.finish)
	}
}
