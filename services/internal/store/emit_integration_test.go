package store_test

import (
	"context"
	"sync"
	"testing"

	"github.com/helmsman/helmsman/internal/events"
	"github.com/helmsman/helmsman/internal/store"
)

// recorderSink is an in-memory events.Sink for asserting that the store
// emits the right NodeEvent / RunEvent on each status write (ADR-028).
type recorderSink struct {
	mu    sync.Mutex
	nodes []events.NodeEvent
	runs  []events.RunEvent
}

func (r *recorderSink) PublishNode(_ context.Context, e events.NodeEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes = append(r.nodes, e)
}

func (r *recorderSink) PublishRun(_ context.Context, e events.RunEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs = append(r.runs, e)
}

func (r *recorderSink) nodeEvents() []events.NodeEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.NodeEvent(nil), r.nodes...)
}

func (r *recorderSink) runEvents() []events.RunEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.RunEvent(nil), r.runs...)
}

// TestUpdateNodeRun_EmitsNodeEvent verifies that with a sink attached, each
// node_run status write publishes a NodeEvent carrying the row's identity +
// timing (the live-view contract).
func TestUpdateNodeRun_EmitsNodeEvent(t *testing.T) {
	s := requireStore(t)
	rec := &recorderSink{}
	s.SetEventSink(rec)

	ctx := context.Background()
	run, nrs, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:  seedWorkflowID,
		VersionID:   seedVersionID,
		TriggerType: store.TriggerManual,
		Nodes:       []store.NodeSpec{{ID: "n1", Type: "trigger.manual"}},
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, run.ID)
	})
	first := nrs[0]

	// pending → running.
	if err := s.UpdateNodeRun(ctx, first.ID, store.UpdateNodeRunParams{
		Status:       store.NodeRunning,
		InputJSON:    []byte(`{"input":"x"}`),
		SetStartedAt: true,
	}); err != nil {
		t.Fatalf("running: %v", err)
	}
	// running → success.
	if err := s.UpdateNodeRun(ctx, first.ID, store.UpdateNodeRunParams{
		Status:        store.NodeSuccess,
		OutputJSON:    []byte(`{"out":42}`),
		SetFinishedAt: true,
	}); err != nil {
		t.Fatalf("success: %v", err)
	}

	evs := rec.nodeEvents()
	if len(evs) != 2 {
		t.Fatalf("node events: got %d, want 2", len(evs))
	}

	running := evs[0]
	if running.Kind != "" && running.Kind != "node" {
		// Kind is stamped by the RedisSink, not the store; recorder sees it empty.
		t.Errorf("unexpected kind on running event: %q", running.Kind)
	}
	if running.RunID != run.ID.String() {
		t.Errorf("running run_id: got %q, want %q", running.RunID, run.ID.String())
	}
	if running.NodeID != "n1" || running.NodeType != "trigger.manual" {
		t.Errorf("running node identity: got id=%q type=%q", running.NodeID, running.NodeType)
	}
	if running.Status != store.NodeRunning {
		t.Errorf("running status: got %q, want running", running.Status)
	}
	if running.Attempt != 1 {
		t.Errorf("running attempt: got %d, want 1", running.Attempt)
	}
	if running.StartedAt == nil {
		t.Error("running event missing started_at")
	}

	success := evs[1]
	if success.Status != store.NodeSuccess {
		t.Errorf("success status: got %q, want success", success.Status)
	}
	if success.FinishedAt == nil {
		t.Error("success event missing finished_at")
	}
}

// TestFinishRun_EmitsRunEvent verifies a terminal run write publishes a
// RunEvent with the final status + error.
func TestFinishRun_EmitsRunEvent(t *testing.T) {
	s := requireStore(t)
	rec := &recorderSink{}
	s.SetEventSink(rec)

	ctx := context.Background()
	run, _, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:  seedWorkflowID,
		VersionID:   seedVersionID,
		TriggerType: store.TriggerManual,
		Nodes:       []store.NodeSpec{{ID: "n1", Type: "trigger.manual"}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, run.ID)
	})

	if err := s.FinishRun(ctx, run.ID, store.RunFailed, "boom"); err != nil {
		t.Fatalf("finish: %v", err)
	}

	evs := rec.runEvents()
	if len(evs) != 1 {
		t.Fatalf("run events: got %d, want 1", len(evs))
	}
	e := evs[0]
	if e.RunID != run.ID.String() {
		t.Errorf("run_id: got %q, want %q", e.RunID, run.ID.String())
	}
	if e.Status != store.RunFailed {
		t.Errorf("status: got %q, want failed", e.Status)
	}
	if e.Error != "boom" {
		t.Errorf("error: got %q, want boom", e.Error)
	}
	if e.FinishedAt == nil {
		t.Error("run event missing finished_at")
	}
}

// TestUpdateNodeRun_NoSinkDoesNotPanic guards the nil-sink path (engine CLI /
// most unit tests run with no sink attached).
func TestUpdateNodeRun_NoSinkDoesNotPanic(t *testing.T) {
	s := requireStore(t)
	// Deliberately do NOT attach a sink.
	ctx := context.Background()
	run, nrs, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:  seedWorkflowID,
		VersionID:   seedVersionID,
		TriggerType: store.TriggerManual,
		Nodes:       []store.NodeSpec{{ID: "n1", Type: "trigger.manual"}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, run.ID)
	})
	if err := s.UpdateNodeRun(ctx, nrs[0].ID, store.UpdateNodeRunParams{
		Status:       store.NodeRunning,
		SetStartedAt: true,
	}); err != nil {
		t.Fatalf("update with no sink: %v", err)
	}
}
