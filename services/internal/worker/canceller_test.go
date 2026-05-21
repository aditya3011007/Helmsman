package worker_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/worker"
)

func TestCanceller_WatchRunCancelsOnSignal(t *testing.T) {
	c := worker.NewCanceller()
	runID := uuid.New()

	ctx, release := c.WatchRun(context.Background(), runID)
	defer release()

	if ctx.Err() != nil {
		t.Fatalf("watch ctx already cancelled: %v", ctx.Err())
	}
	c.CancelRun(runID)

	select {
	case <-ctx.Done():
		// expected
	case <-time.After(100 * time.Millisecond):
		t.Fatal("watch ctx did not fire after CancelRun")
	}
}

func TestCanceller_CancelBeforeWatchReturnsAlreadyDone(t *testing.T) {
	c := worker.NewCanceller()
	runID := uuid.New()

	c.CancelRun(runID)

	ctx, release := c.WatchRun(context.Background(), runID)
	defer release()
	select {
	case <-ctx.Done():
		// expected — race-late watcher must still see the cancel.
	default:
		t.Fatal("expected watch ctx to be already cancelled")
	}
}

func TestCanceller_IsCancelledAfterCancelRun(t *testing.T) {
	c := worker.NewCanceller()
	runID := uuid.New()

	if c.IsCancelled(runID) {
		t.Error("IsCancelled should be false before CancelRun")
	}
	c.CancelRun(runID)
	if !c.IsCancelled(runID) {
		t.Error("IsCancelled should be true after CancelRun")
	}
}

func TestCanceller_ForgetRunResetsState(t *testing.T) {
	c := worker.NewCanceller()
	runID := uuid.New()

	c.CancelRun(runID)
	c.ForgetRun(runID)
	if c.IsCancelled(runID) {
		t.Error("ForgetRun should clear cancelled state")
	}

	// New WatchRun after ForgetRun should NOT be pre-cancelled.
	ctx, release := c.WatchRun(context.Background(), runID)
	defer release()
	if ctx.Err() != nil {
		t.Error("post-ForgetRun WatchRun should return a live context")
	}
}

func TestCanceller_MultipleWatchersAllFire(t *testing.T) {
	c := worker.NewCanceller()
	runID := uuid.New()

	ctx1, release1 := c.WatchRun(context.Background(), runID)
	defer release1()
	ctx2, release2 := c.WatchRun(context.Background(), runID)
	defer release2()
	ctx3, release3 := c.WatchRun(context.Background(), runID)
	defer release3()

	c.CancelRun(runID)

	for i, ctx := range []context.Context{ctx1, ctx2, ctx3} {
		select {
		case <-ctx.Done():
			// ok
		case <-time.After(100 * time.Millisecond):
			t.Errorf("watcher %d did not fire", i+1)
		}
	}
}

func TestCanceller_DifferentRunsAreIsolated(t *testing.T) {
	c := worker.NewCanceller()
	runA, runB := uuid.New(), uuid.New()

	ctxA, releaseA := c.WatchRun(context.Background(), runA)
	defer releaseA()
	ctxB, releaseB := c.WatchRun(context.Background(), runB)
	defer releaseB()

	c.CancelRun(runA)

	select {
	case <-ctxA.Done():
		// ok
	case <-time.After(100 * time.Millisecond):
		t.Error("runA watcher did not fire")
	}
	select {
	case <-ctxB.Done():
		t.Error("runB watcher fired even though only runA was cancelled")
	case <-time.After(50 * time.Millisecond):
		// ok
	}
}
