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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/helmsman/helmsman/internal/ai"
	"github.com/helmsman/helmsman/internal/backoff"
	"github.com/helmsman/helmsman/internal/events"
	"github.com/helmsman/helmsman/internal/exec"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/telemetry"
	"github.com/helmsman/helmsman/internal/version"
	"github.com/helmsman/helmsman/internal/worker"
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
// Wiring:
//  1. Open Postgres + Redis (operational errors → exit 2).
//  2. queue.EnsureGroup (idempotent across N concurrent worker starts).
//  3. Construct Dispatcher (worker drives OnNodeSuccess/OnNodeFailure
//     after every node completes) + Registry (action.* / trigger.manual /
//     ai.* in later sprints) + Processor.
//  4. Spawn N goroutines, each with its own Consumer.Next loop.
//  5. Spawn 1 goroutine running Consumer.Reclaim every 30s (PEL recovery).
//  6. Block on SIGINT/SIGTERM.
//  7. On signal: cancel context → goroutines drain → wait + close.
func run(ctx context.Context, cfg Config, logger *slog.Logger) int {
	logger = logger.With("consumer_id", cfg.ConsumerID, "concurrency", cfg.Concurrency)

	// OpenTelemetry tracing (Sprint 11 / S11-05, ADR-031). No-op unless an
	// OTLP endpoint is configured. The worker EXTRACTS each job's traceparent
	// (processor.Process) so its execute spans join the dispatcher's trace.
	shutdownTel, err := telemetry.Init(ctx, "helmsman-worker", version.Version)
	if err != nil {
		logger.Warn("otel init failed; continuing without tracing", "error", err.Error())
	}
	defer func() { _ = shutdownTel(context.Background()) }()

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

	// Live-execution event bus (Sprint 10 / ADR-028): every node_run status
	// write the processor makes now publishes a NodeEvent on
	// helmsman:run:events, which the gateway fans out to the run's WS room.
	// Attached during single-threaded startup, before any consumer goroutine.
	s.SetEventSink(events.NewRedisSink(rdb, logger.With("role", "run-events")))

	if err := queue.EnsureGroup(ctx, rdb); err != nil {
		logger.Error("ensure consumer group failed", "error", err.Error())
		return exitOperational
	}

	// Per-worker registry with built-in executors. The trigger.manual
	// payload is nil here — per-run payload pass-through is threaded via
	// NodeView.TriggerPayload (Sprint 7), not the constructor binding.
	reg := exec.NewRegistry()
	exec.RegisterBuiltins(reg, nil)
	// Sprint 8: register the ai.* executors, backed by an HTTP client to the
	// Python ai-service. Kept out of exec.RegisterBuiltins so the exec core
	// carries no AI dependency (plugin seam, ADR-010 / ADR-023).
	aiClient := ai.NewClient(aiServiceURLFromEnv(), aiTimeoutFromEnv())
	ai.RegisterExecutors(reg, aiClient)

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)
	// Canceller fans gateway-emitted run-cancel signals into per-node
	// execCtx (Sprint 6 / S06-06). Shared across every consumer
	// goroutine in this worker process.
	canceller := worker.NewCanceller()
	proc := worker.New(s, reg, disp, prod, logger, worker.Config{
		WorkerID:      cfg.ConsumerID, // stamps node_runs.worker_id on every update
		MaxAttempts:   maxAttemptsFromEnv(),
		BackoffConfig: backoffConfigFromEnv(),
		Canceller:     canceller,
	})

	// Cancellable context drives all goroutines.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Embedded /health + /metrics HTTP server (docker-compose healthcheck
	// target + Prometheus scrape target).
	startHealthServer(runCtx, s, rdb, logger.With("role", "health"))

	var wg sync.WaitGroup

	// Sprint 11 / S11-07: keep the helmsman_dlq_depth gauge fresh for the
	// DLQ-backlog alert. One updater per process.
	wg.Add(1)
	go func() {
		defer wg.Done()
		startDLQDepthUpdater(runCtx, rdb, logger.With("role", "dlq-metrics"))
	}()

	// Spawn N consumer goroutines, one per concurrency unit.
	for i := 0; i < cfg.Concurrency; i++ {
		consumerID := fmt.Sprintf("%s-%d", cfg.ConsumerID, i)
		cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: consumerID})
		if err != nil {
			logger.Error("new consumer failed", "error", err.Error(), "consumer", consumerID)
			cancel()
			return exitOperational
		}
		wg.Add(1)
		go consumerLoop(runCtx, &wg, cons, proc, logger.With("consumer", consumerID))
	}

	// One reclaim ticker per process — periodically pull crashed-peer
	// PEL entries via XAUTOCLAIM and feed them to the same processor.
	reclaimer, err := queue.NewConsumer(rdb, queue.ConsumerOpts{
		ConsumerID: cfg.ConsumerID + "-reclaim",
	})
	if err == nil {
		wg.Add(1)
		go reclaimLoop(runCtx, &wg, reclaimer, proc, logger.With("role", "reclaim"))
	}

	// One scheduler ticker per process — drains the delayed-jobs ZSET
	// into the main stream. Multiple scheduler instances across replicas
	// are safe (Lua atomicity, ADR-018).
	sched := queue.NewScheduler(rdb, logger.With("role", "scheduler"), queue.SchedulerOpts{
		TickInterval: schedulerTickFromEnv(),
		BatchSize:    schedulerBatchFromEnv(),
	})
	wg.Add(1)
	go func() { defer wg.Done(); sched.Run(runCtx) }()

	// One run-cancel subscriber per process — relays gateway cancel
	// publishes into the canceller (Sprint 6 / S06-06).
	wg.Add(1)
	go func() {
		defer wg.Done()
		worker.SubscribeRunCancels(runCtx, rdb, canceller, logger.With("role", "run-cancel-sub"))
	}()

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

	logger.Info("worker shutting down — draining in-flight jobs")
	cancel()  // tell goroutines to stop pulling new work
	wg.Wait() // wait for in-flight jobs to finish processing
	logger.Info("worker stopped")
	return exitOK
}

// consumerLoop pulls one delivery at a time and processes it. Returns
// when ctx is cancelled. Process errors are logged + the loop continues
// (the message stays in PEL for reclaim).
func consumerLoop(
	ctx context.Context, wg *sync.WaitGroup,
	cons *queue.Consumer, proc *worker.Processor, logger *slog.Logger,
) {
	defer wg.Done()
	for {
		if ctx.Err() != nil {
			return
		}
		d, err := cons.Next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			logger.Error("consumer next failed", "error", err.Error())
			time.Sleep(500 * time.Millisecond)
			continue
		}
		if d == nil {
			// Idle timeout — loop back.
			continue
		}
		if _, perr := proc.Process(ctx, d); perr != nil {
			logger.Error("process failed (message stays in PEL for reclaim)",
				"error", perr.Error(),
				"msg_id", d.MsgID,
				"run_id", d.Job.RunID.String(),
				"node_id", d.Job.NodeID,
			)
		}
	}
}

// reclaimLoop runs XAUTOCLAIM every 30s to recover messages whose
// owners crashed. Recovered deliveries flow through the same processor.
func reclaimLoop(
	ctx context.Context, wg *sync.WaitGroup,
	cons *queue.Consumer, proc *worker.Processor, logger *slog.Logger,
) {
	defer wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			deliveries, err := cons.Reclaim(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				logger.Error("reclaim failed", "error", err.Error())
				continue
			}
			for _, d := range deliveries {
				logger.Info("reclaiming idle PEL entry",
					"msg_id", d.MsgID, "node_id", d.Job.NodeID)
				if _, perr := proc.Process(ctx, d); perr != nil {
					logger.Error("reclaimed process failed", "error", perr.Error())
				}
			}
		}
	}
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

// EnvMaxAttempts caps how many times a transient failure can re-enqueue
// the same (run_id, node_id) job before the worker DLQs. Default 3.
const EnvMaxAttempts = "JOB_MAX_ATTEMPTS"

// Sprint 8 AI-service connection knobs.
const (
	EnvAIServiceURL = "AI_SERVICE_URL"
	EnvAITimeoutMs  = "AI_TIMEOUT_MS"
)

// aiServiceURLFromEnv resolves the ai-service base URL, defaulting to the
// compose-internal address.
func aiServiceURLFromEnv() string {
	if v := strings.TrimSpace(os.Getenv(EnvAIServiceURL)); v != "" {
		return v
	}
	return ai.DefaultBaseURL
}

// aiTimeoutFromEnv resolves the per-AI-request HTTP timeout (default 30s). The
// ai-service's own provider timeouts are ~25s, so the client must allow a touch
// more headroom plus the failover walk.
func aiTimeoutFromEnv() time.Duration {
	if v, ok := durationFromMsEnv(EnvAITimeoutMs); ok {
		return v
	}
	return ai.DefaultTimeout
}

func maxAttemptsFromEnv() int {
	raw := os.Getenv(EnvMaxAttempts)
	if raw == "" {
		return 3
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 3
	}
	return n
}

// Sprint 6 / ADR-018 backoff env knobs. All optional — backoff falls
// back to backoff.Default* when unset.
const (
	EnvBackoffBaseDelayMs = "JOB_BASE_DELAY_MS"
	EnvBackoffMaxDelayMs  = "JOB_MAX_DELAY_MS"
	EnvBackoffJitterMin   = "JOB_JITTER_MIN"
	EnvBackoffJitterMax   = "JOB_JITTER_MAX"
)

func backoffConfigFromEnv() backoff.Config {
	var cfg backoff.Config
	if v, ok := durationFromMsEnv(EnvBackoffBaseDelayMs); ok {
		cfg.Base = v
	}
	if v, ok := durationFromMsEnv(EnvBackoffMaxDelayMs); ok {
		cfg.MaxDelay = v
	}
	if v, ok := floatFromEnv(EnvBackoffJitterMin); ok {
		cfg.JitterMin = v
	}
	if v, ok := floatFromEnv(EnvBackoffJitterMax); ok {
		cfg.JitterMax = v
	}
	return cfg
}

func schedulerTickFromEnv() time.Duration {
	if v, ok := durationFromMsEnv(queue.EnvSchedulerIntervalMs); ok {
		return v
	}
	return queue.DefaultSchedulerTick
}

func schedulerBatchFromEnv() int {
	raw := os.Getenv(queue.EnvSchedulerBatchSize)
	if raw == "" {
		return queue.DefaultSchedulerBatchSize
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return queue.DefaultSchedulerBatchSize
	}
	return n
}

func durationFromMsEnv(name string) (time.Duration, bool) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, false
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 1 {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}

func floatFromEnv(name string) (float64, bool) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || f <= 0 {
		return 0, false
	}
	return f, true
}
