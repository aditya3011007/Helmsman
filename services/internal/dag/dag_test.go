package dag_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/helmsman/helmsman/internal/dag"
)

// schemaTestPath points the loader at the repo-checked-in artifact when
// running `go test` from inside services/engine/internal/dag. Tests set
// HELMSMAN_DAG_SCHEMA_PATH so the search-path fallback isn't exercised
// (it's brittle under `go test`'s sandboxed cwd).
func schemaTestPath(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	// services/engine/internal/dag → repo root is up 4 levels.
	root := filepath.Join(wd, "..", "..", "..", "..")
	p := filepath.Join(root, "packages", "shared-types", "dist", "dag-schema.json")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("DAG JSON Schema artifact not built at %s — run 'npm run build:shared-types' from the repo root", p)
	}
	return p
}

func withSchema(t *testing.T) {
	t.Helper()
	t.Setenv(dag.SchemaEnvVar, schemaTestPath(t))
	dag.ResetSchemaCache()
}

const linearValidDAG = `{
  "nodes": [
    {"id": "n1", "type": "trigger.manual", "position": {"x": 0, "y": 0}, "config": {}},
    {"id": "n2", "type": "action.http",    "position": {"x": 100, "y": 0},
     "config": {"method": "GET", "url": "https://example.com"}}
  ],
  "edges": [{"source": "n1", "target": "n2"}]
}`

func TestParseAndValidate_LinearHappyPath(t *testing.T) {
	withSchema(t)
	d, err := dag.ParseAndValidate([]byte(linearValidDAG))
	if err != nil {
		t.Fatalf("expected ok, got error: %v", err)
	}
	if got, want := len(d.Nodes), 2; got != want {
		t.Errorf("nodes: got %d, want %d", got, want)
	}
	if got, want := len(d.Edges), 1; got != want {
		t.Errorf("edges: got %d, want %d", got, want)
	}
}

func TestParseAndValidate_InvalidJSON(t *testing.T) {
	withSchema(t)
	_, err := dag.ParseAndValidate([]byte("not-json-at-all"))
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) {
		t.Fatalf("expected ValidationErrors, got %T: %v", err, err)
	}
	if ves[0].Code != dag.CodeJSON {
		t.Errorf("code: got %q, want %q", ves[0].Code, dag.CodeJSON)
	}
}

func TestParseAndValidate_MissingNodes(t *testing.T) {
	withSchema(t)
	_, err := dag.ParseAndValidate([]byte(`{"edges": []}`))
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) {
		t.Fatalf("expected ValidationErrors, got %T: %v", err, err)
	}
	// Should report SHAPE for the missing-required-field violation.
	hasShape := false
	for _, v := range ves {
		if v.Code == dag.CodeShape {
			hasShape = true
		}
	}
	if !hasShape {
		t.Errorf("expected at least one SHAPE error, got: %v", ves)
	}
}

func TestParseAndValidate_DuplicateNodeIDs(t *testing.T) {
	withSchema(t)
	const raw = `{
      "nodes": [
        {"id": "n1", "type": "trigger.manual", "position": {"x": 0, "y": 0}, "config": {}},
        {"id": "n1", "type": "action.http", "position": {"x": 0, "y": 0},
         "config": {"method": "GET", "url": "https://x"}}
      ],
      "edges": []
    }`
	_, err := dag.ParseAndValidate([]byte(raw))
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) || !containsCode(ves, dag.CodeDuplicateID) {
		t.Fatalf("expected DUPLICATE_ID error, got: %v", err)
	}
}

func TestParseAndValidate_UnknownType(t *testing.T) {
	withSchema(t)
	const raw = `{
      "nodes": [
        {"id": "n1", "type": "bogus.type", "position": {"x": 0, "y": 0}, "config": {}}
      ],
      "edges": []
    }`
	_, err := dag.ParseAndValidate([]byte(raw))
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) || !containsCode(ves, dag.CodeUnknownType) {
		t.Fatalf("expected UNKNOWN_TYPE error, got: %v", err)
	}
}

func TestParseAndValidate_DanglingEdge(t *testing.T) {
	withSchema(t)
	const raw = `{
      "nodes": [
        {"id": "n1", "type": "trigger.manual", "position": {"x": 0, "y": 0}, "config": {}}
      ],
      "edges": [{"source": "n1", "target": "ghost"}]
    }`
	_, err := dag.ParseAndValidate([]byte(raw))
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) || !containsCode(ves, dag.CodeDangleEdge) {
		t.Fatalf("expected DANGLING_EDGE error, got: %v", err)
	}
}

func TestParseAndValidate_SelfLoop(t *testing.T) {
	withSchema(t)
	const raw = `{
      "nodes": [
        {"id": "n1", "type": "trigger.manual", "position": {"x": 0, "y": 0}, "config": {}}
      ],
      "edges": [{"source": "n1", "target": "n1"}]
    }`
	_, err := dag.ParseAndValidate([]byte(raw))
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) || !containsCode(ves, dag.CodeSelfLoop) {
		t.Fatalf("expected SELF_LOOP error, got: %v", err)
	}
}

func TestParseAndValidate_Cycle(t *testing.T) {
	withSchema(t)
	const raw = `{
      "nodes": [
        {"id": "n1", "type": "trigger.manual", "position": {"x": 0, "y": 0}, "config": {}},
        {"id": "n2", "type": "action.transform", "position": {"x": 0, "y": 0}, "config": {"mapping": {}}},
        {"id": "n3", "type": "action.transform", "position": {"x": 0, "y": 0}, "config": {"mapping": {}}}
      ],
      "edges": [
        {"source": "n1", "target": "n2"},
        {"source": "n2", "target": "n3"},
        {"source": "n3", "target": "n2"}
      ]
    }`
	_, err := dag.ParseAndValidate([]byte(raw))
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) || !containsCode(ves, dag.CodeCycle) {
		t.Fatalf("expected CYCLE error, got: %v", err)
	}
	// Cycle should be n2 → n3 → (back to n2).
	for _, v := range ves {
		if v.Code == dag.CodeCycle {
			if !contains(v.Nodes, "n2") || !contains(v.Nodes, "n3") {
				t.Errorf("cycle nodes: got %v, want both n2 and n3", v.Nodes)
			}
		}
	}
}

func TestParseAndValidate_SchemaMissing(t *testing.T) {
	t.Setenv(dag.SchemaEnvVar, "/tmp/nope-not-here.json")
	dag.ResetSchemaCache()
	t.Cleanup(func() { dag.ResetSchemaCache() }) // don't poison sibling tests
	_, err := dag.ParseAndValidate([]byte(linearValidDAG))
	if err == nil {
		t.Fatal("expected operational error, got nil")
	}
	if !strings.Contains(err.Error(), "open dag schema") {
		t.Errorf("expected open-failure message, got: %v", err)
	}
}

func containsCode(es dag.ValidationErrors, code string) bool {
	for _, e := range es {
		if e.Code == code {
			return true
		}
	}
	return false
}

func contains(s []string, want string) bool {
	for _, v := range s {
		if v == want {
			return true
		}
	}
	return false
}
