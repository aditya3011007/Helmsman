// Sprint 7 / S07-02 — trigger.webhook end-to-end across the worker fleet.
//
// Verifies that a run skeleton seeded with runs.trigger_payload (the
// gateway-side shape from S07-01: {body, headers, query}) flows
// correctly through the worker: trigger.webhook executor produces the
// 3-key output, and a downstream action.transform can template
// {{trigger.body.foo}} against it.
//
// This is the integration counterpart to the unit tests in
// internal/exec/triggerwebhook_test.go — those cover the executor
// shape in isolation; this covers the full processor → store →
// executor → store wiring.
package tests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

func TestTriggerWebhook_PayloadFlowsThroughToTemplate(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 13)

	// Two-node DAG: trigger.webhook → action.transform that pulls
	// fields out of the trigger payload via templates. If the
	// trigger payload didn't reach the executor (Sprint 7 / S07-02
	// regression), the template resolution would fail and the
	// transform would land in `failed`.
	//
	// Header keys are NOT templated here because the template engine
	// rejects hyphenated segments (template.go templateInner regex
	// is `[A-Za-z_][A-Za-z0-9_]*` — by design, matches TS contract).
	// Real HTTP headers are hyphenated, so headers will land in the
	// trigger row's output_json for downstream non-template consumers
	// (e.g., a future ai.* node receiving the full payload) but are
	// asserted directly from output_json below, not via template.
	dagJSON := `{
      "nodes": [
        {"id":"trigger","type":"trigger.webhook","position":{"x":0,"y":0},"config":{}},
        {"id":"echo","type":"action.transform","position":{"x":100,"y":0},
         "config":{"mapping":{
           "got_foo":"{{trigger.body.foo}}",
           "got_q":"{{trigger.query.q}}"
         }}}
      ],
      "edges":[{"source":"trigger","target":"echo"}]
    }`

	payload := map[string]any{
		"body":    map[string]any{"foo": "bar-value"},
		"headers": map[string]any{"x-custom": "h-value"},
		"query":   map[string]any{"q": "q-value"},
	}
	payloadBytes, _ := json.Marshal(payload)

	_, run, nrs, d := seedWebhookRun(t, s, "webhook-trigger-e2e", dagJSON, payloadBytes)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)

	fleet := []string{
		"wh-worker-1-" + uuid.NewString()[:8],
		"wh-worker-2-" + uuid.NewString()[:8],
	}
	stop := bootWorkerFleet(t, rdb, s, disp, prod, reg, fleet)
	defer stop()

	if err := disp.Start(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("dispatcher start: %v", err)
	}
	r := waitForTerminalRun(t, s, run.ID, 5*time.Second)
	if r.Status != store.RunSuccess {
		t.Fatalf("run status: got %q, want success (error: %s)", r.Status, r.Error)
	}

	// trigger.webhook output: assert the 3-key shape was persisted.
	rows, _ := s.LoadNodeRuns(context.Background(), run.ID)
	var triggerRow, echoRow *store.NodeRun
	for _, nr := range rows {
		switch nr.NodeID {
		case "trigger":
			triggerRow = nr
		case "echo":
			echoRow = nr
		}
	}
	if triggerRow == nil || echoRow == nil {
		t.Fatalf("missing node rows: trigger=%v echo=%v", triggerRow, echoRow)
	}
	if triggerRow.Status != store.NodeSuccess {
		t.Errorf("trigger row status=%q want success (err=%s)", triggerRow.Status, triggerRow.Error)
	}
	if echoRow.Status != store.NodeSuccess {
		t.Errorf("echo row status=%q want success (err=%s)", echoRow.Status, echoRow.Error)
	}

	var triggerOut map[string]any
	if err := json.Unmarshal(triggerRow.OutputJSON, &triggerOut); err != nil {
		t.Fatalf("unmarshal trigger output: %v", err)
	}
	body, _ := triggerOut["body"].(map[string]any)
	if body["foo"] != "bar-value" {
		t.Errorf("trigger.body.foo=%v want bar-value", body["foo"])
	}
	headers, _ := triggerOut["headers"].(map[string]any)
	if headers["x-custom"] != "h-value" {
		t.Errorf("trigger.headers.x-custom=%v want h-value", headers["x-custom"])
	}

	// echo (action.transform) output: assert the templates resolved
	// against the trigger payload — this is the integration claim.
	var echoOut map[string]any
	if err := json.Unmarshal(echoRow.OutputJSON, &echoOut); err != nil {
		t.Fatalf("unmarshal echo output: %v", err)
	}
	if echoOut["got_foo"] != "bar-value" {
		t.Errorf("echo.got_foo=%v want bar-value", echoOut["got_foo"])
	}
	if echoOut["got_q"] != "q-value" {
		t.Errorf("echo.got_q=%v want q-value", echoOut["got_q"])
	}
}

// seedWebhookRun is seedWorkflowAndRun's webhook-shaped twin: stamps
// trigger_type='webhook' + a non-nil trigger_payload so the worker
// processor's S07-02 read-and-thread path actually has bytes to work
// with. Mirrors the row-shape the gateway's POST /hooks/:token
// creates in production.
func seedWebhookRun(
	t *testing.T, s *store.Store, name, dagJSON string, payload []byte,
) (uuid.UUID, *store.Run, []*store.NodeRun, *dag.Dag) {
	t.Helper()
	ctx := context.Background()
	userID := uuid.New()
	workflowID := uuid.New()
	versionID := uuid.New()
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'x')`,
		userID, "wh-"+uuid.NewString()+"@helmsman.local"); err != nil {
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
		WorkflowID:     workflowID,
		VersionID:      wv.ID,
		TriggerType:    store.TriggerWebhook,
		TriggerPayload: payload,
		Nodes:          specs,
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	return workflowID, run, nrs, d
}
