// Package exec defines the node-executor contract the engine runner
// consumes, plus the registry that maps DAG node-type strings to
// concrete executors. New node types (Sprints 8 / 11) are added by
// implementing Executor and registering against a fresh string id —
// no engine-core code changes required. This is the plugin seam the
// master prompt §10.5 / ADR-010 calls out.
//
// This package is the runtime (Go) half of the node-plugin contract
// formalized in ADR-029. The declarative half lives in
// packages/shared-types (the NODE_TYPES registry: type + category +
// zod configSchema). A node type is added by touching ONLY those two
// surfaces — never internal/dag, internal/runner, internal/worker, the
// gateway routes, or any frontend component. The full contributor guide
// is docs/PLUGINS.md; action.template is the reference plugin.
package exec

import (
	"context"
	"time"
)

// NodeView is the slice of a DAG node an executor cares about at run
// time. Position and edge metadata aren't passed because executors are
// pure: input → output, no graph traversal.
//
// Attempt and StartedAt are populated by the worker processor from the
// node_runs row before Execute is called. Most executors ignore them.
// action.delay (Sprint 6 / S06-05) uses StartedAt to decide whether
// its configured delay has elapsed; retry-aware executors (Sprint 8
// ai.* nodes that want exotic per-attempt behaviour) can read Attempt.
//
// Attempt is always ≥ 1. StartedAt is the time the worker stamped
// `started_at` on the node_runs row for THIS attempt — non-nil by the
// time Execute is called.
//
// TriggerPayload (Sprint 7 / S07-02) is the decoded `runs.trigger_payload`
// for the parent run. The trigger.webhook / trigger.manual executors
// read it as their node output; non-trigger executors ignore it. nil
// means SQL NULL (legacy CLI runs); a non-nil interface wrapping a
// nil concrete value is impossible because the processor only sets
// this when the bytes are non-nil. trigger.manual specifically falls
// back to its constructor binding when this field is nil — preserves
// the Sprint-4 `engine run --input ...` semantics for back-compat.
type NodeView struct {
	ID             string
	Type           string
	Config         map[string]any
	Attempt        int
	StartedAt      *time.Time
	TriggerPayload any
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
