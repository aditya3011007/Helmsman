package exec_test

import (
	"context"
	"testing"

	"github.com/helmsman/helmsman/internal/exec"
)

// Sprint 7 / S07-02 — trigger.webhook executor surfaces NodeView.TriggerPayload.

func TestTriggerWebhook_NilPayloadProducesCanonicalEmptyShape(t *testing.T) {
	tw := exec.NewTriggerWebhook()
	out, err := tw.Execute(context.Background(), exec.NodeView{ID: "t", Type: "trigger.webhook"}, nil)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if out["body"] != nil {
		t.Errorf("expected body=nil, got %v", out["body"])
	}
	headers, ok := out["headers"].(map[string]any)
	if !ok || len(headers) != 0 {
		t.Errorf("expected empty headers map, got %v", out["headers"])
	}
	query, ok := out["query"].(map[string]any)
	if !ok || len(query) != 0 {
		t.Errorf("expected empty query map, got %v", out["query"])
	}
}

func TestTriggerWebhook_FullPayloadFans3Keys(t *testing.T) {
	payload := map[string]any{
		"body":    map[string]any{"foo": "bar"},
		"headers": map[string]any{"x-custom": "v"},
		"query":   map[string]any{"q": "42"},
	}
	tw := exec.NewTriggerWebhook()
	out, _ := tw.Execute(context.Background(), exec.NodeView{
		ID: "t", Type: "trigger.webhook", TriggerPayload: payload,
	}, nil)

	body, _ := out["body"].(map[string]any)
	if body["foo"] != "bar" {
		t.Errorf("body.foo=%v want bar", body["foo"])
	}
	headers, _ := out["headers"].(map[string]any)
	if headers["x-custom"] != "v" {
		t.Errorf("headers.x-custom=%v want v", headers["x-custom"])
	}
	query, _ := out["query"].(map[string]any)
	if query["q"] != "42" {
		t.Errorf("query.q=%v want 42", query["q"])
	}
}

func TestTriggerWebhook_PartialPayloadFillsMissingKeysWithDefaults(t *testing.T) {
	// Only body present — headers + query should be the empty defaults
	// so downstream templates resolve cleanly.
	payload := map[string]any{"body": "hi"}
	tw := exec.NewTriggerWebhook()
	out, _ := tw.Execute(context.Background(), exec.NodeView{
		ID: "t", Type: "trigger.webhook", TriggerPayload: payload,
	}, nil)
	if out["body"] != "hi" {
		t.Errorf("body=%v want hi", out["body"])
	}
	if h, ok := out["headers"].(map[string]any); !ok || len(h) != 0 {
		t.Errorf("expected empty headers map, got %v", out["headers"])
	}
	if q, ok := out["query"].(map[string]any); !ok || len(q) != 0 {
		t.Errorf("expected empty query map, got %v", out["query"])
	}
}

func TestTriggerWebhook_NonObjectPayloadWrappedAsBody(t *testing.T) {
	// `engine run --trigger webhook --input '"raw"'` produces a string
	// payload; we wrap it under body so {{trigger.body}} works.
	tw := exec.NewTriggerWebhook()
	out, _ := tw.Execute(context.Background(), exec.NodeView{
		ID: "t", Type: "trigger.webhook", TriggerPayload: "raw",
	}, nil)
	if out["body"] != "raw" {
		t.Errorf("body=%v want raw", out["body"])
	}
}

func TestTriggerWebhook_ArrayPayloadWrappedAsBody(t *testing.T) {
	tw := exec.NewTriggerWebhook()
	out, _ := tw.Execute(context.Background(), exec.NodeView{
		ID: "t", Type: "trigger.webhook", TriggerPayload: []any{1, 2, 3},
	}, nil)
	body, ok := out["body"].([]any)
	if !ok || len(body) != 3 {
		t.Errorf("expected body=[1,2,3], got %v", out["body"])
	}
}

// Sprint 7 / S07-02 — trigger.manual fallback semantics.
//
// When NodeView.TriggerPayload is non-nil (Sprint 7 path) it wins over
// the constructor-bound value. When nil (legacy CLI / in-process path)
// the constructor binding still wins, preserving Sprint-4 behaviour.

func TestTriggerManual_NodeViewPayloadOverridesConstructor(t *testing.T) {
	tr := exec.NewTriggerManual(map[string]any{"from": "constructor"})
	out, _ := tr.Execute(context.Background(), exec.NodeView{
		ID: "n", Type: "trigger.manual", TriggerPayload: map[string]any{"from": "nodeview"},
	}, nil)
	got, _ := out["payload"].(map[string]any)
	if got["from"] != "nodeview" {
		t.Errorf("expected NodeView payload to win, got %v", out["payload"])
	}
}

func TestTriggerManual_NilNodeViewPayloadFallsBackToConstructor(t *testing.T) {
	// The Sprint-4 CLI path: NodeView.TriggerPayload is nil, the
	// constructor-bound value is what the trigger surfaces.
	tr := exec.NewTriggerManual(map[string]any{"from": "constructor"})
	out, _ := tr.Execute(context.Background(), exec.NodeView{ID: "n", Type: "trigger.manual"}, nil)
	got, _ := out["payload"].(map[string]any)
	if got["from"] != "constructor" {
		t.Errorf("expected constructor payload, got %v", out["payload"])
	}
}
