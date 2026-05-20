// End-to-end integration test for the Sprint 4 engine.
//
// Drives a full execution path against the live Sprint-1 Postgres:
//   1. Inserts a fresh test user + workflow + workflow_version whose DAG
//      is trigger.manual → action.http(httptest) → action.transform
//      (echoes the http body).
//   2. Loads the version through the engine's store, parses the DAG,
//      creates the run skeleton, dispatches through the runner.
//   3. Asserts the run finished success, all node_runs success, and
//      that the transform's output references the http body verbatim
//      (proves the template resolver + executor + persistence are all
//      working together).
//
// Skipped (with a clear message) when Postgres is unreachable on
// localhost:5433 — so a CI runner without docker-compose isn't tripped
// up by this file.
package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

const e2eDSN = "postgresql://helmsman:helmsman_dev_only_change_me@localhost:5433/helmsman"

func requireStoreE2E(t *testing.T) *store.Store {
	t.Helper()
	dsn := os.Getenv(store.EnvDatabaseURL)
	if dsn == "" {
		dsn = e2eDSN
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Skipf("Postgres unreachable at %s — skipping engine end-to-end: %v", dsn, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestEndToEnd_TriggerHTTPTransformLinearRun(t *testing.T) {
	s := requireStoreE2E(t)
	ctx := context.Background()
	db := s.DB()

	// httptest server returns a JSON body the downstream transform can echo.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":"hello from httptest","count":3}`))
	}))
	defer srv.Close()

	// Bootstrap: one test user + one workflow + one version with the 3-node DAG.
	userID := uuid.New()
	workflowID := uuid.New()
	versionID := uuid.New()

	if _, err := db.ExecContext(ctx, `
		INSERT INTO users (id, email, password_hash)
		VALUES ($1, $2, $3)`,
		userID, "e2e-"+uuid.NewString()+"@helmsman.local", "$2a$10$dummyhashdummyhashdummyhashduX",
	); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})

	if _, err := db.ExecContext(ctx, `
		INSERT INTO workflows (id, user_id, name)
		VALUES ($1, $2, $3)`,
		workflowID, userID, "Sprint 4 end-to-end test workflow",
	); err != nil {
		t.Fatalf("seed workflow: %v", err)
	}

	dagJSON, _ := json.Marshal(map[string]any{
		"nodes": []map[string]any{
			{"id": "n1", "type": "trigger.manual", "position": map[string]int{"x": 0, "y": 0}, "config": map[string]any{}},
			{
				"id": "n2", "type": "action.http",
				"position": map[string]int{"x": 0, "y": 0},
				"config": map[string]any{
					"method": "GET", "url": srv.URL, "headers": map[string]any{}, "timeoutMs": 3000,
				},
			},
			{
				"id": "n3", "type": "action.transform",
				"position": map[string]int{"x": 0, "y": 0},
				"config": map[string]any{
					"mapping": map[string]any{
						"echoed_body":  "{{n2.body}}",   // type-preserved → whole object
						"echoed_count": "{{n2.body.count}}",
						"label":        "got {{n2.body.message}}",
					},
				},
			},
		},
		"edges": []map[string]string{
			{"source": "n1", "target": "n2"},
			{"source": "n2", "target": "n3"},
		},
	})

	if _, err := db.ExecContext(ctx, `
		INSERT INTO workflow_versions (id, workflow_id, version, dag_json)
		VALUES ($1, $2, 1, $3::jsonb)`,
		versionID, workflowID, dagJSON,
	); err != nil {
		t.Fatalf("seed workflow_version: %v", err)
	}

	// Engine path: load, parse, create-run, drive.
	wv, err := s.LoadWorkflowVersion(ctx, workflowID, 0)
	if err != nil {
		t.Fatalf("load workflow version: %v", err)
	}
	d, err := dag.ParseAndValidate(wv.DagJSON)
	if err != nil {
		t.Fatalf("parse + validate: %v", err)
	}
	specs := make([]store.NodeSpec, len(d.Nodes))
	for i, n := range d.Nodes {
		specs[i] = store.NodeSpec{ID: n.ID, Type: n.Type}
	}
	run, nodeRuns, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID: workflowID, VersionID: wv.ID,
		TriggerType: store.TriggerManual, Nodes: specs,
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	// action.http needs the private-host opt-out for the httptest URL.
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)

	res, opErr := runner.New(s, reg).RunInProcess(ctx, run, d, nodeRuns)
	if opErr != nil {
		t.Fatalf("runner op error: %v", opErr)
	}
	if res.Status != store.RunSuccess {
		t.Fatalf("run status: got %q, want success (error: %v)", res.Status, res.Error)
	}
	if len(res.Nodes) != 3 {
		t.Fatalf("node results: got %d, want 3", len(res.Nodes))
	}

	// Reload from Postgres to assert persistence matches the in-memory result.
	rerun, err := s.LoadRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if rerun.Status != store.RunSuccess {
		t.Errorf("persisted run status: got %q", rerun.Status)
	}
	if rerun.FinishedAt == nil {
		t.Error("persisted run.finished_at is null")
	}
	reloadedNRs, err := s.LoadNodeRuns(ctx, run.ID)
	if err != nil {
		t.Fatalf("reload node_runs: %v", err)
	}
	for _, nr := range reloadedNRs {
		if nr.Status != store.NodeSuccess {
			t.Errorf("node %s: status %q, want success", nr.NodeID, nr.Status)
		}
		if nr.FinishedAt == nil {
			t.Errorf("node %s: finished_at null", nr.NodeID)
		}
	}

	// n3's output should reference the httptest body verbatim.
	var n3 *store.NodeRun
	for _, nr := range reloadedNRs {
		if nr.NodeID == "n3" {
			n3 = nr
		}
	}
	if n3 == nil {
		t.Fatal("missing n3 in reloaded node_runs")
	}
	var out map[string]any
	if err := json.Unmarshal(n3.OutputJSON, &out); err != nil {
		t.Fatalf("unmarshal n3 output: %v\n%s", err, n3.OutputJSON)
	}
	if out["label"] != "got hello from httptest" {
		t.Errorf("label: got %v, want 'got hello from httptest'", out["label"])
	}
	if out["echoed_count"] != float64(3) {
		t.Errorf("echoed_count: got %v (%T), want 3", out["echoed_count"], out["echoed_count"])
	}
	echoed, ok := out["echoed_body"].(map[string]any)
	if !ok {
		t.Fatalf("echoed_body type: got %T", out["echoed_body"])
	}
	if echoed["message"] != "hello from httptest" {
		t.Errorf("echoed_body.message: got %v", echoed["message"])
	}
}

func TestEndToEnd_FailingNodeMarksRunFailedAndSkipsDownstream(t *testing.T) {
	s := requireStoreE2E(t)
	ctx := context.Background()
	db := s.DB()

	// Server always returns 400 → action.http reports a PermanentError.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	userID := uuid.New()
	workflowID := uuid.New()
	versionID := uuid.New()

	if _, err := db.ExecContext(ctx, `
		INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'x')`,
		userID, "e2e-fail-"+uuid.NewString()+"@helmsman.local",
	); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})

	if _, err := db.ExecContext(ctx, `
		INSERT INTO workflows (id, user_id, name) VALUES ($1, $2, $3)`,
		workflowID, userID, "Sprint 4 e2e failure test",
	); err != nil {
		t.Fatalf("seed workflow: %v", err)
	}

	dagJSON, _ := json.Marshal(map[string]any{
		"nodes": []map[string]any{
			{"id": "n1", "type": "trigger.manual", "position": map[string]int{"x": 0, "y": 0}, "config": map[string]any{}},
			{
				"id": "n2", "type": "action.http",
				"position": map[string]int{"x": 0, "y": 0},
				"config": map[string]any{
					"method": "GET", "url": srv.URL, "headers": map[string]any{}, "timeoutMs": 3000,
				},
			},
			{
				"id": "n3", "type": "action.transform",
				"position": map[string]int{"x": 0, "y": 0},
				"config": map[string]any{
					"mapping": map[string]any{"never": "runs"},
				},
			},
		},
		"edges": []map[string]string{
			{"source": "n1", "target": "n2"},
			{"source": "n2", "target": "n3"},
		},
	})
	if _, err := db.ExecContext(ctx, `
		INSERT INTO workflow_versions (id, workflow_id, version, dag_json)
		VALUES ($1, $2, 1, $3::jsonb)`,
		versionID, workflowID, dagJSON,
	); err != nil {
		t.Fatalf("seed workflow_version: %v", err)
	}

	wv, _ := s.LoadWorkflowVersion(ctx, workflowID, 0)
	d, _ := dag.ParseAndValidate(wv.DagJSON)
	specs := make([]store.NodeSpec, len(d.Nodes))
	for i, n := range d.Nodes {
		specs[i] = store.NodeSpec{ID: n.ID, Type: n.Type}
	}
	run, nodeRuns, _ := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID: workflowID, VersionID: wv.ID,
		TriggerType: store.TriggerManual, Nodes: specs,
	})

	t.Setenv(exec.EnvAllowPrivateHTTP, "true")
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)

	res, _ := runner.New(s, reg).RunInProcess(ctx, run, d, nodeRuns)
	if res.Status != store.RunFailed {
		t.Fatalf("status: got %q, want failed", res.Status)
	}

	reloaded, _ := s.LoadNodeRuns(ctx, run.ID)
	got := map[string]string{}
	for _, nr := range reloaded {
		got[nr.NodeID] = nr.Status
	}
	if got["n1"] != store.NodeSuccess {
		t.Errorf("n1: got %q", got["n1"])
	}
	if got["n2"] != store.NodeFailed {
		t.Errorf("n2: got %q", got["n2"])
	}
	if got["n3"] != store.NodeSkipped {
		t.Errorf("n3: got %q, want skipped", got["n3"])
	}

	// n2's output_json should still contain the 400 response (action.http
	// returns BOTH output and error on 4xx, and the runner persists both).
	var n2 *store.NodeRun
	for _, nr := range reloaded {
		if nr.NodeID == "n2" {
			n2 = nr
		}
	}
	if n2 == nil || len(n2.OutputJSON) == 0 {
		t.Error("expected n2.output_json populated even on failure")
	}
}
