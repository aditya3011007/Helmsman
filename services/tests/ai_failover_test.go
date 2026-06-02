// Integration tests for the Sprint 8 AI node path (S08-08).
//
// Drives a full engine→worker run of `trigger.manual → ai.summarize` against
// the live Sprint-1 Postgres + Redis, with the ai.summarize executor pointed at
// an in-process httptest server standing in for the Python ai-service. This
// proves the worker-side contract end to end (ADR-023) without needing live
// free-tier keys or the containerised ai-service in test mode:
//
//   - a 200 from the service → the run succeeds, the node output carries
//     result.text + provider_used, and error_class is empty;
//   - a 502 all_providers_exhausted → the worker classifies it transient
//     (ClassAIExhausted), retries to the per-node cap, then fails the run
//     cleanly with error_class="ai_exhausted" — it never crashes.
//
// Skipped when Postgres/Redis are unreachable (requireStack), like the other
// integration tests in this package.
package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/ai"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

// TestAIFailover_SummarizeSuccess: a 200 from the ai-service yields a successful
// run with the summary persisted as the node output.
func TestAIFailover_SummarizeSuccess(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 10)

	// The service's own Groq→Gemini failover is invisible to the worker — it
	// only sees the final 200. The attempts trail rides along in the body.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
          "result":{"text":"a mock summary"},
          "provider_used":"gemini",
          "attempts":[
            {"provider":"groq","status":"rate_limited","code":429,"duration_ms":5},
            {"provider":"gemini","status":"success","code":200,"duration_ms":40}
          ]
        }`))
	}))
	defer srv.Close()

	dagJSON := `{
      "nodes": [
        {"id":"n1","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"n2","type":"ai.summarize","position":{"x":0,"y":0},
         "config":{"prompt":"Summarize the input.","input":"The quick brown fox.","provider":"auto"}}
      ],
      "edges":[{"source":"n1","target":"n2"}]
    }`

	_, run, nrs, d := seedWorkflowAndRun(t, s, "ai-success", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)
	ai.RegisterExecutors(reg, ai.NewClient(srv.URL, 5*time.Second))

	stop := bootWorkerFleet(t, rdb, s, disp, prod, reg, []string{"ai-ok-" + uuid.NewString()[:8]})
	defer stop()

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 10*time.Second)
	if r.Status != store.RunSuccess {
		t.Fatalf("run status: got %q, want success (error: %s)", r.Status, r.Error)
	}

	nr := latestNodeRun(t, s, run.ID, "n2")
	if nr.Status != store.NodeSuccess {
		t.Errorf("n2 status %q, want success", nr.Status)
	}
	if nr.ErrorClass != "" {
		t.Errorf("n2 error_class %q, want empty on success", nr.ErrorClass)
	}
	out := map[string]any{}
	if err := json.Unmarshal(nr.OutputJSON, &out); err != nil {
		t.Fatalf("n2 output unmarshal: %v (raw=%s)", err, nr.OutputJSON)
	}
	result, _ := out["result"].(map[string]any)
	if result["text"] != "a mock summary" {
		t.Errorf("n2 output result.text = %v, want 'a mock summary'", result["text"])
	}
	if out["provider_used"] != "gemini" {
		t.Errorf("n2 output provider_used = %v, want gemini", out["provider_used"])
	}
}

// TestAIFailover_AllExhausted_FailsCleanly: a 502 all_providers_exhausted is
// retried to the per-node cap, then the run fails with error_class="ai_exhausted"
// — never a crash.
func TestAIFailover_AllExhausted_FailsCleanly(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 7)

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"code":"all_providers_exhausted",` +
			`"message":"groq=rate_limited, gemini=rate_limited, openrouter=rate_limited",` +
			`"attempts":[]}}`))
	}))
	defer srv.Close()

	// Per-node retry keeps the cap at 3 with a 50ms base so the test stays fast.
	dagJSON := `{
      "nodes": [
        {"id":"n1","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
        {"id":"n2","type":"ai.summarize","position":{"x":0,"y":0},
         "config":{"prompt":"Summarize.","input":"x","provider":"auto",
                   "retry":{"maxAttempts":3,"baseDelayMs":50}}}
      ],
      "edges":[{"source":"n1","target":"n2"}]
    }`

	_, run, nrs, d := seedWorkflowAndRun(t, s, "ai-exhausted", dagJSON)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)
	ai.RegisterExecutors(reg, ai.NewClient(srv.URL, 5*time.Second))

	stop := bootWorkerFleet(t, rdb, s, disp, prod, reg, []string{"ai-ex-" + uuid.NewString()[:8]})
	defer stop()

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 15*time.Second)
	if r.Status != store.RunFailed {
		t.Fatalf("run status: got %q, want failed (error: %s)", r.Status, r.Error)
	}

	// Service was hit once per attempt (3 = the cap).
	if got := calls.Load(); got < 3 {
		t.Errorf("ai-service called %d times, want >= 3 (retried to cap)", got)
	}

	nr := latestNodeRun(t, s, run.ID, "n2")
	if nr.Status != store.NodeFailed {
		t.Errorf("n2 final status %q, want failed", nr.Status)
	}
	if nr.ErrorClass != exec.ClassAIExhausted {
		t.Errorf("n2 error_class %q, want %q", nr.ErrorClass, exec.ClassAIExhausted)
	}
}

// latestNodeRun returns the highest-attempt node_run row for nodeID.
func latestNodeRun(t *testing.T, s *store.Store, runID uuid.UUID, nodeID string) *store.NodeRun {
	t.Helper()
	rows, err := s.LoadNodeRuns(context.Background(), runID)
	if err != nil {
		t.Fatalf("load node_runs: %v", err)
	}
	var latest *store.NodeRun
	for _, nr := range rows {
		if nr.NodeID != nodeID {
			continue
		}
		if latest == nil || nr.Attempt > latest.Attempt {
			latest = nr
		}
	}
	if latest == nil {
		t.Fatalf("no node_run found for node %q", nodeID)
	}
	return latest
}
