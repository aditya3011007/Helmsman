package dag

import "strings"

// CycleError is returned by DetectCycle and TopoLevels when a back-edge
// closes a cycle. Cycle is the ordered list of node IDs forming the loop
// (single ID for a self-loop, two for an A→B→A pair, etc.).
type CycleError struct {
	Cycle []string
}

func (e *CycleError) Error() string {
	return "DAG contains a cycle: " + strings.Join(e.Cycle, " → ")
}

// DetectCycle runs DFS with grey/black coloring (the same algorithm as
// packages/shared-types/src/cycle.ts) and returns a *CycleError on the
// first back-edge found. Self-loops register as a 1-node cycle.
//
// Dangling edges (source or target not in the node set) are skipped —
// they're a separate validation concern handled by ParseAndValidate.
//
// O(V + E).
func DetectCycle(d *Dag) *CycleError {
	const (
		white = 0
		grey  = 1
		black = 2
	)

	adj := make(map[string][]string, len(d.Nodes))
	for _, n := range d.Nodes {
		adj[n.ID] = nil
	}
	for _, e := range d.Edges {
		if _, ok := adj[e.Source]; !ok {
			continue
		}
		if _, ok := adj[e.Target]; !ok {
			continue
		}
		if e.Source == e.Target {
			return &CycleError{Cycle: []string{e.Source}}
		}
		adj[e.Source] = append(adj[e.Source], e.Target)
	}

	color := make(map[string]int, len(adj))
	// Iterate in node-list order for deterministic cycle reporting.
	for _, n := range d.Nodes {
		if color[n.ID] != white {
			continue
		}
		if cycle := dfs(n.ID, adj, color, grey, black); cycle != nil {
			return &CycleError{Cycle: cycle}
		}
	}
	return nil
}

// TopoLevels returns a Kahn-style topological sort grouped by "level": every
// node in level i has all its parents in levels < i. The grouping is what
// Sprint 6's parallel-branch dispatcher consumes — each level is a unit of
// independent work that can be fanned out to the worker pool.
//
// Returns *CycleError if the DAG contains a cycle (TopoLevels can't make
// progress past the cyclic component). Otherwise, every node in d.Nodes
// appears in exactly one level. Node ordering within a level is preserved
// from d.Nodes — useful for deterministic test output and for keeping
// run-log output stable across runs.
//
// O(V + E).
func TopoLevels(d *Dag) ([][]string, error) {
	indeg := make(map[string]int, len(d.Nodes))
	adj := make(map[string][]string, len(d.Nodes))
	for _, n := range d.Nodes {
		indeg[n.ID] = 0
		adj[n.ID] = nil
	}
	for _, e := range d.Edges {
		if _, ok := indeg[e.Source]; !ok {
			continue // dangling — parser flags separately
		}
		if _, ok := indeg[e.Target]; !ok {
			continue
		}
		adj[e.Source] = append(adj[e.Source], e.Target)
		indeg[e.Target]++
	}

	// Preserve d.Nodes order for deterministic levels.
	order := make([]string, len(d.Nodes))
	for i, n := range d.Nodes {
		order[i] = n.ID
	}

	var levels [][]string
	frontier := make([]string, 0, len(order))
	for _, id := range order {
		if indeg[id] == 0 {
			frontier = append(frontier, id)
		}
	}

	visited := 0
	for len(frontier) > 0 {
		level := append([]string(nil), frontier...)
		levels = append(levels, level)

		// Build the next frontier in d.Nodes order so emit is deterministic.
		var nextSet = make(map[string]struct{})
		for _, id := range frontier {
			visited++
			for _, child := range adj[id] {
				indeg[child]--
				if indeg[child] == 0 {
					nextSet[child] = struct{}{}
				}
			}
		}
		next := make([]string, 0, len(nextSet))
		for _, id := range order {
			if _, ok := nextSet[id]; ok {
				next = append(next, id)
			}
		}
		frontier = next
	}

	if visited != len(d.Nodes) {
		// At least one node was never reached because its in-degree never hit
		// zero — i.e., it lives downstream of a cycle. Defer to DetectCycle
		// for the actual cycle path so the error message names offenders.
		if ce := DetectCycle(d); ce != nil {
			return nil, ce
		}
		// Defensive: shouldn't happen on a well-formed DAG with no cycle.
		return nil, &CycleError{Cycle: nil}
	}
	return levels, nil
}

// dfs is an iterative DFS that returns the cycle path (slice of node IDs
// from the first occurrence of the back-edge target to the current top)
// on a grey hit; nil otherwise.
func dfs(start string, adj map[string][]string, color map[string]int, grey, black int) []string {
	type frame struct {
		id   string
		next int // index into adj[id]
	}
	stack := []frame{{id: start}}
	color[start] = grey

	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		children := adj[top.id]
		if top.next >= len(children) {
			color[top.id] = black
			stack = stack[:len(stack)-1]
			continue
		}
		child := children[top.next]
		top.next++
		switch color[child] {
		case grey:
			// Back-edge: slice the stack from the first appearance of `child`.
			for i, f := range stack {
				if f.id == child {
					cycle := make([]string, 0, len(stack)-i)
					for _, f := range stack[i:] {
						cycle = append(cycle, f.id)
					}
					return cycle
				}
			}
		case 0: // white
			color[child] = grey
			stack = append(stack, frame{id: child})
		}
	}
	return nil
}
