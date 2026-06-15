package dag

// KnownNodeTypes is the Go-side mirror of the node-type list in
// `packages/shared-types/src/registry.ts`. The parser uses it to reject
// DAGs that reference unknown node types at validation time; the executor
// registry (internal/exec, S04-05) is keyed by the same strings.
//
// When a new node type is added in shared-types, add the matching entry
// here. registry_test.go asserts the two lists stay in sync.
var KnownNodeTypes = map[string]NodeCategory{
	"trigger.manual":   CategoryTrigger,
	"trigger.webhook":  CategoryTrigger,
	"action.http":      CategoryAction,
	"action.transform": CategoryAction,
	"action.delay":     CategoryAction,
	"action.template":  CategoryAction,
	"logic.branch":     CategoryLogic,
	"ai.summarize":     CategoryAI,
	"ai.classify":      CategoryAI,
	"ai.extract":       CategoryAI,
	"ai.generate":      CategoryAI,
}

// NodeCategory groups node types for UI palettes + future routing decisions.
type NodeCategory string

const (
	CategoryTrigger NodeCategory = "trigger"
	CategoryAction  NodeCategory = "action"
	CategoryLogic   NodeCategory = "logic"
	CategoryAI      NodeCategory = "ai"
)

// IsKnownNodeType returns true when t is registered with the engine.
func IsKnownNodeType(t string) bool {
	_, ok := KnownNodeTypes[t]
	return ok
}
