// Sprint 7 / S07-03 — cron Scheduler integration smoke against the
// live Postgres + Redis stack.
//
// This is the minimum proof-of-life: a schedule with `@every 2s` is
// inserted, the Scheduler is started, and within a wall-clock window
// of ~5s at least one run skeleton lands in Postgres with
// trigger_type='schedule' + a valid trigger_payload. The
// corresponding run id is RPUSH'd onto helmsman:runs:pending where
// the engine consumer (cmd/engine/serve.go) would normally drain it.
//
// Restart recovery + leader-failover + split-brain tests live in
// cron_restart_test.go / cron_split_brain_test.go (Sprint 7 / S07-06).
package tests

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/cron"
	"github.com/helmsman/helmsman/internal/queue"
)

func TestCronScheduler_FiresScheduledRunEndToEnd(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 14)

	// Seed a workflow whose DAG is a trivial 1-node noop. We don't
	// need a worker fleet here — the assertion is that the
	// scheduler fires (creates the run row + RPUSHes), not that the
	// worker executes. Worker execution path is covered by
	// webhook_trigger_test.go (S07-02 integration).
	dagJSON := `{
      "nodes": [
        {"id":"t","type":"trigger.manual","position":{"x":0,"y":0},"config":{}}
      ],
      "edges":[]
    }`
	workflowID, _, _, _ := seedWorkflowAndRun(t, s, "cron-e2e", dagJSON)

	// Insert the schedule directly via SQL so we control the cron
	// expression precisely. `@every 1s` fires once per second; we
	// wait up to 6s for at least one fire.
	ctx := context.Background()
	scheduleID := uuid.New()
	now := time.Now()
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO schedules (id, workflow_id, cron_expr, enabled, next_fire_at, catchup_policy)
		VALUES ($1, $2, '@every 1s', true, $3, 'skip_missed')`,
		scheduleID, workflowID, now); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM schedules WHERE id = $1`, scheduleID)
	})

	// Boot the Scheduler against the live stack.
	logger := slog.New(slog.NewTextHandler(testLogWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	prod := queue.NewProducer(rdb)
	starter := cron.NewStoreRunStarter(s)
	scheduler := cron.NewScheduler(s, starter, prod, logger, cron.SchedulerOpts{})

	startCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := scheduler.Start(startCtx); err != nil {
		t.Fatalf("scheduler start: %v", err)
	}
	defer scheduler.Stop()

	// Wait for at least one scheduled run to appear AND for at least
	// one RPUSH to helmsman:runs:pending. Both must be observable
	// for the scheduler's contract to hold (Postgres = SoT,
	// helmsman:runs:pending = engine handoff).
	deadline := time.Now().Add(6 * time.Second)
	var firedRunID uuid.UUID
	for time.Now().Before(deadline) {
		row := s.DB().QueryRowContext(ctx, `
			SELECT id FROM runs
			 WHERE workflow_id = $1 AND trigger_type = 'schedule'
			 ORDER BY started_at DESC LIMIT 1`, workflowID)
		if err := row.Scan(&firedRunID); err == nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if firedRunID == uuid.Nil {
		t.Fatalf("no scheduled run appeared within 6s — scheduler didn't fire")
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE id = $1`, firedRunID)
	})

	// Inspect the trigger_payload — must carry the schedule_id and
	// the scheduled_at the scheduler computed.
	var payloadJSON []byte
	if err := s.DB().QueryRowContext(ctx,
		`SELECT trigger_payload FROM runs WHERE id = $1`, firedRunID).
		Scan(&payloadJSON); err != nil {
		t.Fatalf("load trigger_payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(payloadJSON, &payload); err != nil {
		t.Fatalf("unmarshal trigger_payload: %v (raw=%q)", err, string(payloadJSON))
	}
	if payload["schedule_id"] != scheduleID.String() {
		t.Errorf("trigger_payload.schedule_id = %v, want %s", payload["schedule_id"], scheduleID)
	}
	if payload["cron_expr"] != "@every 1s" {
		t.Errorf("trigger_payload.cron_expr = %v, want @every 1s", payload["cron_expr"])
	}
	if _, ok := payload["scheduled_at"].(string); !ok {
		t.Errorf("trigger_payload.scheduled_at missing or non-string: %v", payload["scheduled_at"])
	}

	// Assert the run_id appears on helmsman:runs:pending. The list
	// MIGHT have multiple entries if the scheduler fired again
	// before we checked, so search rather than equality-compare.
	pendingList, err := rdb.LRange(ctx, queue.RunsPendingList, 0, -1).Result()
	if err != nil {
		t.Fatalf("lrange helmsman:runs:pending: %v", err)
	}
	found := false
	for _, v := range pendingList {
		if v == firedRunID.String() {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("run %s not on helmsman:runs:pending (got %v) — RPUSH may have failed",
			firedRunID, pendingList)
	}

	// schedules.last_fire_at must have advanced past the seeded
	// next_fire_at value — proves the SQL CAS path executed.
	var lastFireAt *time.Time
	if err := s.DB().QueryRowContext(ctx,
		`SELECT last_fire_at FROM schedules WHERE id = $1`, scheduleID).
		Scan(&lastFireAt); err != nil {
		t.Fatalf("load schedule: %v", err)
	}
	if lastFireAt == nil || lastFireAt.Before(now.Add(-time.Millisecond)) {
		t.Errorf("schedules.last_fire_at not advanced; got %v (want > %v)", lastFireAt, now)
	}

	// Best-effort cleanup of any extra runs the @every 1s schedule
	// fired during the test (so subsequent test runs against the
	// same DB don't accumulate).
	if _, err := s.DB().ExecContext(context.Background(),
		`DELETE FROM runs WHERE workflow_id = $1`, workflowID); err != nil {
		t.Logf("cleanup runs: %v (non-fatal)", err)
	}
	if _, err := rdb.Del(context.Background(), queue.RunsPendingList).Result(); err != nil && err != redis.Nil {
		t.Logf("cleanup pending list: %v (non-fatal)", err)
	}
}

type testLogWriter struct{ t *testing.T }

func (w testLogWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
