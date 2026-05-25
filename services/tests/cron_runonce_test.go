// Sprint 7 / S07-06 — run_once catch-up policy.
//
// Verifies the ADR-021 `run_once` guarantee: exactly ONE catch-up
// fire per missed slot, NOT N catch-ups across N scheduler boots.
//
// Setup:
//   - Schedule with `0 * * * *` (top of every hour),
//     catchup_policy='run_once', next_fire_at = 30min ago,
//     last_fire_at = 90min ago. The `last_fire_at < next_fire_at`
//     check means the catch-up has NOT yet happened.
//
// Test:
//   1. Boot Scheduler → assert exactly ONE catch-up fire within 3s.
//   2. Verify next_fire_at advanced past now() (the run_once
//      step recomputes next via cron.Next(now)).
//   3. Stop scheduler.
//   4. Boot Scheduler AGAIN with the updated row state.
//   5. Assert NO additional catch-up fires (because
//      last_fire_at >= next_fire_at would still be a "future"
//      next_fire_at; the run_once step short-circuits).
package tests

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/cron"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/store"
)

func TestCron_RunOnce_FiresExactlyOnceAcrossRestarts(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 16)

	dagJSON := `{
      "nodes": [
        {"id":"t","type":"trigger.manual","position":{"x":0,"y":0},"config":{}}
      ],
      "edges":[]
    }`
	workflowID, _, _, _ := seedWorkflowAndRun(t, s, "cron-runonce", dagJSON)

	ctx := context.Background()
	scheduleID := uuid.New()

	// Seed a stale-next-fire-at schedule with run_once policy.
	missedNext := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)
	staleLast := time.Now().UTC().Add(-90 * time.Minute).Truncate(time.Second)
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO schedules (id, workflow_id, cron_expr, enabled, next_fire_at, last_fire_at, catchup_policy)
		VALUES ($1, $2, '0 * * * *', true, $3, $4, 'run_once')`,
		scheduleID, workflowID, missedNext, staleLast); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM schedules WHERE id = $1`, scheduleID)
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE workflow_id = $1`, workflowID)
	})

	logger := slog.New(slog.NewTextHandler(testLogWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	prod := queue.NewProducer(rdb)
	starter := cron.NewStoreRunStarter(s)

	// ─── Boot 1: assert exactly one catch-up run fires ───
	schedA := cron.NewScheduler(s, starter, prod, logger.With("boot", "1"), cron.SchedulerOpts{})
	ctxA, cancelA := context.WithCancel(context.Background())
	if err := schedA.Start(ctxA); err != nil {
		t.Fatalf("boot 1 start: %v", err)
	}

	// Wait up to 3s for the catch-up.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		_ = s.DB().QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID).Scan(&n)
		if n >= 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var afterBoot1 int
	_ = s.DB().QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID).Scan(&afterBoot1)
	if afterBoot1 != 1 {
		t.Fatalf("run_once boot 1 should fire exactly one catch-up, got %d", afterBoot1)
	}

	// next_fire_at must have advanced past now().
	loaded, err := s.LoadSchedule(ctx, scheduleID)
	if err != nil {
		t.Fatalf("load schedule: %v", err)
	}
	if loaded.NextFireAt == nil || loaded.NextFireAt.Before(time.Now()) {
		t.Errorf("next_fire_at = %v, want > now after run_once catch-up", loaded.NextFireAt)
	}
	// last_fire_at must have advanced to the previously-missed slot.
	if loaded.LastFireAt == nil || !loaded.LastFireAt.UTC().Equal(missedNext) {
		t.Errorf("last_fire_at = %v, want %v (the missed slot we just caught up)", loaded.LastFireAt, missedNext)
	}
	if loaded.CatchupPolicy != store.CatchupRunOnce {
		t.Errorf("catchup_policy = %q after boot 1 (expected unchanged)", loaded.CatchupPolicy)
	}

	cancelA()
	schedA.Stop()

	// ─── Boot 2: assert NO additional catch-up ───
	schedB := cron.NewScheduler(s, starter, prod, logger.With("boot", "2"), cron.SchedulerOpts{})
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	if err := schedB.Start(ctxB); err != nil {
		t.Fatalf("boot 2 start: %v", err)
	}

	// Sleep 1s — well within the 3s catch-up window for any
	// erroneous double-fire to surface. The actual `0 * * * *`
	// cron expression has its next fire on the next hour boundary,
	// so any new runs in this window would HAVE to be erroneous
	// catch-ups.
	time.Sleep(1500 * time.Millisecond)

	var afterBoot2 int
	_ = s.DB().QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID).Scan(&afterBoot2)
	if afterBoot2 != afterBoot1 {
		t.Errorf("run_once boot 2 should NOT fire a second catch-up: afterBoot1=%d afterBoot2=%d (delta=%d)",
			afterBoot1, afterBoot2, afterBoot2-afterBoot1)
	}
	cancelB()
	schedB.Stop()
	t.Logf("run_once across restarts: total=%d (expected 1 catch-up + 0 double-fires)", afterBoot2)
}
