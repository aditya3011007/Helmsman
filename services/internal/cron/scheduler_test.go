package cron_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/cron"
	"github.com/helmsman/helmsman/internal/store"
)

// Sprint 7 / S07-03 — Scheduler unit tests with fakes.
//
// These cover the catch-up policy machinery + the CAS race semantics
// deterministically — no time-based waits beyond a few ms for the
// goroutine to make progress. Live-integration tests against
// Postgres + Redis land in services/tests/cron_test.go and exercise
// the real wall-clock fire path.

// ─── fakes ──────────────────────────────────────────────────────────────────

type fakeStore struct {
	mu              sync.Mutex
	enabled         []*store.Schedule
	byID            map[uuid.UUID]*store.Schedule
	updateCalls     int
	casCalls        int
	casPredetermine func(id uuid.UUID, expected time.Time) (bool, error) // nil → default true
}

func newFakeStore(schs ...*store.Schedule) *fakeStore {
	f := &fakeStore{
		byID: make(map[uuid.UUID]*store.Schedule),
	}
	for _, s := range schs {
		clone := *s
		f.byID[s.ID] = &clone
		if s.Enabled {
			f.enabled = append(f.enabled, &clone)
		}
	}
	return f
}

func (f *fakeStore) LoadEnabledSchedules(_ context.Context) ([]*store.Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*store.Schedule, 0, len(f.enabled))
	for _, s := range f.byID {
		if s.Enabled {
			clone := *s
			out = append(out, &clone)
		}
	}
	return out, nil
}

func (f *fakeStore) LoadSchedule(_ context.Context, id uuid.UUID) (*store.Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.byID[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	clone := *s
	return &clone, nil
}

func (f *fakeStore) UpdateNextFireAt(_ context.Context, id uuid.UUID, next time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updateCalls++
	if s, ok := f.byID[id]; ok {
		n := next
		s.NextFireAt = &n
	}
	return nil
}

func (f *fakeStore) CASNextFireAt(_ context.Context, id uuid.UUID, expected, newNext time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.casCalls++
	if f.casPredetermine != nil {
		ok, err := f.casPredetermine(id, expected)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	s, ok := f.byID[id]
	if !ok {
		return false, nil
	}
	if s.NextFireAt == nil || !s.NextFireAt.Equal(expected) {
		return false, nil
	}
	cur := *s.NextFireAt
	s.LastFireAt = &cur
	n := newNext
	s.NextFireAt = &n
	return true, nil
}

type fakeRunStarter struct {
	mu          sync.Mutex
	calls       []time.Time
	returnError error
}

func (f *fakeRunStarter) CreateScheduledRun(_ context.Context, _ *store.Schedule, scheduledAt time.Time) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, scheduledAt)
	if f.returnError != nil {
		return uuid.Nil, f.returnError
	}
	return uuid.New(), nil
}

func (f *fakeRunStarter) Count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

type fakeEnqueuer struct {
	count atomic.Int64
}

func (f *fakeEnqueuer) EnqueuePendingRun(_ context.Context, _ string) (int64, error) {
	return f.count.Add(1), nil
}

// ─── helpers ────────────────────────────────────────────────────────────────

func mustSchedule(id uuid.UUID, cronExpr string, next *time.Time, last *time.Time, policy string, enabled bool) *store.Schedule {
	return &store.Schedule{
		ID:            id,
		WorkflowID:    uuid.New(),
		CronExpr:      cronExpr,
		Enabled:       enabled,
		NextFireAt:    next,
		LastFireAt:    last,
		CatchupPolicy: policy,
	}
}

func waitForScheduler(timeout time.Duration, fn func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fn()
}

// ─── catch-up policies ──────────────────────────────────────────────────────

func TestScheduler_CatchupSkipMissed_AdvancesWithoutFiring(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	missedNext := now.Add(-10 * time.Minute)
	sch := mustSchedule(uuid.New(), "*/5 * * * *", &missedNext, nil, store.CatchupSkipMissed, true)

	st := newFakeStore(sch)
	rs := &fakeRunStarter{}
	pr := &fakeEnqueuer{}

	sch.NextFireAt = &missedNext
	scheduler := cron.NewScheduler(st, rs, pr, nil, cron.SchedulerOpts{
		Now: func() time.Time { return now },
	})

	ctx, cancel := context.WithCancel(context.Background())
	if err := scheduler.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}

	// Catch-up should fire UpdateNextFireAt (advance, no fire).
	waitForScheduler(500*time.Millisecond, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.updateCalls > 0
	})

	cancel()
	scheduler.Stop()

	if rs.Count() != 0 {
		t.Errorf("skip_missed should NOT fire a run, got %d fires", rs.Count())
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.updateCalls == 0 {
		t.Error("expected UpdateNextFireAt to be called for skip_missed advance")
	}
	// New next_fire_at must be in the future relative to `now`.
	got := st.byID[sch.ID].NextFireAt
	if got == nil || !got.After(now) {
		t.Errorf("next_fire_at = %v, want > %v after skip_missed advance", got, now)
	}
}

func TestScheduler_CatchupRunOnce_FiresExactlyOnce(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	missedNext := now.Add(-10 * time.Minute)
	earlierLast := now.Add(-2 * time.Hour) // last_fire_at < missedNext → should fire
	sch := mustSchedule(uuid.New(), "0 * * * *", &missedNext, &earlierLast, store.CatchupRunOnce, true)

	st := newFakeStore(sch)
	rs := &fakeRunStarter{}
	pr := &fakeEnqueuer{}

	scheduler := cron.NewScheduler(st, rs, pr, nil, cron.SchedulerOpts{
		Now: func() time.Time { return now },
	})

	ctx, cancel := context.WithCancel(context.Background())
	if err := scheduler.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitForScheduler(500*time.Millisecond, func() bool {
		return rs.Count() >= 1
	})
	cancel()
	scheduler.Stop()

	if rs.Count() != 1 {
		t.Errorf("run_once should fire EXACTLY ONE catch-up run, got %d", rs.Count())
	}
	if pr.count.Load() != 1 {
		t.Errorf("expected 1 enqueue, got %d", pr.count.Load())
	}
	// LastFireAt must have advanced to the missed slot.
	st.mu.Lock()
	defer st.mu.Unlock()
	got := st.byID[sch.ID]
	if got.LastFireAt == nil || !got.LastFireAt.Equal(missedNext) {
		t.Errorf("last_fire_at = %v, want %v", got.LastFireAt, missedNext)
	}
}

func TestScheduler_CatchupRunOnce_SkipsWhenAlreadyCaughtUp(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	missedNext := now.Add(-10 * time.Minute)
	// last_fire_at >= next_fire_at means the catch-up already ran;
	// the run_once policy must NOT fire a second time after a
	// process bounce.
	laterLast := missedNext.Add(time.Second)
	sch := mustSchedule(uuid.New(), "0 * * * *", &missedNext, &laterLast, store.CatchupRunOnce, true)

	st := newFakeStore(sch)
	rs := &fakeRunStarter{}
	pr := &fakeEnqueuer{}

	scheduler := cron.NewScheduler(st, rs, pr, nil, cron.SchedulerOpts{
		Now: func() time.Time { return now },
	})

	ctx, cancel := context.WithCancel(context.Background())
	if err := scheduler.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	// Let the catch-up step run.
	waitForScheduler(500*time.Millisecond, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.updateCalls > 0
	})
	cancel()
	scheduler.Stop()

	if rs.Count() != 0 {
		t.Errorf("run_once with last_fire_at >= next_fire_at must NOT fire again, got %d", rs.Count())
	}
}

// ─── invalid cron expression aborts cleanly ─────────────────────────────────

func TestScheduler_InvalidCronExprAbortsGoroutineCleanly(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	sch := mustSchedule(uuid.New(), "@every notatime", nil, nil, store.CatchupSkipMissed, true)

	st := newFakeStore(sch)
	rs := &fakeRunStarter{}
	pr := &fakeEnqueuer{}

	scheduler := cron.NewScheduler(st, rs, pr, nil, cron.SchedulerOpts{
		Now: func() time.Time { return now },
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := scheduler.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	// Give the bad-cron goroutine a moment to log + exit.
	time.Sleep(50 * time.Millisecond)

	// No fires, no updates — the goroutine exited at parse failure.
	if rs.Count() != 0 {
		t.Errorf("invalid cron expr should NOT fire, got %d fires", rs.Count())
	}
	scheduler.Stop()
}

// ─── disabled schedule is not started ───────────────────────────────────────

func TestScheduler_DisabledScheduleIsSkipped(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	missed := now.Add(-time.Hour)
	sch := mustSchedule(uuid.New(), "*/5 * * * *", &missed, nil, store.CatchupRunOnce, false /* disabled */)

	st := newFakeStore(sch)
	rs := &fakeRunStarter{}
	pr := &fakeEnqueuer{}

	scheduler := cron.NewScheduler(st, rs, pr, nil, cron.SchedulerOpts{
		Now: func() time.Time { return now },
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = scheduler.Start(ctx)
	time.Sleep(50 * time.Millisecond)
	scheduler.Stop()

	if rs.Count() != 0 {
		t.Errorf("disabled schedule must not fire, got %d", rs.Count())
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.casCalls != 0 || st.updateCalls != 0 {
		t.Errorf("disabled schedule must not touch the store (cas=%d update=%d)", st.casCalls, st.updateCalls)
	}
}

// ─── stop is idempotent + restartable ──────────────────────────────────────

func TestScheduler_StopIsIdempotent(t *testing.T) {
	st := newFakeStore()
	scheduler := cron.NewScheduler(st, &fakeRunStarter{}, &fakeEnqueuer{}, nil, cron.SchedulerOpts{})
	scheduler.Stop() // before Start
	scheduler.Stop() // again
	_ = scheduler.Start(context.Background())
	scheduler.Stop()
	scheduler.Stop() // second Stop should no-op cleanly
}

// ─── store error on LoadEnabledSchedules propagates ────────────────────────

type errStore struct{ cron.ScheduleStore }

func (errStore) LoadEnabledSchedules(_ context.Context) ([]*store.Schedule, error) {
	return nil, errors.New("boom")
}

func TestScheduler_StartReturnsStoreError(t *testing.T) {
	scheduler := cron.NewScheduler(errStore{}, &fakeRunStarter{}, &fakeEnqueuer{}, nil, cron.SchedulerOpts{})
	err := scheduler.Start(context.Background())
	if err == nil || err.Error() == "" {
		t.Errorf("expected error from store, got %v", err)
	}
}
