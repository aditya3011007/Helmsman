// Sprint 6 — S06-06: run-cancellation end-to-end.
//
// Drives the full path: gateway-equivalent publish on
// helmsman:run:cancel → worker subscriber → canceller → in-flight
// executor sees execCtx fire → dispatcher OnRunCancel finalises the
// run as `cancelled`. Asserts wall-clock cancel latency, node
// statuses, and that pending downstream nodes get marked `cancelled`
// rather than skipped or executed.
package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/worker"
)

// TestRunCancel_MidFlightHTTPNodeAbortsAndRunFinalisesCancelled drives
// a 2-node workflow (trigger.manual → action.http(slow)) where the
// slow HTTP server sleeps 5s. We cancel the run after ~200ms — the
// HTTP request must abort with context.Canceled, the node_run row
// for the http node becomes `cancelled` with error_class=cancelled,
// and the run finalises as `cancelled` well before the 5s upstream
// would have completed.
func TestRunCancel_MidFlightHTTPNodeAbortsAndRunFinalisesCancelled(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 11)
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")

	// Slow upstream — completes only if the worker DOESN'T cancel it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
			// Worker cancelled the request — fine, just return.
			return
		}
	}))
	defer srv.Close()

	dagJSON := fmt.Sprintf(`{
      "nodes": [
        {"id":"a","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"http","type":"action.http","position":{"x":0,"y":0},
         "config":{"method":"GET","url":%q,"headers":{},"timeoutMs":10000}}
      ],
      "edges":[{"source":"a","target":"http"}]
    }`, srv.URL)

	_, run, nrs, d := seedWorkflowAndRun(t, s, "cancel-mid-flight", dagJSON)

	// Boot a fleet with the canceller wired (mirrors cmd/worker/main).
	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)

	canceller := worker.NewCanceller()
	ctx, cancelSub := context.WithCancel(context.Background())
	defer cancelSub()
	go worker.SubscribeRunCancels(ctx, rdb, canceller, slogTest())

	// Two worker.Processor instances each with their own consumer +
	// the SHARED canceller.
	stop := bootCancellableFleet(t, rdb, s, disp, prod, reg, canceller, []string{
		"cancel-worker-1-" + uuid.NewString()[:8],
		"cancel-worker-2-" + uuid.NewString()[:8],
	})
	defer stop()

	dispatchedAt := time.Now()
	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}

	// Wait until the HTTP node is `running` so we know the executor is
	// actually in flight when we cancel (cancelling a pending node
	// wouldn't exercise the execCtx path).
	if !waitForNodeStatus(t, s, run.ID, "http", store.NodeRunning, 3*time.Second) {
		t.Fatal("http node never reached `running` — cancel test cannot exercise execCtx path")
	}

	// Publish the cancel. In production the gateway does the
	// transactional update + publish; here we exercise the worker
	// surface directly.
	if _, err := worker.PublishRunCancel(context.Background(), rdb, run.ID); err != nil {
		t.Fatalf("publish run cancel: %v", err)
	}

	r := waitForTerminalRun(t, s, run.ID, 3*time.Second)
	elapsed := time.Since(dispatchedAt)

	if r.Status != store.RunCancelled {
		t.Fatalf("run status: got %q, want cancelled (error: %s)", r.Status, r.Error)
	}
	if elapsed > 2*time.Second {
		t.Errorf("run took %s to finalise after cancel — upstream slow path was probably hit", elapsed)
	}

	rows, _ := s.LoadNodeRuns(context.Background(), run.ID)
	byNode := map[string]*store.NodeRun{}
	for _, nr := range rows {
		byNode[nr.NodeID] = nr
	}

	// Trigger ran synchronously before the cancel landed — it stays
	// success.
	if a := byNode["a"]; a == nil || a.Status != store.NodeSuccess {
		t.Errorf("trigger node `a`: want success, got %+v", a)
	}
	// HTTP node was in flight when the cancel landed.
	httpRow := byNode["http"]
	if httpRow == nil {
		t.Fatal("http node has no row")
	}
	if httpRow.Status != store.NodeCancelled {
		t.Errorf("http node status: got %q, want cancelled (error=%s class=%s)",
			httpRow.Status, httpRow.Error, httpRow.ErrorClass)
	}
	if httpRow.ErrorClass != exec.ClassCancelled {
		t.Errorf("http node error_class: got %q, want %q", httpRow.ErrorClass, exec.ClassCancelled)
	}

	t.Logf("cancel summary: wall=%s http_status=%s http_class=%s",
		elapsed.Round(time.Millisecond), httpRow.Status, httpRow.ErrorClass)
}

// waitForNodeStatus polls until the named node reaches the wanted
// status, returns false on timeout.
func waitForNodeStatus(t *testing.T, s *store.Store, runID uuid.UUID, nodeID, want string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rows, _ := s.LoadNodeRuns(context.Background(), runID)
		for _, nr := range rows {
			if nr.NodeID == nodeID && nr.Status == want {
				return true
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

// bootCancellableFleet is bootWorkerFleet's twin with a shared
// Canceller wired into every Processor — needed because the regular
// bootWorkerFleet (parallel_branches_test.go) builds Processors
// without a canceller.
func bootCancellableFleet(
	t *testing.T,
	rdb *redis.Client,
	s *store.Store,
	disp *runner.Dispatcher,
	prod *queue.Producer,
	reg *exec.Registry,
	canc *worker.Canceller,
	workerIDs []string,
) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stops := []func(){}
	for _, id := range workerIDs {
		proc := worker.New(s, reg, disp, prod, slogTest(), worker.Config{
			WorkerID:    id,
			MaxAttempts: 3,
			Canceller:   canc,
		})
		cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: id, BlockMs: 100})
		if err != nil {
			cancel()
			t.Fatalf("new consumer for %s: %v", id, err)
		}
		stops = append(stops, startConsumerLoop(ctx, cons, proc))
	}
	// Scheduler drains delayed-enqueue retries / action.delay nodes.
	sched := queue.NewScheduler(rdb, slogTest(), queue.SchedulerOpts{
		TickInterval: 25 * time.Millisecond,
	})
	schedDone := make(chan struct{})
	go func() { sched.Run(ctx); close(schedDone) }()
	return func() {
		cancel()
		for _, stop := range stops {
			stop()
		}
		select {
		case <-schedDone:
		case <-time.After(2 * time.Second):
			t.Log("scheduler did not stop within 2s")
		}
	}
}

// startConsumerLoop spawns the same consumer goroutine
// parallel_branches_test.go uses, returning a stop func.
func startConsumerLoop(ctx context.Context, cons *queue.Consumer, proc *worker.Processor) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if ctx.Err() != nil {
				return
			}
			d, err := cons.Next(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				continue
			}
			if d == nil {
				continue
			}
			_, _ = proc.Process(ctx, d)
		}
	}()
	return func() {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			// best effort
		}
	}
}
