package worker_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/credentials"
	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/worker"
)

// Test key + a Node-gateway-encrypted blob of "hello-cross-lang" (same fixture
// as internal/credentials/crypto_test.go) — used as a stored credential's
// ciphertext so the worker decrypts a real Node-format value.
const credTestKey = "kWdxT0dJta+Z0FWtlGDuqSotP92f7/9A1WONuTe99P4="
const credNodeBlob = "b2VsYE1pvNagaUPDnvUwHGizZWX2s88Q7XuUP9cRZwua29FOOhVpY4gF4gs="

// TestProcessor_InjectsCredentialAndRedacts verifies the S11-04 worker path:
// a credentialId on action.http is decrypted + injected as an Authorization
// header for the executor, while the persisted input_json keeps the
// credentialId reference but NEVER the decrypted secret.
func TestProcessor_InjectsCredentialAndRedacts(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()
	t.Setenv(credentials.EnvKey, credTestKey)

	fs := newFakeStore()
	fj := &fakeJoin{}

	workflowID := uuid.New()
	versionID := uuid.New()
	runID := uuid.New()
	credID := uuid.New()

	dagJSON := `{"nodes":[
		{"id":"n1","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
		{"id":"n2","type":"action.http","position":{"x":1,"y":0},"config":{"method":"GET","url":"https://example.com","headers":{},"credentialId":"` + credID.String() + `"}}
	],"edges":[{"source":"n1","target":"n2"}]}`

	fs.versions[versionID] = &store.WorkflowVersion{
		ID: versionID, WorkflowID: workflowID, Version: 1, DagJSON: []byte(dagJSON),
	}
	fs.runs[runID] = &store.Run{
		ID: runID, WorkflowID: workflowID, VersionID: versionID,
		Status: store.RunRunning, TriggerType: store.TriggerManual,
	}
	for _, spec := range []struct{ nodeID, nodeType, status string }{
		{"n1", "trigger.manual", store.NodeSuccess},
		{"n2", "action.http", store.NodePending},
	} {
		id := uuid.New()
		nr := &store.NodeRun{ID: id, RunID: runID, NodeID: spec.nodeID, NodeType: spec.nodeType, Status: spec.status, Attempt: 1}
		if spec.nodeID == "n1" {
			nr.OutputJSON = []byte(`{}`)
		}
		fs.nodeRuns[id] = nr
	}

	blob, _ := base64.StdEncoding.DecodeString(credNodeBlob)
	fs.creds[credID] = &store.Credential{ID: credID, Type: "bearer", EncryptedValue: blob}

	reg := exec.NewRegistry()
	var capturedCfg map[string]any
	reg.Register("action.http", &fakeExecutor{
		fn: func(_ context.Context, n exec.NodeView, _ exec.Inputs) (exec.Output, error) {
			capturedCfg = n.Config
			return exec.Output{"status": float64(200)}, nil
		},
	})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("process: %v", err)
	}
	if status != store.NodeSuccess {
		t.Fatalf("status: got %q, want success", status)
	}

	// 1. The executor saw the injected Authorization header.
	headers, _ := capturedCfg["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer hello-cross-lang" {
		t.Errorf("injected header: got %v, want 'Bearer hello-cross-lang'", headers["Authorization"])
	}

	// 2. The persisted input_json carries the credentialId reference but NEVER
	//    the decrypted secret.
	var runningInput string
	for _, c := range fs.updateCalls {
		if c.Status == store.NodeRunning {
			runningInput = string(c.InputJSON)
		}
	}
	if runningInput == "" {
		t.Fatal("no running update with input_json captured")
	}
	if strings.Contains(runningInput, "hello-cross-lang") {
		t.Errorf("SECRET LEAKED into node_runs.input_json: %s", runningInput)
	}
	if !strings.Contains(runningInput, credID.String()) {
		t.Errorf("expected credentialId reference in input_json: %s", runningInput)
	}
}
