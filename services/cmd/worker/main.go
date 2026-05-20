// Worker — Helmsman job-processing daemon.
//
// Pulls node jobs from the Redis Streams consumer group
// (helmsman:workers on helmsman:jobs), executes them against the
// shared exec.Registry, persists the per-node result to Postgres, and
// drives the dispatcher's join semantics (OnNodeSuccess / OnNodeFailure).
//
// Sprint 5 scope: this binary boots, connects to Redis + Postgres,
// ensures the consumer group exists, and waits for SIGINT/SIGTERM
// before exiting cleanly. The consumer loop that actually pulls + processes
// messages lands in S05-05.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/version"
)

const usageText = `worker — Helmsman job-processing daemon.

Usage:
  worker [flags]

Flags:
  --consumer-id ID       stable identifier inside the consumer group
                         (default: WORKER_CONSUMER_ID env, else hostname)
  --concurrency N        worker goroutines per process (default: 4; lands in S05-05)
  --version              print version banner and exit
  --help                 show this message
`

// Exit codes.
const (
	exitOK            = 0
	exitOperational   = 2 // Postgres / Redis unreachable, bad config, etc.
	exitInvalidConfig = 2
)

// Config is the parsed CLI + env configuration. Built by parseFlags so
// unit tests can drive it without invoking real services.
type Config struct {
	ConsumerID  string
	Concurrency int

	ShowVersion bool
	ShowHelp    bool
}

func main() {
	cfg, err := parseFlags(os.Args[1:], os.Stderr)
	if err != nil {
		os.Exit(exitInvalidConfig)
	}
	if cfg.ShowHelp {
		fmt.Fprint(os.Stdout, usageText)
		os.Exit(exitOK)
	}
	if cfg.ShowVersion {
		fmt.Fprintf(os.Stdout, "worker %s (commit %s, built %s)\n",
			version.Version, version.Commit, version.BuildDate)
		os.Exit(exitOK)
	}

	logger := newLogger(os.Stderr)
	os.Exit(run(context.Background(), cfg, logger))
}

// run is the testable entry point. Returns the process exit code so
// tests can drive it without spawning a subprocess.
//
// Sprint 5 wiring:
//   1. Open Postgres + Redis (operational errors → exit 2).
//   2. queue.EnsureGroup (idempotent across N concurrent worker starts).
//   3. Construct queue.Consumer with the supplied ID + defaults.
//   4. Log "ready" + the consumer ID.
//   5. Block on SIGINT/SIGTERM.
//   6. On signal: log shutdown, close both connections, return.
//
// S05-05 wraps step 5 with the actual consumer loop.
func run(ctx context.Context, cfg Config, logger *slog.Logger) int {
	logger = logger.With("consumer_id", cfg.ConsumerID, "concurrency", cfg.Concurrency)

	dbCtx, dbCancel := context.WithTimeout(ctx, 5*time.Second)
	defer dbCancel()
	s, err := store.OpenFromEnv(dbCtx)
	if err != nil {
		logger.Error("postgres open failed", "error", err.Error())
		return exitOperational
	}
	defer s.Close() //nolint:errcheck

	rdb, err := queue.Open(ctx, "")
	if err != nil {
		logger.Error("redis open failed", "error", err.Error())
		return exitOperational
	}
	defer rdb.Close() //nolint:errcheck

	if err := queue.EnsureGroup(ctx, rdb); err != nil {
		logger.Error("ensure consumer group failed", "error", err.Error())
		return exitOperational
	}

	cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: cfg.ConsumerID})
	if err != nil {
		logger.Error("new consumer failed", "error", err.Error())
		return exitOperational
	}
	// Use it so future-test of unused-var lint stays clean. The S05-05
	// processor loop is the real reader.
	_ = cons

	logger.Info("worker ready",
		"version", version.Version,
		"commit", version.Commit,
		"stream", queue.StreamJobs,
		"group", queue.GroupWorkers,
	)

	// Block on signal.
	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()

	logger.Info("worker shutting down")
	return exitOK
}

// parseFlags is the testable shell. Returns Config + flag-parse error.
// Honors WORKER_CONSUMER_ID env when --consumer-id is empty; falls
// back to the host's hostname otherwise.
func parseFlags(args []string, stderr io.Writer) (Config, error) {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cfg Config
	fs.StringVar(&cfg.ConsumerID, "consumer-id", "", "stable consumer id inside the group")
	fs.IntVar(&cfg.Concurrency, "concurrency", 4, "worker goroutines per process")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version banner and exit")
	fs.BoolVar(&cfg.ShowHelp, "help", false, "show usage")

	fs.Usage = func() { fmt.Fprint(stderr, usageText) }

	if err := fs.Parse(args); err != nil {
		// flag.ContinueOnError already wrote a message.
		return cfg, err
	}
	if cfg.ShowVersion || cfg.ShowHelp {
		return cfg, nil
	}

	if cfg.ConsumerID == "" {
		cfg.ConsumerID = os.Getenv(queue.EnvConsumerID)
	}
	if cfg.ConsumerID == "" {
		host, err := os.Hostname()
		if err != nil {
			return cfg, fmt.Errorf("resolve consumer id (set --consumer-id or %s): %w", queue.EnvConsumerID, err)
		}
		cfg.ConsumerID = host
	}
	if cfg.Concurrency < 1 {
		return cfg, errors.New("--concurrency must be ≥ 1")
	}
	return cfg, nil
}

// newLogger mirrors the engine binary: JSON when ENGINE_LOG_FORMAT=json,
// text otherwise. The env name is shared deliberately so a single
// LOG_FORMAT toggle covers every Go binary.
func newLogger(w io.Writer) *slog.Logger {
	if strings.EqualFold(os.Getenv("ENGINE_LOG_FORMAT"), "json") {
		return slog.New(slog.NewJSONHandler(w, nil))
	}
	return slog.New(slog.NewTextHandler(w, nil))
}
