// Engine — Helmsman workflow execution binary.
//
// Sprint 4 ships only the `version` subcommand. `engine run <workflowID>` is
// added in story S04-09 once the DAG parser (S04-02), executor interface
// (S04-05), and built-in executors (S04-06) are in place. The CLI dispatch
// scaffolding here is sized for those additions: each subcommand is one
// switch arm + one function.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/helmsman/helmsman/internal/version"
)

const usageText = `engine — Helmsman workflow execution binary.

Usage:
  engine <subcommand> [args...]

Subcommands:
  run <workflowID>  Execute a workflow end-to-end against Postgres.
                    Flags: --version N --trigger manual|webhook|schedule --input <json|@file>
  version           Print build version, commit, and date.
  help              Show this message.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the testable entry point. It returns the process exit code so that
// unit tests in cmd/engine_test.go can drive it without spawning a subprocess.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	switch args[0] {
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "engine %s (commit %s, built %s)\n",
			version.Version, version.Commit, version.BuildDate)
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return 0
	case "run":
		return runCmd(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "engine: unknown subcommand %q\n\n", args[0])
		fmt.Fprint(stderr, usageText)
		return 2
	}
}
