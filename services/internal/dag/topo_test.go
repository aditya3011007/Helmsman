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

// ─── TopoLevels ──────────────────────────────────────────────────────────────

func levelsEqual(got, want [][]string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if len(got[i]) != len(want[i]) {
			return false
		}
		for j := range got[i] {
			if got[i][j] != want[i][j] {
				return false
			}
		}
	}
	return true
}

func TestTopoLevels_LinearFourOfOne(t *testing.T) {
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c"), node("d")},
		Edges: []Edge{
			{Source: "a", Target: "b"},
			{Source: "b", Target: "c"},
			{Source: "c", Target: "d"},
		},
	}
	got, err := TopoLevels(d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := [][]string{{"a"}, {"b"}, {"c"}, {"d"}}
	if !levelsEqual(got, want) {
		t.Errorf("levels: got %v, want %v", got, want)
	}
}

func TestTopoLevels_DiamondThreeLevels(t *testing.T) {
	// a → b, a → c, b&c → d   → levels [[a], [b,c], [d]]
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c"), node("d")},
		Edges: []Edge{
			{Source: "a", Target: "b"},
			{Source: "a", Target: "c"},
			{Source: "b", Target: "d"},
			{Source: "c", Target: "d"},
		},
	}
	got, err := TopoLevels(d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := [][]string{{"a"}, {"b", "c"}, {"d"}}
	if !levelsEqual(got, want) {
		t.Errorf("levels: got %v, want %v", got, want)
	}
}

func TestTopoLevels_TwoIndependentChains(t *testing.T) {
	// Two disjoint chains: a→b and c→d.   Levels [[a,c], [b,d]].
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c"), node("d")},
		Edges: []Edge{
			{Source: "a", Target: "b"},
			{Source: "c", Target: "d"},
		},
	}
	got, err := TopoLevels(d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := [][]string{{"a", "c"}, {"b", "d"}}
	if !levelsEqual(got, want) {
		t.Errorf("levels: got %v, want %v", got, want)
	}
}

func TestTopoLevels_FanOutThenJoin(t *testing.T) {
	// a → b/c/d → e   → [[a], [b,c,d], [e]]
	d := &Dag{
		Nodes: []Node{node("a"), node("b"), node("c"), node("d"), node("e")},
		Edges: []Edge{
			{Source: "a", Target: "b"},
			{Source: "a", Target: "c"},
			{Source: "a", Target: "d"},
			{Source: "b", Target: "e"},
			{Source: "c", Target: "e"},
			{Source: "d", Target: "e"},
		},
	}
	got, err := TopoLevels(d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := [][]string{{"a"}, {"b", "c", "d"}, {"e"}}
	if !levelsEqual(got, want) {
		t.Errorf("levels: got %v, want %v", got, want)
	}
}

func TestTopoLevels_DeterministicOrderingFollowsNodeListOrder(t *testing.T) {
	// Independent siblings — the order in the emitted level must mirror
	// the order in d.Nodes (a then b), not insertion order into the
	// frontier or hash-map iteration order.
	d := &Dag{
		Nodes: []Node{node("a"), node("b")},
		Edges: nil,
	}
	got, err := TopoLevels(d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !levelsEqual(got, [][]string{{"a", "b"}}) {
		t.Errorf("got %v, want [[a b]]", got)
	}

	// Reversed Nodes list → reversed level order.
	d.Nodes = []Node{node("b"), node("a")}
	got, err = TopoLevels(d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !levelsEqual(got, [][]string{{"b", "a"}}) {
		t.Errorf("got %v, want [[b a]]", got)
	}
}

func TestTopoLevels_CycleReturnsError(t *testing.T) {
	d := &Dag{
		Nodes: []Node{node("a"), node("b")},
		Edges: []Edge{{Source: "a", Target: "b"}, {Source: "b", Target: "a"}},
	}
	_, err := TopoLevels(d)
	if err == nil {
		t.Fatal("expected error on cyclic DAG")
	}
	var ce *CycleError
	if !errorsAs(err, &ce) {
		t.Fatalf("expected *CycleError, got %T: %v", err, err)
	}
}

// errorsAs is a tiny helper so the test file doesn't need errors-package import noise.
func errorsAs(err error, target any) bool {
	switch t := target.(type) {
	case **CycleError:
		if ce, ok := err.(*CycleError); ok {
			*t = ce
			return true
		}
	}
	return false
}
