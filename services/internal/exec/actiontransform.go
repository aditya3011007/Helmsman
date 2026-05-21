package exec

import (
	"context"
	"fmt"
)

// ActionTransform is the executor for the `action.transform` node type.
// Its config carries a `mapping` (a JSON object whose values may contain
// `{{nodeId.field}}` templates); the executor returns the mapping with
// all templates resolved against upstream outputs. Non-string mapping
// values pass through verbatim.
//
// Template-resolution failures are permanent — the workflow is broken,
// retry won't help.
type ActionTransform struct{}

// NewActionTransform returns a stateless transform executor.
func NewActionTransform() *ActionTransform { return &ActionTransform{} }

// Execute resolves every template inside node.Config["mapping"] and
// returns the resolved object as the node's output.
func (ActionTransform) Execute(_ context.Context, node NodeView, inputs Inputs) (Output, error) {
	raw, ok := node.Config["mapping"]
	if !ok {
		return nil, Permanentf(ClassConfig, "action.transform node %q: missing required config field 'mapping'", node.ID)
	}
	mapping, ok := raw.(map[string]any)
	if !ok {
		return nil, Permanentf(ClassConfig,
			"action.transform node %q: 'mapping' must be an object, got %T",
			node.ID, raw,
		)
	}

	resolved, err := ResolveValue(mapping, inputs)
	if err != nil {
		return nil, Permanent(ClassTemplate, fmt.Errorf(
			"action.transform node %q: template resolution failed: %w", node.ID, err,
		))
	}

	out, ok := resolved.(map[string]any)
	if !ok {
		// ResolveValue preserves shape — a map in is a map out — so this is
		// defensive against future grammar changes.
		return nil, Permanentf(ClassConfig,
			"action.transform node %q: resolved mapping has unexpected type %T", node.ID, resolved,
		)
	}
	return Output(out), nil
}
