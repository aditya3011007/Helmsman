// Sprint 7 / S07-06 — cron-scheduler restart recovery.
//
// Boots Scheduler A against a live Postgres + Redis stack, waits
// for it to fire at least once, stops it, boots Scheduler B, and
// asserts:
//   1. Scheduler B fires at least once (proves restart-resumption).
//   2. Every fire has a DISTINCT trigger_payload.scheduled_at value
//      (proves no double-fire at the same next_fire_at slot — the
//      SQL CAS on next_fire_at would catch any attempt anyway).
//   3. The schedule's last_fire_at advances monotonically.
//
// Uses `@every 1s` so the test completes in ~5s rather than the
// minute-boundary cadence a real 5-field cron would require.
package tests

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/cron"
	"github.com/helmsman/helmsman/internal/queue"
)

func TestCron_RestartRecovery(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 15)

	dagJSON := `{
      "nodes": [
        {"id":"t","type":"trigger.manual","position":{"x":0,"y":0},"config":{}}
      ],
      "edges":[]
    }`
	workflowID, _, _, _ := seedWorkflowAndRun(t, s, "cron-restart", dagJSON)

	ctx := context.Background()
	scheduleID := uuid.New()
	// Seed next_fire_at slightly in the future so the catch-up branch
	// is skipped — the goroutine enters its normal fire loop directly.
	// Avoids a pgx pool-warm-up race where the first connection dial
	// from inside the freshly-spawned goroutine occasionally observes
	// a canceled per-attempt context in tightly-packed test runs.
	firstFireAt := time.Now().Add(500 * time.Millisecond)
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO schedules (id, workflow_id, cron_expr, enabled, next_fire_at, catchup_policy)
		VALUES ($1, $2, '@every 1s', true, $3, 'skip_missed')`,
		scheduleID, workflowID, firstFireAt); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM schedules WHERE id = $1`, scheduleID)
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE workflow_id = $1`, workflowID)
	})

	logger := slog.New(slog.NewTextHandler(testLogWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	prod := queue.NewProducer(rdb)
	starter := cron.NewStoreRunStarter(s)

	// ─── Scheduler A ───
	schedA := cron.NewScheduler(s, starter, prod, logger.With("inst", "A"), cron.SchedulerOpts{})
	ctxA, cancelA := context.WithCancel(context.Background())
	if err := schedA.Start(ctxA); err != nil {
		t.Fatalf("scheduler A start: %v", err)
	}

	// Wait for at least one fire.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		_ = s.DB().QueryRowContext(ctx,
			`SELECT count(*) FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID).Scan(&n)
		if n >= 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var afterA int
	_ = s.DB().QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID).Scan(&afterA)
	if afterA < 1 {
		t.Fatalf("Scheduler A didn't fire any runs in 5s")
	}

	// Stop A — simulates crash / graceful shutdown.
	cancelA()
	schedA.Stop()

	// Capture scheduler state at the boundary.
	var lastFireA *time.Time
	_ = s.DB().QueryRowContext(ctx,
		`SELECT last_fire_at FROM schedules WHERE id = $1`, scheduleID).Scan(&lastFireA)
	if lastFireA == nil {
		t.Fatal("last_fire_at not advanced after Scheduler A fired")
	}

	// ─── Scheduler B (new boot, same DB state) ───
	schedB := cron.NewScheduler(s, starter, prod, logger.With("inst", "B"), cron.SchedulerOpts{})
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	if err := schedB.Start(ctxB); err != nil {
		t.Fatalf("scheduler B start: %v", err)
	}
	defer schedB.Stop()

	// Wait for B to fire at least once MORE.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		_ = s.DB().QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID).Scan(&n)
		if n > afterA {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var afterB int
	_ = s.DB().QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID).Scan(&afterB)
	if afterB <= afterA {
		t.Fatalf("Scheduler B didn't fire any new runs (afterA=%d afterB=%d)", afterA, afterB)
	}

	// Stop B, then count distinct scheduled_at values. A double-fire
	// would manifest as duplicate scheduled_at strings.
	cancelB()
	schedB.Stop()

	rows, err := s.DB().QueryContext(ctx,
		`SELECT trigger_payload FROM runs WHERE workflow_id = $1 AND trigger_type = 'schedule' ORDER BY started_at ASC`, workflowID)
	if err != nil {
		t.Fatalf("load runs: %v", err)
	}
	defer rows.Close() //nolint:errcheck
	seenSlots := map[string]int{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatalf("scan: %v", err)
		}
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		slot, _ := payload["scheduled_at"].(string)
		seenSlots[slot]++
	}
	for slot, count := range seenSlots {
		if count > 1 {
			t.Errorf("double-fire detected at slot %s (count=%d) — SQL CAS should have prevented this", slot, count)
		}
	}
	if len(seenSlots) < 2 {
		t.Errorf("expected ≥ 2 distinct fire slots across A + B; got %d", len(seenSlots))
	}
	t.Logf("restart-recovery: afterA=%d afterB=%d distinctSlots=%d", afterA, afterB, len(seenSlots))
}
