package cron_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/cron"
)

// Sprint 7 / S07-03 — Elector unit tests against miniredis.
//
// miniredis supports SET ... NX PX + PEXPIRE + DEL + EVAL (gopher-lua
// backend) which is everything the Elector touches. The lease TTLs are
// real time-of-day in miniredis 2.x, so we use short test TTLs (250ms
// lease, 75ms renew, 100ms candidate) to keep the suite fast without
// fighting timing.

func newElector(t *testing.T, rdb *redis.Client, instanceID string) *cron.Elector {
	t.Helper()
	return cron.NewElector(rdb, slog.New(slog.NewTextHandler(testWriter{t: t}, nil)),
		cron.ElectorOpts{
			LeaseTTL:          250 * time.Millisecond,
			RenewInterval:     75 * time.Millisecond,
			CandidateInterval: 100 * time.Millisecond,
			InstanceID:        instanceID,
		})
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) { w.t.Log(string(p)); return len(p), nil }

func newMiniredisClient(t *testing.T) (*redis.Client, *miniredis.Miniredis) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	t.Cleanup(mr.Close)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb, mr
}

// waitFor polls fn until it returns true or the deadline elapses.
// Returns whether fn was satisfied. Short interval keeps tests
// responsive without burning CPU.
func waitFor(timeout time.Duration, fn func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fn()
}

// Sprint 7 / S07-07 — Elector.InstanceID is exposed for telemetry +
// /health; exercise it so coverage reflects the surface.
func TestElector_InstanceIDReturnsConstructorValue(t *testing.T) {
	rdb, _ := newMiniredisClient(t)
	e := newElector(t, rdb, "node-id-exposed")
	if got := e.InstanceID(); got != "node-id-exposed" {
		t.Errorf("InstanceID = %q, want node-id-exposed", got)
	}
}

func TestElector_AcquiresLeaseFromEmpty(t *testing.T) {
	rdb, mr := newMiniredisClient(t)
	e := newElector(t, rdb, "node-a")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.Run(ctx)

	if !waitFor(2*time.Second, func() bool { return e.IsLeader() }) {
		t.Fatal("Elector did not become leader within 2s")
	}
	if got, _ := mr.Get(cron.LeaderKey); got != "node-a" {
		t.Errorf("lease holder: got %q, want node-a", got)
	}

	// Promotion channel emitted the transition.
	select {
	case promoted := <-e.Promotions():
		if !promoted {
			t.Errorf("first promotion = %v, want true", promoted)
		}
	case <-time.After(time.Second):
		t.Error("no promotion signal emitted within 1s")
	}
}

func TestElector_ContentionOnlyOneAcquires(t *testing.T) {
	rdb, _ := newMiniredisClient(t)
	a := newElector(t, rdb, "node-a")
	b := newElector(t, rdb, "node-b")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.Run(ctx) }()
	go func() { defer wg.Done(); b.Run(ctx) }()

	// Give both a chance to compete.
	if !waitFor(2*time.Second, func() bool { return a.IsLeader() || b.IsLeader() }) {
		t.Fatal("neither elector became leader within 2s")
	}
	// Steady-state: exactly one leader.
	time.Sleep(200 * time.Millisecond)
	if a.IsLeader() && b.IsLeader() {
		t.Error("both electors believe they're leader simultaneously (lease leak)")
	}
	if !a.IsLeader() && !b.IsLeader() {
		t.Error("no elector is leader (both lost)")
	}
}

func TestElector_LeaseLossDemotes(t *testing.T) {
	rdb, mr := newMiniredisClient(t)
	e := newElector(t, rdb, "node-a")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.Run(ctx)

	if !waitFor(2*time.Second, func() bool { return e.IsLeader() }) {
		t.Fatal("did not become leader")
	}
	// Drain the promote signal so the demote signal is observable.
	<-e.Promotions()

	// Force-evict the lease (simulates network partition + lease
	// expiry then peer acquisition).
	mr.Del(cron.LeaderKey)
	mr.Set(cron.LeaderKey, "stranger")

	// The next renew tick must observe the strange value and demote.
	if !waitFor(2*time.Second, func() bool { return !e.IsLeader() }) {
		t.Fatal("Elector did not demote within 2s of lease loss")
	}
	select {
	case promoted := <-e.Promotions():
		if promoted {
			t.Errorf("expected demote (false), got promote (true)")
		}
	case <-time.After(2 * time.Second):
		t.Error("no demote signal within 2s")
	}
}

func TestElector_ReleaseOnShutdownLetsPeerPromote(t *testing.T) {
	rdb, mr := newMiniredisClient(t)
	a := newElector(t, rdb, "node-a")

	ctxA, cancelA := context.WithCancel(context.Background())
	go a.Run(ctxA)

	if !waitFor(2*time.Second, func() bool { return a.IsLeader() }) {
		t.Fatal("A did not become leader")
	}

	// Shut down A — the deferred release should DEL the lease.
	cancelA()
	if !waitFor(2*time.Second, func() bool {
		got, _ := mr.Get(cron.LeaderKey)
		return got == ""
	}) {
		t.Error("lease still held after A shut down (release CAS didn't fire)")
	}
}

func TestElector_RenewExtendsTTL(t *testing.T) {
	rdb, mr := newMiniredisClient(t)
	e := newElector(t, rdb, "node-a")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.Run(ctx)

	if !waitFor(2*time.Second, func() bool { return e.IsLeader() }) {
		t.Fatal("did not become leader")
	}

	// Hold leadership across multiple renew ticks (75ms × ~10 = 750ms;
	// well beyond the 250ms TTL). If renew didn't extend TTL, the
	// lease would expire and IsLeader would flip to false.
	time.Sleep(800 * time.Millisecond)
	mr.FastForward(0) // no-op trigger to ensure miniredis processes
	if !e.IsLeader() {
		t.Error("lease was not renewed across 800ms — TTL expired")
	}
}
