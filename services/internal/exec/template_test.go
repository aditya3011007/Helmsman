package exec_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/helmsman/helmsman/internal/exec"
)

// Mirrors packages/shared-types/tests/templating.test.ts so the two
// implementations agree by construction.

func TestParseTemplates_SingleToken(t *testing.T) {
	got, err := exec.ParseTemplates("{{n1.body}}")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	want := []exec.ParsedTemplate{{Raw: "{{n1.body}}", NodeID: "n1", Path: []string{"body"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestParseTemplates_MultipleTokens(t *testing.T) {
	got, err := exec.ParseTemplates("hi {{n1.body}} and {{n2.status.code}}")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	want := []exec.ParsedTemplate{
		{Raw: "{{n1.body}}", NodeID: "n1", Path: []string{"body"}},
		{Raw: "{{n2.status.code}}", NodeID: "n2", Path: []string{"status", "code"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestParseTemplates_NoTokensReturnsNilNil(t *testing.T) {
	got, err := exec.ParseTemplates("plain string")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != nil {
		t.Errorf("expected nil, got %v", got)
	}
}

func TestParseTemplates_AllowsInnerWhitespace(t *testing.T) {
	got, err := exec.ParseTemplates("{{ n1.body }}")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(got) != 1 || got[0].NodeID != "n1" || got[0].Path[0] != "body" {
		t.Errorf("got %#v", got)
	}
}

func TestParseTemplates_RejectsNoDotPath(t *testing.T) {
	if _, err := exec.ParseTemplates("{{n1}}"); err == nil {
		t.Error("expected error for {{n1}}")
	}
}

func TestParseTemplates_RejectsInvalidIdentifier(t *testing.T) {
	if _, err := exec.ParseTemplates("{{1n.body}}"); err == nil {
		t.Error("expected error for {{1n.body}}")
	}
}

func TestParseTemplates_RejectsEmptyToken(t *testing.T) {
	if _, err := exec.ParseTemplates("{{}}"); err == nil {
		t.Error("expected error for {{}}")
	}
}

func TestCollectTemplates_WalksNestedStructures(t *testing.T) {
	value := map[string]any{
		"url":     "{{n1.body.url}}",
		"headers": map[string]any{"Authorization": "Bearer {{n0.token}}"},
		"items":   []any{"{{n2.first}}", 42, nil, true},
	}
	got, err := exec.CollectTemplates(value)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	// Map iteration order isn't deterministic. Convert to a set of NodeIDs
	// and assert membership.
	gotIDs := make(map[string]struct{}, len(got))
	for _, t := range got {
		gotIDs[t.NodeID] = struct{}{}
	}
	for _, wantID := range []string{"n1", "n0", "n2"} {
		if _, ok := gotIDs[wantID]; !ok {
			t.Errorf("missing %s in %v", wantID, gotIDs)
		}
	}
}

func TestCollectTemplates_MalformedReturnsError(t *testing.T) {
	if _, err := exec.CollectTemplates(map[string]any{"k": "bad {{n1}}"}); err == nil {
		t.Error("expected error for malformed template inside map")
	}
}

func TestCollectTemplates_IgnoresNonStringLeaves(t *testing.T) {
	got, err := exec.CollectTemplates(map[string]any{"n": 1, "b": true, "x": nil})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected 0, got %d (%v)", len(got), got)
	}
}

// ─── ResolveString ───────────────────────────────────────────────────────────

func TestResolveString_FullSingleTokenPreservesType(t *testing.T) {
	inputs := exec.Inputs{
		"n1": exec.Output{"body": map[string]any{"hello": "world"}},
	}
	got, err := exec.ResolveString("{{n1.body}}", inputs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	m, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("expected map, got %T %v", got, got)
	}
	if m["hello"] != "world" {
		t.Errorf("got %v", m)
	}
}

func TestResolveString_LiteralPlusTokenStringifies(t *testing.T) {
	inputs := exec.Inputs{
		"n1": exec.Output{"status": 200},
	}
	got, err := exec.ResolveString("status={{n1.status}}", inputs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "status=200" {
		t.Errorf("got %q", got)
	}
}

func TestResolveString_MultipleTokensInterpolated(t *testing.T) {
	inputs := exec.Inputs{
		"a": exec.Output{"x": "first"},
		"b": exec.Output{"y": "second"},
	}
	got, err := exec.ResolveString("{{a.x}}-{{b.y}}", inputs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "first-second" {
		t.Errorf("got %q", got)
	}
}

func TestResolveString_PlainStringPassesThrough(t *testing.T) {
	got, err := exec.ResolveString("no template here", nil)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "no template here" {
		t.Errorf("got %v", got)
	}
}

func TestResolveString_UnknownNodeError(t *testing.T) {
	_, err := exec.ResolveString("{{ghost.x}}", exec.Inputs{})
	if err == nil || !strings.Contains(err.Error(), "no upstream node") {
		t.Fatalf("err: %v", err)
	}
}

func TestResolveString_PathMissError(t *testing.T) {
	inputs := exec.Inputs{"n1": exec.Output{"body": map[string]any{}}}
	_, err := exec.ResolveString("{{n1.body.missing}}", inputs)
	if err == nil || !strings.Contains(err.Error(), `no field "missing"`) {
		t.Fatalf("err: %v", err)
	}
}

func TestResolveString_IndexIntoNonMapError(t *testing.T) {
	inputs := exec.Inputs{"n1": exec.Output{"body": "a string"}}
	_, err := exec.ResolveString("{{n1.body.deeper}}", inputs)
	if err == nil || !strings.Contains(err.Error(), "cannot index") {
		t.Fatalf("err: %v", err)
	}
}

func TestResolveString_MalformedTokenError(t *testing.T) {
	_, err := exec.ResolveString("{{bogus}}", nil)
	if err == nil || !strings.Contains(err.Error(), "malformed template") {
		t.Fatalf("err: %v", err)
	}
}

// ─── ResolveValue (recursive walker) ─────────────────────────────────────────

func TestResolveValue_RecursiveMap(t *testing.T) {
	inputs := exec.Inputs{
		"n1": exec.Output{"name": "alice", "id": 7},
	}
	in := map[string]any{
		"who": "{{n1.name}}",
		"meta": map[string]any{
			"id_str": "id is {{n1.id}}",
			"plain":  "no template",
		},
		"tags": []any{"x", "{{n1.name}}"},
		"keep": 99,
	}
	out, err := exec.ResolveValue(in, inputs)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	m := out.(map[string]any)
	if m["who"] != "alice" {
		t.Errorf("who: got %v", m["who"])
	}
	if m["meta"].(map[string]any)["id_str"] != "id is 7" {
		t.Errorf("id_str: got %v", m["meta"])
	}
	if m["meta"].(map[string]any)["plain"] != "no template" {
		t.Errorf("plain leaf changed: %v", m["meta"])
	}
	if m["tags"].([]any)[1] != "alice" {
		t.Errorf("tags: got %v", m["tags"])
	}
	if m["keep"] != 99 {
		t.Errorf("non-string leaf dropped: %v", m["keep"])
	}
	// Source map should be unchanged (we don't mutate input).
	if in["who"] != "{{n1.name}}" {
		t.Errorf("source mutated: %v", in["who"])
	}
}

func TestResolveValue_ErrorBubbles(t *testing.T) {
	_, err := exec.ResolveValue(map[string]any{"k": "{{ghost.x}}"}, exec.Inputs{})
	if err == nil {
		t.Fatal("expected error to bubble")
	}
}
