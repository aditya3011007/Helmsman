// Engine — Helmsman workflow execution binary.
//
// CLI dispatch: each subcommand is one switch arm + one function.
// Sprint 5 adds `dlq inspect` for read-only DLQ inspection.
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
  run <workflowID>      Execute a workflow end-to-end against Postgres.
                        Flags: --version N --trigger manual|webhook|schedule --input <json|@file>
  serve                 Long-lived daemon: dispatcher consumer + (Sprint 7)
                        cron-leader + scheduler. /health on :8091.
                        Flags: --no-cron
  dlq inspect           List recent dead-letter entries (Sprint 5+).
                        Flags: --limit N
  version               Print build version, commit, and date.
  help                  Show this message.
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
	case "serve":
		return serveCmd(args[1:], stdout, stderr)
	case "dlq":
		return dlqCmd(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "engine: unknown subcommand %q\n\n", args[0])
		fmt.Fprint(stderr, usageText)
		return 2
	}
}
