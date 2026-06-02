package ai

import (
	"context"
	"testing"

	"github.com/helmsman/helmsman/internal/exec"
)

// fakeInvoker records the last op + request and returns a canned response/error.
type fakeInvoker struct {
	lastOp  string
	lastReq Request
	resp    *Response
	err     error
}

func (f *fakeInvoker) record(op string, req Request) (*Response, error) {
	f.lastOp = op
	f.lastReq = req
	return f.resp, f.err
}

func (f *fakeInvoker) Summarize(_ context.Context, r Request) (*Response, error) {
	return f.record("summarize", r)
}
func (f *fakeInvoker) Generate(_ context.Context, r Request) (*Response, error) {
	return f.record("generate", r)
}
func (f *fakeInvoker) Classify(_ context.Context, r Request) (*Response, error) {
	return f.record("classify", r)
}
func (f *fakeInvoker) Extract(_ context.Context, r Request) (*Response, error) {
	return f.record("extract", r)
}

func okResp() *Response {
	code := 200
	return &Response{
		Result:       map[string]any{"text": "hello"},
		ProviderUsed: "groq",
		Attempts:     []Attempt{{Provider: "groq", Status: "success", Code: &code, DurationMs: 10}},
	}
}

func node(typ string, cfg map[string]any) exec.NodeView {
	return exec.NodeView{ID: "n1", Type: typ, Config: cfg}
}

func TestSummarize_BuildsRequestAndShapesOutput(t *testing.T) {
	fake := &fakeInvoker{resp: okResp()}
	e := AISummarize{client: fake}

	out, err := e.Execute(context.Background(), node("ai.summarize", map[string]any{
		"prompt": "Summarize", "input": "long text", "provider": "gemini",
		"maxWords": float64(50),
	}), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fake.lastOp != "summarize" {
		t.Errorf("op = %q", fake.lastOp)
	}
	if fake.lastReq.Prompt != "Summarize" || fake.lastReq.Input != "long text" {
		t.Errorf("req = %+v", fake.lastReq)
	}
	if fake.lastReq.ProviderPreference != "gemini" {
		t.Errorf("preference = %q, want gemini", fake.lastReq.ProviderPreference)
	}
	if fake.lastReq.MaxWords != 50 {
		t.Errorf("maxWords = %d, want 50", fake.lastReq.MaxWords)
	}
	if out["provider_used"] != "groq" {
		t.Errorf("output provider_used = %v", out["provider_used"])
	}
	result, _ := out["result"].(map[string]any)
	if result["text"] != "hello" {
		t.Errorf("output result = %v", out["result"])
	}
	attempts, _ := out["attempts"].([]any)
	if len(attempts) != 1 {
		t.Fatalf("attempts = %v", out["attempts"])
	}
}

func TestBaseRequest_DefaultsProviderToAuto(t *testing.T) {
	fake := &fakeInvoker{resp: okResp()}
	e := AIGenerate{client: fake}
	_, err := e.Execute(context.Background(), node("ai.generate", map[string]any{
		"prompt": "p", "input": "i", "maxTokens": float64(256), "temperature": 0.7,
	}), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fake.lastReq.ProviderPreference != "auto" {
		t.Errorf("preference = %q, want auto", fake.lastReq.ProviderPreference)
	}
	if fake.lastReq.MaxTokens != 256 || fake.lastReq.Temperature != 0.7 {
		t.Errorf("generate params not forwarded: %+v", fake.lastReq)
	}
}

func TestMissingPrompt_IsPermanentConfig(t *testing.T) {
	e := AISummarize{client: &fakeInvoker{resp: okResp()}}
	_, err := e.Execute(context.Background(), node("ai.summarize", map[string]any{"input": "i"}), nil)
	if !exec.IsPermanent(err) || exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("want permanent config, got %v", err)
	}
}

func TestMissingInput_IsPermanentConfig(t *testing.T) {
	e := AISummarize{client: &fakeInvoker{resp: okResp()}}
	_, err := e.Execute(context.Background(), node("ai.summarize", map[string]any{"prompt": "p"}), nil)
	if !exec.IsPermanent(err) || exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("want permanent config, got %v", err)
	}
}

func TestClassify_ForwardsLabels(t *testing.T) {
	fake := &fakeInvoker{resp: okResp()}
	e := AIClassify{client: fake}
	_, err := e.Execute(context.Background(), node("ai.classify", map[string]any{
		"prompt": "p", "input": "i", "labels": []any{"foo", "bar", "baz"},
	}), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(fake.lastReq.Labels) != 3 || fake.lastReq.Labels[0] != "foo" {
		t.Errorf("labels = %v", fake.lastReq.Labels)
	}
}

func TestClassify_TooFewLabels_IsPermanentConfig(t *testing.T) {
	e := AIClassify{client: &fakeInvoker{resp: okResp()}}
	_, err := e.Execute(context.Background(), node("ai.classify", map[string]any{
		"prompt": "p", "input": "i", "labels": []any{"only-one"},
	}), nil)
	if !exec.IsPermanent(err) || exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("want permanent config, got %v", err)
	}
}

func TestExtract_ForwardsSchema(t *testing.T) {
	fake := &fakeInvoker{resp: okResp()}
	e := AIExtract{client: fake}
	schema := map[string]any{"type": "object"}
	_, err := e.Execute(context.Background(), node("ai.extract", map[string]any{
		"prompt": "p", "input": "i", "schema": schema,
	}), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fake.lastReq.Schema["type"] != "object" {
		t.Errorf("schema = %v", fake.lastReq.Schema)
	}
}

func TestExtract_MissingSchema_IsPermanentConfig(t *testing.T) {
	e := AIExtract{client: &fakeInvoker{resp: okResp()}}
	_, err := e.Execute(context.Background(), node("ai.extract", map[string]any{
		"prompt": "p", "input": "i",
	}), nil)
	if !exec.IsPermanent(err) || exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("want permanent config, got %v", err)
	}
}

func TestClientError_PropagatesUnchanged(t *testing.T) {
	wantErr := exec.Transientf(exec.ClassAIExhausted, "all providers exhausted")
	e := AISummarize{client: &fakeInvoker{err: wantErr}}
	_, err := e.Execute(context.Background(), node("ai.summarize", map[string]any{
		"prompt": "p", "input": "i",
	}), nil)
	if exec.Classify(err) != exec.ClassAIExhausted {
		t.Fatalf("want ai_exhausted propagated, got %v", err)
	}
}

func TestRegisterExecutors_RegistersFourTypes(t *testing.T) {
	r := exec.NewRegistry()
	RegisterExecutors(r, NewClient("", 0))
	for _, typ := range []string{"ai.summarize", "ai.generate", "ai.classify", "ai.extract"} {
		if _, ok := r.Get(typ); !ok {
			t.Errorf("type %q not registered", typ)
		}
	}
}
