package queue_test

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/trace"

	"github.com/helmsman/helmsman/internal/jobs"
	"github.com/helmsman/helmsman/internal/queue"
	"github.com/helmsman/helmsman/internal/telemetry"
)

// Tests use db=1 on the Sprint-1 Redis (mapped to host:6380) to keep
// any leftover Sprint-2 gateway rate-limiter / future engine state on
// db=0 untouched. FLUSHDB at the top of each test isolates between
// runs.
const testRedisDSN = "redis://localhost:6380/1"

func requireRedis(t *testing.T) *redis.Client {
	t.Helper()
	dsn := os.Getenv(queue.EnvRedisURL)
	if dsn == "" {
		dsn = testRedisDSN
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rdb, err := queue.Open(ctx, dsn)
	if err != nil {
		t.Skipf("Redis unreachable at %s — skipping queue integration: %v", dsn, err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		t.Fatalf("flushdb: %v", err)
	}
	if err := queue.EnsureGroup(context.Background(), rdb); err != nil {
		t.Fatalf("ensure group: %v", err)
	}
	return rdb
}

// ─── Trace propagation across the Redis hop (Sprint 11 / S11-05) ─────────────

// The producer is the single site that stamps the active span's W3C
// traceparent onto every job; the worker rejoins that trace on the far side.
// This asserts the full enqueue→consume hop carries it end-to-end through Redis.
func TestEnqueue_StampsTraceParent_AcrossRedis(t *testing.T) {
	rdb := requireRedis(t)
	ctx := context.Background()

	// Wire the W3C propagator (no exporter / collector needed).
	if _, err := telemetry.Init(ctx, "queue-test", ""); err != nil {
		t.Fatalf("telemetry init: %v", err)
	}
	tid, err := trace.TraceIDFromHex("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	sid, err := trace.SpanIDFromHex("0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	spanCtx := trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    tid,
		SpanID:     sid,
		TraceFlags: trace.FlagsSampled,
	}))

	prod := queue.NewProducer(rdb)
	cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: "tp-1", BlockMs: 500})
	if err != nil {
		t.Fatalf("new consumer: %v", err)
	}

	// Enqueue WITHIN the active span — no explicit traceparent passed.
	if _, err := prod.Enqueue(spanCtx, jobs.New(uuid.New(), "n1", 1)); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	got, err := cons.Next(ctx)
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	if got == nil {
		t.Fatal("expected delivery, got nil")
	}
	if got.Job.TraceParent == "" {
		t.Fatal("consumed job is missing the producer-stamped traceparent")
	}
	if want := telemetry.TraceParentFromContext(spanCtx); got.Job.TraceParent != want {
		t.Errorf("traceparent: got %q want %q", got.Job.TraceParent, want)
	}
	// The far side recovers the SAME trace id — the worker would join this trace.
	rsc := trace.SpanContextFromContext(telemetry.ContextWithTraceParent(ctx, got.Job.TraceParent))
	if rsc.TraceID() != tid {
		t.Errorf("recovered trace id: got %s want %s", rsc.TraceID(), tid)
	}
	if err := got.Ack(ctx); err != nil {
		t.Fatalf("ack: %v", err)
	}
}

// ─── Producer + Consumer round-trip ──────────────────────────────────────────

func TestEnqueueConsumeAck_RoundTrip(t *testing.T) {
	rdb := requireRedis(t)
	ctx := context.Background()

	prod := queue.NewProducer(rdb)
	cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: "test-1", BlockMs: 500})
	if err != nil {
		t.Fatalf("new consumer: %v", err)
	}

	in := jobs.New(uuid.New(), "n1", 1)
	msgID, err := prod.Enqueue(ctx, in)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if msgID == "" {
		t.Error("expected non-empty msg id")
	}

	got, err := cons.Next(ctx)
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	if got == nil {
		t.Fatal("expected delivery, got nil")
	}
	if got.Job != in {
		t.Errorf("job round-trip: got %+v, want %+v", got.Job, in)
	}

	if err := got.Ack(ctx); err != nil {
		t.Fatalf("ack: %v", err)
	}

	// After Ack, pending count for this consumer = 0.
	pending, err := cons.PendingCount(ctx)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending != 0 {
		t.Errorf("pending after ack: got %d, want 0", pending)
	}
}

func TestNext_IdleTimeoutReturnsNilNil(t *testing.T) {
	rdb := requireRedis(t)
	cons, _ := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: "idle-1", BlockMs: 200})

	got, err := cons.Next(context.Background())
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != nil {
		t.Errorf("expected nil delivery on idle timeout, got %+v", got)
	}
}

// ─── No double-delivery across concurrent consumers ─────────────────────────

func TestConcurrentConsumers_NoDoubleDelivery(t *testing.T) {
	rdb := requireRedis(t)
	prod := queue.NewProducer(rdb)

	const N = 25
	enqueued := make(map[string]struct{}, N)
	for i := 0; i < N; i++ {
		j := jobs.New(uuid.New(), "n1", 1)
		if _, err := prod.Enqueue(context.Background(), j); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		enqueued[j.RunID.String()] = struct{}{}
	}

	var mu sync.Mutex
	seen := map[string]int{}
	var processed atomic.Int32

	const workers = 3
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			cons, err := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: id, BlockMs: 200})
			if err != nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for {
				if int(processed.Load()) >= N {
					return
				}
				d, err := cons.Next(ctx)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					continue
				}
				if d == nil {
					continue
				}
				mu.Lock()
				seen[d.Job.RunID.String()]++
				mu.Unlock()
				_ = d.Ack(ctx)
				processed.Add(1)
			}
		}("w-" + uuid.NewString()[:8])
	}
	wg.Wait()

	if len(seen) != N {
		t.Errorf("distinct jobs processed: got %d, want %d", len(seen), N)
	}
	for id, c := range seen {
		if c != 1 {
			t.Errorf("job %s processed %d times (want 1)", id, c)
		}
		if _, ok := enqueued[id]; !ok {
			t.Errorf("processed an id never enqueued: %s", id)
		}
	}
}

// ─── XAUTOCLAIM reclaim path ─────────────────────────────────────────────────

func TestReclaim_RecoversIdlePELEntry(t *testing.T) {
	rdb := requireRedis(t)
	prod := queue.NewProducer(rdb)

	// Crash-the-worker scenario: consumer A reads the message but never
	// acks. Consumer B reclaims after the idle threshold expires.
	a, _ := queue.NewConsumer(rdb, queue.ConsumerOpts{ConsumerID: "crash-a", BlockMs: 500})
	b, _ := queue.NewConsumer(rdb, queue.ConsumerOpts{
		ConsumerID: "recover-b", BlockMs: 500,
		ReclaimAfterMs: 50, // tiny threshold so the test doesn't drag
	})

	in := jobs.New(uuid.New(), "n1", 1)
	if _, err := prod.Enqueue(context.Background(), in); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	gotA, err := a.Next(context.Background())
	if err != nil || gotA == nil {
		t.Fatalf("a.Next: %v / %v", err, gotA)
	}
	// Deliberately do NOT ack — simulates crash.

	// Wait past the reclaim threshold.
	time.Sleep(80 * time.Millisecond)

	deliveries, err := b.Reclaim(context.Background())
	if err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	if len(deliveries) != 1 {
		t.Fatalf("reclaimed: got %d, want 1", len(deliveries))
	}
	if deliveries[0].Job != in {
		t.Errorf("reclaimed job: got %+v, want %+v", deliveries[0].Job, in)
	}
	if err := deliveries[0].Ack(context.Background()); err != nil {
		t.Fatalf("ack reclaimed: %v", err)
	}
}

// ─── DLQ writes ──────────────────────────────────────────────────────────────

func TestEnqueueDLQ_WritesToDLQStream(t *testing.T) {
	rdb := requireRedis(t)
	prod := queue.NewProducer(rdb)

	raw := []byte(`{"v":1,"run_id":"00000000-0000-0000-0000-000000000007","node_id":"n1","attempt":3}`)
	if _, err := prod.EnqueueDLQ(context.Background(), raw, "max attempts exceeded"); err != nil {
		t.Fatalf("enqueue dlq: %v", err)
	}

	// Read it back via XRANGE.
	msgs, err := rdb.XRange(context.Background(), queue.StreamDLQ, "-", "+").Result()
	if err != nil {
		t.Fatalf("xrange dlq: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("dlq length: got %d, want 1", len(msgs))
	}
	if msgs[0].Values["reason"] != "max attempts exceeded" {
		t.Errorf("reason: got %v", msgs[0].Values["reason"])
	}
}

// ─── Group bootstrap idempotency ─────────────────────────────────────────────

func TestEnsureGroup_IdempotentOnConcurrentBootstrap(t *testing.T) {
	rdb := requireRedis(t)
	// Already created by requireRedis. Calling again should be a no-op.
	if err := queue.EnsureGroup(context.Background(), rdb); err != nil {
		t.Errorf("ensure-group repeat: %v", err)
	}
	if err := queue.EnsureGroup(context.Background(), rdb); err != nil {
		t.Errorf("ensure-group third: %v", err)
	}
}

// ─── Open / DSN handling ─────────────────────────────────────────────────────

func TestOpen_EmptyDSNError(t *testing.T) {
	t.Setenv(queue.EnvRedisURL, "")
	_, err := queue.Open(context.Background(), "")
	if err == nil {
		t.Fatal("expected error for empty DSN")
	}
}

func TestOpen_BadDSNError(t *testing.T) {
	_, err := queue.Open(context.Background(), "not-a-redis-url")
	if err == nil {
		t.Fatal("expected error for malformed DSN")
	}
}
