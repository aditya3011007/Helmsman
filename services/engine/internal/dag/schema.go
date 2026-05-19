package dag

import (
	"fmt"
	"os"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// SchemaSearchPaths is the ordered list of locations the loader consults
// when HELMSMAN_DAG_SCHEMA_PATH is unset. Tests can mutate this in setup
// when running from non-standard working directories.
//
//   - Relative paths are tried as-is (resolved against the current working
//     directory of the engine process).
//   - The Docker convention path lets the runtime image bake the artifact in.
var SchemaSearchPaths = []string{
	"packages/shared-types/dist/dag-schema.json",       // repo root
	"../../packages/shared-types/dist/dag-schema.json", // from services/engine
	"/opt/shared-types/dist/dag-schema.json",           // Docker runtime
}

// SchemaEnvVar is the override env variable; when set, only this path is
// consulted (no fallback search) so misconfiguration fails loudly.
const SchemaEnvVar = "HELMSMAN_DAG_SCHEMA_PATH"

var (
	cachedSchema *jsonschema.Schema
	cachedErr    error
	loadOnce     sync.Once
)

// LoadDAGSchema returns the compiled JSON Schema, loading + caching it on
// the first call. Subsequent calls return the cached instance.
func LoadDAGSchema() (*jsonschema.Schema, error) {
	loadOnce.Do(func() { cachedSchema, cachedErr = loadDAGSchemaUncached() })
	return cachedSchema, cachedErr
}

// ResetSchemaCache clears the loader cache. Test-only — use SetSchemaSearchPaths
// + this in a setup hook to point a test at a fixture artifact.
func ResetSchemaCache() {
	loadOnce = sync.Once{}
	cachedSchema = nil
	cachedErr = nil
}

func loadDAGSchemaUncached() (*jsonschema.Schema, error) {
	if p := os.Getenv(SchemaEnvVar); p != "" {
		return compileFrom(p)
	}
	for _, p := range SchemaSearchPaths {
		if _, err := os.Stat(p); err == nil {
			return compileFrom(p)
		}
	}
	return nil, fmt.Errorf(
		"helmsman: DAG JSON Schema artifact not found in any of %v — "+
			"run 'npm run build:shared-types' from the repo root, "+
			"or set %s to an explicit path",
		SchemaSearchPaths, SchemaEnvVar,
	)
}

func compileFrom(path string) (*jsonschema.Schema, error) {
	f, err := os.Open(path) //nolint:gosec // path is operator-supplied config
	if err != nil {
		return nil, fmt.Errorf("helmsman: open dag schema %q: %w", path, err)
	}
	defer f.Close() //nolint:errcheck // read-only file handle

	doc, err := jsonschema.UnmarshalJSON(f)
	if err != nil {
		return nil, fmt.Errorf("helmsman: parse dag schema %q: %w", path, err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(path, doc); err != nil {
		return nil, fmt.Errorf("helmsman: register dag schema %q: %w", path, err)
	}
	sc, err := c.Compile(path)
	if err != nil {
		return nil, fmt.Errorf("helmsman: compile dag schema %q: %w", path, err)
	}
	return sc, nil
}
