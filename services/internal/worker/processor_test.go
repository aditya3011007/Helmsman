package worker_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/worker"
)

// ─── Fakes ───────────────────────────────────────────────────────────────────

type fakeStore struct {
	mu       sync.Mutex
	runs     map[uuid.UUID]*store.Run
	versions map[uuid.UUID]*store.WorkflowVersion
	nodeRuns map[uuid.UUID]*store.NodeRun // keyed by node_run.ID
	creds    map[uuid.UUID]*store.Credential

	updateCalls []store.UpdateNodeRunParams
	finishCalls []finishCall
}

type finishCall struct {
	RunID  uuid.UUID
	Status string
	Error  string
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		runs:     map[uuid.UUID]*store.Run{},
		versions: map[uuid.UUID]*store.WorkflowVersion{},
		nodeRuns: map[uuid.UUID]*store.NodeRun{},
		creds:    map[uuid.UUID]*store.Credential{},
	}
}

func (f *fakeStore) GetCredentialForWorkflowOwner(_ context.Context, _, credentialID uuid.UUID) (*store.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.creds[credentialID]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *c
	return &cp, nil
}

func (f *fakeStore) LoadRun(_ context.Context, runID uuid.UUID) (*store.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.runs[runID]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *r
	return &cp, nil
}

func (f *fakeStore) LoadWorkflowVersion(_ context.Context, _ uuid.UUID, _ int) (*store.WorkflowVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.versions {
		cp := *v
		return &cp, nil
	}
	return nil, store.ErrNotFound
}

func (f *fakeStore) LoadNodeRuns(_ context.Context, runID uuid.UUID) ([]*store.NodeRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*store.NodeRun
	for _, nr := range f.nodeRuns {
		if nr.RunID != runID {
			continue
		}
		cp := *nr
		out = append(out, &cp)
	}
	return out, nil
}

func (f *fakeStore) GetNodeRun(_ context.Context, runID uuid.UUID, nodeID string, attempt int) (*store.NodeRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, nr := range f.nodeRuns {
		if nr.RunID == runID && nr.NodeID == nodeID && nr.Attempt == attempt {
			cp := *nr
			return &cp, nil
		}
	}
	return nil, store.ErrNotFound
}

func (f *fakeStore) UpdateNodeRun(_ context.Context, id uuid.UUID, p store.UpdateNodeRunParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	nr, ok := f.nodeRuns[id]
	if !ok {
		return store.ErrNotFound
	}
	nr.Status = p.Status
	if p.InputJSON != nil {
		nr.InputJSON = p.InputJSON
	}
	if p.OutputJSON != nil {
		nr.OutputJSON = p.OutputJSON
	}
	if p.Error != "" {
		nr.Error = p.Error
	}
	f.updateCalls = append(f.updateCalls, p)
	return nil
}

func (f *fakeStore) FinishRun(_ context.Context, runID uuid.UUID, status, errMsg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finishCalls = append(f.finishCalls, finishCall{RunID: runID, Status: status, Error: errMsg})
	return nil
}

func (f *fakeStore) InsertRetryNodeRun(_ context.Context, runID uuid.UUID, nodeID, nodeType string, attempt int) (*store.NodeRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Idempotency: if a row with (run_id, node_id, attempt) already exists,
	// return ErrNotFound to mirror the real ON CONFLICT DO NOTHING path.
	for _, nr := range f.nodeRuns {
		if nr.RunID == runID && nr.NodeID == nodeID && nr.Attempt == attempt {
			return nil, store.ErrNotFound
		}
	}
	id := uuid.New()
	nr := &store.NodeRun{
		ID: id, RunID: runID, NodeID: nodeID, NodeType: nodeType,
		Status: store.NodePending, Attempt: attempt,
	}
	f.nodeRuns[id] = nr
	cp := *nr
	return &cp, nil
}

// fakeJoin records every OnNodeSuccess / OnNodeFailure / OnRunCancel call.
type fakeJoin struct {
	mu        sync.Mutex
	successes []string
	failures  []failure
	cancels   []failure // (run-level "failure" with cause)
}
type failure struct {
	NodeID string
	Cause  error
}

func (f *fakeJoin) OnNodeSuccess(_ context.Context, _ *dag.Dag, _ uuid.UUID, completedNodeID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.successes = append(f.successes, completedNodeID)
	return nil
}

func (f *fakeJoin) OnNodeFailure(_ context.Context, _ uuid.UUID, failedNodeID string, cause error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures = append(f.failures, failure{NodeID: failedNodeID, Cause: cause})
	return nil
}

func (f *fakeJoin) OnRunCancel(_ context.Context, runID uuid.UUID, cause error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, failure{NodeID: runID.String(), Cause: cause})
	return nil
}

// fakeExecutor stub.
type fakeExecutor struct {
	out exec.Output
	err error
	fn  func(ctx context.Context, n exec.NodeView, in exec.Inputs) (exec.Output, error)
}

func (f *fakeExecutor) Execute(ctx context.Context, n exec.NodeView, in exec.Inputs) (exec.Output, error) {
	if f.fn != nil {
		return f.fn(ctx, n, in)
	}
	return f.out, f.err
}

// ─── helpers ─────────────────────────────────────────────────────────────────

const linearDagJSON = `{
  "nodes": [
    {"id":"n1","type":"trigger.manual","position":{"x":0,"y":0},"config":{}},
    {"id":"n2","type":"action.transform","position":{"x":0,"y":0},
     "config":{"mapping":{"hello":"{{n1.payload}}"}}}
  ],
  "edges": [{"source":"n1","target":"n2"}]
}`

func setupLinearRun(t *testing.T, fs *fakeStore, n1Status, n2Status string) (uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	workflowID := uuid.New()
	versionID := uuid.New()
	runID := uuid.New()
	fs.versions[versionID] = &store.WorkflowVersion{
		ID: versionID, WorkflowID: workflowID, Version: 1, DagJSON: []byte(linearDagJSON),
	}
	fs.runs[runID] = &store.Run{
		ID: runID, WorkflowID: workflowID, VersionID: versionID, Status: store.RunRunning, TriggerType: store.TriggerManual,
	}
	for _, spec := range []struct {
		nodeID, nodeType, status string
	}{
		{"n1", "trigger.manual", n1Status},
		{"n2", "action.transform", n2Status},
	} {
		id := uuid.New()
		fs.nodeRuns[id] = &store.NodeRun{
			ID: id, RunID: runID, NodeID: spec.nodeID, NodeType: spec.nodeType,
			Status: spec.status, Attempt: 1,
		}
	}
	return workflowID, versionID, runID
}

// ensureSchemaForWorker points HELMSMAN_DAG_SCHEMA_PATH at the repo
// shared-types artifact; skips the test if the artifact is missing
// (run `npm run build:shared-types` to populate it).
func ensureSchemaForWorker(t *testing.T) {
	t.Helper()
	const path = "../../../packages/shared-types/dist/dag-schema.json"
	if _, err := os.Stat(path); err != nil {
		t.Skipf("DAG JSON Schema artifact missing at %s — run 'npm run build:shared-types' from repo root", path)
	}
	t.Setenv(dag.SchemaEnvVar, path)
}

// ─── Tests ───────────────────────────────────────────────────────────────────

func TestProcessor_SuccessPathPersistsAndDispatchesJoin(t *testing.T) {
	ensureSchemaForWorker(t)
	// Reset cached dag schema so the new HELMSMAN_DAG_SCHEMA_PATH lands.
	dag.ResetSchemaCache()

	fs := newFakeStore()
	fj := &fakeJoin{}
	_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, store.NodePending)

	// Seed n1's output_json so n2's template resolution + executor see it.
	for _, nr := range fs.nodeRuns {
		if nr.NodeID == "n1" {
			nr.OutputJSON = []byte(`{"payload":"world"}`)
		}
	}

	reg := exec.NewRegistry()
	var capturedInputs exec.Inputs
	var capturedCfg map[string]any
	reg.Register("action.transform", &fakeExecutor{
		fn: func(_ context.Context, n exec.NodeView, in exec.Inputs) (exec.Output, error) {
			capturedInputs = in
			capturedCfg = n.Config
			return exec.Output{"got": n.Config["mapping"]}, nil
		},
	})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})

	// Build a delivery for n2 attempt 1.
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if status != store.NodeSuccess {
		t.Errorf("status: got %q, want success", status)
	}
	// Template should have been resolved against n1's output.
	mapping, _ := capturedCfg["mapping"].(map[string]any)
	if mapping["hello"] != "world" {
		t.Errorf("config.mapping.hello: got %v, want world", mapping["hello"])
	}
	if _, ok := capturedInputs["n1"]; !ok {
		t.Errorf("inputs missing n1 parent: got %v", capturedInputs)
	}
	// Join hook should have fired.
	if len(fj.successes) != 1 || fj.successes[0] != "n2" {
		t.Errorf("join successes: got %v, want [n2]", fj.successes)
	}
}

func TestProcessor_IdempotentOnTerminalNodeRun(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	fs := newFakeStore()
	fj := &fakeJoin{}
	_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, store.NodeSuccess) // n2 already success

	reg := exec.NewRegistry()
	reg.Register("action.transform", &fakeExecutor{out: exec.Output{"should": "not run"}})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if status != store.NodeSuccess {
		t.Errorf("status: got %q", status)
	}
	// Executor should NOT have been called: no UpdateNodeRun for n2.
	if len(fs.updateCalls) != 0 {
		t.Errorf("expected zero updates on idempotent ack, got %d", len(fs.updateCalls))
	}
	if len(fj.successes)+len(fj.failures) != 0 {
		t.Errorf("expected zero join calls on idempotent ack")
	}
}

func TestProcessor_ExecutorFailureCallsOnNodeFailureWithCause(t *testing.T) {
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
	boom := errors.New("ka-boom")
	reg.Register("action.transform", &fakeExecutor{err: boom})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if status != store.NodeFailed {
		t.Errorf("status: got %q", status)
	}
	if len(fj.failures) != 1 {
		t.Fatalf("join failures: got %d, want 1", len(fj.failures))
	}
	if !errors.Is(fj.failures[0].Cause, boom) {
		t.Errorf("cause: got %v", fj.failures[0].Cause)
	}
}

func TestProcessor_UnknownExecutorIsPermanentFailure(t *testing.T) {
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

	reg := exec.NewRegistry() // empty — no action.transform registered

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if status != store.NodeFailed {
		t.Errorf("status: got %q", status)
	}
	if len(fj.failures) != 1 || !exec.IsPermanent(fj.failures[0].Cause) {
		t.Errorf("expected permanent failure, got %+v", fj.failures)
	}
}

func TestProcessor_PanickingExecutorIsRecovered(t *testing.T) {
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
	reg.Register("action.transform", &fakeExecutor{
		fn: func(_ context.Context, _ exec.NodeView, _ exec.Inputs) (exec.Output, error) {
			panic("uh oh")
		},
	})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if status != store.NodeFailed {
		t.Errorf("status: got %q", status)
	}
	if len(fj.failures) != 1 {
		t.Fatalf("failure call missing")
	}
	if fj.failures[0].Cause == nil || !contains(fj.failures[0].Cause.Error(), "panic") {
		t.Errorf("expected panic in error message, got: %v", fj.failures[0].Cause)
	}
}

func TestProcessor_TemplateResolutionFailureIsPermanent(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	fs := newFakeStore()
	fj := &fakeJoin{}
	_, _, runID := setupLinearRun(t, fs, store.NodeSuccess, store.NodePending)
	// Leave n1's output_json empty so the template `{{n1.payload}}` can't resolve.
	// (parents-without-output is treated as op error by buildInputs; force a
	// resolution miss by giving an output without the referenced field.)
	for _, nr := range fs.nodeRuns {
		if nr.NodeID == "n1" {
			nr.OutputJSON = []byte(`{"other":"thing"}`)
		}
	}

	reg := exec.NewRegistry()
	reg.Register("action.transform", &fakeExecutor{out: exec.Output{"ok": true}})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if status != store.NodeFailed {
		t.Errorf("status: got %q", status)
	}
	if len(fj.failures) != 1 || !exec.IsPermanent(fj.failures[0].Cause) {
		t.Errorf("expected permanent failure, got %+v", fj.failures)
	}
}

func TestProcessor_OperationalErrorOnGetNodeRunPropagates(t *testing.T) {
	ensureSchemaForWorker(t)
	dag.ResetSchemaCache()

	fs := newFakeStore() // empty — no node_run exists
	fj := &fakeJoin{}
	reg := exec.NewRegistry()

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{})
	d := deliveryFor(t, uuid.New(), "ghost", 1)
	status, err := p.Process(context.Background(), d)
	if err == nil {
		t.Fatal("expected operational error")
	}
	if status != "" {
		t.Errorf("status on op-error: got %q, want empty", status)
	}
}

// ─── Retry / DLQ / Max-attempts ──────────────────────────────────────────────

// fakeProducer records every Enqueue + EnqueueAfter + EnqueueDLQ call.
type fakeProducer struct {
	mu       sync.Mutex
	enqueued []jobs.Job
	delays   []time.Duration // parallel to enqueued; 0 for immediate Enqueue
	dlq      []dlqEntry
	enqErr   error
	dlqErr   error
}

type dlqEntry struct {
	Raw    []byte
	Reason string
}

func (f *fakeProducer) Enqueue(_ context.Context, j jobs.Job) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enqErr != nil {
		return "", f.enqErr
	}
	f.enqueued = append(f.enqueued, j)
	f.delays = append(f.delays, 0)
	return uuid.NewString(), nil
}

func (f *fakeProducer) EnqueueAfter(_ context.Context, j jobs.Job, delay time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enqErr != nil {
		return "", f.enqErr
	}
	f.enqueued = append(f.enqueued, j)
	f.delays = append(f.delays, delay)
	return uuid.NewString(), nil
}

func (f *fakeProducer) EnqueueDLQ(_ context.Context, raw []byte, reason string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dlqErr != nil {
		return "", f.dlqErr
	}
	f.dlq = append(f.dlq, dlqEntry{Raw: append([]byte(nil), raw...), Reason: reason})
	return uuid.NewString(), nil
}

func TestProcessor_TransientFailureSchedulesRetry(t *testing.T) {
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
	reg.Register("action.transform", &fakeExecutor{err: errors.New("transient — DB down")}) // plain error = transient
	fp := &fakeProducer{}

	p := worker.New(fs, reg, fj, fp, slogTestLogger(), worker.Config{MaxAttempts: 3})
	d := deliveryFor(t, runID, "n2", 1)
	status, err := p.Process(context.Background(), d)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if status != store.NodeFailed {
		t.Errorf("status: got %q, want failed", status)
	}
	// Should have enqueued attempt 2; DLQ should be empty.
	if len(fp.enqueued) != 1 || fp.enqueued[0].Attempt != 2 {
		t.Errorf("enqueued: got %+v, want [attempt=2]", fp.enqueued)
	}
	if len(fp.dlq) != 0 {
		t.Errorf("DLQ should be empty on retryable transient: got %+v", fp.dlq)
	}
	// Join should NOT have been called yet (retry pending).
	if len(fj.failures) != 0 {
		t.Errorf("OnNodeFailure should not fire on retryable transient: got %+v", fj.failures)
	}
}

func TestProcessor_PermanentFailureGoesToDLQ(t *testing.T) {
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
	reg.Register("action.transform", &fakeExecutor{err: exec.Permanentf(exec.ClassConfig, "bad config")})
	fp := &fakeProducer{}

	p := worker.New(fs, reg, fj, fp, slogTestLogger(), worker.Config{MaxAttempts: 3})
	d := deliveryFor(t, runID, "n2", 1)
	status, _ := p.Process(context.Background(), d)
	if status != store.NodeFailed {
		t.Errorf("status: got %q", status)
	}
	if len(fp.enqueued) != 0 {
		t.Errorf("permanent should NOT enqueue retry: got %+v", fp.enqueued)
	}
	if len(fp.dlq) != 1 {
		t.Fatalf("DLQ: got %d, want 1", len(fp.dlq))
	}
	if !contains(fp.dlq[0].Reason, "permanent") {
		t.Errorf("DLQ reason: got %q", fp.dlq[0].Reason)
	}
	if len(fj.failures) != 1 {
		t.Errorf("OnNodeFailure should fire on permanent: got %+v", fj.failures)
	}
}

func TestProcessor_MaxAttemptsReachedGoesToDLQ(t *testing.T) {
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
	reg.Register("action.transform", &fakeExecutor{err: errors.New("still flaky")})
	fp := &fakeProducer{}

	p := worker.New(fs, reg, fj, fp, slogTestLogger(), worker.Config{MaxAttempts: 3})
	// Pretend this is attempt 3 (the worker would have run attempts 1+2 already).
	// We need to add a node_run row at attempt=3 since the processor looks
	// it up via GetNodeRun.
	thirdID := uuid.New()
	fs.nodeRuns[thirdID] = &store.NodeRun{
		ID: thirdID, RunID: runID, NodeID: "n2", NodeType: "action.transform",
		Status: store.NodePending, Attempt: 3,
	}
	d := deliveryFor(t, runID, "n2", 3)
	status, _ := p.Process(context.Background(), d)
	if status != store.NodeFailed {
		t.Errorf("status: got %q", status)
	}
	if len(fp.enqueued) != 0 {
		t.Errorf("max-attempts should NOT enqueue retry: got %+v", fp.enqueued)
	}
	if len(fp.dlq) != 1 {
		t.Fatalf("DLQ: got %d, want 1", len(fp.dlq))
	}
	if !contains(fp.dlq[0].Reason, "max attempts") {
		t.Errorf("DLQ reason: got %q", fp.dlq[0].Reason)
	}
	if len(fj.failures) != 1 {
		t.Errorf("OnNodeFailure should fire on max-attempts: got %+v", fj.failures)
	}
}

func TestProcessor_RetryWithNilProducerGoesToDLQ(t *testing.T) {
	// Defensive: even though production always wires a producer, a
	// nil-producer caller (e.g., a misconfigured test or a future
	// scenario where the queue is intentionally absent) should still
	// finalize the run gracefully instead of looping or panicking.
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
	reg.Register("action.transform", &fakeExecutor{err: errors.New("transient")})

	p := worker.New(fs, reg, fj, nil, slogTestLogger(), worker.Config{MaxAttempts: 3})
	d := deliveryFor(t, runID, "n2", 1)
	status, _ := p.Process(context.Background(), d)
	if status != store.NodeFailed {
		t.Errorf("status: got %q", status)
	}
	if len(fj.failures) != 1 {
		t.Errorf("OnNodeFailure should fire when no producer is wired: got %+v", fj.failures)
	}
}

// ─── tiny helpers ────────────────────────────────────────────────────────────

func deliveryFor(t *testing.T, runID uuid.UUID, nodeID string, attempt int) *queue.Delivery {
	t.Helper()
	j := jobs.New(runID, nodeID, attempt)
	raw, err := j.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return queue.NewDeliveryForTest("0-1", j, raw, func(_ context.Context) error { return nil })
}

func slogTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, nil))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func contains(haystack, needle string) bool { return strings.Contains(haystack, needle) }
