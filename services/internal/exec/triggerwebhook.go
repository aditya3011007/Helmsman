package exec

import "context"

// TriggerWebhook is the executor for the `trigger.webhook` node type.
//
// The webhook trigger has no upstream parents. Its output is the
// inbound HTTP request as the gateway captured it: `{body, headers,
// query}`. The gateway (Sprint 7 / S07-01 `src/hooks/routes.ts`)
// builds that structure and writes it to `runs.trigger_payload` when
// creating the run skeleton; the worker processor (Sprint 7 / S07-02)
// decodes the jsonb bytes once per job and threads the result into
// `NodeView.TriggerPayload`.
//
// Downstream nodes template against `{{<trigger-id>.body}}`,
// `{{<trigger-id>.headers}}`, `{{<trigger-id>.query}}`. If the
// trigger payload is nil (defensive — the gateway should always set
// one, but the engine-run CLI path `engine run --trigger webhook`
// without `--input` is technically reachable), we still produce the
// canonical 3-key shape with empty values so templates resolve to
// nil-cleanly rather than fail with "missing field".
type TriggerWebhook struct{}

// NewTriggerWebhook constructs the executor. Stateless — one instance
// per worker process is fine. Registered by RegisterBuiltins.
func NewTriggerWebhook() *TriggerWebhook { return &TriggerWebhook{} }

// Execute surfaces the trigger payload. When the payload is a
// well-shaped object with body / headers / query keys (the gateway
// builds it this way) we forward each as a top-level output field;
// otherwise we wrap whatever we got under `body` so partial / legacy
// payloads still flow downstream.
func (*TriggerWebhook) Execute(_ context.Context, view NodeView, _ Inputs) (Output, error) {
	out := Output{
		"body":    nil,
		"headers": map[string]any{},
		"query":   map[string]any{},
	}

	switch payload := view.TriggerPayload.(type) {
	case nil:
		// Defensive: no payload at all. The default 3-key shape stays.
	case map[string]any:
		// Canonical case — populated only for keys present in the
		// payload, leaving the defaults for any missing key. Values
		// of any JSON-shape (object / array / scalar / nil) pass
		// through verbatim.
		if v, ok := payload["body"]; ok {
			out["body"] = v
		}
		if v, ok := payload["headers"]; ok {
			out["headers"] = v
		}
		if v, ok := payload["query"]; ok {
			out["query"] = v
		}
	default:
		// Non-object payload (a scalar or array sent via `engine run
		// --trigger webhook --input "scalar"`). Wrap under `body` so
		// downstream templates referencing `body` still work.
		out["body"] = payload
	}

	return out, nil
}
