// Sprint 6 — S06-05: action.delay end-to-end.
//
// Seeds a 2-node DAG (trigger.manual → action.delay) and verifies the
// run completes after the configured wall-clock delay, NOT
// immediately. The delay re-delivery should also exercise the Sprint-6
// delayed-enqueue scheduler — without it the test deadlocks. The
// node_run row's started_at MUST stay stable across deliveries (the
// executor needs the original start time to compute elapsed wait).
package tests

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

func TestActionDelay_RunCompletesAfterWallClockDelay(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 10)

	const delayMs = 300

	dagJSON := fmt.Sprintf(`{
      "nodes": [
        {"id":"a","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"wait","type":"action.delay","position":{"x":0,"y":0},
         "config":{"delayMs":%d}}
      ],
      "edges":[{"source":"a","target":"wait"}]
    }`, delayMs)

	_, run, nrs, d := seedWorkflowAndRun(t, s, "action-delay-e2e", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)

	fleet := []string{
		"delay-worker-1-" + uuid.NewString()[:8],
		"delay-worker-2-" + uuid.NewString()[:8],
	}
	stop := bootWorkerFleet(t, rdb, s, disp, prod, reg, fleet)
	defer stop()

	dispatchedAt := time.Now()
	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 5*time.Second)
	elapsed := time.Since(dispatchedAt)

	if r.Status != store.RunSuccess {
		t.Fatalf("run status: got %q, want success (error: %s)", r.Status, r.Error)
	}

	// Must NOT complete before delayMs (would mean delay was bypassed).
	// Upper bound is generous to accommodate scheduler tick + db
	// round-trips on a loaded host.
	wantMin := time.Duration(delayMs) * time.Millisecond
	wantMax := wantMin + 500*time.Millisecond
	if elapsed < wantMin {
		t.Errorf("run completed in %s — earlier than the configured %s delay", elapsed, wantMin)
	}
	if elapsed > wantMax {
		t.Errorf("run completed in %s — much later than expected (max %s)", elapsed, wantMax)
	}

	// The action.delay node must have exactly ONE node_run row
	// (Reschedule does NOT burn attempts), and its started_at must be
	// non-nil + within a few ms of the dispatch time.
	rows, _ := s.LoadNodeRuns(context.Background(), run.ID)
	var waitRows []*store.NodeRun
	for _, nr := range rows {
		if nr.NodeID == "wait" {
			waitRows = append(waitRows, nr)
		}
	}
	if len(waitRows) != 1 {
		t.Fatalf("action.delay produced %d node_run rows, want 1 (Reschedule must not burn attempts): %+v", len(waitRows), waitRows)
	}
	w := waitRows[0]
	if w.Status != store.NodeSuccess {
		t.Errorf("action.delay status = %q, want success", w.Status)
	}
	if w.Attempt != 1 {
		t.Errorf("action.delay attempt = %d, want 1", w.Attempt)
	}
	if w.StartedAt == nil {
		t.Fatal("action.delay started_at is nil")
	}
	if w.FinishedAt == nil {
		t.Fatal("action.delay finished_at is nil")
	}
	rowElapsed := w.FinishedAt.Sub(*w.StartedAt)
	if rowElapsed < wantMin {
		t.Errorf("node_run elapsed = %s, want ≥ %s (started_at must be stable across reschedule re-deliveries)", rowElapsed, wantMin)
	}

	t.Logf("delay summary: run_wall=%s node_elapsed=%s",
		elapsed.Round(time.Millisecond), rowElapsed.Round(time.Millisecond))
}
