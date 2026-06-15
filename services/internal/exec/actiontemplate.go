package exec

import (
	"context"
	"fmt"
)

// ActionTemplate is the executor for the `action.template` node type — the
// reference plugin (Sprint 11 / S11-02, ADR-029). Its config carries a single
// `template` string which may contain `{{nodeId.field}}` references; the
// executor renders it against upstream outputs and returns
// {"rendered": <string>}.
//
// It was added by touching ONLY the shared-types registry, this file, and one
// line in RegisterBuiltins — no engine-core / gateway / frontend edits. That's
// the plugin contract working.
//
// Template-resolution failures are permanent: a broken template won't fix
// itself on retry.
type ActionTemplate struct{}

// NewActionTemplate returns a stateless template executor.
func NewActionTemplate() *ActionTemplate { return &ActionTemplate{} }

// Execute renders node.Config["template"] against inputs.
func (ActionTemplate) Execute(_ context.Context, node NodeView, inputs Inputs) (Output, error) {
	raw, ok := node.Config["template"]
	if !ok {
		return nil, Permanentf(ClassConfig, "action.template node %q: missing required config field 'template'", node.ID)
	}
	tmpl, ok := raw.(string)
	if !ok {
		return nil, Permanentf(ClassConfig,
			"action.template node %q: 'template' must be a string, got %T", node.ID, raw)
	}

	resolved, err := ResolveString(tmpl, inputs)
	if err != nil {
		return nil, Permanent(ClassTemplate, fmt.Errorf(
			"action.template node %q: template resolution failed: %w", node.ID, err,
		))
	}

	// A template node renders to text: interpolation already yields a string;
	// a bare whole-string reference to a non-string value is stringified.
	rendered, ok := resolved.(string)
	if !ok {
		rendered = fmt.Sprint(resolved)
	}
	return Output{"rendered": rendered}, nil
}
