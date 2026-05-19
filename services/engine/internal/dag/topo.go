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
