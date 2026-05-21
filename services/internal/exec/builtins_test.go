package exec_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/helmsman/helmsman/internal/exec"
)

// ─── TriggerManual ───────────────────────────────────────────────────────────

func TestTriggerManual_PassesPayloadThrough(t *testing.T) {
	payload := map[string]any{"hello": "world"}
	tr := exec.NewTriggerManual(payload)
	out, err := tr.Execute(context.Background(), exec.NodeView{ID: "n1"}, nil)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got, ok := out["payload"].(map[string]any); !ok || got["hello"] != "world" {
		t.Errorf("expected payload echoed, got %v", out["payload"])
	}
}

func TestTriggerManual_NilPayloadProducesNullOutput(t *testing.T) {
	tr := exec.NewTriggerManual(nil)
	out, _ := tr.Execute(context.Background(), exec.NodeView{ID: "n1"}, nil)
	if v, present := out["payload"]; !present || v != nil {
		t.Errorf("expected null payload, got %v (present=%v)", v, present)
	}
}

// ─── ActionTransform ─────────────────────────────────────────────────────────

func TestActionTransform_ResolvesMapping(t *testing.T) {
	inputs := exec.Inputs{
		"n1": exec.Output{"name": "alice", "id": 7},
	}
	node := exec.NodeView{
		ID: "t1", Type: "action.transform",
		Config: map[string]any{
			"mapping": map[string]any{
				"greeting": "hello {{n1.name}}",
				"copy":     "{{n1.id}}",
				"static":   42,
			},
		},
	}
	out, err := exec.NewActionTransform().Execute(context.Background(), node, inputs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if out["greeting"] != "hello alice" {
		t.Errorf("greeting: got %v", out["greeting"])
	}
	if out["copy"] != 7 { // single-token preserves type
		t.Errorf("copy: got %v (%T)", out["copy"], out["copy"])
	}
	if out["static"] != 42 {
		t.Errorf("static: got %v", out["static"])
	}
}

func TestActionTransform_MissingMappingIsPermanent(t *testing.T) {
	node := exec.NodeView{ID: "t1", Type: "action.transform", Config: map[string]any{}}
	_, err := exec.NewActionTransform().Execute(context.Background(), node, nil)
	if !exec.IsPermanent(err) {
		t.Errorf("expected permanent, got %v", err)
	}
}

func TestActionTransform_BadTemplateIsPermanent(t *testing.T) {
	node := exec.NodeView{
		ID: "t1", Type: "action.transform",
		Config: map[string]any{
			"mapping": map[string]any{"bad": "{{ghost.x}}"},
		},
	}
	_, err := exec.NewActionTransform().Execute(context.Background(), node, exec.Inputs{})
	if !exec.IsPermanent(err) {
		t.Errorf("expected permanent on template miss, got %v", err)
	}
}

// ─── ActionHTTP ──────────────────────────────────────────────────────────────

// allowPrivate enables loopback calls for httptest servers.
func allowPrivate(t *testing.T) {
	t.Helper()
	t.Setenv(exec.EnvAllowPrivateHTTP, "true")
}

func TestActionHTTP_HappyPath_JSON(t *testing.T) {
	allowPrivate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method: got %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"items":[1,2,3]}`))
	}))
	defer srv.Close()

	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{"method": "GET", "url": srv.URL},
	}
	out, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if out["status"] != 200 {
		t.Errorf("status: got %v", out["status"])
	}
	body, ok := out["body"].(map[string]any)
	if !ok {
		t.Fatalf("body type: got %T %v", out["body"], out["body"])
	}
	if body["ok"] != true {
		t.Errorf("body[ok]: got %v", body["ok"])
	}
}

func TestActionHTTP_4xxIsPermanent(t *testing.T) {
	allowPrivate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{"method": "GET", "url": srv.URL},
	}
	out, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if !exec.IsPermanent(err) {
		t.Errorf("expected permanent, got %v", err)
	}
	if out["status"] != 400 {
		t.Errorf("status: got %v", out["status"])
	}
}

func TestActionHTTP_5xxIsTransient(t *testing.T) {
	allowPrivate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{"method": "GET", "url": srv.URL},
	}
	_, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if err == nil {
		t.Fatal("expected error for 5xx")
	}
	if exec.IsPermanent(err) {
		t.Error("5xx should be transient, not permanent")
	}
}

func TestActionHTTP_PrivateHostRefusedByDefault(t *testing.T) {
	// Do NOT call allowPrivate — the guard should fire.
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{"method": "GET", "url": "http://127.0.0.1:65535/"},
	}
	_, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if !exec.IsPermanent(err) {
		t.Fatalf("expected permanent, got %v", err)
	}
	if !strings.Contains(err.Error(), "private") {
		t.Errorf("expected 'private' in error, got: %v", err)
	}
}

func TestActionHTTP_LocalhostRefusedByDefault(t *testing.T) {
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{"method": "GET", "url": "http://localhost:1/"},
	}
	_, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if !exec.IsPermanent(err) {
		t.Fatalf("expected permanent, got %v", err)
	}
}

func TestActionHTTP_MissingMethodIsPermanent(t *testing.T) {
	allowPrivate(t)
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{"url": "http://example.com/"},
	}
	_, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if !exec.IsPermanent(err) {
		t.Errorf("expected permanent, got %v", err)
	}
}

func TestActionHTTP_InvalidSchemeIsPermanent(t *testing.T) {
	allowPrivate(t)
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{"method": "GET", "url": "ftp://example.com/"},
	}
	_, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if !exec.IsPermanent(err) {
		t.Errorf("expected permanent, got %v", err)
	}
}

func TestActionHTTP_TimeoutIsTransient(t *testing.T) {
	allowPrivate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{
			"method":    "GET",
			"url":       srv.URL,
			"timeoutMs": float64(50),
		},
	}
	_, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if exec.IsPermanent(err) {
		t.Error("timeout should be transient")
	}
}

func TestActionHTTP_BodyMarshaled(t *testing.T) {
	allowPrivate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if v["key"] != "value" {
			t.Errorf("body: got %v", v)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content-type: got %q", ct)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{
			"method": "POST",
			"url":    srv.URL,
			"body":   map[string]any{"key": "value"},
		},
	}
	out, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if out["status"] != 204 {
		t.Errorf("status: got %v", out["status"])
	}
}

func TestActionHTTP_CustomHeadersForwarded(t *testing.T) {
	allowPrivate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Custom") != "yes" {
			t.Errorf("expected X-Custom=yes, got %q", r.Header.Get("X-Custom"))
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	node := exec.NodeView{
		ID: "h1", Type: "action.http",
		Config: map[string]any{
			"method":  "GET",
			"url":     srv.URL,
			"headers": map[string]any{"X-Custom": "yes"},
		},
	}
	_, err := exec.NewActionHTTP(nil).Execute(context.Background(), node, nil)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
}

// ─── RegisterBuiltins ────────────────────────────────────────────────────────

func TestRegisterBuiltins_AllThreePresent(t *testing.T) {
	r := exec.NewRegistry()
	exec.RegisterBuiltins(r, map[string]any{"hello": "world"})
	for _, typ := range []string{"trigger.manual", "action.http", "action.transform"} {
		if _, ok := r.Get(typ); !ok {
			t.Errorf("missing %s in registry", typ)
		}
	}
}

func TestRegisterBuiltins_TriggerPayloadIsBound(t *testing.T) {
	r := exec.NewRegistry()
	exec.RegisterBuiltins(r, "bound-payload")
	e, _ := r.Get("trigger.manual")
	out, _ := e.Execute(context.Background(), exec.NodeView{ID: "n1"}, nil)
	if out["payload"] != "bound-payload" {
		t.Errorf("payload: got %v", out["payload"])
	}
}

// Compile-time check that the standard library's errors.Is path works for
// PermanentError wrapping (ADR-010 promise).
func TestPermanentError_WrappingIsCompatibleWithErrorsIs(t *testing.T) {
	base := errors.New("root cause")
	wrapped := exec.Permanent(exec.ClassConfig, base)
	if !errors.Is(wrapped, base) {
		t.Error("errors.Is should walk through PermanentError.Cause")
	}
}
