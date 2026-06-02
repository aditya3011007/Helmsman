package ai

import (
	"context"

	"github.com/helmsman/helmsman/internal/exec"
)

// invoker is the slice of *Client each executor needs — declared as an
// interface so executors can be unit-tested with a fake transport.
type invoker interface {
	Summarize(ctx context.Context, req Request) (*Response, error)
	Generate(ctx context.Context, req Request) (*Response, error)
	Classify(ctx context.Context, req Request) (*Response, error)
	Extract(ctx context.Context, req Request) (*Response, error)
}

// RegisterExecutors wires the four ai.* node types into r, each backed by c.
// Called by the worker after exec.RegisterBuiltins. The engine CLI and the
// integration-test harnesses don't call this, so an ai.* node there fails with
// the registry's standard "no executor registered" permanent-config error —
// which is the correct behaviour (AI nodes execute on the worker fleet).
func RegisterExecutors(r *exec.Registry, c *Client) {
	r.Register("ai.summarize", AISummarize{client: c})
	r.Register("ai.generate", AIGenerate{client: c})
	r.Register("ai.classify", AIClassify{client: c})
	r.Register("ai.extract", AIExtract{client: c})
}

// AISummarize executes the ai.summarize node type.
type AISummarize struct{ client invoker }

func (e AISummarize) Execute(ctx context.Context, node exec.NodeView, _ exec.Inputs) (exec.Output, error) {
	req, err := baseRequest(node)
	if err != nil {
		return nil, err
	}
	if w, ok := optInt(node.Config, "maxWords"); ok {
		req.MaxWords = w
	}
	resp, err := e.client.Summarize(ctx, req)
	if err != nil {
		return nil, err
	}
	return toOutput(resp), nil
}

// AIGenerate executes the ai.generate node type.
type AIGenerate struct{ client invoker }

func (e AIGenerate) Execute(ctx context.Context, node exec.NodeView, _ exec.Inputs) (exec.Output, error) {
	req, err := baseRequest(node)
	if err != nil {
		return nil, err
	}
	if t, ok := optInt(node.Config, "maxTokens"); ok {
		req.MaxTokens = t
	}
	if temp, ok := optFloat(node.Config, "temperature"); ok {
		req.Temperature = temp
	}
	resp, err := e.client.Generate(ctx, req)
	if err != nil {
		return nil, err
	}
	return toOutput(resp), nil
}

// AIClassify executes the ai.classify node type.
type AIClassify struct{ client invoker }

func (e AIClassify) Execute(ctx context.Context, node exec.NodeView, _ exec.Inputs) (exec.Output, error) {
	req, err := baseRequest(node)
	if err != nil {
		return nil, err
	}
	labels, err := stringSlice(node.Config, "labels")
	if err != nil {
		return nil, err
	}
	if len(labels) < 2 {
		return nil, exec.Permanentf(exec.ClassConfig,
			"ai.classify node %q: 'labels' must have at least 2 entries", node.ID)
	}
	req.Labels = labels
	resp, err := e.client.Classify(ctx, req)
	if err != nil {
		return nil, err
	}
	return toOutput(resp), nil
}

// AIExtract executes the ai.extract node type.
type AIExtract struct{ client invoker }

func (e AIExtract) Execute(ctx context.Context, node exec.NodeView, _ exec.Inputs) (exec.Output, error) {
	req, err := baseRequest(node)
	if err != nil {
		return nil, err
	}
	schema, ok := node.Config["schema"].(map[string]any)
	if !ok {
		return nil, exec.Permanentf(exec.ClassConfig,
			"ai.extract node %q: 'schema' must be a JSON object", node.ID)
	}
	req.Schema = schema
	resp, err := e.client.Extract(ctx, req)
	if err != nil {
		return nil, err
	}
	return toOutput(resp), nil
}

// ─── shared config readers ───────────────────────────────────────────────────

// baseRequest builds the common Request fields (prompt, input,
// provider_preference) shared by every ai.* op, validating the required ones.
func baseRequest(node exec.NodeView) (Request, error) {
	prompt, ok := reqString(node.Config, "prompt")
	if !ok {
		return Request{}, exec.Permanentf(exec.ClassConfig,
			"%s node %q: missing required config field 'prompt'", node.Type, node.ID)
	}
	input, ok := reqString(node.Config, "input")
	if !ok {
		return Request{}, exec.Permanentf(exec.ClassConfig,
			"%s node %q: missing required config field 'input'", node.Type, node.ID)
	}
	req := Request{Prompt: prompt, Input: input, ProviderPreference: "auto"}
	if p, ok := node.Config["provider"].(string); ok && p != "" {
		req.ProviderPreference = p
	}
	return req, nil
}

// reqString returns a non-empty string config value.
func reqString(cfg map[string]any, key string) (string, bool) {
	s, ok := cfg[key].(string)
	if !ok || s == "" {
		return "", false
	}
	return s, true
}

// optInt reads an optional integer config value (JSON numbers decode to float64).
func optInt(cfg map[string]any, key string) (int, bool) {
	switch v := cfg[key].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	default:
		return 0, false
	}
}

// optFloat reads an optional float config value.
func optFloat(cfg map[string]any, key string) (float64, bool) {
	switch v := cfg[key].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	default:
		return 0, false
	}
}

// stringSlice reads a required []string config value (JSON arrays decode to []any).
func stringSlice(cfg map[string]any, key string) ([]string, error) {
	raw, ok := cfg[key].([]any)
	if !ok {
		return nil, exec.Permanentf(exec.ClassConfig, "config field %q must be an array", key)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, exec.Permanentf(exec.ClassConfig,
				"config field %q must contain only strings", key)
		}
		out = append(out, s)
	}
	return out, nil
}

// toOutput shapes the ai-service Response into the node's Output. Downstream
// nodes template against {{nodeId.result.<field>}} / {{nodeId.provider_used}}.
func toOutput(resp *Response) exec.Output {
	attempts := make([]any, 0, len(resp.Attempts))
	for _, a := range resp.Attempts {
		entry := map[string]any{
			"provider":    a.Provider,
			"status":      a.Status,
			"duration_ms": a.DurationMs,
		}
		if a.Code != nil {
			entry["code"] = *a.Code
		}
		attempts = append(attempts, entry)
	}
	return exec.Output{
		"result":        resp.Result,
		"provider_used": resp.ProviderUsed,
		"attempts":      attempts,
	}
}
