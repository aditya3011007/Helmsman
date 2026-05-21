package queue_test

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
)

// silentLogger discards every log line. Schedulers print at Debug, so
// even slog.LevelInfo would already eat the per-tick noise — this keeps
// CI output clean either way.
func silentLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}

// TestEnqueueAfter_ImmediatePromotionWhenDelayElapses verifies the
// scheduler picks up entries whose ready_at has passed and writes them
// onto the main stream, leaving future entries behind in the ZSET.
func TestEnqueueAfter_ImmediatePromotionWhenDelayElapses(t *testing.T) {
	rdb := requireRedis(t)
	ctx := context.Background()

	prod := queue.NewProducer(rdb)

	// EnqueueAfter's contract treats delay <= 0 as immediate (short-
	// circuits to Enqueue). To exercise the scheduler we therefore
	// always use positive delays, then sleep past them before ticking.
	//
	// Three jobs scheduled at: +5ms, +5ms, +30s.
	due1 := jobs.New(uuid.New(), "due-1", 1)
	due2 := jobs.New(uuid.New(), "due-2", 1)
	future := jobs.New(uuid.New(), "future", 1)

	if _, err := prod.EnqueueAfter(ctx, due1, 5*time.Millisecond); err != nil {
		t.Fatalf("EnqueueAfter due1: %v", err)
	}
	if _, err := prod.EnqueueAfter(ctx, due2, 5*time.Millisecond); err != nil {
		t.Fatalf("EnqueueAfter due2: %v", err)
	}
	if _, err := prod.EnqueueAfter(ctx, future, 30*time.Second); err != nil {
		t.Fatalf("EnqueueAfter future: %v", err)
	}

	// Sleep past the ready_at of the two due entries.
	time.Sleep(50 * time.Millisecond)

	sched := queue.NewScheduler(rdb, silentLogger(), queue.SchedulerOpts{})

	moved, err := sched.Tick(ctx)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if moved != 2 {
		t.Errorf("tick moved %d jobs, want 2 (due1 + due2)", moved)
	}

	// Main stream should now hold exactly the 2 due jobs.
	streamLen, err := rdb.XLen(ctx, queue.StreamJobs).Result()
	if err != nil {
		t.Fatalf("XLEN %s: %v", queue.StreamJobs, err)
	}
	if streamLen != 2 {
		t.Errorf("StreamJobs length = %d, want 2", streamLen)
	}

	// Delayed ZSET should still hold the future entry.
	zCount, err := rdb.ZCard(ctx, queue.StreamDelayed).Result()
	if err != nil {
		t.Fatalf("ZCARD %s: %v", queue.StreamDelayed, err)
	}
	if zCount != 1 {
		t.Errorf("StreamDelayed cardinality = %d, want 1 (future only)", zCount)
	}
}

// TestEnqueueAfter_NonPositiveDelayShortCircuits asserts that delay <=0
// goes straight to the main stream (matches Producer.Enqueue) without
// hitting the ZSET — important because S06-05 (action.delay) and the
// processor retry branch both pass through EnqueueAfter even when the
// caller already knows the delay is zero.
func TestEnqueueAfter_NonPositiveDelayShortCircuits(t *testing.T) {
	rdb := requireRedis(t)
	ctx := context.Background()

	prod := queue.NewProducer(rdb)
	j := jobs.New(uuid.New(), "immediate", 1)
	if _, err := prod.EnqueueAfter(ctx, j, 0); err != nil {
		t.Fatalf("EnqueueAfter zero-delay: %v", err)
	}
	streamLen, _ := rdb.XLen(ctx, queue.StreamJobs).Result()
	zCount, _ := rdb.ZCard(ctx, queue.StreamDelayed).Result()
	if streamLen != 1 || zCount != 0 {
		t.Errorf("zero-delay enqueue: stream=%d zset=%d, want stream=1 zset=0",
			streamLen, zCount)
	}
}

// TestScheduler_DrainsWithinTickInterval drives a real Scheduler.Run
// goroutine and asserts a delayed job appears on the main stream
// within one tick interval of its ready_at.
func TestScheduler_DrainsWithinTickInterval(t *testing.T) {
	rdb := requireRedis(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	prod := queue.NewProducer(rdb)
	// Schedule the job 100ms in the future. With a 50ms tick interval
	// we expect it on the main stream within ~150ms of dispatch.
	j := jobs.New(uuid.New(), "future-drain", 1)
	enqueuedAt := time.Now()
	if _, err := prod.EnqueueAfter(ctx, j, 100*time.Millisecond); err != nil {
		t.Fatalf("EnqueueAfter: %v", err)
	}

	sched := queue.NewScheduler(rdb, silentLogger(), queue.SchedulerOpts{
		TickInterval: 50 * time.Millisecond,
	})
	go sched.Run(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		n, _ := rdb.XLen(ctx, queue.StreamJobs).Result()
		if n >= 1 {
			elapsed := time.Since(enqueuedAt)
			// Should land within 50ms past the 100ms ready_at — give
			// some headroom for go scheduling / network so the test
			// stays robust on CI.
			if elapsed > 400*time.Millisecond {
				t.Errorf("scheduler delivered after %s (ready_at was 100ms after enqueue)", elapsed)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("scheduler never drained the delayed job within 2s")
}

// TestScheduler_ConcurrentSchedulersDoNotDoubleEnqueue verifies the
// Lua atomicity: two parallel Scheduler instances draining the same
// ZSET should produce the same total XADD count as one instance.
func TestScheduler_ConcurrentSchedulersDoNotDoubleEnqueue(t *testing.T) {
	rdb := requireRedis(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	prod := queue.NewProducer(rdb)

	// Pre-load 20 due jobs (positive delays + sleep keeps things simple
	// vs ZADD-direct; the producer is the canonical write path here).
	const N = 20
	for i := 0; i < N; i++ {
		j := jobs.New(uuid.New(), "race", 1)
		if _, err := prod.EnqueueAfter(ctx, j, 5*time.Millisecond); err != nil {
			t.Fatalf("EnqueueAfter: %v", err)
		}
	}
	time.Sleep(50 * time.Millisecond)

	// Two schedulers, same backing client, same key.
	s1 := queue.NewScheduler(rdb, silentLogger(), queue.SchedulerOpts{BatchSize: 8})
	s2 := queue.NewScheduler(rdb, silentLogger(), queue.SchedulerOpts{BatchSize: 8})

	var moved atomic.Int64
	tick := func(s *queue.Scheduler) {
		// Each scheduler ticks until nothing left, then stops.
		for {
			n, err := s.Tick(ctx)
			if err != nil {
				return
			}
			moved.Add(int64(n))
			if n == 0 {
				return
			}
		}
	}
	done := make(chan struct{}, 2)
	go func() { tick(s1); done <- struct{}{} }()
	go func() { tick(s2); done <- struct{}{} }()
	<-done
	<-done

	if got := int(moved.Load()); got != N {
		t.Errorf("two-scheduler total drains = %d, want %d (Lua atomicity broken?)", got, N)
	}
	streamLen, _ := rdb.XLen(ctx, queue.StreamJobs).Result()
	if streamLen != int64(N) {
		t.Errorf("StreamJobs length = %d after concurrent drain, want %d", streamLen, N)
	}
}
