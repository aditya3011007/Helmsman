// Sprint 6 / S06-07: idempotency end-to-end.
//
// Mirrors the unit-level idempotency tests in internal/worker/, but
// drives the WHOLE stack — live Postgres + Redis + worker processor
// — to make sure the terminal-status short-circuit composes with
// XADD/XREADGROUP/XACK rather than just with the fakeStore.
//
// Scenario: pre-write a `success` node_run row to Postgres, then
// manually XADD a job for that (run, node, attempt). A booted worker
// fleet consumes the message, sees the row is already terminal, and
// acks without re-executing. PostCondition: no new attempts inserted,
// no extra UpdateNodeRun side-effects, no message left in PEL.
package tests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

// TestIdempotency_ReDeliveryOfTerminalNodeIsNoOp seeds a tiny linear
// workflow, marks n2 as `success` directly in Postgres (simulating
// "the worker that processed n2 acked but the message got reclaimed
// before XACK could land"), enqueues an n2-attempt-1 job, and
// verifies the worker fleet acks the message without re-executing.
func TestIdempotency_ReDeliveryOfTerminalNodeIsNoOp(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 12)
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")

	// A 2-node linear DAG. n1 = trigger.manual (cheap), n2 =
	// action.transform — but we never expect it to run because n2 is
	// already terminal.
	const dagJSON = `{
      "nodes": [
        {"id":"n1","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"n2","type":"action.transform","position":{"x":0,"y":0},
         "config":{"mapping":{"never":"executed"}}}
      ],
      "edges":[{"source":"n1","target":"n2"}]
    }`

	_, run, nrs, _ := seedWorkflowAndRun(t, s, "idempotency-redelivery", dagJSON)

	// Pre-mark n2 as success — that's the "already done" precondition.
	var n2RowID uuid.UUID
	for _, nr := range nrs {
		if nr.NodeID == "n2" {
			n2RowID = nr.ID
		}
	}
	if n2RowID == uuid.Nil {
		t.Fatal("could not find n2 in the seeded node_runs")
	}
	now := time.Now()
	if err := s.UpdateNodeRun(context.Background(), n2RowID, store.UpdateNodeRunParams{
		Status:        store.NodeSuccess,
		WorkerID:      "pre-seed",
		OutputJSON:    []byte(`{"pre":"seeded"}`),
		SetStartedAt:  true,
		SetFinishedAt: true,
	}); err != nil {
		t.Fatalf("pre-seed n2 success: %v", err)
	}
	_ = now

	// Boot a fleet — same shape as parallel_branches_test.bootWorkerFleet
	// without the canceller (S06-07 doesn't exercise cancellation).
	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)
	stop := bootWorkerFleet(t, rdb, s, disp, prod, reg, []string{
		"idemp-worker-1-" + uuid.NewString()[:8],
	})
	defer stop()

	// Skip the dispatcher's natural enqueue (which would race the
	// pre-seeded row) and manually XADD an n2 job. This simulates the
	// reclaim scenario directly.
	job := jobs.New(run.ID, "n2", 1)
	if _, err := prod.Enqueue(context.Background(), job); err != nil {
		t.Fatalf("manual enqueue: %v", err)
	}

	// Wait for the message to drain from the consumer group's pending
	// list — that's the signal the worker acked. Generous timeout
	// because the worker has BlockMs=200 idle reads.
	if !waitForPELEmpty(t, rdb, 5*time.Second) {
		t.Fatal("PEL did not drain — worker may not have acked the re-delivered terminal job")
	}

	// n2's row should still be success with the pre-seeded output.
	// Any executor-run side effect would overwrite output_json.
	reloaded, _ := s.LoadNodeRuns(context.Background(), run.ID)
	var n2Reloaded *store.NodeRun
	attempt2Count := 0
	for _, nr := range reloaded {
		if nr.NodeID == "n2" && nr.Attempt == 1 {
			n2Reloaded = nr
		}
		if nr.NodeID == "n2" && nr.Attempt > 1 {
			attempt2Count++
		}
	}
	if n2Reloaded == nil {
		t.Fatal("n2 attempt 1 row vanished")
	}
	if n2Reloaded.Status != store.NodeSuccess {
		t.Errorf("n2 status changed to %q (idempotency violation)", n2Reloaded.Status)
	}
	// Postgres jsonb canonicalises whitespace; compare semantically.
	var reloadedOut map[string]any
	if err := json.Unmarshal(n2Reloaded.OutputJSON, &reloadedOut); err != nil {
		t.Errorf("n2 output_json no longer valid JSON: %v", err)
	} else if reloadedOut["pre"] != "seeded" {
		t.Errorf("n2 output_json mutated: got %v, want {pre:seeded}", reloadedOut)
	}
	if attempt2Count != 0 {
		t.Errorf("a retry row was created (%d attempt-2 rows) — terminal short-circuit should never InsertRetryNodeRun", attempt2Count)
	}
	if n2Reloaded.WorkerID != "pre-seed" {
		t.Errorf("n2 worker_id mutated: got %q, want pre-seed", n2Reloaded.WorkerID)
	}
}

// waitForPELEmpty polls XPENDING for the workers consumer group on
// the main stream until the pending-list count drops to zero or
// timeout fires. Returns true on drain, false on timeout.
func waitForPELEmpty(t *testing.T, rdb *redis.Client, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		summary, err := rdb.XPending(context.Background(), queue.StreamJobs, queue.GroupWorkers).Result()
		if err == nil && summary.Count == 0 {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}
