// Package ai is the Go side of Sprint 8's AI nodes: an HTTP client for the
// Python ai-service plus the four ai.* executors that call it.
//
// Dependency direction: this package imports internal/exec (for the Executor
// contract and the error taxonomy) — never the reverse. Housing the executors
// here (rather than in exec's builtins.go) keeps exec free of an AI-client
// dependency and lets ai.* register itself via RegisterExecutors, honouring the
// plugin seam (ADR-010): a new node family wires in without modifying engine
// core. See ADR-023 for the failover-classification contract this client
// implements at the HTTP boundary.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/helmsman/helmsman/internal/exec"
)

// DefaultBaseURL / DefaultTimeout back the worker's env-driven construction.
const (
	DefaultBaseURL = "http://ai-service:4200"
	DefaultTimeout = 30 * time.Second
)

// Request is the uniform body POSTed to /ai/{op}. Op-specific fields are
// omitted when empty so each endpoint receives only what it needs.
type Request struct {
	Prompt             string         `json:"prompt"`
	Input              string         `json:"input"`
	ProviderPreference string         `json:"provider_preference,omitempty"`
	MaxTokens          int            `json:"max_tokens,omitempty"`
	Temperature        float64        `json:"temperature,omitempty"`
	Labels             []string       `json:"labels,omitempty"`
	Schema             map[string]any `json:"schema,omitempty"`
	MaxWords           int            `json:"max_words,omitempty"`
}

// Attempt mirrors one entry of the ai-service's per-provider failover trail.
type Attempt struct {
	Provider   string `json:"provider"`
	Status     string `json:"status"`
	Code       *int   `json:"code"`
	DurationMs int    `json:"duration_ms"`
}

// Response is the ai-service's 200 body. Result is op-specific
// (summarize/generate → {"text":...}, classify → {"label":...,"confidence":...},
// extract → {"data":...}).
type Response struct {
	Result       map[string]any `json:"result"`
	ProviderUsed string         `json:"provider_used"`
	Attempts     []Attempt      `json:"attempts"`
}

// errorEnvelope is the ai-service's non-200 body: {"error":{code,message,...}}.
type errorEnvelope struct {
	Error struct {
		Code     string    `json:"code"`
		Message  string    `json:"message"`
		Attempts []Attempt `json:"attempts"`
	} `json:"error"`
}

// Client calls the Python ai-service over HTTP.
type Client struct {
	baseURL string
	http    *http.Client
}

// NewClient returns a Client targeting baseURL with the given per-request
// timeout. An empty baseURL falls back to DefaultBaseURL; a non-positive
// timeout falls back to DefaultTimeout.
func NewClient(baseURL string, timeout time.Duration) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultBaseURL
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: timeout},
	}
}

// Summarize / Generate / Classify / Extract / Embed are thin op wrappers.
func (c *Client) Summarize(ctx context.Context, req Request) (*Response, error) {
	return c.call(ctx, "summarize", req)
}

func (c *Client) Generate(ctx context.Context, req Request) (*Response, error) {
	return c.call(ctx, "generate", req)
}

func (c *Client) Classify(ctx context.Context, req Request) (*Response, error) {
	return c.call(ctx, "classify", req)
}

func (c *Client) Extract(ctx context.Context, req Request) (*Response, error) {
	return c.call(ctx, "extract", req)
}

func (c *Client) Embed(ctx context.Context, req Request) (*Response, error) {
	return c.call(ctx, "embed", req)
}

// call POSTs req to /ai/<op> and maps the HTTP outcome onto the exec error
// taxonomy (ADR-023):
//
//	200            → *Response, nil
//	400 / other 4xx→ Permanent(config)        — author must fix the node
//	502            → Transient(ai_exhausted)  — capped retry per ADR-023
//	503            → Permanent(config)         — operator must set keys
//	5xx / network  → Transient(ai_unavailable) — service may be mid-restart
//	ctx cancelled  → unchanged                 — worker cancel path (ADR-020)
func (c *Client) call(ctx context.Context, op string, req Request) (*Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, exec.Permanentf(exec.ClassConfig, "ai: marshal %s request: %v", op, err)
	}

	url := c.baseURL + "/ai/" + op
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, exec.Permanentf(exec.ClassConfig, "ai: build %s request: %v", op, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(httpReq)
	if err != nil {
		// Preserve a genuine user-cancel so the worker's ADR-020 cancel path
		// classifies it as cancelled rather than a retryable AI outage.
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, exec.Transient(exec.ClassAIUnavailable,
			fmt.Errorf("ai: %s request failed: %w", op, err))
	}
	defer resp.Body.Close() //nolint:errcheck

	raw, _ := io.ReadAll(resp.Body)

	switch {
	case resp.StatusCode == http.StatusOK:
		var r Response
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, exec.Transient(exec.ClassAIUnavailable,
				fmt.Errorf("ai: decode %s 200 body: %w", op, err))
		}
		return &r, nil

	case resp.StatusCode == http.StatusBadGateway: // 502 all_providers_exhausted
		return nil, exec.Transientf(exec.ClassAIExhausted,
			"ai-service: all providers exhausted: %s", errMessage(raw))

	case resp.StatusCode == http.StatusServiceUnavailable: // 503 no_keys_configured
		return nil, exec.Permanentf(exec.ClassConfig,
			"ai-service: %s", errMessage(raw))

	case resp.StatusCode >= 400 && resp.StatusCode < 500: // 400/422/other 4xx
		return nil, exec.Permanentf(exec.ClassConfig,
			"ai-service: invalid request (%d): %s", resp.StatusCode, errMessage(raw))

	default: // 5xx and anything unexpected
		return nil, exec.Transientf(exec.ClassAIUnavailable,
			"ai-service: unexpected status %d: %s", resp.StatusCode, snippet(raw))
	}
}

// errMessage pulls the human message out of the error envelope, falling back to
// a raw snippet when the body isn't the expected shape.
func errMessage(raw []byte) string {
	var env errorEnvelope
	if err := json.Unmarshal(raw, &env); err == nil && env.Error.Message != "" {
		return env.Error.Message
	}
	return snippet(raw)
}

// snippet returns a bounded, single-line view of a response body for logs.
func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 200 {
		return s[:200] + "…"
	}
	if s == "" {
		return "(empty body)"
	}
	return s
}
