// Cross-language schema contract test (ADR-007). Validates that:
//  1. The shared-types JSON Schema artifact exists at the expected location.
//  2. A known-valid DAG (the Sprint-1 seeded workflow) passes the schema.
//  3. A known-invalid DAG (missing the required `nodes` field) fails.
//
// If the artifact isn't present, the test SKIPs with a clear instruction
// rather than failing — so a fresh checkout that hasn't run
// `npm run build:shared-types` yet is a warning, not a red CI build.
package tests

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/helmsman/helmsman/internal/dag"
)

func schemaArtifactPath(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	// services/engine/tests → up 3 = repo root.
	root := filepath.Join(wd, "..", "..", "..")
	return filepath.Join(root, "packages", "shared-types", "dist", "dag-schema.json")
}

func requireSchema(t *testing.T) {
	t.Helper()
	p := schemaArtifactPath(t)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("DAG JSON Schema artifact not found at %s — "+
			"run 'npm run build:shared-types' from the repo root", p)
	}
	t.Setenv(dag.SchemaEnvVar, p)
	dag.ResetSchemaCache()
}

// The exact DAG seeded by infra/postgres/init/02-seed-deferred-by-script.sh
// in Sprint 1 (S01-05). Hardcoded here so the test doesn't need Postgres up.
const seededDemoDAG = `{
  "nodes": [
    {"id": "n1", "type": "trigger.manual",
     "position": {"x": 0, "y": 0}, "config": {}},
    {"id": "n2", "type": "action.http",
     "position": {"x": 200, "y": 0},
     "config": {"method": "GET", "url": "https://example.com",
                "headers": {}, "timeoutMs": 15000}}
  ],
  "edges": [{"source": "n1", "target": "n2"}]
}`

func TestSchemaContract_SeededDemoDAGValidates(t *testing.T) {
	requireSchema(t)
	d, err := dag.ParseAndValidate([]byte(seededDemoDAG))
	if err != nil {
		t.Fatalf("seeded demo DAG should validate against the shared-types schema: %v", err)
	}
	if len(d.Nodes) != 2 {
		t.Errorf("expected 2 nodes, got %d", len(d.Nodes))
	}
}

func TestSchemaContract_MissingNodesFieldRejected(t *testing.T) {
	requireSchema(t)
	_, err := dag.ParseAndValidate([]byte(`{"edges": []}`))
	if err == nil {
		t.Fatal("DAG missing 'nodes' field should not validate")
	}
	var ves dag.ValidationErrors
	if !errors.As(err, &ves) {
		t.Fatalf("expected ValidationErrors, got %T: %v", err, err)
	}
	// At least one SHAPE-coded entry must reference the missing-nodes problem.
	gotShape := false
	for _, v := range ves {
		if v.Code == dag.CodeShape {
			gotShape = true
			break
		}
	}
	if !gotShape {
		t.Errorf("expected a SHAPE-coded error, got: %v", ves)
	}
}

// TestSchemaContract_RoundTripJSON guards the Go types' JSON shape against
// silent drift from what shared-types emits. If a field is renamed in
// shared-types without updating the Go struct tags, this will fail.
func TestSchemaContract_RoundTripJSON(t *testing.T) {
	requireSchema(t)
	d, err := dag.ParseAndValidate([]byte(seededDemoDAG))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// Re-parse the marshaled output — must validate against the schema
	// once more (proves Go's emit matches what the schema accepts).
	if _, err := dag.ParseAndValidate(out); err != nil {
		t.Fatalf("round-trip validation failed: %v\n%s", err, out)
	}
}
