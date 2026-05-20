package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

// Exit codes for the `run` subcommand.
const (
	exitRunSuccess    = 0 // workflow ran to completion successfully
	exitRunFailed     = 1 // a node failed → run.status = failed
	exitOperational   = 2 // bad CLI args, Postgres unreachable, etc.
	exitInvalidConfig = 2
)

// runCmd parses subcommand flags then executes the run, printing one
// summary line per node + a final run summary. Returns the process exit
// code.
//
// Usage:
//
//	engine run <workflowID> [--version N] [--trigger manual|webhook|schedule] [--input <json>|@<file>]
func runCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		versionN    int
		triggerType string
		inputArg    string
	)
	fs.IntVar(&versionN, "version", 0, "workflow version to run (0 = latest)")
	fs.StringVar(&triggerType, "trigger", store.TriggerManual, "trigger type: manual | webhook | schedule")
	fs.StringVar(&inputArg, "input", "", "trigger payload as JSON, or @path to read from a file")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: engine run <workflowID> [flags]\n\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		// flag.ContinueOnError already printed the message.
		return exitInvalidConfig
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return exitInvalidConfig
	}
	workflowID, err := uuid.Parse(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "engine run: invalid workflow id %q: %v\n", fs.Arg(0), err)
		return exitInvalidConfig
	}

	logger := newLogger(stderr)

	payload, err := loadPayload(inputArg)
	if err != nil {
		fmt.Fprintf(stderr, "engine run: --input: %v\n", err)
		return exitInvalidConfig
	}

	ctx := context.Background()

	// 1) Open Postgres.
	s, err := store.OpenFromEnv(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "engine run: postgres: %v\n", err)
		return exitOperational
	}
	defer s.Close() //nolint:errcheck // shutdown path

	// 2) Load the workflow version + parse the DAG.
	wv, err := s.LoadWorkflowVersion(ctx, workflowID, versionN)
	if err != nil {
		fmt.Fprintf(stderr, "engine run: load workflow version: %v\n", err)
		return exitOperational
	}
	d, err := dag.ParseAndValidate(wv.DagJSON)
	if err != nil {
		fmt.Fprintf(stderr, "engine run: workflow version %d failed validation: %v\n", wv.Version, err)
		return exitOperational
	}

	// 3) Create the run skeleton (one tx).
	nodeSpecs := make([]store.NodeSpec, len(d.Nodes))
	for i, n := range d.Nodes {
		nodeSpecs[i] = store.NodeSpec{ID: n.ID, Type: n.Type}
	}
	run, nodeRuns, err := s.CreateRun(ctx, store.CreateRunParams{
		WorkflowID:  workflowID,
		VersionID:   wv.ID,
		TriggerType: triggerType,
		Nodes:       nodeSpecs,
	})
	if err != nil {
		fmt.Fprintf(stderr, "engine run: create run: %v\n", err)
		return exitOperational
	}

	logger = logger.With("run_id", run.ID.String(), "workflow_id", workflowID.String())
	logger.Info("run started",
		"version", wv.Version,
		"trigger", triggerType,
		"nodes", len(d.Nodes),
	)

	// 4) Build per-run registry with the trigger payload bound.
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, payload)

	// 5) Drive the runner.
	result, opErr := runner.New(s, reg).Run(ctx, run, d, nodeRuns)
	if opErr != nil {
		// Operational failure inside the runner (rare — topo on validated
		// DAG, store outage mid-run, etc.). Run was already marked failed.
		fmt.Fprintf(stderr, "engine run: operational: %v\n", opErr)
		return exitOperational
	}

	// 6) Per-node summary.
	for _, n := range result.Nodes {
		printNodeLine(stdout, n)
	}

	// 7) Final summary + exit code.
	switch result.Status {
	case store.RunSuccess:
		fmt.Fprintf(stdout, "Run %s finished: success in %s\n", result.RunID, result.Duration.Round(1e6))
		logger.Info("run success", "duration_ms", result.Duration.Milliseconds())
		return exitRunSuccess
	case store.RunFailed:
		fmt.Fprintf(stdout, "Run %s finished: failed in %s — %v\n", result.RunID, result.Duration.Round(1e6), result.Error)
		logger.Info("run failed", "duration_ms", result.Duration.Milliseconds(), "error", result.Error.Error())
		return exitRunFailed
	default:
		fmt.Fprintf(stderr, "engine run: unexpected status %q\n", result.Status)
		return exitOperational
	}
}

func printNodeLine(w io.Writer, n runner.NodeResult) {
	mark := "✓"
	status := "ok"
	if n.Error != nil {
		mark = "✗"
		status = "failed"
	}
	if n.Error != nil {
		fmt.Fprintf(w, "  %s %s %s %s %s: %v\n",
			mark, n.NodeID, n.NodeType, status, n.Duration.Round(1e6), n.Error)
		return
	}
	fmt.Fprintf(w, "  %s %s %s %s %s\n",
		mark, n.NodeID, n.NodeType, status, n.Duration.Round(1e6))
}

// loadPayload interprets the --input flag value:
//   - empty → nil
//   - "@<path>" → contents of file at path, parsed as JSON
//   - otherwise → arg parsed as JSON
func loadPayload(arg string) (any, error) {
	if arg == "" {
		return nil, nil //nolint:nilnil // a nil payload IS the success case
	}
	raw := []byte(arg)
	if strings.HasPrefix(arg, "@") {
		bytes, err := os.ReadFile(strings.TrimPrefix(arg, "@")) //nolint:gosec // user-supplied path is expected
		if err != nil {
			return nil, fmt.Errorf("read file %q: %w", strings.TrimPrefix(arg, "@"), err)
		}
		raw = bytes
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}
	return v, nil
}

// newLogger returns a slog logger. JSON when ENGINE_LOG_FORMAT=json
// (the compose default), text otherwise (readable in dev terminals).
func newLogger(w io.Writer) *slog.Logger {
	if strings.EqualFold(os.Getenv("ENGINE_LOG_FORMAT"), "json") {
		return slog.New(slog.NewJSONHandler(w, nil))
	}
	return slog.New(slog.NewTextHandler(w, nil))
}
