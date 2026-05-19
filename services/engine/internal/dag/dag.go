// Package dag holds the engine-side representation of a Helmsman workflow
// DAG along with the parser + validator that turn raw JSON (as stored in
// Postgres workflow_versions.dag_json) into a typed, executable graph.
//
// The wire format is canonically defined by `packages/shared-types/src/dag.ts`
// (TypeScript / zod). The Go types here mirror that contract field-for-field.
// Shape validation runs against the same JSON Schema artifact the gateway
// uses, so a schema change in shared-types automatically flows through here
// without code-level synchronization (see ADR-007, ADR-009).
package dag

// Position is a node's coordinate on the editor canvas. Engine ignores it
// at execution time, but round-trips it so saves preserve layout.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Node is one vertex in the DAG. Config is opaque at the wire layer; the
// per-type config schema lives in the registry (shared-types/src/registry.ts
// on the TS side; internal/dag/registry.go here) and the executor validates
// it again at run time.
type Node struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Position Position       `json:"position"`
	Config   map[string]any `json:"config"`
}

// Edge is a directed dependency from Source to Target. Both must reference
// IDs present in the node list (enforced by ParseAndValidate).
type Edge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// Dag is the top-level structure persisted in Postgres.
type Dag struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}
