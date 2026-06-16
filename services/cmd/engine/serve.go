package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/helmsman/helmsman/internal/cron"
	"github.com/helmsman/helmsman/internal/dag"
	"github.com/helmsman/helmsman/internal/events"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/runner"
	"github.com/helmsman/helmsman/internal/store"
	"github.com/helmsman/helmsman/internal/telemetry"
	"github.com/helmsman/helmsman/internal/version"
)

// Sprint 7 / S07-03 — `engine serve` long-lived daemon.
//
// Hosts three concurrent components plus a healthcheck:
//
//  1. DispatcherConsumer — `BLPOP helmsman:runs:pending 0` loop.
//     Picks up run skeletons created by the gateway (webhook
//     trigger, S07-01) and the cron scheduler (this command) and
//     hands them to runner.Dispatcher.Start. This is the SINGLE
//     dispatch path that lights up node-level execution across the
//     worker fleet.
//
//  2. Elector — competes for the cron-leader lease. Promotions are
//     wired to start/stop the Scheduler so only one engine in the
//     fleet fires schedules (ADR-022).
//
//  3. Scheduler — Started on a Promotion(true), Stopped on
//     Promotion(false). Hosts per-schedule goroutines that fire
//     scheduled runs (ADR-021 catch-up + ADR-022 SQL CAS).
//
//  4. /health HTTP — reports {postgres, redis, leader, scheduler_started}.
//     docker-compose's healthcheck probes it.

const (
	// EnvServeHealthAddr lets ops override the serve-mode health
	// listen address. Defaults to :8091 (worker is :8090).
	EnvServeHealthAddr = "ENGINE_SERVE_HEALTH_ADDR"
	defaultServeHealthAddr = ":8091"

	// EnvCronEnabled gates the cron half of `engine serve`. Set to
	// "0" / "false" to run the dispatcher consumer alone (useful
	// when fronting a fleet with a single dedicated cron pod).
	// Default: enabled.
	EnvCronEnabled = "ENGINE_CRON_ENABLED"

	// EnvDispatcherBlockMs is the BLPOP wait. Long blocks keep the
	// queue responsive without burning CPU; the context cancel
	// interrupts an in-flight BLPOP via the redis client's
	// per-call context. Default 5s.
	EnvDispatcherBlockMs = "ENGINE_DISPATCHER_BLOCK_MS"
)

// serveCmd implements `engine serve`.
//
// Usage:
//
//	engine serve [--no-cron]
//
// Flags (env overrides also accepted, see EnvCronEnabled etc):
//
//	--no-cron   skip the Elector + Scheduler; run dispatcher-only mode.
func serveCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	noCron := fs.Bool("no-cron", false, "disable the cron-leader + scheduler; dispatcher-only mode")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: engine serve [--no-cron]")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "Long-lived daemon. Boots a dispatcher consumer + (unless --no-cron")
		fmt.Fprintln(stderr, "or ENGINE_CRON_ENABLED=0) the cron scheduler. Listens on :8091 for")
		fmt.Fprintln(stderr, "/health probes.")
	}
	if err := fs.Parse(args); err != nil {
		return exitInvalidConfig
	}

	logger := newLogger(stderr)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// OpenTelemetry tracing (Sprint 11 / S11-05, ADR-031). No-op unless an
	// OTLP endpoint is configured, so `engine run` / tests need no collector.
	shutdownTel, err := telemetry.Init(ctx, "helmsman-engine", version.Version)
	if err != nil {
		logger.Warn("otel init failed; continuing without tracing", "error", err.Error())
	}
	defer func() { _ = shutdownTel(context.Background()) }()

	// Postgres.
	dbCtx, dbCancel := context.WithTimeout(ctx, 5*time.Second)
	defer dbCancel()
	s, err := store.OpenFromEnv(dbCtx)
	if err != nil {
		fmt.Fprintf(stderr, "engine serve: postgres: %v\n", err)
		return exitOperational
	}
	defer s.Close() //nolint:errcheck

	// Redis.
	rdb, err := queue.Open(ctx, "")
	if err != nil {
		fmt.Fprintf(stderr, "engine serve: redis: %v\n", err)
		return exitOperational
	}
	defer rdb.Close() //nolint:errcheck

	// Live-execution event bus (Sprint 10 / ADR-028): the dispatcher's run
	// finalisation + skip transitions publish run/node events on
	// helmsman:run:events for the gateway's WS fan-out. Attached at startup.
	s.SetEventSink(events.NewRedisSink(rdb, logger.With("role", "run-events")))

	if err := queue.EnsureGroup(ctx, rdb); err != nil {
		fmt.Fprintf(stderr, "engine serve: ensure consumer group: %v\n", err)
		return exitOperational
	}

	prod := queue.NewProducer(rdb)
	disp := runner.NewDispatcher(s, runner.QueueProducerAdapter{P: prod}, rdb)

	var wg sync.WaitGroup

	// /health server — reports postgres + redis + (when cron is on)
	// leader status. Started before everything else so probes get a
	// response during the brief warm-up window.
	cronEnabled := !*noCron && cronEnabledFromEnv()
	var elector *cron.Elector
	if cronEnabled {
		elector = cron.NewElector(rdb, logger.With("component", "cron"), cron.ElectorOpts{
			LeaseTTL:          leaseTTLFromEnv(),
			RenewInterval:     renewIntervalFromEnv(),
			CandidateInterval: candidateIntervalFromEnv(),
		})
	}
	hs := startServeHealthServer(ctx, s, rdb, elector, logger.With("role", "health"))
	_ = hs

	// Dispatcher consumer — always runs. Pulls run ids off
	// helmsman:runs:pending and starts them through the engine
	// dispatcher.
	wg.Add(1)
	go func() {
		defer wg.Done()
		dispatcherConsumerLoop(ctx, rdb, s, disp, logger.With("role", "dispatcher-consumer"))
	}()

	// Cron half — Elector loop + Scheduler started/stopped from
	// promotions.
	if cronEnabled {
		runStarter := cron.NewStoreRunStarter(s)
		scheduler := cron.NewScheduler(s, runStarter, prod, logger.With("component", "cron"), cron.SchedulerOpts{})

		wg.Add(1)
		go func() {
			defer wg.Done()
			elector.Run(ctx)
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			runSchedulerFromPromotions(ctx, elector, scheduler, logger.With("component", "cron"))
		}()

		// S07-04: schedules:changed subscriber. Runs as long as the
		// engine process — even when this instance ISN'T the cron
		// leader, the subscriber stays connected (Refresh is a no-op
		// on a non-started Scheduler). That way a brand-new
		// schedule's first fire isn't delayed by a leader transition.
		wg.Add(1)
		go func() {
			defer wg.Done()
			cron.RunSchedulesChangedSubscriber(ctx, rdb, scheduler, logger.With("component", "cron"))
		}()

		logger.Info("engine serve: cron enabled",
			"instance_id", elector.InstanceID(),
			"lease_ttl", leaseTTLFromEnv().String())
	} else {
		logger.Info("engine serve: cron disabled (dispatcher-only mode)")
	}

	logger.Info("engine serve: ready",
		"health_addr", serveHealthAddrFromEnvOrDefault(),
		"cron_enabled", cronEnabled,
	)

	// Block until SIGINT/SIGTERM.
	<-ctx.Done()
	logger.Info("engine serve: shutting down")
	cancel() // belt-and-suspenders so any not-yet-cancelled children see Done

	// Wait for goroutines to drain. The dispatcher loop respects
	// ctx done on its BLPOP timeout boundaries; the Elector
	// gracefully releases its lease; the Scheduler tears down its
	// per-schedule goroutines.
	wg.Wait()
	fmt.Fprintln(stdout, "engine serve: stopped cleanly")
	return 0
}

// runSchedulerFromPromotions consumes the Elector's promotion
// channel and starts/stops the Scheduler accordingly. Blocks until
// ctx is cancelled.
func runSchedulerFromPromotions(ctx context.Context, e *cron.Elector, sched *cron.Scheduler, logger *slog.Logger) {
	for {
		select {
		case <-ctx.Done():
			sched.Stop()
			return
		case promoted := <-e.Promotions():
			if promoted {
				logger.Info("cron promotion: starting scheduler")
				if err := sched.Start(ctx); err != nil {
					logger.Error("scheduler start failed", "error", err.Error())
				}
			} else {
				logger.Info("cron demotion: stopping scheduler")
				sched.Stop()
			}
		}
	}
}

// dispatcherConsumerLoop is the BLPOP-then-dispatch loop. One per
// engine process — multiple engines run concurrently fine because
// Redis BLPOP is single-consumer-wakeup (the LIST primitive
// guarantees each push is observed by exactly one waiter).
//
// On each pop:
//   1. Parse the run id (LPUSH'd as a UUID string).
//   2. LoadRun → 404? → skip (the run was deleted before we picked it up).
//   3. LoadWorkflowVersion → dag.ParseAndValidate → LoadNodeRuns.
//   4. Dispatcher.Start.
//
// Errors in steps 2-4 are logged + skipped; the BLPOP is
// already-acknowledged (LPOP removed it), so we cannot re-deliver.
// Lost run ids are surfaced via runs.status == 'running' indefinitely
// — Sprint 11+ adds a sweeper that detects stuck runs.
func dispatcherConsumerLoop(ctx context.Context, rdb *redis.Client, s *store.Store, disp *runner.Dispatcher, logger *slog.Logger) {
	blockTimeout := dispatcherBlockTimeoutFromEnv()
	logger.Info("dispatcher consumer started",
		"list", queue.RunsPendingList,
		"block", blockTimeout.String())

	for {
		if ctx.Err() != nil {
			logger.Info("dispatcher consumer shutting down")
			return
		}
		// BLPOP returns (key, value) on hit, ("", "") on timeout, error otherwise.
		// We bound the BLPOP wait so ctx-cancellation is observed
		// every `blockTimeout` interval; production default is 5s.
		blpopCtx, cancel := context.WithTimeout(ctx, blockTimeout+time.Second)
		res, err := rdb.BLPop(blpopCtx, blockTimeout, queue.RunsPendingList).Result()
		cancel()
		if err != nil {
			if errors.Is(err, redis.Nil) || errors.Is(err, context.DeadlineExceeded) {
				// Normal: BLPOP timed out with no entries. Loop.
				continue
			}
			if ctx.Err() != nil {
				return
			}
			logger.Warn("BLPOP errored; sleeping 1s before retry", "error", err.Error())
			if !sleepCtx(ctx, time.Second) {
				return
			}
			continue
		}
		// res = [list_name, popped_value]
		if len(res) < 2 {
			continue
		}
		runIDStr := res[1]
		dispatchOnePending(ctx, s, disp, runIDStr, logger)
	}
}

// dispatchOnePending materialises one run skeleton and hands it to
// the dispatcher. Errors are logged + swallowed — the BLPOP was
// already an LPOP, so we cannot retry.
func dispatchOnePending(ctx context.Context, s *store.Store, disp *runner.Dispatcher, runIDStr string, logger *slog.Logger) {
	runID, err := uuid.Parse(runIDStr)
	if err != nil {
		logger.Warn("BLPOP returned non-UUID payload; skipping", "value", runIDStr)
		return
	}
	logger = logger.With("run_id", runID.String())

	// Sprint 11 / S11-05 (ADR-031): this is the root of the run's
	// cross-service trace. The span's context flows into disp.Start →
	// producer.Enqueue, which stamps its W3C traceparent on each entry-node
	// job so the worker's execute spans (and their ai-service calls) all nest
	// under this one trace.
	ctx, span := telemetry.Tracer().Start(ctx, "dispatch run",
		trace.WithAttributes(attribute.String("helmsman.run_id", runID.String())))
	defer span.End()

	run, err := s.LoadRun(ctx, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			logger.Info("run not found (deleted before pickup); skipping")
			return
		}
		logger.Warn("load run failed", "error", err.Error())
		return
	}
	if run.Status != store.RunRunning {
		logger.Info("run not in running state; skipping", "status", run.Status)
		return
	}

	wv, err := s.LoadWorkflowVersionByID(ctx, run.VersionID)
	if err != nil {
		logger.Warn("load workflow_version failed", "error", err.Error())
		_ = s.FinishRun(ctx, run.ID, store.RunFailed, "dispatcher: load workflow version: "+err.Error())
		return
	}
	d, err := dag.ParseAndValidate(wv.DagJSON)
	if err != nil {
		logger.Warn("dag parse/validate failed", "error", err.Error())
		_ = s.FinishRun(ctx, run.ID, store.RunFailed, "dispatcher: dag validate: "+err.Error())
		return
	}

	nrs, err := s.LoadNodeRuns(ctx, run.ID)
	if err != nil {
		logger.Warn("load node_runs failed", "error", err.Error())
		_ = s.FinishRun(ctx, run.ID, store.RunFailed, "dispatcher: load node_runs: "+err.Error())
		return
	}

	if err := disp.Start(ctx, run, d, nrs); err != nil {
		logger.Warn("dispatcher.Start failed", "error", err.Error())
		_ = s.FinishRun(ctx, run.ID, store.RunFailed, "dispatcher: "+err.Error())
		return
	}
	logger.Info("run dispatched", "trigger", run.TriggerType, "version_id", run.VersionID.String())
}

// sleepCtx mirrors internal/cron.sleepCtx; duplicated here so the
// cmd package doesn't import the internal helper.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ─── /health server ─────────────────────────────────────────────────────────

type serveHealth struct {
	store   *store.Store
	rdb     *redis.Client
	elector *cron.Elector
	srv     *http.Server
}

func startServeHealthServer(ctx context.Context, s *store.Store, rdb *redis.Client, elector *cron.Elector, logger *slog.Logger) *serveHealth {
	addr := serveHealthAddrFromEnvOrDefault()
	h := &serveHealth{store: s, rdb: rdb, elector: elector}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.handleHealth)
	h.srv = &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 2 * time.Second,
	}
	go func() {
		logger.Info("engine /health listening", "addr", addr)
		if err := h.srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("engine /health exited", "error", err.Error())
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = h.srv.Shutdown(shutdownCtx)
	}()
	return h
}

func (h *serveHealth) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 1*time.Second)
	defer cancel()
	status := map[string]any{
		"postgres":          "ok",
		"redis":             "ok",
		"leader":            false,
		"cron_enabled":      h.elector != nil,
	}
	degraded := false
	if db := h.store.DB(); db != nil {
		if err := db.PingContext(ctx); err != nil {
			status["postgres"] = err.Error()
			degraded = true
		}
	}
	if err := h.rdb.Ping(ctx).Err(); err != nil {
		status["redis"] = err.Error()
		degraded = true
	}
	if h.elector != nil {
		status["leader"] = h.elector.IsLeader()
		status["instance_id"] = h.elector.InstanceID()
	}
	w.Header().Set("Content-Type", "application/json")
	if degraded {
		w.WriteHeader(http.StatusServiceUnavailable)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_ = json.NewEncoder(w).Encode(status)
}

// ─── env helpers ────────────────────────────────────────────────────────────

func cronEnabledFromEnv() bool {
	raw := os.Getenv(EnvCronEnabled)
	if raw == "" {
		return true // default on
	}
	switch raw {
	case "0", "false", "FALSE", "off", "OFF", "no", "NO":
		return false
	}
	return true
}

func serveHealthAddrFromEnvOrDefault() string {
	if v := os.Getenv(EnvServeHealthAddr); v != "" {
		return v
	}
	return defaultServeHealthAddr
}

func dispatcherBlockTimeoutFromEnv() time.Duration {
	raw := os.Getenv(EnvDispatcherBlockMs)
	if raw == "" {
		return 5 * time.Second
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 5 * time.Second
	}
	return time.Duration(n) * time.Millisecond
}

func leaseTTLFromEnv() time.Duration {
	return positiveMsEnvOrDefault(cron.EnvLeaseTTLMs, cron.DefaultLeaseTTL)
}

func renewIntervalFromEnv() time.Duration {
	return positiveMsEnvOrDefault(cron.EnvRenewMs, cron.DefaultRenewInterval)
}

func candidateIntervalFromEnv() time.Duration {
	return positiveMsEnvOrDefault(cron.EnvCandidateMs, cron.DefaultCandidateInterval)
}

func positiveMsEnvOrDefault(name string, fallback time.Duration) time.Duration {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return time.Duration(n) * time.Millisecond
}
