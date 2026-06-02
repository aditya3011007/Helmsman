package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/helmsman/helmsman/internal/exec"
)

// newTestServer returns a server that replies with the given status + body and
// records the last request path + decoded body.
func newTestServer(t *testing.T, status int, body string) (*httptest.Server, *Request, *string) {
	t.Helper()
	var gotReq Request
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotReq)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &gotReq, &gotPath
}

func TestClient_Success(t *testing.T) {
	body := `{"result":{"text":"a summary"},"provider_used":"groq",` +
		`"attempts":[{"provider":"groq","status":"success","code":200,"duration_ms":42}]}`
	srv, gotReq, gotPath := newTestServer(t, http.StatusOK, body)
	c := NewClient(srv.URL, 2*time.Second)

	resp, err := c.Summarize(context.Background(), Request{Prompt: "p", Input: "i", MaxWords: 50})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if *gotPath != "/ai/summarize" {
		t.Errorf("path = %q, want /ai/summarize", *gotPath)
	}
	if gotReq.Prompt != "p" || gotReq.Input != "i" || gotReq.MaxWords != 50 {
		t.Errorf("server received unexpected request: %+v", *gotReq)
	}
	if resp.ProviderUsed != "groq" || resp.Result["text"] != "a summary" {
		t.Errorf("unexpected response: %+v", resp)
	}
	if len(resp.Attempts) != 1 || resp.Attempts[0].Status != "success" {
		t.Errorf("unexpected attempts: %+v", resp.Attempts)
	}
}

func TestClient_502_AllProvidersExhausted_IsTransientAIExhausted(t *testing.T) {
	body := `{"error":{"code":"all_providers_exhausted","message":"groq=rate_limited","attempts":[]}}`
	srv, _, _ := newTestServer(t, http.StatusBadGateway, body)
	c := NewClient(srv.URL, time.Second)

	_, err := c.Generate(context.Background(), Request{Prompt: "p", Input: "i"})
	if !exec.IsTransient(err) {
		t.Fatalf("want transient, got %v (permanent=%v)", err, exec.IsPermanent(err))
	}
	if got := exec.Classify(err); got != exec.ClassAIExhausted {
		t.Errorf("class = %q, want %q", got, exec.ClassAIExhausted)
	}
}

func TestClient_503_NoKeys_IsPermanentConfig(t *testing.T) {
	body := `{"error":{"code":"no_keys_configured","message":"set GROQ_API_KEY","attempts":[]}}`
	srv, _, _ := newTestServer(t, http.StatusServiceUnavailable, body)
	c := NewClient(srv.URL, time.Second)

	_, err := c.Classify(context.Background(), Request{Prompt: "p", Input: "i", Labels: []string{"a", "b"}})
	if !exec.IsPermanent(err) {
		t.Fatalf("want permanent, got %v", err)
	}
	if got := exec.Classify(err); got != exec.ClassConfig {
		t.Errorf("class = %q, want %q", got, exec.ClassConfig)
	}
}

func TestClient_400_InvalidConfig_IsPermanentConfig(t *testing.T) {
	body := `{"error":{"code":"invalid_config","message":"bad","attempts":[]}}`
	srv, _, _ := newTestServer(t, http.StatusBadRequest, body)
	c := NewClient(srv.URL, time.Second)

	_, err := c.Extract(context.Background(), Request{Prompt: "p", Input: "i", Schema: map[string]any{}})
	if !exec.IsPermanent(err) || exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("want permanent config, got %v", err)
	}
}

func TestClient_422_IsPermanentConfig(t *testing.T) {
	srv, _, _ := newTestServer(t, http.StatusUnprocessableEntity, `{"detail":"bad"}`)
	c := NewClient(srv.URL, time.Second)

	_, err := c.Summarize(context.Background(), Request{Prompt: "p", Input: "i"})
	if !exec.IsPermanent(err) || exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("want permanent config, got %v", err)
	}
}

func TestClient_500_IsTransientAIUnavailable(t *testing.T) {
	srv, _, _ := newTestServer(t, http.StatusInternalServerError, `boom`)
	c := NewClient(srv.URL, time.Second)

	_, err := c.Summarize(context.Background(), Request{Prompt: "p", Input: "i"})
	if !exec.IsTransient(err) || exec.Classify(err) != exec.ClassAIUnavailable {
		t.Fatalf("want transient ai_unavailable, got %v", err)
	}
}

func TestClient_NetworkError_IsTransientAIUnavailable(t *testing.T) {
	// Point at a closed server so the dial fails.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c := NewClient(url, 500*time.Millisecond)

	_, err := c.Summarize(context.Background(), Request{Prompt: "p", Input: "i"})
	if !exec.IsTransient(err) || exec.Classify(err) != exec.ClassAIUnavailable {
		t.Fatalf("want transient ai_unavailable, got %v", err)
	}
}

func TestClient_ContextCanceled_IsPreserved(t *testing.T) {
	srv, _, _ := newTestServer(t, http.StatusOK, `{}`)
	c := NewClient(srv.URL, time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before the call

	_, err := c.Summarize(ctx, Request{Prompt: "p", Input: "i"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled preserved, got %v", err)
	}
	// Must NOT be wrapped as an AI-transient error (worker cancel path needs it raw).
	if exec.IsTransient(err) || exec.IsPermanent(err) {
		t.Errorf("cancel error must stay unwrapped, got transient=%v permanent=%v",
			exec.IsTransient(err), exec.IsPermanent(err))
	}
}

func TestNewClient_Defaults(t *testing.T) {
	c := NewClient("", 0)
	if c.baseURL != DefaultBaseURL {
		t.Errorf("baseURL = %q, want %q", c.baseURL, DefaultBaseURL)
	}
	if c.http.Timeout != DefaultTimeout {
		t.Errorf("timeout = %v, want %v", c.http.Timeout, DefaultTimeout)
	}
}
