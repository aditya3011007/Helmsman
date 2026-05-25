// Sprint 7 / S07-06 — cron leader-election + split-brain resistance.
//
// Boots two Electors against the same Redis lease and asserts:
//   1. Exactly one becomes leader (SET NX serialises the race).
//   2. Force-evicting the leader's key promotes the runner-up
//      within the candidate-poll interval.
//   3. Even when BOTH Electors briefly believe they're leader
//      (the eviction window), the SQL CAS on schedules.next_fire_at
//      ensures exactly one fire per slot — no duplicate run rows.
//
// The lease-eviction simulation is the closest in-process proxy
// we have for a real network-partition split-brain. Production
// can additionally observe lease loss when the holder's renewal
// PING times out under load.
package tests

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/cron"
	"github.com/helmsman/helmsman/internal/queue"
)

func TestCron_TwoElectors_OnlyOneIsLeader(t *testing.T) {
	pointSchemaAt(t)
	_, rdb := requireStack(t, 17)

	// Make sure no stale lease from previous tests pollutes the run.
	if err := rdb.Del(context.Background(), cron.LeaderKey).Err(); err != nil {
		t.Fatalf("del leader key: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(testLogWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelInfo}))

	makeElector := func(id string) *cron.Elector {
		return cron.NewElector(rdb, logger.With("inst", id), cron.ElectorOpts{
			LeaseTTL:          1 * time.Second,
			RenewInterval:     300 * time.Millisecond,
			CandidateInterval: 250 * time.Millisecond,
			InstanceID:        id,
		})
	}

	a := makeElector("A")
	b := makeElector("B")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	go b.Run(ctx)

	// Wait for exactly one to claim leadership.
	if !waitForBool(2*time.Second, func() bool { return a.IsLeader() || b.IsLeader() }) {
		t.Fatal("neither Elector became leader within 2s")
	}
	if a.IsLeader() && b.IsLeader() {
		t.Fatal("both Electors believe they're leader simultaneously (SET NX failed?)")
	}
	t.Logf("initial leader: a=%v b=%v", a.IsLeader(), b.IsLeader())

	// Force-evict the current leader's key (simulates Redis blip
	// or partition + reconciliation where the leader's lease
	// disappears).
	if err := rdb.Del(context.Background(), cron.LeaderKey).Err(); err != nil {
		t.Fatalf("force-evict: %v", err)
	}

	// Within the candidate-poll interval (250ms) + a renewal tick
	// for the previous leader to demote (300ms), exactly one Elector
	// should be leader again — though possibly the OTHER one.
	if !waitForBool(2*time.Second, func() bool {
		l := 0
		if a.IsLeader() {
			l++
		}
		if b.IsLeader() {
			l++
		}
		return l == 1
	}) {
		t.Fatalf("post-eviction: didn't reach exactly-one-leader steady state (a=%v b=%v)",
			a.IsLeader(), b.IsLeader())
	}
	t.Logf("post-eviction leader: a=%v b=%v", a.IsLeader(), b.IsLeader())
}

func TestCron_SplitBrain_SQLCASPreventsDoubleFire(t *testing.T) {
	pointSchemaAt(t)
	s, rdb := requireStack(t, 18)

	if err := rdb.Del(context.Background(), cron.LeaderKey).Err(); err != nil {
		t.Fatalf("del leader key: %v", err)
	}

	dagJSON := `{
      "nodes": [
        {"id":"t","type":"trigger.manual","position":{"x":0,"y":0},"config":{}}
      ],
      "edges":[]
    }`
	workflowID, _, _, _ := seedWorkflowAndRun(t, s, "cron-split-brain", dagJSON)

	ctx := context.Background()
	scheduleID := uuid.New()
	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO schedules (id, workflow_id, cron_expr, enabled, next_fire_at, catchup_policy)
		VALUES ($1, $2, '@every 1s', true, $3, 'skip_missed')`,
		scheduleID, workflowID, time.Now()); err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM schedules WHERE id = $1`, scheduleID)
		_, _ = s.DB().ExecContext(context.Background(), `DELETE FROM runs WHERE workflow_id = $1`, workflowID)
	})

	logger := slog.New(slog.NewTextHandler(testLogWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	prod := queue.NewProducer(rdb)
	starter := cron.NewStoreRunStarter(s)

	// Boot TWO Schedulers in parallel — both fire against the same
	// schedule row. The Redis lease normally prevents this in
	// production (only the leader's Scheduler is running), but a
	// split-brain window or a misconfigured operator could land
	// here. The SQL CAS on next_fire_at is the safety net.
	schedA := cron.NewScheduler(s, starter, prod, logger.With("inst", "A"), cron.SchedulerOpts{})
	schedB := cron.NewScheduler(s, starter, prod, logger.With("inst", "B"), cron.SchedulerOpts{})

	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelA()
	defer cancelB()
	if err := schedA.Start(ctxA); err != nil {
		t.Fatalf("A start: %v", err)
	}
	if err := schedB.Start(ctxB); err != nil {
		t.Fatalf("B start: %v", err)
	}
	defer schedA.Stop()
	defer schedB.Stop()

	// Let both run for ~3s; each will independently try to fire
	// every second. The SQL CAS must collapse concurrent attempts.
	time.Sleep(3500 * time.Millisecond)

	// Count fires + count distinct scheduled_at slots. They MUST be
	// equal — a double-fire would show up as duplicate slot strings.
	rows, err := s.DB().QueryContext(ctx,
		`SELECT trigger_payload->>'scheduled_at' FROM runs
		  WHERE workflow_id = $1 AND trigger_type = 'schedule'`, workflowID)
	if err != nil {
		t.Fatalf("load runs: %v", err)
	}
	defer rows.Close() //nolint:errcheck
	slotCounts := map[string]int{}
	totalRuns := 0
	for rows.Next() {
		var slot string
		if err := rows.Scan(&slot); err != nil {
			t.Fatalf("scan: %v", err)
		}
		slotCounts[slot]++
		totalRuns++
	}
	for slot, count := range slotCounts {
		if count > 1 {
			t.Errorf("DOUBLE FIRE at slot %s (count=%d) — SQL CAS failed to serialise concurrent Schedulers",
				slot, count)
		}
	}
	if totalRuns < 2 {
		t.Errorf("expected ≥ 2 fires in 3.5s; got %d", totalRuns)
	}
	t.Logf("split-brain: totalRuns=%d distinctSlots=%d (must be equal)", totalRuns, len(slotCounts))
}

// waitForBool is the existing helper but lives in cron_split_brain_test.go's
// package — duplicated to avoid importing the cron package's test helpers
// across package boundaries.
func waitForBool(timeout time.Duration, fn func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fn()
}
