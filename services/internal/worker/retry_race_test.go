// Sprint 6 / S06-07: retry-row insertion race.
//
// When two workers race to schedule the next attempt for a
// transiently-failed node, the (run_id, node_id, attempt) unique
// constraint on node_runs guarantees exactly one InsertRetryNodeRun
// succeeds. The loser sees store.ErrNotFound and acks gracefully —
// no duplicate retry row, no double-enqueue.
//
// This test drives two Process invocations in parallel against the
// SAME delivery payload to exercise the failPersistAndJoin retry
// branch under contention. With the fake store mirroring the SQL
// constraint via its for-loop in InsertRetryNodeRun, both calls reach
// the retry branch, race on the insert, and the loser falls into the
// errors.Is(irr, store.ErrNotFound) clause and acks.
package worker_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/worker"
)

// deliveryWithCustomAck builds a delivery for (runID, nodeID, attempt)
// whose ack closure invokes the supplied func. Used by retry-race
// tests that need to count acks across multiple concurrent Process
// invocations.
func deliveryWithCustomAck(t *testing.T, runID uuid.UUID, nodeID string, attempt int, ack func(context.Context) error) *queue.Delivery {
	t.Helper()
	j := jobs.New(runID, nodeID, attempt)
	raw, err := j.Marshal()
	if err != nil {
		t.Fatalf("marshal job: %v", err)
	}
	return queue.NewDeliveryForTest("0-retry-race", j, raw, ack)
}

// TestRetryRace_TwoProcessorsAgainstSameFailingJob_ExactlyOneRetryRow
// asserts the unique-constraint race-safety: two concurrent Process
// calls handling the same (run_id, node_id, attempt) failure result
// in exactly ONE attempt-2 row and ONE retry enqueue.
func TestRetryRace_TwoProcessorsAgainstSameFailingJob_ExactlyOneRetryRow(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	fs := newFakeStore()
	fj := &fakeJoin{}
	_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, store.NodePending)

	// Seed n1's output so the template resolves.
	for _, nr := range fs.nodeRuns {
		if nr.NodeID == "n1" {
			nr.OutputJSON = []byte(`{"payload":"x"}`)
		}
	}

	reg := exec.NewRegistry()
	reg.Register("action.transform", &fakeExecutor{
		err: errors.New("flake — retryable transient"),
	})

	fp := &fakeProducer{}
	p := worker.New(fs, reg, fj, fp, slogTestLogger(), worker.Config{MaxAttempts: 3})

	d1 := deliveryFor(t, runID, "n2", 1)
	d2 := deliveryFor(t, runID, "n2", 1)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = p.Process(context.Background(), d1)
	}()
	go func() {
		defer wg.Done()
		_, _ = p.Process(context.Background(), d2)
	}()
	wg.Wait()

	// Count attempt-2 rows for n2. Must be exactly one.
	var attempt2Count int
	for _, nr := range fs.nodeRuns {
		if nr.NodeID == "n2" && nr.Attempt == 2 {
			attempt2Count++
		}
	}
	if attempt2Count != 1 {
		t.Errorf("attempt-2 rows for n2 = %d, want 1 (the unique-constraint race must dedupe)", attempt2Count)
	}

	// Count retry enqueues — the winner calls producer.EnqueueAfter
	// (or Enqueue under the immediate-retry fallback when delay <= 0).
	// Either way, exactly one retry enqueue must land.
	if got, want := len(fp.enqueued), 1; got != want {
		t.Errorf("retry enqueues = %d, want %d", got, want)
	}
	if len(fp.enqueued) > 0 && fp.enqueued[0].Attempt != 2 {
		t.Errorf("retry enqueue attempt = %d, want 2", fp.enqueued[0].Attempt)
	}
}

// TestRetryRace_DeliveryIsAlwaysAcked guards against the loser
// silently leaving the message in PEL — if either Process call's ack
// closure didn't fire, the message would replay forever and the
// retry-row race would re-fire on every reclaim.
func TestRetryRace_DeliveryIsAlwaysAcked(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	fs := newFakeStore()
	fj := &fakeJoin{}
	_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, store.NodePending)
	for _, nr := range fs.nodeRuns {
		if nr.NodeID == "n1" {
			nr.OutputJSON = []byte(`{"payload":"x"}`)
		}
	}

	reg := exec.NewRegistry()
	reg.Register("action.transform", &fakeExecutor{err: errors.New("flake")})

	fp := &fakeProducer{}
	p := worker.New(fs, reg, fj, fp, slogTestLogger(), worker.Config{MaxAttempts: 3})

	var ack1, ack2 int
	var ackMu sync.Mutex
	d1 := deliveryWithCustomAck(t, runID, "n2", 1, func(context.Context) error {
		ackMu.Lock()
		defer ackMu.Unlock()
		ack1++
		return nil
	})
	d2 := deliveryWithCustomAck(t, runID, "n2", 1, func(context.Context) error {
		ackMu.Lock()
		defer ackMu.Unlock()
		ack2++
		return nil
	})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = p.Process(context.Background(), d1)
	}()
	go func() {
		defer wg.Done()
		_, _ = p.Process(context.Background(), d2)
	}()
	wg.Wait()

	if ack1+ack2 != 2 {
		t.Errorf("ack total = %d, want 2 (winner + loser must both ack)", ack1+ack2)
	}
}
