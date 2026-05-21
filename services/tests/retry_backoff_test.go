// Sprint 6 — S06-02: exponential backoff with jitter, end-to-end.
//
// Drives a flaky upstream (503 twice → 200 once) through the
// dispatcher → ZSET → scheduler → worker → backoff → retry path. Pins
// the per-node retry config to a fast curve (baseDelayMs=100,
// maxAttempts=3) so the test runs in well under a second while still
// observing the doubling between attempts within the jitter window.
package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

// TestRetryBackoff_FlakyUpstreamRetriesWithIncreasingDelay verifies:
//
//   1. A 503 → 503 → 200 server triggers exactly 3 node_runs rows for
//      the action.http node: attempts 1 (failed), 2 (failed), 3 (success).
//   2. The retry waits respect the per-node config.retry override —
//      attempt-2 starts at least ~baseDelayMs after attempt-1 finishes,
//      attempt-3 starts at least ~2*baseDelayMs after attempt-2 (within
//      the jitter window).
//   3. The run terminates as success — the third attempt's 200 finishes
//      the workflow.
func TestRetryBackoff_FlakyUpstreamRetriesWithIncreasingDelay(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 9)
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")

	// Flaky upstream: 503 on the first two requests, 200 on the third.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"err":"flake"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	const baseDelayMs = 100 // 100ms keeps the test under a second.
	dagJSON := fmt.Sprintf(`{
      "nodes": [
        {"id":"a","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"http","type":"action.http","position":{"x":0,"y":0},
         "config":{
           "method":"GET","url":%q,"headers":{},"timeoutMs":3000,
           "retry":{"maxAttempts":3,"baseDelayMs":%d}
         }}
      ],
      "edges":[{"source":"a","target":"http"}]
    }`, srv.URL, baseDelayMs)

	_, run, nrs, d := seedWorkflowAndRun(t, s, "retry-backoff", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)

	// Use the fleet helper so the scheduler goroutine drains delayed
	// retries; without it the run would deadlock waiting for the ZSET
	// to fire.
	fleet := []string{
		"retry-worker-1-" + uuid.NewString()[:8],
		"retry-worker-2-" + uuid.NewString()[:8],
	}
	stop := bootWorkerFleet(t, rdb, s, disp, prod, reg, fleet)
	defer stop()

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	// Inline poll w/ diagnostic dump on timeout so we can see what
	// state the run is stuck in (waitForTerminalRun would t.Fatal
	// before logging anything useful).
	deadline := time.Now().Add(10 * time.Second)
	var r *store.Run
	for time.Now().Before(deadline) {
		r, _ = s.LoadRun(context.Background(), run.ID)
		if r != nil && (r.Status == store.RunSuccess || r.Status == store.RunFailed || r.Status == store.RunCancelled) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if r == nil || (r.Status != store.RunSuccess && r.Status != store.RunFailed && r.Status != store.RunCancelled) {
		rows, _ := s.LoadNodeRuns(context.Background(), run.ID)
		t.Logf("run did not terminate; last run status=%v", func() string {
			if r == nil {
				return "<nil>"
			}
			return r.Status
		}())
		t.Logf("upstream call count: %d", calls.Load())
		for _, nr := range rows {
			t.Logf("node_run: node=%s attempt=%d status=%s error=%q worker=%s",
				nr.NodeID, nr.Attempt, nr.Status, nr.Error, nr.WorkerID)
		}
		// Also dump the delayed ZSET so we can see if jobs are stuck.
		zEntries, _ := rdb.ZRangeWithScores(context.Background(), queue.StreamDelayed, 0, -1).Result()
		for _, z := range zEntries {
			t.Logf("delayed ZSET: score=%v member=%v", z.Score, z.Member)
		}
		t.Fatal("run did not reach terminal status within 10s")
	}
	if r.Status != store.RunSuccess {
		rows, _ := s.LoadNodeRuns(context.Background(), run.ID)
		for _, nr := range rows {
			t.Logf("node_run: node=%s attempt=%d status=%s error=%q worker=%s",
				nr.NodeID, nr.Attempt, nr.Status, nr.Error, nr.WorkerID)
		}
		t.Fatalf("run status: got %q, want success (error: %s)", r.Status, r.Error)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("upstream call count = %d, want 3 (2 fails + 1 success)", got)
	}

	// Group node_runs by NodeID + attempt for clean assertions.
	reloaded, _ := s.LoadNodeRuns(context.Background(), run.ID)
	byNodeAttempt := map[string]map[int]*store.NodeRun{}
	for _, nr := range reloaded {
		if _, ok := byNodeAttempt[nr.NodeID]; !ok {
			byNodeAttempt[nr.NodeID] = map[int]*store.NodeRun{}
		}
		byNodeAttempt[nr.NodeID][nr.Attempt] = nr
	}

	// Trigger node ran once successfully.
	if a := byNodeAttempt["a"]; len(a) != 1 || a[1] == nil || a[1].Status != store.NodeSuccess {
		t.Errorf("trigger node `a`: want 1 success attempt, got %+v", a)
	}

	// HTTP node: 3 attempts with statuses failed/failed/success. The
	// two failed rows must carry error_class=http_5xx (Sprint 6
	// S06-03 classification); the success row clears the class.
	httpAttempts := byNodeAttempt["http"]
	if len(httpAttempts) != 3 {
		t.Fatalf("http node attempts = %d, want 3 (got rows: %+v)", len(httpAttempts), httpAttempts)
	}
	wantPerAttempt := map[int]struct {
		Status     string
		ErrorClass string
	}{
		1: {store.NodeFailed, "http_5xx"},
		2: {store.NodeFailed, "http_5xx"},
		3: {store.NodeSuccess, ""}, // success → class stays empty.
	}
	for n, want := range wantPerAttempt {
		nr := httpAttempts[n]
		if nr == nil {
			t.Errorf("http attempt %d: missing row", n)
			continue
		}
		if nr.Status != want.Status {
			t.Errorf("http attempt %d: status=%q, want %q (error=%s)", n, nr.Status, want.Status, nr.Error)
		}
		if nr.ErrorClass != want.ErrorClass {
			t.Errorf("http attempt %d: error_class=%q, want %q", n, nr.ErrorClass, want.ErrorClass)
		}
	}

	// Timing: backoff curve = base * 2^(attempt-1) * jitter, jitter in
	// [0.5, 1.5). After attempt 1 fails, attempt 2 should fire at least
	// 0.5×base ≈ 50ms later. After attempt 2 fails, attempt 3 should
	// fire at least 0.5×2×base ≈ 100ms later. Upper bound is 1.5×curve
	// + scheduler tick + dispatcher round-trip — give generous headroom
	// to keep the test stable.
	const base = baseDelayMs * time.Millisecond
	gapAttempt2 := durationBetween(httpAttempts[1].FinishedAt, httpAttempts[2].StartedAt)
	gapAttempt3 := durationBetween(httpAttempts[2].FinishedAt, httpAttempts[3].StartedAt)

	// Lower bounds are the jitter floor (0.5x). Upper bounds allow
	// 1.5x jitter + ~150ms slack for scheduler + db round-trip on a
	// loaded CI runner.
	if gapAttempt2 < base/2 || gapAttempt2 > 3*base/2+150*time.Millisecond {
		t.Errorf("attempt-2 wait = %s, want ~%s (base*1, jitter [0.5,1.5))", gapAttempt2, base)
	}
	if gapAttempt3 < base || gapAttempt3 > 3*base+150*time.Millisecond {
		t.Errorf("attempt-3 wait = %s, want ~%s (base*2, jitter [0.5,1.5))", gapAttempt3, 2*base)
	}

	t.Logf("retry-backoff summary: attempt2_wait=%s attempt3_wait=%s upstream_calls=%d",
		gapAttempt2.Round(time.Millisecond),
		gapAttempt3.Round(time.Millisecond),
		calls.Load())
}

// durationBetween returns from→to as a Duration, or 0 if either side
// is nil. Helper for the timing assertions.
func durationBetween(from, to *time.Time) time.Duration {
	if from == nil || to == nil {
		return 0
	}
	return to.Sub(*from)
}
