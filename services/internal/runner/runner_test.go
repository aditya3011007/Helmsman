package runner_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

// ─── Fakes ───────────────────────────────────────────────────────────────────

// fakeStore captures every UpdateNodeRun + FinishRun call. Reads back
// via accessors so assertions are explicit about what we're checking.
type fakeStore struct {
	updates map[uuid.UUID][]store.UpdateNodeRunParams
	finish  *finishCall
}

type finishCall struct {
	RunID  uuid.UUID
	Status string
	Error  string
}

func newFakeStore() *fakeStore {
	return &fakeStore{updates: map[uuid.UUID][]store.UpdateNodeRunParams{}}
}

func (f *fakeStore) UpdateNodeRun(_ context.Context, id uuid.UUID, p store.UpdateNodeRunParams) error {
	f.updates[id] = append(f.updates[id], p)
	return nil
}

func (f *fakeStore) FinishRun(_ context.Context, runID uuid.UUID, status, errMsg string) error {
	f.finish = &finishCall{RunID: runID, Status: status, Error: errMsg}
	return nil
}

func (f *fakeStore) finalStatus(id uuid.UUID) string {
	calls := f.updates[id]
	if len(calls) == 0 {
		return ""
	}
	return calls[len(calls)-1].Status
}

// fakeExecutor lets each test return whatever it wants without spinning
// up real HTTP servers or templates.
type fakeExecutor struct {
	out exec.Output
	err error
	// fn, when set, takes precedence over (out, err). Lets a test inspect
	// the inputs map the runner built for the node.
	fn func(ctx context.Context, node exec.NodeView, inputs exec.Inputs) (exec.Output, error)
}

func (f *fakeExecutor) Execute(ctx context.Context, node exec.NodeView, inputs exec.Inputs) (exec.Output, error) {
	if f.fn != nil {
		return f.fn(ctx, node, inputs)
	}
	return f.out, f.err
}

// helper: build the (run, nodeRuns) pair from a node-id list.
func newRunSkeleton(t *testing.T, nodeIDs []string) (*store.Run, []*store.NodeRun) {
	t.Helper()
	runID := uuid.New()
	run := &store.Run{ID: runID, Status: store.RunRunning}
	nrs := make([]*store.NodeRun, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		nrs = append(nrs, &store.NodeRun{ID: uuid.New(), RunID: runID, NodeID: id, Status: store.NodePending})
	}
	return run, nrs
}

func mkNode(id, typ string, cfg map[string]any) dag.Node {
	if cfg == nil {
		cfg = map[string]any{}
	}
	return dag.Node{ID: id, Type: typ, Config: cfg}
}

// ─── Tests ───────────────────────────────────────────────────────────────────

func TestRunner_LinearAllSuccess(t *testing.T) {
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("n1", "test.trig", nil),
			mkNode("n2", "test.act", nil),
			mkNode("n3", "test.act", nil),
		},
		Edges: []dag.Edge{
			{Source: "n1", Target: "n2"}, {Source: "n2", Target: "n3"},
		},
	}
	run, nrs := newRunSkeleton(t, []string{"n1", "n2", "n3"})

	reg := exec.NewRegistry()
	reg.Register("test.trig", &fakeExecutor{out: exec.Output{"payload": "hi"}})
	reg.Register("test.act", &fakeExecutor{out: exec.Output{"ok": true}})

	fs := newFakeStore()
	r := runner.New(fs, reg)

	res, err := r.RunInProcess(context.Background(), run, d, nrs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if res.Status != store.RunSuccess {
		t.Errorf("run status: got %q, want success", res.Status)
	}
	if len(res.Nodes) != 3 {
		t.Errorf("node results: got %d, want 3", len(res.Nodes))
	}
	for _, n := range res.Nodes {
		if n.Error != nil {
			t.Errorf("node %s should have no error, got %v", n.NodeID, n.Error)
		}
	}
	// Every node_run should end at success.
	for _, nr := range nrs {
		if got := fs.finalStatus(nr.ID); got != store.NodeSuccess {
			t.Errorf("node %s final status: got %q, want success", nr.NodeID, got)
		}
	}
	if fs.finish == nil || fs.finish.Status != store.RunSuccess {
		t.Errorf("finish: got %+v, want success", fs.finish)
	}
}

func TestRunner_DiamondInputsFromBothParents(t *testing.T) {
	// a → b, a → c, b&c → d. Capture d's inputs to verify both parents were collected.
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("a", "test.trig", nil),
			mkNode("b", "test.act", nil),
			mkNode("c", "test.act", nil),
			mkNode("d", "test.sink", nil),
		},
		Edges: []dag.Edge{
			{Source: "a", Target: "b"}, {Source: "a", Target: "c"},
			{Source: "b", Target: "d"}, {Source: "c", Target: "d"},
		},
	}
	run, nrs := newRunSkeleton(t, []string{"a", "b", "c", "d"})

	reg := exec.NewRegistry()
	reg.Register("test.trig", &fakeExecutor{out: exec.Output{"x": 1}})
	reg.Register("test.act", &fakeExecutor{out: exec.Output{"y": 2}})

	gotInputs := make(exec.Inputs)
	reg.Register("test.sink", &fakeExecutor{
		fn: func(_ context.Context, _ exec.NodeView, inputs exec.Inputs) (exec.Output, error) {
			for k, v := range inputs {
				gotInputs[k] = v
			}
			return exec.Output{"ok": true}, nil
		},
	})

	r := runner.New(newFakeStore(), reg)
	if _, err := r.RunInProcess(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("err: %v", err)
	}
	if _, ok := gotInputs["b"]; !ok {
		t.Errorf("d should have input from b, got %v", gotInputs)
	}
	if _, ok := gotInputs["c"]; !ok {
		t.Errorf("d should have input from c, got %v", gotInputs)
	}
	if _, ok := gotInputs["a"]; ok {
		t.Errorf("d should NOT have input from non-parent a, got %v", gotInputs)
	}
}

func TestRunner_TemplateResolutionInConfig(t *testing.T) {
	// n1 produces an output; n2's config references it via template.
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("n1", "test.trig", nil),
			mkNode("n2", "test.act", map[string]any{"target": "{{n1.value}}"}),
		},
		Edges: []dag.Edge{{Source: "n1", Target: "n2"}},
	}
	run, nrs := newRunSkeleton(t, []string{"n1", "n2"})

	reg := exec.NewRegistry()
	reg.Register("test.trig", &fakeExecutor{out: exec.Output{"value": "resolved!"}})

	var seenConfig map[string]any
	reg.Register("test.act", &fakeExecutor{
		fn: func(_ context.Context, node exec.NodeView, _ exec.Inputs) (exec.Output, error) {
			seenConfig = node.Config
			return exec.Output{"ok": true}, nil
		},
	})

	r := runner.New(newFakeStore(), reg)
	if _, err := r.RunInProcess(context.Background(), run, d, nrs); err != nil {
		t.Fatalf("err: %v", err)
	}
	if seenConfig["target"] != "resolved!" {
		t.Errorf("template not resolved: got %v", seenConfig["target"])
	}
}

func TestRunner_FirstFailureStopsRunAndSkipsRest(t *testing.T) {
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("n1", "test.trig", nil),
			mkNode("n2", "test.boom", nil),
			mkNode("n3", "test.act", nil),
		},
		Edges: []dag.Edge{
			{Source: "n1", Target: "n2"}, {Source: "n2", Target: "n3"},
		},
	}
	run, nrs := newRunSkeleton(t, []string{"n1", "n2", "n3"})

	boom := errors.New("ka-boom")
	reg := exec.NewRegistry()
	reg.Register("test.trig", &fakeExecutor{out: exec.Output{"x": 1}})
	reg.Register("test.boom", &fakeExecutor{err: boom})
	reg.Register("test.act", &fakeExecutor{out: exec.Output{"ok": true}})

	fs := newFakeStore()
	r := runner.New(fs, reg)
	res, err := r.RunInProcess(context.Background(), run, d, nrs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if res.Status != store.RunFailed {
		t.Errorf("status: got %q, want failed", res.Status)
	}
	if !errors.Is(res.Error, boom) {
		t.Errorf("error: got %v, want boom", res.Error)
	}
	// Only n1 + n2 should be in the executed-results list; n3 was never
	// dispatched (skipped via markRemainingSkipped).
	if len(res.Nodes) != 2 {
		t.Errorf("executed nodes: got %d, want 2 (n1, n2)", len(res.Nodes))
	}
	if got := fs.finalStatus(nrs[0].ID); got != store.NodeSuccess {
		t.Errorf("n1 status: got %q", got)
	}
	if got := fs.finalStatus(nrs[1].ID); got != store.NodeFailed {
		t.Errorf("n2 status: got %q", got)
	}
	if got := fs.finalStatus(nrs[2].ID); got != store.NodeSkipped {
		t.Errorf("n3 status: got %q, want skipped", got)
	}
	if fs.finish.Status != store.RunFailed {
		t.Errorf("finish: %+v", fs.finish)
	}
	if fs.finish.Error == "" {
		t.Error("finish.Error should carry the failing node's error message")
	}
}

func TestRunner_TemplateMissPermanentFailure(t *testing.T) {
	// n1's config references a non-existent node — there's no parent to
	// resolve from, so template resolution should fail and the node
	// should be marked failed-permanent.
	d := &dag.Dag{
		Nodes: []dag.Node{
			mkNode("n1", "test.act", map[string]any{"x": "{{ghost.y}}"}),
		},
	}
	run, nrs := newRunSkeleton(t, []string{"n1"})
	reg := exec.NewRegistry()
	reg.Register("test.act", &fakeExecutor{out: exec.Output{"ok": true}})

	fs := newFakeStore()
	res, err := runner.New(fs, reg).RunInProcess(context.Background(), run, d, nrs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if res.Status != store.RunFailed {
		t.Errorf("status: got %q", res.Status)
	}
	if !exec.IsPermanent(res.Error) {
		t.Errorf("expected permanent error, got %v", res.Error)
	}
}

func TestRunner_UnknownNodeTypePermanentFailure(t *testing.T) {
	d := &dag.Dag{
		Nodes: []dag.Node{mkNode("n1", "test.never-registered", nil)},
	}
	run, nrs := newRunSkeleton(t, []string{"n1"})
	reg := exec.NewRegistry() // empty

	res, err := runner.New(newFakeStore(), reg).RunInProcess(context.Background(), run, d, nrs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if res.Status != store.RunFailed {
		t.Errorf("status: got %q", res.Status)
	}
	if !exec.IsPermanent(res.Error) {
		t.Errorf("expected permanent error, got %v", res.Error)
	}
}

func TestRunner_PartialOutputPersistedOnExecutorError(t *testing.T) {
	// action.http returns an output AND an error for 4xx/5xx — the
	// runner must persist the output (so users can inspect the response)
	// even though the node failed.
	d := &dag.Dag{
		Nodes: []dag.Node{mkNode("n1", "test.partial", nil)},
	}
	run, nrs := newRunSkeleton(t, []string{"n1"})
	reg := exec.NewRegistry()
	reg.Register("test.partial", &fakeExecutor{
		out: exec.Output{"status": 500, "body": "oops"},
		err: errors.New("server error"),
	})

	fs := newFakeStore()
	res, _ := runner.New(fs, reg).RunInProcess(context.Background(), run, d, nrs)
	if res.Status != store.RunFailed {
		t.Errorf("status: got %q", res.Status)
	}
	// The persisted update for n1 should include the output JSON.
	calls := fs.updates[nrs[0].ID]
	if len(calls) < 2 {
		t.Fatalf("expected ≥ 2 updates (running + failed), got %d", len(calls))
	}
	finalCall := calls[len(calls)-1]
	if string(finalCall.OutputJSON) == "" {
		t.Error("expected output JSON persisted on failure")
	}
}
