// Sprint 5 — distribution / join / DLQ integration tests.
//
// Drives the full distributed path (engine dispatcher + Redis Streams +
// worker processor + Postgres lifecycle) against the live Sprint-1
// stack. Skips cleanly if Postgres or Redis is unreachable so the test
// suite stays runnable on a fresh CI runner.
//
// Each test isolates Redis state on its own db number (5–7) so
// parallel runs don't collide.
package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/worker"
)

const distroPostgresDSN = "postgresql://helmsman:helmsman_dev_only_change_me@localhost:5433/helmsman"

// requireStack opens Postgres + Redis on the supplied test-isolated
// Redis db number. Skips cleanly if either is unreachable.
func requireStack(t *testing.T, redisDB int) (*store.Store, *redis.Client) {
	t.Helper()
	dsn := os.Getenv(store.EnvDatabaseURL)
	if dsn == "" {
		dsn = distroPostgresDSN
	}
	pgCtx, pgCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer pgCancel()
	s, err := store.Open(pgCtx, dsn)
	if err != nil {
		t.Skipf("Postgres unreachable at %s — skipping distribution test: %v", dsn, err)
	}
	t.Cleanup(func() { _ = s.Close() })

	redisDSN := fmt.Sprintf("redis://localhost:6380/%d", redisDB)
	rdbCtx, rdbCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer rdbCancel()
	rdb, err := queue.Open(rdbCtx, redisDSN)
	if err != nil {
		t.Skipf("Redis unreachable at %s — skipping distribution test: %v", redisDSN, err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		t.Fatalf("flushdb: %v", err)
	}
	if err := queue.EnsureGroup(context.Background(), rdb); err != nil {
		t.Fatalf("ensure group: %v", err)
	}
	return s, rdb
}

// seedWorkflowAndRun inserts a fresh user + workflow + workflow_version
// and creates the run skeleton. Returns (workflowID, run, nodeRuns, dag).
func seedWorkflowAndRun(t *testing.T, s *store.Store, name, dagJSON string) (uuid.UUID, *store.Run, []*store.NodeRun, *dag.Dag) {
	t.Helper()
	ctx := context.Background()
	userID := uuid.New()
	workflowID := uuid.New()
	versionID := uuid.New()
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'x')`,
		userID, "dist-"+uuid.NewString()+"@helmsman.local"); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO workflows (id, user_id, name) VALUES ($1, $2, $3)`,
		workflowID, userID, name); err != nil {
		t.Fatalf("seed workflow: %v", err)
	}
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO workflow_versions (id, workflow_id, version, dag_json)
		VALUES ($1, $2, 1, $3::jsonb)`,
		versionID, workflowID, dagJSON); err != nil {
		t.Fatalf("seed workflow_version: %v", err)
	}
	wv, err := s.LoadWorkflowVersion(ctx, workflowID, 0)
	if err != nil {
		t.Fatalf("load wv: %v", err)
	}
	d, err := dag.ParseAndValidate(wv.DagJSON)
	if err != nil {
		t.Fatalf("parse + validate: %v", err)
	}
	specs := make([]store.NodeSpec, len(d.Nodes))
	for i, n := range d.Nodes {
		specs[i] = store.NodeSpec{ID: n.ID, Type: n.Type}
	}
	run, nrs, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID: workflowID, VersionID: wv.ID,
		TriggerType: store.TriggerManual, Nodes: specs,
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	return workflowID, run, nrs, d
}

// bootWorkers spawns nWorkers goroutines that each pull from a unique
// consumer in the group and dispatch to the supplied processor. It
// also spawns ONE Scheduler goroutine so delayed-enqueued retries
// (Sprint 6 / ADR-018) get drained back into the main stream — without
// this, retry-path tests time out because the ZSET grows but never
// drains. Returns a cleanup func that cancels the context and waits
// for drain.
func bootWorkers(t *testing.T, rdb *redis.Client, proc *worker.Processor, nWorkers int) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < nWorkers; i++ {
		consumerID := fmt.Sprintf("dist-worker-%d-%s", i, uuid.NewString()[:8])
		cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: consumerID, BlockMs: 200})
		if err != nil {
			cancel()
			t.Fatalf("new consumer: %v", err)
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
	// One scheduler per test process so delayed retries actually fire.
	// A tight 25ms tick keeps tests fast — production uses 200ms.
	sched := queue.NewScheduler(rdb, slogTest(), queue.SchedulerOpts{
		TickInterval: 25 * time.Millisecond,
	})
	wg.Add(1)
	go func() { defer wg.Done(); sched.Run(ctx) }()
	return func() {
		cancel()
		// Bounded join — workers are designed to exit fast on ctx.Done().
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Log("workers did not drain within 3s")
		}
	}
}

func waitForTerminalRun(t *testing.T, s *store.Store, runID uuid.UUID, timeout time.Duration) *store.Run {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		r, err := s.LoadRun(context.Background(), runID)
		if err != nil {
			t.Fatalf("load run: %v", err)
		}
		if r.Status == store.RunSuccess || r.Status == store.RunFailed || r.Status == store.RunCancelled {
			return r
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("run %s did not terminate within %s", runID, timeout)
	return nil
}

// pointSchemaAt sets HELMSMAN_DAG_SCHEMA_PATH to the repo artifact for
// this test process so the parser doesn't need the workspace cwd.
func pointSchemaAt(t *testing.T) {
	t.Helper()
	const path = "../../packages/shared-types/dist/dag-schema.json"
	if _, err := os.Stat(path); err != nil {
		t.Skipf("DAG JSON Schema artifact missing at %s — run 'npm run build:shared-types'", path)
	}
	t.Setenv(dag.SchemaEnvVar, path)
	dag.ResetSchemaCache()
}

// ─── Test 1: linear workflow against 2 workers, each node processed once ────

func TestDistribution_LinearRunWithTwoWorkers(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 5)
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hello":"world"}`))
	}))
	defer srv.Close()

	dagJSON := fmt.Sprintf(`{
      "nodes": [
        {"id":"n1","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"n2","type":"action.http","position":{"x":0,"y":0},
         "config":{"method":"GET","url":%q,"headers":{},"timeoutMs":3000}},
        {"id":"n3","type":"action.transform","position":{"x":0,"y":0},
         "config":{"mapping":{"echoed":"{{n2.body}}"}}}
      ],
      "edges":[{"source":"n1","target":"n2"},{"source":"n2","target":"n3"}]
    }`, srv.URL)

	_, run, nrs, d := seedWorkflowAndRun(t, s, "distro-linear", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)
	proc := worker.New(s, reg, disp, prod, slogTest(), worker.Config{
		WorkerID: "test-worker", MaxAttempts: 3,
	})

	stop := bootWorkers(t, rdb, proc, 2)
	defer stop()

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 10*time.Second)
	if r.Status != store.RunSuccess {
		t.Fatalf("run status: got %q, want success (error: %s)", r.Status, r.Error)
	}

	reloaded, _ := s.LoadNodeRuns(context.Background(), run.ID)
	statusByNode := map[string]string{}
	attemptByNode := map[string][]int{}
	for _, nr := range reloaded {
		statusByNode[nr.NodeID] = nr.Status
		attemptByNode[nr.NodeID] = append(attemptByNode[nr.NodeID], nr.Attempt)
	}
	for _, id := range []string{"n1", "n2", "n3"} {
		if statusByNode[id] != store.NodeSuccess {
			t.Errorf("node %s: status %q, want success", id, statusByNode[id])
		}
		if got := attemptByNode[id]; len(got) != 1 || got[0] != 1 {
			t.Errorf("node %s: attempts %v, want [1] (no double-processing on a non-flaky executor)", id, got)
		}
	}
}

// ─── Test 2: diamond DAG join semantics ──────────────────────────────────────

func TestDistribution_DiamondDAGJoin(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 6)

	// All four nodes are action.transform — they just echo the upstream
	// payload. Tests exercise the Lua join counter against a fan-out then
	// join shape with real workers.
	dagJSON := `{
      "nodes": [
        {"id":"a","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"b","type":"action.transform","position":{"x":0,"y":0},
         "config":{"mapping":{"from_a":"{{a.payload}}"}}},
        {"id":"c","type":"action.transform","position":{"x":0,"y":0},
         "config":{"mapping":{"from_a":"{{a.payload}}"}}},
        {"id":"d","type":"action.transform","position":{"x":0,"y":0},
         "config":{"mapping":{"b_branch":"{{b.from_a}}","c_branch":"{{c.from_a}}"}}}
      ],
      "edges":[
        {"source":"a","target":"b"},
        {"source":"a","target":"c"},
        {"source":"b","target":"d"},
        {"source":"c","target":"d"}
      ]
    }`

	_, run, nrs, d := seedWorkflowAndRun(t, s, "distro-diamond", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	// Non-nil trigger payload so a.payload templates into something
	// observable downstream. With nil payload, b/c's from_a resolves to
	// nil and the d.{b_branch,c_branch} assertion below trivially fails
	// (BUG-005, surfaced during the Sprint 6 pre-DoD smoke).
	exec.RegisterBuiltins(reg, map[string]any{"seed": "diamond"})
	proc := worker.New(s, reg, disp, prod, slogTest(), worker.Config{
		WorkerID: "test-worker-diamond", MaxAttempts: 3,
	})

	stop := bootWorkers(t, rdb, proc, 3)
	defer stop()

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 10*time.Second)
	if r.Status != store.RunSuccess {
		t.Fatalf("run status: got %q, want success (error: %s)", r.Status, r.Error)
	}

	reloaded, _ := s.LoadNodeRuns(context.Background(), run.ID)
	byID := map[string]*store.NodeRun{}
	for _, nr := range reloaded {
		byID[nr.NodeID] = nr
	}
	// Join invariant: d.started_at must be >= max(b.finished_at, c.finished_at).
	dRow := byID["d"]
	bRow := byID["b"]
	cRow := byID["c"]
	if dRow == nil || bRow == nil || cRow == nil {
		t.Fatalf("missing node rows: %+v", byID)
	}
	if dRow.StartedAt == nil || bRow.FinishedAt == nil || cRow.FinishedAt == nil {
		t.Fatalf("missing timestamps: d.started=%v b.finished=%v c.finished=%v",
			dRow.StartedAt, bRow.FinishedAt, cRow.FinishedAt)
	}
	if dRow.StartedAt.Before(*bRow.FinishedAt) || dRow.StartedAt.Before(*cRow.FinishedAt) {
		t.Errorf("join violated: d started at %v but b finished at %v, c at %v",
			dRow.StartedAt, bRow.FinishedAt, cRow.FinishedAt)
	}

	// d's output must reference both parents (templating from both branches).
	var dOut map[string]any
	if err := json.Unmarshal(dRow.OutputJSON, &dOut); err != nil {
		t.Fatalf("d output unmarshal: %v\n%s", err, dRow.OutputJSON)
	}
	if dOut["b_branch"] == nil || dOut["c_branch"] == nil {
		t.Errorf("d output missing branch inputs: got %+v", dOut)
	}
}

// ─── Test 3: DLQ flow on a node that always 500s ─────────────────────────────

func TestDistribution_DLQOnPersistent5xx(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 7)
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")

	// Server always responds 503 — action.http classifies that as
	// TRANSIENT, so the processor retries up to MaxAttempts (3) and
	// then DLQs.
	var requestCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	dagJSON := fmt.Sprintf(`{
      "nodes": [
        {"id":"n1","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"n2","type":"action.http","position":{"x":0,"y":0},
         "config":{"method":"GET","url":%q,"headers":{},"timeoutMs":1000}}
      ],
      "edges":[{"source":"n1","target":"n2"}]
    }`, srv.URL)

	_, run, nrs, d := seedWorkflowAndRun(t, s, "distro-dlq", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)
	proc := worker.New(s, reg, disp, prod, slogTest(), worker.Config{
		WorkerID: "test-worker-dlq", MaxAttempts: 3,
	})

	stop := bootWorkers(t, rdb, proc, 2)
	defer stop()

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 15*time.Second)
	if r.Status != store.RunFailed {
		t.Fatalf("run status: got %q, want failed", r.Status)
	}

	// 3 attempts should have been recorded for n2.
	reloaded, _ := s.LoadNodeRuns(context.Background(), run.ID)
	n2Attempts := 0
	for _, nr := range reloaded {
		if nr.NodeID == "n2" {
			n2Attempts++
			if nr.Status != store.NodeFailed {
				t.Errorf("n2 attempt %d: status %q, want failed", nr.Attempt, nr.Status)
			}
		}
	}
	if n2Attempts != 3 {
		t.Errorf("n2 attempts persisted: got %d, want 3", n2Attempts)
	}
	if got := requestCount.Load(); got != 3 {
		t.Errorf("httptest server hits: got %d, want 3", got)
	}

	// DLQ should contain exactly one entry.
	dlqMsgs, err := rdb.XRange(context.Background(), queue.StreamDLQ, "-", "+").Result()
	if err != nil {
		t.Fatalf("xrange dlq: %v", err)
	}
	if len(dlqMsgs) != 1 {
		t.Fatalf("DLQ entries: got %d, want 1", len(dlqMsgs))
	}
	if reason, _ := dlqMsgs[0].Values["reason"].(string); reason == "" {
		t.Error("DLQ entry missing reason")
	}
}

// ─── helpers ─────────────────────────────────────────────────────────────────

// slogTest returns a real *slog.Logger writing to /dev/null so tests
// don't spam the terminal but the processor's slog calls compile.
func slogTest() *slog.Logger {
	return slog.New(slog.NewTextHandler(discardWriter{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
