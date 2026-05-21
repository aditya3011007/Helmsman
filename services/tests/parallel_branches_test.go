// Sprint 6 — S06-01: parallel branch execution.
//
// Sprint 5 fanned out independent nodes via the consumer group, but the
// only end-to-end proof was the 2-branch diamond test (which doesn't
// distinguish "actually parallel" from "fast enough that serial works
// too"). Sprint 6 needs a 4-way fan-out under a 3-replica worker fleet
// to:
//   1. confirm wall-clock < sum-of-leaf-durations (proof of concurrency),
//   2. confirm all 4 leaves dispatch simultaneously (per-node started_at
//      timestamps cluster within one leaf duration), and
//   3. confirm load actually distributes across replicas (≥ 2 distinct
//      node_runs.worker_id values across the 4 leaves).
//
// This story IS the baseline-verification + ARCHITECTURE.md update; no
// new production code changes hang off it.
package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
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

// bootWorkerFleet boots N worker.Processor goroutines, each with its
// OWN WorkerID + consumer ID, sharing one Postgres store + Redis client.
// Returns a cleanup func that stops the fleet.
//
// Differs from bootWorkers (distribution_test.go) which spawns N
// CONSUMERS but only ONE Processor — useful for "no double-processing"
// shape tests but useless for verifying node_runs.worker_id
// distribution because every UpdateNodeRun call would stamp the same
// WorkerID. This helper makes the per-replica WorkerID observable.
func bootWorkerFleet(
	t *testing.T,
	rdb *redis.Client,
	s *store.Store,
	disp *runner.Dispatcher,
	prod *queue.Producer,
	reg *exec.Registry,
	workerIDs []string,
) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, id := range workerIDs {
		proc := worker.New(s, reg, disp, prod, slogTest(), worker.Config{
			WorkerID: id, MaxAttempts: 3,
		})
		cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: id, BlockMs: 200})
		if err != nil {
			cancel()
			t.Fatalf("new consumer for %s: %v", id, err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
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
	}
	// One scheduler shared across the fleet — drains delayed-enqueue
	// retries (Sprint 6 / ADR-018). 25ms tick keeps tests fast.
	sched := queue.NewScheduler(rdb, slogTest(), queue.SchedulerOpts{
		TickInterval: 25 * time.Millisecond,
	})
	wg.Add(1)
	go func() { defer wg.Done(); sched.Run(ctx) }()
	return func() {
		cancel()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Log("worker fleet did not drain within 3s")
		}
	}
}

// TestParallelBranches_FourWayFanOutAcrossThreeReplicas exercises the
// shape `a → {b,c,d,e}` with b/c/d/e each hitting an httptest server
// that sleeps 200ms. Verifies (1) the 4 branches ran concurrently, not
// serially, (2) they all started within one leaf-duration of each
// other, and (3) ≥ 2 distinct worker IDs appear across the 4 leaves.
func TestParallelBranches_FourWayFanOutAcrossThreeReplicas(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 8)
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")

	const leafSleep = 200 * time.Millisecond

	// One server is fine — net/http handles concurrent requests on
	// separate goroutines by default. The 200ms sleep is what makes
	// the serial-vs-parallel difference observable.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(leafSleep)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	dagJSON := fmt.Sprintf(`{
      "nodes": [
        {"id":"a","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"b","type":"action.http","position":{"x":0,"y":0},
         "config":{"method":"GET","url":%q,"headers":{},"timeoutMs":5000}},
        {"id":"c","type":"action.http","position":{"x":0,"y":0},
         "config":{"method":"GET","url":%q,"headers":{},"timeoutMs":5000}},
        {"id":"d","type":"action.http","position":{"x":0,"y":0},
         "config":{"method":"GET","url":%q,"headers":{},"timeoutMs":5000}},
        {"id":"e","type":"action.http","position":{"x":0,"y":0},
         "config":{"method":"GET","url":%q,"headers":{},"timeoutMs":5000}}
      ],
      "edges":[
        {"source":"a","target":"b"},
        {"source":"a","target":"c"},
        {"source":"a","target":"d"},
        {"source":"a","target":"e"}
      ]
    }`, srv.URL, srv.URL, srv.URL, srv.URL)

	_, run, nrs, d := seedWorkflowAndRun(t, s, "parallel-branches", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)

	// Three worker IDs → three Processors. Each consumer's WorkerID is
	// the WorkerID that node_runs.worker_id will record.
	fleetIDs := []string{
		"fleet-worker-1-" + uuid.NewString()[:8],
		"fleet-worker-2-" + uuid.NewString()[:8],
		"fleet-worker-3-" + uuid.NewString()[:8],
	}
	stop := bootWorkerFleet(t, rdb, s, disp, prod, reg, fleetIDs)
	defer stop()

	dispatchedAt := time.Now()
	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 10*time.Second)
	wallClock := time.Since(dispatchedAt)

	if r.Status != store.RunSuccess {
		t.Fatalf("run status: got %q, want success (error: %s)", r.Status, r.Error)
	}

	// (1) Concurrency proof: total wall-clock must be substantially
	// less than serial-equivalent (4 leaves × 200ms = 800ms). Allow
	// generous margin for queue + db round-trips while still proving
	// parallelism — 600ms is comfortably below 800ms serial.
	const maxWallClock = 600 * time.Millisecond
	if wallClock > maxWallClock {
		t.Errorf("run wall-clock %s exceeds %s (parallel branches likely serialised; serial would be ~%s)",
			wallClock, maxWallClock, 4*leafSleep)
	}

	reloaded, _ := s.LoadNodeRuns(context.Background(), run.ID)
	rowByNode := map[string]*store.NodeRun{}
	for _, nr := range reloaded {
		rowByNode[nr.NodeID] = nr
	}

	// All five rows present, all success, all attempt=1.
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		row := rowByNode[id]
		if row == nil {
			t.Fatalf("node %s: no node_run row", id)
		}
		if row.Status != store.NodeSuccess {
			t.Errorf("node %s: status %q, want success", id, row.Status)
		}
		if row.Attempt != 1 {
			t.Errorf("node %s: attempt=%d, want 1", id, row.Attempt)
		}
	}

	// (2) Simultaneous-dispatch proof: fully serial fan-out would
	// spread the 4 leaves' started_at across 3 × leafSleep (= 600ms).
	// We have 3 worker replicas with one consumer goroutine each, so
	// at most 3 leaves execute concurrently — the 4th necessarily
	// waits ~leafSleep for a slot. Expected spread is therefore close
	// to one leaf duration, NOT zero; we just want strong evidence
	// the fleet wasn't bottlenecked into single-file processing.
	leafRows := []*store.NodeRun{rowByNode["b"], rowByNode["c"], rowByNode["d"], rowByNode["e"]}
	earliest := leafRows[0].StartedAt
	latest := leafRows[0].StartedAt
	for _, row := range leafRows[1:] {
		if row.StartedAt == nil {
			t.Fatalf("node %s has nil started_at", row.NodeID)
		}
		if row.StartedAt.Before(*earliest) {
			earliest = row.StartedAt
		}
		if row.StartedAt.After(*latest) {
			latest = row.StartedAt
		}
	}
	spread := latest.Sub(*earliest)
	const maxSpread = 2 * leafSleep // 400ms — well below 3×leafSleep serial floor (600ms).
	if spread > maxSpread {
		t.Errorf("leaves' started_at spread %s exceeds %s — branches likely dispatched sequentially (3×leafSleep serial floor = %s)",
			spread, maxSpread, 3*leafSleep)
	}

	// (3) Fleet-distribution proof: at least 2 distinct WorkerIDs
	// must appear across the 4 leaves. With 3 replicas and 4 jobs
	// fanned out to a consumer group, pigeonhole guarantees ≥ 2
	// replicas got work. A single-worker outcome means the group
	// fanned to one consumer (which would silently kill scale-out
	// claims in the demo).
	workerSet := map[string]int{}
	for _, row := range leafRows {
		if row.WorkerID == "" {
			t.Errorf("node %s: worker_id empty (Sprint-5 stamping regressed?)", row.NodeID)
			continue
		}
		workerSet[row.WorkerID]++
	}
	if len(workerSet) < 2 {
		t.Errorf("leaves processed by only %d distinct worker(s): %v — fleet didn't distribute (expected ≥ 2)",
			len(workerSet), workerSet)
	}

	t.Logf("parallel-branch summary: wall=%s, spread=%s, worker-distribution=%v",
		wallClock.Round(time.Millisecond),
		spread.Round(time.Millisecond),
		workerSet)
}
