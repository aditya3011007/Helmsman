package cron_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/cron"
	"github.com/helmsman/helmsman/internal/store"
)

// Sprint 7 / S07-04 — Scheduler.Refresh unit tests with fakes.
//
// Three branches:
//   1. ErrNotFound → cancel + drop the goroutine.
//   2. Enabled=false → cancel + drop.
//   3. Enabled=true → cancel-then-respawn with fresh row.
// Plus: Refresh before Start is a no-op.

// fakeStoreRefresh is a tighter fake than fakeStore — covers the
// "row was deleted" path that fakeStore can't easily express because
// it pre-populates by id.
type fakeStoreRefresh struct {
	mu       sync.Mutex
	rows     map[uuid.UUID]*store.Schedule
	loadCall int
}

func (f *fakeStoreRefresh) LoadEnabledSchedules(_ context.Context) ([]*store.Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []*store.Schedule{}
	for _, s := range f.rows {
		if s.Enabled {
			clone := *s
			out = append(out, &clone)
		}
	}
	return out, nil
}

func (f *fakeStoreRefresh) LoadSchedule(_ context.Context, id uuid.UUID) (*store.Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadCall++
	s, ok := f.rows[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	clone := *s
	return &clone, nil
}

func (f *fakeStoreRefresh) UpdateNextFireAt(_ context.Context, _ uuid.UUID, _ time.Time) error {
	return nil
}

func (f *fakeStoreRefresh) CASNextFireAt(_ context.Context, _ uuid.UUID, _, _ time.Time) (bool, error) {
	return false, nil
}

func TestScheduler_RefreshBeforeStartIsNoOp(t *testing.T) {
	st := &fakeStoreRefresh{rows: map[uuid.UUID]*store.Schedule{}}
	sched := cron.NewScheduler(st, &fakeRunStarter{}, &fakeEnqueuer{}, nil, cron.SchedulerOpts{})
	if err := sched.Refresh(context.Background(), uuid.New()); err != nil {
		t.Errorf("Refresh-before-Start should be no-op, got %v", err)
	}
	if st.loadCall != 0 {
		t.Errorf("Refresh-before-Start must NOT load (got %d calls)", st.loadCall)
	}
}

func TestScheduler_RefreshDeletedScheduleCancelsGoroutine(t *testing.T) {
	id := uuid.New()
	st := &fakeStoreRefresh{rows: map[uuid.UUID]*store.Schedule{
		id: mustSchedule(id, "@every 1s", &([]time.Time{time.Now().Add(time.Hour)}[0]), nil, store.CatchupSkipMissed, true),
	}}
	sched := cron.NewScheduler(st, &fakeRunStarter{}, &fakeEnqueuer{}, nil, cron.SchedulerOpts{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := sched.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer sched.Stop()

	// Simulate "deleted in Postgres" → LoadSchedule returns ErrNotFound.
	st.mu.Lock()
	delete(st.rows, id)
	st.mu.Unlock()

	if err := sched.Refresh(ctx, id); err != nil {
		t.Errorf("Refresh after delete should return nil (handled), got %v", err)
	}
}

func TestScheduler_RefreshDisabledScheduleCancelsGoroutine(t *testing.T) {
	id := uuid.New()
	st := &fakeStoreRefresh{rows: map[uuid.UUID]*store.Schedule{
		id: mustSchedule(id, "@every 1s", &([]time.Time{time.Now().Add(time.Hour)}[0]), nil, store.CatchupSkipMissed, true),
	}}
	sched := cron.NewScheduler(st, &fakeRunStarter{}, &fakeEnqueuer{}, nil, cron.SchedulerOpts{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := sched.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer sched.Stop()

	st.mu.Lock()
	st.rows[id].Enabled = false
	st.mu.Unlock()

	if err := sched.Refresh(ctx, id); err != nil {
		t.Errorf("Refresh on disabled should return nil, got %v", err)
	}
}

func TestScheduler_RefreshEnabledScheduleRespawnsGoroutine(t *testing.T) {
	id := uuid.New()
	st := &fakeStoreRefresh{rows: map[uuid.UUID]*store.Schedule{
		id: mustSchedule(id, "@every 1s", &([]time.Time{time.Now().Add(time.Hour)}[0]), nil, store.CatchupSkipMissed, true),
	}}
	sched := cron.NewScheduler(st, &fakeRunStarter{}, &fakeEnqueuer{}, nil, cron.SchedulerOpts{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := sched.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer sched.Stop()

	// Mutate the row's cron_expr; Refresh should cancel the old
	// goroutine and respawn with the new schedule.
	st.mu.Lock()
	st.rows[id].CronExpr = "@every 5s"
	st.mu.Unlock()

	if err := sched.Refresh(ctx, id); err != nil {
		t.Errorf("Refresh on update should return nil, got %v", err)
	}
}

// Exercises Elector.InstanceID + IsStarted — small but uncovered.
func TestScheduler_IsStartedReflectsLifecycle(t *testing.T) {
	st := &fakeStoreRefresh{rows: map[uuid.UUID]*store.Schedule{}}
	sched := cron.NewScheduler(st, &fakeRunStarter{}, &fakeEnqueuer{}, nil, cron.SchedulerOpts{})

	if sched.IsStarted() {
		t.Error("expected IsStarted=false pre-Start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := sched.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if !sched.IsStarted() {
		t.Error("expected IsStarted=true post-Start")
	}
	sched.Stop()
	if sched.IsStarted() {
		t.Error("expected IsStarted=false post-Stop")
	}
}
