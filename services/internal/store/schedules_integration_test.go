package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/store"
)

// Sprint 7 / S07-03 — schedules query layer integration tests.

// schedulesSeed inserts a fresh workflow + schedule row and returns
// the schedule. Cleans up on test end.
func schedulesSeed(t *testing.T, s *store.Store, next *time.Time, catchup string) *store.Schedule {
	t.Helper()
	ctx := context.Background()
	userID := uuid.New()
	wfID := uuid.New()
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'x')`,
		userID, "sched-"+uuid.NewString()+"@helmsman.local"); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO workflows (id, user_id, name) VALUES ($1, $2, $3)`,
		wfID, userID, "sched-test-wf"); err != nil {
		t.Fatalf("seed workflow: %v", err)
	}
	row := s.DB().QueryRowContext(ctx, `
		INSERT INTO schedules (workflow_id, cron_expr, enabled, next_fire_at, catchup_policy)
		VALUES ($1, '*/5 * * * *', true, $2, $3)
		RETURNING id`, wfID, next, catchup)
	var id uuid.UUID
	if err := row.Scan(&id); err != nil {
		t.Fatalf("insert schedule: %v", err)
	}
	sch, err := s.LoadSchedule(ctx, id)
	if err != nil {
		t.Fatalf("load schedule: %v", err)
	}
	return sch
}

func TestSchedules_LoadEnabledOnlyReturnsEnabledRows(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()
	now := time.Now()

	enabledSch := schedulesSeed(t, s, &now, store.CatchupSkipMissed)

	// Seed a disabled schedule too. It must NOT appear in the result.
	disabledID := uuid.New()
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO schedules (id, workflow_id, cron_expr, enabled, next_fire_at, catchup_policy)
		VALUES ($1, $2, '@hourly', false, $3, 'skip_missed')`,
		disabledID, enabledSch.WorkflowID, now); err != nil {
		t.Fatalf("seed disabled: %v", err)
	}

	got, err := s.LoadEnabledSchedules(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var foundEnabled, foundDisabled bool
	for _, sch := range got {
		if sch.ID == enabledSch.ID {
			foundEnabled = true
		}
		if sch.ID == disabledID {
			foundDisabled = true
		}
	}
	if !foundEnabled {
		t.Error("enabled schedule missing from LoadEnabledSchedules")
	}
	if foundDisabled {
		t.Error("disabled schedule appeared in LoadEnabledSchedules")
	}
}

func TestSchedules_LoadByIDIncludesDisabled(t *testing.T) {
	// LoadSchedule (single-row refresh) returns the row regardless of
	// enabled — the scheduler uses it to detect "this schedule was
	// disabled, drop the in-process goroutine".
	s := requireStore(t)
	ctx := context.Background()
	now := time.Now()

	sch := schedulesSeed(t, s, &now, store.CatchupSkipMissed)
	if _, err := s.DB().ExecContext(ctx, `UPDATE schedules SET enabled = false WHERE id = $1`, sch.ID); err != nil {
		t.Fatalf("disable: %v", err)
	}
	loaded, err := s.LoadSchedule(ctx, sch.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Enabled {
		t.Error("expected enabled=false after disable")
	}
}

func TestSchedules_LoadNonExistentReturnsErrNotFound(t *testing.T) {
	s := requireStore(t)
	_, err := s.LoadSchedule(context.Background(), uuid.New())
	if err != store.ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestSchedules_CASNextFireAt_HappyPath(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()
	expected := time.Now().UTC().Truncate(time.Second)
	newNext := expected.Add(5 * time.Minute)

	sch := schedulesSeed(t, s, &expected, store.CatchupSkipMissed)

	ok, err := s.CASNextFireAt(ctx, sch.ID, expected, newNext)
	if err != nil {
		t.Fatalf("cas: %v", err)
	}
	if !ok {
		t.Fatal("expected CAS to succeed on first attempt")
	}
	loaded, _ := s.LoadSchedule(ctx, sch.ID)
	if loaded.LastFireAt == nil || !loaded.LastFireAt.UTC().Equal(expected) {
		t.Errorf("last_fire_at: got %v, want %v", loaded.LastFireAt, expected)
	}
	if loaded.NextFireAt == nil || !loaded.NextFireAt.UTC().Equal(newNext) {
		t.Errorf("next_fire_at: got %v, want %v", loaded.NextFireAt, newNext)
	}
}

func TestSchedules_CASNextFireAt_LosesRaceReturnsFalse(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()
	t1 := time.Now().UTC().Truncate(time.Second)
	t2 := t1.Add(5 * time.Minute)
	t3 := t1.Add(10 * time.Minute)

	sch := schedulesSeed(t, s, &t1, store.CatchupSkipMissed)

	// First fire: peer A wins.
	okA, err := s.CASNextFireAt(ctx, sch.ID, t1, t2)
	if err != nil || !okA {
		t.Fatalf("first CAS: ok=%v err=%v", okA, err)
	}

	// Peer B races for the SAME slot (still expecting t1). Postgres
	// row was already advanced to t2 — CAS must return false.
	okB, err := s.CASNextFireAt(ctx, sch.ID, t1, t3)
	if err != nil {
		t.Fatalf("second CAS err: %v", err)
	}
	if okB {
		t.Error("expected CAS to lose race (return false) when expected != current")
	}

	// The row's next_fire_at must still be t2 (peer A's value), NOT t3.
	loaded, _ := s.LoadSchedule(ctx, sch.ID)
	if loaded.NextFireAt == nil || !loaded.NextFireAt.UTC().Equal(t2) {
		t.Errorf("next_fire_at clobbered: got %v, want %v", loaded.NextFireAt, t2)
	}
}

func TestSchedules_UpdateNextFireAt_Unconditional(t *testing.T) {
	s := requireStore(t)
	ctx := context.Background()
	t1 := time.Now().UTC().Truncate(time.Second)
	t2 := t1.Add(time.Hour)

	sch := schedulesSeed(t, s, &t1, store.CatchupSkipMissed)
	if err := s.UpdateNextFireAt(ctx, sch.ID, t2); err != nil {
		t.Fatalf("update: %v", err)
	}
	loaded, _ := s.LoadSchedule(ctx, sch.ID)
	if loaded.NextFireAt == nil || !loaded.NextFireAt.UTC().Equal(t2) {
		t.Errorf("next_fire_at: got %v, want %v", loaded.NextFireAt, t2)
	}
}
