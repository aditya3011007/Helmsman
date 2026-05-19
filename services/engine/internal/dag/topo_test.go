package dag

import (
	"testing"
)

func node(id string) Node { return Node{ID: id, Type: "trigger.manual"} }

func TestDetectCycle_LinearAcyclic(t *testing.T) {
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c")},
		Edges: []Edge{{Source: "a", Target: "b"}, {Source: "b", Target: "c"}},
	}
	if got := DetectCycle(d); got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
}

func TestDetectCycle_DiamondAcyclic(t *testing.T) {
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c"), node("d")},
		Edges: []Edge{
			{Source: "a", Target: "b"},
			{Source: "a", Target: "c"},
			{Source: "b", Target: "d"},
			{Source: "c", Target: "d"},
		},
	}
	if got := DetectCycle(d); got != nil {
		t.Fatalf("expected nil for diamond, got %v", got)
	}
}

func TestDetectCycle_SelfLoop(t *testing.T) {
	d := &Dag{
		Nodes: []Node{node("a")},
		Edges: []Edge{{Source: "a", Target: "a"}},
	}
	ce := DetectCycle(d)
	if ce == nil {
		t.Fatal("expected self-loop, got nil")
	}
	if len(ce.Cycle) != 1 || ce.Cycle[0] != "a" {
		t.Errorf("cycle: got %v, want [a]", ce.Cycle)
	}
}

func TestDetectCycle_TwoCycle(t *testing.T) {
	d := &Dag{
		Nodes: []Node{node("a"), node("b")},
		Edges: []Edge{{Source: "a", Target: "b"}, {Source: "b", Target: "a"}},
	}
	ce := DetectCycle(d)
	if ce == nil {
		t.Fatal("expected cycle, got nil")
	}
	if len(ce.Cycle) != 2 {
		t.Errorf("cycle length: got %d, want 2 (%v)", len(ce.Cycle), ce.Cycle)
	}
}

func TestDetectCycle_ThreeCycle(t *testing.T) {
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c")},
		Edges: []Edge{
			{Source: "a", Target: "b"},
			{Source: "b", Target: "c"},
			{Source: "c", Target: "a"},
		},
	}
	ce := DetectCycle(d)
	if ce == nil || len(ce.Cycle) != 3 {
		t.Fatalf("expected 3-cycle, got %v", ce)
	}
}

func TestDetectCycle_CycleInSubgraph(t *testing.T) {
	// a → b (acyclic side); c → d → c (cyclic side).
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c"), node("d")},
		Edges: []Edge{
			{Source: "a", Target: "b"},
			{Source: "c", Target: "d"},
			{Source: "d", Target: "c"},
		},
	}
	ce := DetectCycle(d)
	if ce == nil {
		t.Fatal("expected cycle in subgraph")
	}
}

func TestDetectCycle_DanglingEdgesIgnored(t *testing.T) {
	// Edge to a non-existent node shouldn't trip cycle detection — that's
	// the parser's job to flag as DANGLING_EDGE.
	d := &Dag{
		Nodes: []Node{node("a")},
		Edges: []Edge{{Source: "a", Target: "ghost"}},
	}
	if got := DetectCycle(d); got != nil {
		t.Fatalf("dangling edge shouldn't be a cycle, got %v", got)
	}
}
