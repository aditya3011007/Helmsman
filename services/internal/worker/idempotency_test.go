// Sprint 6 / S06-07: idempotency on re-delivered jobs.
//
// PEL re-deliveries (a peer reclaiming an idle message via XAUTOCLAIM)
// must NOT re-execute work that already completed. The processor's
// first-line defence is the terminal-status check at the top of
// Process(): if the node_run row is already in a terminal status, ack
// + return without touching the executor.
//
// Sprint 5 covered NodeSuccess in a single test. Sprint 6 extends to
// every terminal status (failed / skipped / cancelled) AND verifies
// that the new non-terminal `delayed` status (S06-05) does NOT
// short-circuit — a re-delivered action.delay job must re-enter the
// executor so its rescheduled wait can resolve.
package worker_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/worker"
)

// deliveryWithAckCounter is a sibling of deliveryFor (processor_test.go)
// whose ack closure increments the supplied counter, letting tests
// assert the ack fired exactly once on the idempotency path.
func deliveryWithAckCounter(t *testing.T, runID uuid.UUID, nodeID string, attempt int, counter *int) *queue.Delivery {
	t.Helper()
	j := jobs.New(runID, nodeID, attempt)
	raw, err := j.Marshal()
	if err != nil {
		t.Fatalf("marshal job: %v", err)
	}
	return queue.NewDeliveryForTest("0-idempotency-test", j, raw, func(context.Context) error {
		*counter++
		return nil
	})
}

func TestProcessor_TerminalStates_AckWithoutExecuteOrUpdate(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	cases := []struct {
		name       string
		seedStatus string
	}{
		{name: "success", seedStatus: store.NodeSuccess},
		{name: "failed", seedStatus: store.NodeFailed},
		{name: "skipped", seedStatus: store.NodeSkipped},
		{name: "cancelled", seedStatus: store.NodeCancelled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeStore()
			fj := &fakeJoin{}
			_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, tc.seedStatus)

			// Wire an executor that would PANIC if invoked — confirms
			// the short-circuit never reaches the executor layer.
			reg := exec.NewRegistry()
			reg.Register("action.transform", &fakeExecutor{
				fn: func(context.Context, exec.NodeView, exec.Inputs) (exec.Output, error) {
					t.Fatalf("executor must NOT run for terminal status %q", tc.seedStatus)
					return nil, nil
				},
			})

			ackedCount := 0
			d := deliveryWithAckCounter(t, runID, "n2", 1, &ackedCount)

			p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
			status, perr := p.Process(context.Background(), d)
			if perr != nil {
				t.Fatalf("Process returned error: %v", perr)
			}

			// The reported status should match the seeded terminal value.
			if status != tc.seedStatus {
				t.Errorf("returned status = %q, want %q", status, tc.seedStatus)
			}
			// No persistence side-effects.
			if len(fs.updateCalls) != 0 {
				t.Errorf("expected 0 UpdateNodeRun calls on terminal short-circuit, got %d: %+v",
					len(fs.updateCalls), fs.updateCalls)
			}
			if len(fs.finishCalls) != 0 {
				t.Errorf("expected 0 FinishRun calls, got %+v", fs.finishCalls)
			}
			// No join callbacks.
			if total := len(fj.successes) + len(fj.failures) + len(fj.cancels); total != 0 {
				t.Errorf("expected 0 join callbacks, got %d", total)
			}
			// Exactly one ack — re-delivery must be ack'd or the message
			// stays in PEL forever and the next reclaim cycle re-fires.
			if ackedCount != 1 {
				t.Errorf("expected exactly 1 ack on terminal short-circuit, got %d", ackedCount)
			}
		})
	}
}

// TestProcessor_DelayedNotTerminal_ContinuesExecution exercises the
// inverse of the terminal-check: a re-delivery for a node currently
// in `delayed` status MUST re-enter the executor (it's how
// action.delay's wait resolves). Without this branch, an
// action.delay node would be acked as a no-op on the second delivery
// and never finish.
func TestProcessor_DelayedNotTerminal_ContinuesExecution(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	fs := newFakeStore()
	fj := &fakeJoin{}
	_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, store.NodeDelayed)

	// Seed n2's started_at well in the past so the real action.delay
	// executor would have returned success by now (not material to this
	// fake-executor test but mirrors the production code path). Also
	// seed n1's output so template resolution doesn't bail.
	pastStart := time.Now().Add(-1 * time.Hour)
	for _, nr := range fs.nodeRuns {
		if nr.NodeID == "n2" {
			nr.StartedAt = &pastStart
		}
		if nr.NodeID == "n1" {
			nr.OutputJSON = []byte(`{"payload":"x"}`)
		}
	}

	executed := false
	reg := exec.NewRegistry()
	reg.Register("action.transform", &fakeExecutor{
		fn: func(context.Context, exec.NodeView, exec.Inputs) (exec.Output, error) {
			executed = true
			return exec.Output{"resumed": true}, nil
		},
	})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, runID, "n2", 1)
	_, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if !executed {
		t.Fatal("executor was NOT called for a re-delivery of a `delayed` row — short-circuit ate the message")
	}
}

// TestProcessor_CancelledRunShortCircuits exercises S06-06's IsCancelled
// path: a re-delivery that arrives AFTER worker.PublishRunCancel
// fired (cancel landed before this worker picked the message up)
// must NOT reach the executor. The row is stamped `cancelled` and
// the delivery is acked.
func TestProcessor_CancelledRunShortCircuits(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	fs := newFakeStore()
	fj := &fakeJoin{}
	_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, store.NodePending)

	reg := exec.NewRegistry()
	reg.Register("action.transform", &fakeExecutor{
		fn: func(context.Context, exec.NodeView, exec.Inputs) (exec.Output, error) {
			t.Fatal("executor must NOT run when run is already cancelled")
			return nil, nil
		},
	})

	canceller := worker.NewCanceller()
	canceller.CancelRun(runID) // gateway already cancelled before we picked the job

	ackedCount := 0
	d := deliveryWithAckCounter(t, runID, "n2", 1, &ackedCount)

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{
		Canceller: canceller,
	})
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if status != store.NodeCancelled {
		t.Errorf("status = %q, want cancelled", status)
	}
	if ackedCount != 1 {
		t.Errorf("ack count = %d, want 1", ackedCount)
	}
	// The row must be stamped cancelled — exactly one UpdateNodeRun
	// (not zero — we WANT the row's status to flip from pending so
	// the dispatcher's already-cancelled finalisation finds it).
	if len(fs.updateCalls) != 1 {
		t.Errorf("expected 1 UpdateNodeRun (status=cancelled), got %d", len(fs.updateCalls))
	}
	if got := fs.updateCalls[0].Status; got != store.NodeCancelled {
		t.Errorf("UpdateNodeRun status = %q, want cancelled", got)
	}
	if got := fs.updateCalls[0].ErrorClass; got != exec.ClassCancelled {
		t.Errorf("UpdateNodeRun error_class = %q, want %q", got, exec.ClassCancelled)
	}
}
