package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Sprint 7 / S07-03 — schedules query layer for the cron scheduler.
//
// The scheduler reads enabled schedules at startup + on pub/sub
// refresh, fires via SQL CAS on next_fire_at (the correctness
// guarantee from ADR-022), and records last_fire_at after each fire.
//
// The catch-up policy ('skip_missed' default; 'run_once' opt-in per
// ADR-021) is stored alongside.

// Catch-up policies (mirror schedules.catchup_policy CHECK constraint).
const (
	CatchupSkipMissed = "skip_missed"
	CatchupRunOnce    = "run_once"
)

// Schedule is one cron-driven workflow trigger.
type Schedule struct {
	ID            uuid.UUID
	WorkflowID    uuid.UUID
	CronExpr      string
	Enabled       bool
	NextFireAt    *time.Time
	LastFireAt    *time.Time
	CatchupPolicy string // CatchupSkipMissed / CatchupRunOnce
}

// LoadEnabledSchedules returns every schedule with enabled=true.
// Called at cron-leader promotion + on schedules:changed pub/sub
// notifications (which trigger a single-schedule re-load via
// LoadSchedule, not a full re-scan; this method is the warm-cache
// builder).
func (s *Store) LoadEnabledSchedules(ctx context.Context) ([]*Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, workflow_id, cron_expr, enabled,
		       next_fire_at, last_fire_at, catchup_policy
		  FROM schedules
		 WHERE enabled = true`)
	if err != nil {
		return nil, fmt.Errorf("store: list schedules: %w", err)
	}
	defer rows.Close() //nolint:errcheck

	var out []*Schedule
	for rows.Next() {
		sch := &Schedule{}
		if err := rows.Scan(
			&sch.ID, &sch.WorkflowID, &sch.CronExpr, &sch.Enabled,
			&sch.NextFireAt, &sch.LastFireAt, &sch.CatchupPolicy,
		); err != nil {
			return nil, fmt.Errorf("store: scan schedule: %w", err)
		}
		out = append(out, sch)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iter schedules: %w", err)
	}
	return out, nil
}

// LoadSchedule fetches one schedule by id regardless of enabled
// state — the scheduler uses this to refresh a single row on a
// schedules:changed notification. Returns ErrNotFound when the row
// doesn't exist (the schedule was deleted; the scheduler then drops
// its in-process state for that id).
func (s *Store) LoadSchedule(ctx context.Context, id uuid.UUID) (*Schedule, error) {
	sch := &Schedule{}
	err := s.db.QueryRowContext(ctx, `
		SELECT id, workflow_id, cron_expr, enabled,
		       next_fire_at, last_fire_at, catchup_policy
		  FROM schedules
		 WHERE id = $1`, id).Scan(
		&sch.ID, &sch.WorkflowID, &sch.CronExpr, &sch.Enabled,
		&sch.NextFireAt, &sch.LastFireAt, &sch.CatchupPolicy,
	)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("store: load schedule %s: %w", id, err)
	}
	return sch, nil
}

// UpdateNextFireAt is the warm-state update issued at scheduler
// boot when applying the catch-up policy. It unconditionally sets
// next_fire_at — used when there's no concurrent fire to race
// against (the row was just loaded for catch-up bookkeeping).
//
// For the fire path itself, callers MUST use CASNextFireAt instead
// (it's the SQL CAS that makes split-brain races safe per ADR-022).
func (s *Store) UpdateNextFireAt(ctx context.Context, id uuid.UUID, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE schedules
		   SET next_fire_at = $2
		 WHERE id = $1`, id, next)
	if err != nil {
		return fmt.Errorf("store: update next_fire_at %s: %w", id, err)
	}
	return nil
}

// CASNextFireAt is the unforgeable correctness guarantee from
// ADR-022. The cron scheduler issues this UPDATE the moment a
// scheduled fire becomes due:
//
//	UPDATE schedules
//	   SET last_fire_at = $expected, next_fire_at = $new
//	 WHERE id = $id AND next_fire_at = $expected
//
// Returns true when the UPDATE affected exactly one row (this leader
// owns the fire — proceed to create the run skeleton + enqueue),
// false when zero rows were updated (a peer fired this slot first —
// silently skip; the peer's run is the authoritative one).
//
// `expected` is the scheduler's understanding of the current
// next_fire_at value at the moment it decided to fire. Postgres
// row-locking serialises concurrent UPDATEs so exactly-once-per-slot
// is guaranteed even during the brief split-brain windows the Redis
// lease allows.
func (s *Store) CASNextFireAt(
	ctx context.Context,
	id uuid.UUID,
	expected time.Time,
	newNext time.Time,
) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE schedules
		   SET last_fire_at = $2,
		       next_fire_at = $3
		 WHERE id = $1
		   AND next_fire_at = $2`,
		id, expected, newNext)
	if err != nil {
		return false, fmt.Errorf("store: cas next_fire_at %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: cas next_fire_at rows-affected: %w", err)
	}
	return n == 1, nil
}
