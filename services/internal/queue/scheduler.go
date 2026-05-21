package queue

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// Defaults for Scheduler.
const (
	DefaultSchedulerTick      = 200 * time.Millisecond
	DefaultSchedulerBatchSize = 64

	// Env-var names so callers / docs can reference one location.
	EnvSchedulerIntervalMs = "JOB_SCHEDULER_INTERVAL_MS"
	EnvSchedulerBatchSize  = "JOB_SCHEDULER_BATCH"
)

//go:embed lua/drain_delayed.lua
var drainDelayedScript string

// Scheduler drains due entries out of the delayed-job ZSET
// (StreamDelayed) and XADDs them onto the main stream (StreamJobs).
//
// One Scheduler runs per worker process — running multiple in parallel
// is safe (the Lua ZREM-then-XADD pair is the serialisation point).
// See ADR-018 for the design rationale and the rejected alternatives.
type Scheduler struct {
	rdb    *redis.Client
	logger *slog.Logger
	opts   SchedulerOpts
	script *redis.Script
}

// SchedulerOpts configures a Scheduler. Zero-valued fields fall back to
// package defaults.
type SchedulerOpts struct {
	TickInterval time.Duration
	BatchSize    int
}

// NewScheduler constructs a Scheduler. The supplied client must point
// at the same Redis instance the workers consume from (the script
// addresses StreamDelayed + StreamJobs by their well-known names).
func NewScheduler(rdb *redis.Client, logger *slog.Logger, opts SchedulerOpts) *Scheduler {
	if opts.TickInterval <= 0 {
		opts.TickInterval = DefaultSchedulerTick
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultSchedulerBatchSize
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{
		rdb:    rdb,
		logger: logger,
		opts:   opts,
		script: redis.NewScript(drainDelayedScript),
	}
}

// Run blocks until ctx is cancelled, ticking every opts.TickInterval.
// A tick that returns an error is logged + skipped — the next tick
// will try again. Caller runs this in a goroutine.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(s.opts.TickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := s.Tick(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				s.logger.Warn("scheduler tick failed", "error", err.Error())
				continue
			}
			if n > 0 {
				s.logger.Debug("scheduler drained delayed jobs", "count", n)
			}
		}
	}
}

// Tick runs exactly one drain pass and returns the number of jobs
// promoted from StreamDelayed → StreamJobs. Exposed so tests can drive
// the drain deterministically without sleeping for the ticker.
func (s *Scheduler) Tick(ctx context.Context) (int, error) {
	nowMs := time.Now().UnixMilli()
	res, err := s.script.Run(
		ctx, s.rdb,
		[]string{StreamDelayed, StreamJobs},
		nowMs, s.opts.BatchSize,
	).Int()
	if err != nil {
		return 0, fmt.Errorf("scheduler: drain: %w", err)
	}
	return res, nil
}
