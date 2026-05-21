package exec_test

import (
	"context"
	"errors"
	"testing"

	"github.com/helmsman/helmsman/internal/exec"
)

// fakeExecutor is a no-op stand-in for tests so registry behavior can be
// verified without pulling in built-in executors (those land in S04-06).
type fakeExecutor struct {
	name string
}

func (f *fakeExecutor) Execute(_ context.Context, _ exec.NodeView, _ exec.Inputs) (exec.Output, error) {
	return exec.Output{"name": f.name}, nil
}

func TestRegistry_RegisterAndGet(t *testing.T) {
	r := exec.NewRegistry()
	r.Register("test.echo", &fakeExecutor{name: "echo"})

	got, ok := r.Get("test.echo")
	if !ok {
		t.Fatal("expected registered executor, got false")
	}
	out, err := got.Execute(context.Background(), exec.NodeView{ID: "n1", Type: "test.echo"}, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if out["name"] != "echo" {
		t.Errorf("output: got %v, want echo", out["name"])
	}
}

func TestRegistry_GetUnknown(t *testing.T) {
	r := exec.NewRegistry()
	if _, ok := r.Get("missing.type"); ok {
		t.Error("expected false for unregistered type, got true")
	}
}

func TestRegistry_DuplicateRegisterPanics(t *testing.T) {
	r := exec.NewRegistry()
	r.Register("test.echo", &fakeExecutor{name: "first"})

	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("expected panic on duplicate, got none")
		}
		msg, ok := recovered.(string)
		if !ok || msg == "" {
			t.Fatalf("expected string panic message, got %T %v", recovered, recovered)
		}
	}()
	r.Register("test.echo", &fakeExecutor{name: "second"})
}

func TestRegistry_NilExecutorPanics(t *testing.T) {
	r := exec.NewRegistry()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on nil executor")
		}
	}()
	r.Register("test.nil", nil)
}

func TestRegistry_TypesSorted(t *testing.T) {
	r := exec.NewRegistry()
	for _, name := range []string{"zeta", "alpha", "mu"} {
		r.Register(name, &fakeExecutor{name: name})
	}
	got := r.Types()
	want := []string{"alpha", "mu", "zeta"}
	if len(got) != len(want) {
		t.Fatalf("len: got %d, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("Types()[%d]: got %q, want %q", i, got[i], want[i])
		}
	}
}

// ─── PermanentError ──────────────────────────────────────────────────────────

func TestPermanent_WrapsCauseAndUnwraps(t *testing.T) {
	base := errors.New("boom")
	p := exec.Permanent(exec.ClassConfig, base)
	if !exec.IsPermanent(p) {
		t.Error("expected IsPermanent to return true")
	}
	if !errors.Is(p, base) {
		t.Error("expected errors.Is(p, base) to be true (Unwrap chain)")
	}
}

func TestPermanent_NilCausePreservesClass(t *testing.T) {
	// Sprint 6 dropped the nil-pass-through (constructor sugar took
	// a class string instead). Callers who used to pass nil for "no
	// error" are expected to just return nil themselves.
	p := exec.Permanent(exec.ClassConfig, nil)
	if !exec.IsPermanent(p) {
		t.Error("Permanent(class, nil) should still type as permanent")
	}
	if got := p.Error(); got != "permanent[config]" {
		t.Errorf("message: got %q, want %q", got, "permanent[config]")
	}
}

func TestPermanentf_FormatsAndIsPermanent(t *testing.T) {
	err := exec.Permanentf(exec.ClassConfig, "bad config for node %s: %d", "n1", 42)
	if !exec.IsPermanent(err) {
		t.Fatal("expected permanent")
	}
	const want = "permanent[config]: bad config for node n1: 42"
	if got := err.Error(); got != want {
		t.Errorf("message: got %q, want %q", got, want)
	}
}

func TestIsPermanent_DoesNotMatchPlainError(t *testing.T) {
	if exec.IsPermanent(errors.New("transient")) {
		t.Error("plain error should not be permanent")
	}
	if exec.IsPermanent(nil) {
		t.Error("nil should not be permanent")
	}
}
