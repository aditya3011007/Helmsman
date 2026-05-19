// Package exec defines the node-executor contract the engine runner
// consumes, plus the registry that maps DAG node-type strings to
// concrete executors. New node types (Sprints 8 / 11) are added by
// implementing Executor and registering against a fresh string id —
// no engine-core code changes required. This is the plugin seam the
// master prompt §10.5 / ADR-010 calls out.
package exec

import (
	"context"
)

// NodeView is the slice of a DAG node an executor cares about at run
// time. Position and edge metadata aren't passed because executors are
// pure: input → output, no graph traversal.
type NodeView struct {
	ID     string
	Type   string
	Config map[string]any
}

// Inputs map an upstream node id to that node's resolved Output. The
// runner builds Inputs from the in-memory output cache before each
// Execute call, populating only direct parents (not transitive
// ancestors) — keeps the contract small and the data flow explicit
// at the workflow-author level.
type Inputs map[string]Output

// Output is the JSON-serializable payload a node returns. The runner
// persists it verbatim into node_runs.output_json and exposes it as
// the upstream input for downstream nodes.
type Output map[string]any

// Executor is what every node type implements. Implementations MUST be
// safe to call concurrently — Sprint 6's parallel-branch dispatcher
// will fan out same-level nodes onto multiple goroutines. Stateful
// behavior (counters, caches) lives on the Executor value itself and
// must be synchronized by the implementation.
type Executor interface {
	Execute(ctx context.Context, node NodeView, inputs Inputs) (Output, error)
}
