package exec

import (
	"fmt"
	"sort"
	"sync"
)

// Registry maps DAG node-type strings (e.g., "action.http") to the
// Executor that runs them. The engine constructs one Registry at
// startup (cmd/engine/main.go), registers every built-in via
// RegisterBuiltins (lands in S04-06), and passes it to the runner.
//
// Safe for concurrent reads after the registration phase. Register is
// expected to be called from a single goroutine during initialization.
type Registry struct {
	mu        sync.RWMutex
	executors map[string]Executor
}

// NewRegistry returns an empty Registry ready for Register calls.
func NewRegistry() *Registry {
	return &Registry{executors: map[string]Executor{}}
}

// Register associates typeName with e. Panics on duplicate registration
// — that's a programming error (two packages claiming the same node
// type would silently shadow each other otherwise).
func (r *Registry) Register(typeName string, e Executor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.executors[typeName]; exists {
		panic(fmt.Sprintf("exec: duplicate executor registered for node type %q", typeName))
	}
	if e == nil {
		panic(fmt.Sprintf("exec: nil executor registered for node type %q", typeName))
	}
	r.executors[typeName] = e
}

// Get returns the executor for typeName, or (nil, false) when unknown.
// Callers should treat the false return as a validation problem (the
// parser already rejects unknown types — a miss here implies a Go
// registry that drifted from the shared-types registry, caught by the
// registry_test.go consistency check in internal/dag).
func (r *Registry) Get(typeName string) (Executor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.executors[typeName]
	return e, ok
}

// Types returns the sorted list of registered node-type names. Used
// by the version command (S04-12+) to print "this engine build
// supports: ..." and by tests that enumerate executors.
func (r *Registry) Types() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.executors))
	for t := range r.executors {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}
