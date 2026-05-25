package cron

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	robcron "github.com/robfig/cron/v3"

	"github.com/helmsman/helmsman/internal/store"
)

// ScheduleStore is the slice of *store.Store the Scheduler depends
// on. Defined as an interface so unit tests can substitute a fake.
type ScheduleStore interface {
	LoadEnabledSchedules(ctx context.Context) ([]*store.Schedule, error)
	LoadSchedule(ctx context.Context, id uuid.UUID) (*store.Schedule, error)
	UpdateNextFireAt(ctx context.Context, id uuid.UUID, next time.Time) error
	CASNextFireAt(ctx context.Context, id uuid.UUID, expected, newNext time.Time) (bool, error)
}

// RunStarter creates the run skeleton (runs row + node_runs rows)
// for a scheduled fire and returns the new run id. Implemented by
// runfactory.go's StoreRunStarter; substitutable in tests.
//
// Returns ErrNotFound when the workflow has no versions (extremely
// unusual but possible if a schedule survives a workflow's last
// version being deleted — though FK CASCADE normally prevents that).
type RunStarter interface {
	CreateScheduledRun(ctx context.Context, sch *store.Schedule, scheduledAt time.Time) (uuid.UUID, error)
}

// RunEnqueuer hands a freshly-created run id off to the engine's
// dispatcher consumer (RPUSH helmsman:runs:pending). Implemented by
// queue.Producer; substitutable in tests.
type RunEnqueuer interface {
	EnqueuePendingRun(ctx context.Context, runID string) (int64, error)
}

// SchedulerOpts configures a Scheduler.
type SchedulerOpts struct {
	// Now is injectable for tests. Production leaves it zero and gets time.Now.
	Now func() time.Time
	// FireDispatchTimeout caps how long the per-fire CAS + run-create
	// + enqueue chain can run before being abandoned (the schedule
	// loop reloads from DB on the next iteration). Zero → 10s.
	FireDispatchTimeout time.Duration
}

// Scheduler runs one goroutine per enabled schedule. Each goroutine:
//   1. Applies ADR-021 catch-up policy at boot.
//   2. Loops: sleep until next_fire_at → SQL CAS → if won, create
//      run skeleton + RPUSH; if lost, reload from DB to recover
//      state.
//
// Started on a cron.Elector.Promotions(true) signal; Stopped on
// Promotions(false). Tear-down is synchronous — Stop blocks until
// every per-schedule goroutine has returned.
//
// The Scheduler does NOT subscribe to helmsman:schedules:changed in
// Sprint 7 / S07-03 — that pub/sub channel is published by the
// gateway's schedules CRUD endpoints landing in S07-04, and the
// subscriber lands alongside (avoid building a subscriber against a
// publisher that doesn't exist yet).
type Scheduler struct {
	store      ScheduleStore
	runStarter RunStarter
	producer   RunEnqueuer
	logger     *slog.Logger
	opts       SchedulerOpts
	parser     robcron.Parser

	// Per-schedule goroutine bookkeeping. The wait group tracks
	// per-schedule goroutines so Stop can block until they've
	// returned. rootCtx is the parent context handed to Start; the
	// pub/sub-driven Refresh uses it to spawn additional per-schedule
	// goroutines with the same cancellation lifetime as the original
	// batch.
	mu      sync.Mutex
	cancels map[uuid.UUID]context.CancelFunc
	wg      sync.WaitGroup
	started atomic.Bool
	rootCtx context.Context
}

// NewScheduler constructs a Scheduler. Constructor is cheap; Start
// is where the real work happens.
func NewScheduler(
	st ScheduleStore,
	rs RunStarter,
	rp RunEnqueuer,
	logger *slog.Logger,
	opts SchedulerOpts,
) *Scheduler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.FireDispatchTimeout <= 0 {
		opts.FireDispatchTimeout = 10 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{
		store:      st,
		runStarter: rs,
		producer:   rp,
		logger:     logger.With("component", "cron-scheduler"),
		opts:       opts,
		// Standard 5-field cron + the @every / @daily descriptors
		// most operators expect. Matches what cron-parser (JS, used
		// by the gateway in S07-04) accepts so server-side parsing
		// stays consistent across the two languages.
		parser:  robcron.NewParser(robcron.Minute | robcron.Hour | robcron.Dom | robcron.Month | robcron.Dow | robcron.Descriptor),
		cancels: make(map[uuid.UUID]context.CancelFunc),
	}
}

// IsStarted reports whether Start has been called (and Stop hasn't
// completed). Used by /health.
func (s *Scheduler) IsStarted() bool { return s.started.Load() }

// Start loads enabled schedules and boots a goroutine per schedule.
// Returns immediately after launching goroutines — actual fires
// happen asynchronously. Idempotent: calling Start while already
// started returns nil without doing anything.
//
// Caller MUST eventually call Stop (typically on a cron.Elector
// demote signal or process shutdown).
func (s *Scheduler) Start(ctx context.Context) error {
	if !s.started.CompareAndSwap(false, true) {
		return nil
	}
	s.mu.Lock()
	s.rootCtx = ctx
	s.mu.Unlock()
	schs, err := s.store.LoadEnabledSchedules(ctx)
	if err != nil {
		s.started.Store(false)
		return fmt.Errorf("cron: load enabled schedules: %w", err)
	}
	s.logger.Info("scheduler starting", "schedule_count", len(schs))
	for _, sch := range schs {
		s.spawnSchedule(ctx, sch)
	}
	return nil
}

// Refresh re-loads one schedule from Postgres and reconciles the
// in-process goroutine state accordingly:
//
//   - Schedule was deleted (LoadSchedule → ErrNotFound) → cancel +
//     drop the goroutine.
//   - Schedule is disabled → cancel + drop.
//   - Schedule is enabled (new or existing) → cancel any existing
//     goroutine then spawn a fresh one with the latest cron_expr /
//     next_fire_at / catchup_policy.
//
// Called by the helmsman:schedules:changed subscriber after a
// gateway-side CRUD operation. Safe to call before Start (no-op).
// Errors only on truly unexpected store failures — ErrNotFound is
// handled as the "schedule was deleted" branch above and returns nil.
func (s *Scheduler) Refresh(ctx context.Context, scheduleID uuid.UUID) error {
	if !s.started.Load() {
		return nil
	}
	sch, err := s.store.LoadSchedule(ctx, scheduleID)
	if err != nil {
		if err == store.ErrNotFound {
			s.cancelOne(scheduleID)
			s.logger.Info("refresh: schedule deleted; goroutine cancelled", "schedule_id", scheduleID.String())
			return nil
		}
		return fmt.Errorf("refresh: load schedule %s: %w", scheduleID, err)
	}
	if !sch.Enabled {
		s.cancelOne(scheduleID)
		s.logger.Info("refresh: schedule disabled; goroutine cancelled", "schedule_id", scheduleID.String())
		return nil
	}
	// Use the same parent context that started the scheduler.
	// spawnSchedule cancels + replaces any existing per-schedule
	// goroutine atomically.
	parent := s.parentCtx()
	if parent == nil {
		// Scheduler stopped between started.Load and parentCtx
		// access; harmless no-op.
		return nil
	}
	s.spawnSchedule(parent, sch)
	s.logger.Info("refresh: schedule (re)started", "schedule_id", scheduleID.String(),
		"cron", sch.CronExpr, "policy", sch.CatchupPolicy)
	return nil
}

func (s *Scheduler) cancelOne(id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel, ok := s.cancels[id]; ok {
		cancel()
		delete(s.cancels, id)
	}
}

func (s *Scheduler) parentCtx() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rootCtx
}

// Stop cancels all per-schedule goroutines and blocks until they've
// returned. Safe to call from any goroutine. Idempotent.
func (s *Scheduler) Stop() {
	if !s.started.CompareAndSwap(true, false) {
		return
	}
	s.mu.Lock()
	cancels := s.cancels
	s.cancels = make(map[uuid.UUID]context.CancelFunc)
	s.rootCtx = nil
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	s.wg.Wait()
	s.logger.Info("scheduler stopped")
}

// spawnSchedule starts (or replaces) the per-schedule goroutine
// for the given schedule. Caller-supplied parent ctx propagates
// process shutdown; the per-schedule cancel handles
// per-schedule lifecycle (disable / delete).
func (s *Scheduler) spawnSchedule(parent context.Context, sch *store.Schedule) {
	if !sch.Enabled {
		return
	}
	s.mu.Lock()
	if existing, ok := s.cancels[sch.ID]; ok {
		existing()
		delete(s.cancels, sch.ID)
	}
	childCtx, cancel := context.WithCancel(parent)
	s.cancels[sch.ID] = cancel
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runOneSchedule(childCtx, sch)
	}()
}

// runOneSchedule is one schedule's goroutine: catch-up at boot, then
// loop forever firing on its cron expression's cadence (or until
// ctx is cancelled).
func (s *Scheduler) runOneSchedule(ctx context.Context, sch *store.Schedule) {
	logger := s.logger.With("schedule_id", sch.ID.String(), "cron", sch.CronExpr)

	schedule, err := s.parser.Parse(sch.CronExpr)
	if err != nil {
		logger.Error("invalid cron expression — scheduling aborted for this row", "error", err.Error())
		return
	}

	// One-shot catch-up. May fire a run; updates next_fire_at as a
	// side effect.
	if err := s.applyCatchup(ctx, sch, schedule); err != nil {
		logger.Warn("catchup step errored; continuing", "error", err.Error())
	}

	// After catch-up, the in-process `sch` may have stale
	// next_fire_at / last_fire_at. Reload from DB to seed the loop.
	fresh, err := s.store.LoadSchedule(ctx, sch.ID)
	if err != nil {
		logger.Warn("reload after catchup failed", "error", err.Error())
		return
	}
	if !fresh.Enabled {
		// Got disabled mid-catchup; goroutine should exit.
		return
	}

	for {
		if ctx.Err() != nil {
			return
		}
		// Ensure we always have a next_fire_at to wait on.
		next := fresh.NextFireAt
		if next == nil {
			n := schedule.Next(s.opts.Now())
			if err := s.store.UpdateNextFireAt(ctx, fresh.ID, n); err != nil {
				logger.Warn("seed next_fire_at failed; retrying in 5s", "error", err.Error())
				if !sleepCtx(ctx, 5*time.Second) {
					return
				}
				continue
			}
			fresh.NextFireAt = &n
			next = &n
		}

		// Sleep until due.
		wait := next.Sub(s.opts.Now())
		if wait > 0 {
			if !sleepCtx(ctx, wait) {
				return
			}
		}

		// Attempt to claim this fire via SQL CAS.
		newNext := schedule.Next(s.opts.Now())
		fireCtx, cancel := context.WithTimeout(ctx, s.opts.FireDispatchTimeout)
		ok, casErr := s.store.CASNextFireAt(fireCtx, fresh.ID, *next, newNext)
		if casErr != nil {
			cancel()
			logger.Warn("CAS errored; sleeping 5s before reload", "error", casErr.Error())
			if !sleepCtx(ctx, 5*time.Second) {
				return
			}
			reloaded, _ := s.store.LoadSchedule(ctx, fresh.ID)
			if reloaded == nil || !reloaded.Enabled {
				return
			}
			fresh = reloaded
			continue
		}

		if ok {
			// We own this fire — create the run skeleton + enqueue.
			runID, err := s.runStarter.CreateScheduledRun(fireCtx, fresh, *next)
			if err != nil {
				logger.Error("create scheduled run failed; advancing to next slot",
					"error", err.Error(), "scheduled_at", next.UTC())
			} else {
				if _, err := s.producer.EnqueuePendingRun(fireCtx, runID.String()); err != nil {
					// The run is already in Postgres; engine
					// consumer would still see it via a future
					// sweep mechanism (Sprint 11+). For now log and
					// continue.
					logger.Warn("rpush helmsman:runs:pending failed; run is in postgres but engine consumer may not pick it up immediately",
						"error", err.Error(), "run_id", runID.String())
				} else {
					logger.Info("scheduled fire dispatched", "run_id", runID.String(), "scheduled_at", next.UTC())
				}
			}
			cancel()
			fresh.LastFireAt = next
			fresh.NextFireAt = &newNext
		} else {
			cancel()
			// Lost — peer claimed this slot. Reload to sync state.
			logger.Info("CAS lost (peer fired this slot); reloading state", "scheduled_at", next.UTC())
			reloaded, err := s.store.LoadSchedule(ctx, fresh.ID)
			if err != nil {
				logger.Warn("post-CAS-loss reload failed", "error", err.Error())
				if !sleepCtx(ctx, 5*time.Second) {
					return
				}
				continue
			}
			if !reloaded.Enabled {
				return
			}
			fresh = reloaded
		}
	}
}

// applyCatchup implements ADR-021. Called once per goroutine at the
// top of runOneSchedule. Mutates `sch` only as a side effect of
// recording fires; callers reload from DB afterwards to get the
// authoritative state.
func (s *Scheduler) applyCatchup(ctx context.Context, sch *store.Schedule, schedule robcron.Schedule) error {
	now := s.opts.Now()
	if sch.NextFireAt == nil || !sch.NextFireAt.Before(now) {
		// next_fire_at is null OR in the future — no catch-up needed.
		// A null next_fire_at on an enabled schedule means it was just
		// created without one; we'll seed it in the main loop's first
		// iteration.
		return nil
	}

	logger := s.logger.With(
		"schedule_id", sch.ID.String(),
		"policy", sch.CatchupPolicy,
		"missed_next", sch.NextFireAt.UTC(),
	)

	switch sch.CatchupPolicy {
	case store.CatchupSkipMissed, "":
		// Default + safety fallback: advance unconditionally.
		newNext := schedule.Next(now)
		if err := s.store.UpdateNextFireAt(ctx, sch.ID, newNext); err != nil {
			return fmt.Errorf("skip_missed: update next_fire_at: %w", err)
		}
		logger.Info("skip_missed: advanced past missed fire", "new_next", newNext.UTC())
		return nil

	case store.CatchupRunOnce:
		shouldFire := sch.LastFireAt == nil || sch.LastFireAt.Before(*sch.NextFireAt)
		if !shouldFire {
			// Already caught up; just advance.
			newNext := schedule.Next(now)
			if err := s.store.UpdateNextFireAt(ctx, sch.ID, newNext); err != nil {
				return fmt.Errorf("run_once already-caught-up: update next_fire_at: %w", err)
			}
			logger.Info("run_once: already caught up; advanced", "new_next", newNext.UTC())
			return nil
		}
		// Attempt the catch-up via CAS — losing the race is fine
		// (peer fired our catch-up; state will reflect that on the
		// post-catchup reload).
		newNext := schedule.Next(now)
		ok, err := s.store.CASNextFireAt(ctx, sch.ID, *sch.NextFireAt, newNext)
		if err != nil {
			return fmt.Errorf("run_once CAS: %w", err)
		}
		if ok {
			runID, err := s.runStarter.CreateScheduledRun(ctx, sch, *sch.NextFireAt)
			if err != nil {
				logger.Error("run_once: create scheduled run failed", "error", err.Error())
				return nil
			}
			if _, err := s.producer.EnqueuePendingRun(ctx, runID.String()); err != nil {
				logger.Warn("run_once: enqueue failed", "error", err.Error())
			}
			logger.Info("run_once: catch-up fire dispatched",
				"run_id", runID.String(), "new_next", newNext.UTC())
		} else {
			logger.Info("run_once: CAS lost (peer fired catch-up)")
		}
		return nil

	default:
		return fmt.Errorf("unknown catchup_policy %q", sch.CatchupPolicy)
	}
}

// sleepCtx sleeps for d unless ctx is cancelled first. Returns true
// when the full sleep completed, false when ctx fired (caller should
// return).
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
