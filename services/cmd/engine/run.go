package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
)

// Exit codes for the `run` subcommand.
const (
	exitRunSuccess    = 0 // workflow ran to completion successfully
	exitRunFailed     = 1 // a node failed → run.status = failed
	exitOperational   = 2 // bad CLI args, Postgres / Redis unreachable, etc.
	exitInvalidConfig = 2
)

// runCmd parses subcommand flags, dispatches the workflow's root nodes
// to the Redis-Streams job queue, then polls Postgres until the run
// reaches a terminal status — streaming per-node completion lines as
// they happen.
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

	if _, err := loadPayload(inputArg); err != nil {
		fmt.Fprintf(stderr, "engine run: --input: %v\n", err)
		return exitInvalidConfig
	}
	// The trigger payload travels into the worker via the run skeleton:
	// the worker re-loads `runs.trigger_payload` (Sprint 7+) or, for
	// Sprint 5's manual trigger, the trigger.manual executor produces a
	// nil payload. Manual-CLI payload binding via `--input` is captured
	// here and will be wired into the worker in Sprint 5's S05-05; for
	// now it's a forward-compatible flag the worker ignores.
	// (The payload bytes are already validated above.)

	ctx := context.Background()

	// 1) Open Postgres.
	s, err := store.OpenFromEnv(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "engine run: postgres: %v\n", err)
		return exitOperational
	}
	defer s.Close() //nolint:errcheck // shutdown path

	// 2) Open Redis (queue substrate).
	rdb, err := queue.Open(ctx, "")
	if err != nil {
		fmt.Fprintf(stderr, "engine run: redis: %v\n", err)
		return exitOperational
	}
	defer rdb.Close() //nolint:errcheck // shutdown path

	if err := queue.EnsureGroup(ctx, rdb); err != nil {
		fmt.Fprintf(stderr, "engine run: ensure consumer group: %v\n", err)
		return exitOperational
	}

	// 3) Load the workflow version + parse the DAG.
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

	// 4) Create the run skeleton (one tx).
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

	// 5) Hand off to the dispatcher (enqueues root nodes; returns).
	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	if err := disp.Start(ctx, run, d, nodeRuns); err != nil {
		fmt.Fprintf(stderr, "engine run: dispatcher: %v\n", err)
		_ = s.FinishRun(ctx, run.ID, store.RunFailed, "dispatcher: "+err.Error())
		return exitOperational
	}

	// 6) Poll Postgres for terminal state, streaming per-node lines.
	startedAt := time.Now()
	finalStatus, finalErr, err := waitForRunTerminal(ctx, s, run.ID, stdout)
	duration := time.Since(startedAt)
	if err != nil {
		fmt.Fprintf(stderr, "engine run: poll: %v\n", err)
		return exitOperational
	}

	switch finalStatus {
	case store.RunSuccess:
		fmt.Fprintf(stdout, "Run %s finished: success in %s\n", run.ID, duration.Round(time.Millisecond))
		logger.Info("run success", "duration_ms", duration.Milliseconds())
		return exitRunSuccess
	case store.RunFailed:
		fmt.Fprintf(stdout, "Run %s finished: failed in %s — %s\n", run.ID, duration.Round(time.Millisecond), finalErr)
		logger.Info("run failed", "duration_ms", duration.Milliseconds(), "error", finalErr)
		return exitRunFailed
	default:
		fmt.Fprintf(stderr, "engine run: unexpected terminal status %q\n", finalStatus)
		return exitOperational
	}
}

// waitForRunTerminal polls runs.status every pollInterval; each tick,
// it also reloads node_runs and prints lines for any node that
// transitioned to a terminal status since the previous tick. Returns
// when the run itself is terminal.
func waitForRunTerminal(
	ctx context.Context, s *store.Store, runID uuid.UUID, stdout io.Writer,
) (string, string, error) {
	pollInterval := pollIntervalFromEnv()
	timeout := pollTimeoutFromEnv()
	deadline := time.Now().Add(timeout)

	printed := map[uuid.UUID]struct{}{}
	for {
		if time.Now().After(deadline) {
			return "", "", fmt.Errorf("run did not reach terminal status within %s (raise ENGINE_RUN_POLL_TIMEOUT_MS)", timeout)
		}

		// Print any newly-terminal node_runs.
		nrs, err := s.LoadNodeRuns(ctx, runID)
		if err != nil {
			return "", "", fmt.Errorf("load node_runs: %w", err)
		}
		// Deterministic print order: sort by finished_at then by node_id.
		sort.SliceStable(nrs, func(i, j int) bool {
			ti, tj := finishedAtOrZero(nrs[i]), finishedAtOrZero(nrs[j])
			if !ti.Equal(tj) {
				return ti.Before(tj)
			}
			return nrs[i].NodeID < nrs[j].NodeID
		})
		for _, nr := range nrs {
			if _, alreadyPrinted := printed[nr.ID]; alreadyPrinted {
				continue
			}
			if !isTerminalNodeStatus(nr.Status) {
				continue
			}
			printPolledNodeLine(stdout, nr)
			printed[nr.ID] = struct{}{}
		}

		// Then check the run itself.
		r, err := s.LoadRun(ctx, runID)
		if err != nil {
			return "", "", fmt.Errorf("load run: %w", err)
		}
		switch r.Status {
		case store.RunSuccess, store.RunFailed, store.RunCancelled:
			return r.Status, r.Error, nil
		}
		time.Sleep(pollInterval)
	}
}

func pollIntervalFromEnv() time.Duration {
	if v, ok := positiveEnvMs("ENGINE_RUN_POLL_MS"); ok {
		return v
	}
	return 250 * time.Millisecond
}

func pollTimeoutFromEnv() time.Duration {
	if v, ok := positiveEnvMs("ENGINE_RUN_POLL_TIMEOUT_MS"); ok {
		return v
	}
	return 5 * time.Minute
}

func positiveEnvMs(name string) (time.Duration, bool) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, false
	}
	return time.Duration(n) * time.Millisecond, true
}

func finishedAtOrZero(nr *store.NodeRun) time.Time {
	if nr.FinishedAt == nil {
		return time.Time{}
	}
	return *nr.FinishedAt
}

func isTerminalNodeStatus(s string) bool {
	return s == store.NodeSuccess || s == store.NodeFailed || s == store.NodeSkipped
}

func printPolledNodeLine(w io.Writer, nr *store.NodeRun) {
	mark := "✓"
	switch nr.Status {
	case store.NodeFailed:
		mark = "✗"
	case store.NodeSkipped:
		mark = "⊘"
	}
	duration := time.Duration(0)
	if nr.StartedAt != nil && nr.FinishedAt != nil {
		duration = nr.FinishedAt.Sub(*nr.StartedAt)
	}
	if nr.Status == store.NodeFailed && nr.Error != "" {
		fmt.Fprintf(w, "  %s %s %s %s %s: %s\n",
			mark, nr.NodeID, nr.NodeType, nr.Status, duration.Round(time.Millisecond), nr.Error)
		return
	}
	fmt.Fprintf(w, "  %s %s %s %s %s\n",
		mark, nr.NodeID, nr.NodeType, nr.Status, duration.Round(time.Millisecond))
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
