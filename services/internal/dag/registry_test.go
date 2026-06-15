package dag_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/helmsman/helmsman/internal/dag"
)

// TestRegistry_InSyncWithSharedTypes asserts the Go registry of known
// node types matches the TS source-of-truth registry. If the lists
// drift, this test fails loudly with the offenders so the engine and
// the shared-types package stay aligned.
//
// Implementation: parses the TS registry as text (no JS runtime in a
// `go test`), extracting each declared `type: "<name>"` line.
func TestRegistry_InSyncWithSharedTypes(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	// services/internal/dag → up 3 levels = repo root.
	// (BUG-007: this was `..` ×4, which overshot to the repo's PARENT, so the
	// file was never found and the whole consistency check silently SKIPPED —
	// the Go↔shared-types registry sync was unenforced. Fixed to ×3, and a
	// missing registry.ts is now a hard failure, not a skip.)
	root := filepath.Join(wd, "..", "..", "..")
	tsPath := filepath.Join(root, "packages", "shared-types", "src", "registry.ts")

	raw, err := os.ReadFile(tsPath) //nolint:gosec // test-time read of repo path
	if err != nil {
		t.Fatalf("could not read the shared-types registry at %s — the "+
			"Go↔TS consistency check cannot run: %v", tsPath, err)
	}

	// `type: 'X'` or `type: "X"`. Permissive whitespace.
	re := regexp.MustCompile(`type:\s*['"]([a-z]+\.[a-z]+)['"]`)
	matches := re.FindAllStringSubmatch(string(raw), -1)
	tsTypes := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		tsTypes[m[1]] = struct{}{}
	}
	if len(tsTypes) == 0 {
		t.Fatalf("found 0 node types in TS registry — regex broke or file moved")
	}

	goTypes := dag.KnownNodeTypes

	var missingInGo, extraInGo []string
	for t := range tsTypes {
		if _, ok := goTypes[t]; !ok {
			missingInGo = append(missingInGo, t)
		}
	}
	for t := range goTypes {
		if _, ok := tsTypes[t]; !ok {
			extraInGo = append(extraInGo, t)
		}
	}
	sort.Strings(missingInGo)
	sort.Strings(extraInGo)

	if len(missingInGo) > 0 || len(extraInGo) > 0 {
		t.Fatalf("Go registry out of sync with shared-types/src/registry.ts:\n"+
			"  missing in Go (add to internal/dag/registry.go): %s\n"+
			"  extra in Go (remove or add to TS registry):     %s",
			strings.Join(missingInGo, ", "),
			strings.Join(extraInGo, ", "),
		)
	}
}

func TestIsKnownNodeType(t *testing.T) {
	if !dag.IsKnownNodeType("trigger.manual") {
		t.Error("trigger.manual should be known")
	}
	if dag.IsKnownNodeType("bogus.thing") {
		t.Error("bogus.thing should be unknown")
	}
}
