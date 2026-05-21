package exec_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/helmsman/helmsman/internal/exec"
)

func TestActionDelay_FirstCallReturnsReschedule(t *testing.T) {
	a := exec.NewActionDelay()
	node := exec.NodeView{
		ID: "d1", Type: "action.delay",
		Config: map[string]any{"delayMs": float64(500)},
		// StartedAt nil → first delivery.
	}
	out, err := a.Execute(context.Background(), node, nil)
	if out == nil {
		t.Error("expected non-nil empty output")
	}
	r, ok := exec.AsReschedule(err)
	if !ok {
		t.Fatalf("expected *Reschedule, got %v", err)
	}
	if r.Delay != 500*time.Millisecond {
		t.Errorf("first-call delay = %s, want 500ms", r.Delay)
	}
}

func TestActionDelay_SubsequentCallWithElapsedReturnsSuccess(t *testing.T) {
	now := time.Date(2026, 5, 21, 0, 0, 1, 0, time.UTC)
	started := now.Add(-600 * time.Millisecond)
	a := exec.NewActionDelayWithClock(func() time.Time { return now })

	node := exec.NodeView{
		ID: "d1", Type: "action.delay",
		Config:    map[string]any{"delayMs": float64(500)},
		StartedAt: &started, // 600ms ago > 500ms requested → done.
	}
	out, err := a.Execute(context.Background(), node, nil)
	if err != nil {
		t.Errorf("expected success after elapsed, got %v", err)
	}
	if out == nil {
		t.Error("expected non-nil output on success")
	}
}

func TestActionDelay_SubsequentCallWithRemainingReturnsReschedule(t *testing.T) {
	now := time.Date(2026, 5, 21, 0, 0, 1, 0, time.UTC)
	started := now.Add(-200 * time.Millisecond)
	a := exec.NewActionDelayWithClock(func() time.Time { return now })

	node := exec.NodeView{
		ID: "d1", Type: "action.delay",
		Config:    map[string]any{"delayMs": float64(500)},
		StartedAt: &started, // 200ms ago; 300ms remain.
	}
	_, err := a.Execute(context.Background(), node, nil)
	r, ok := exec.AsReschedule(err)
	if !ok {
		t.Fatalf("expected *Reschedule, got %v", err)
	}
	if r.Delay != 300*time.Millisecond {
		t.Errorf("remaining delay = %s, want 300ms", r.Delay)
	}
}

func TestActionDelay_MissingConfigIsPermanent(t *testing.T) {
	a := exec.NewActionDelay()
	node := exec.NodeView{ID: "d1", Type: "action.delay", Config: map[string]any{}}
	_, err := a.Execute(context.Background(), node, nil)
	if !exec.IsPermanent(err) {
		t.Errorf("missing delayMs should be permanent, got %v", err)
	}
	if got := exec.Classify(err); got != exec.ClassConfig {
		t.Errorf("class = %q, want %q", got, exec.ClassConfig)
	}
}

func TestActionDelay_OutOfRangeIsPermanent(t *testing.T) {
	a := exec.NewActionDelay()
	cases := []struct {
		name string
		v    any
	}{
		{"zero", float64(0)},
		{"negative", float64(-1)},
		{"too-large", float64(24*60*60*1000 + 1)},
		{"non-number", "soon"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := exec.NodeView{
				ID: "d1", Type: "action.delay",
				Config: map[string]any{"delayMs": tc.v},
			}
			_, err := a.Execute(context.Background(), node, nil)
			if !exec.IsPermanent(err) {
				t.Errorf("delayMs=%v: expected permanent, got %v", tc.v, err)
			}
		})
	}
}

func TestActionDelay_AsRescheduleWalksWrapping(t *testing.T) {
	inner := &exec.Reschedule{Delay: time.Second}
	wrapped := errors.Join(errors.New("contextual"), inner)
	r, ok := exec.AsReschedule(wrapped)
	if !ok || r.Delay != time.Second {
		t.Errorf("AsReschedule should walk through errors.Join wrap; got ok=%v r=%+v", ok, r)
	}
}
