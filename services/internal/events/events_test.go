package events_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/events"
)

func TestFormatTime(t *testing.T) {
	if got := events.FormatTime(nil); got != nil {
		t.Errorf("nil time: got %v, want nil", *got)
	}
	ts := time.Date(2026, 6, 9, 12, 0, 0, 0, time.UTC)
	got := events.FormatTime(&ts)
	if got == nil {
		t.Fatal("non-nil time formatted to nil")
	}
	if *got != "2026-06-09T12:00:00Z" {
		t.Errorf("formatted: got %q", *got)
	}
}

// redisDSN resolves the test redis URL, defaulting to the compose-mapped
// host port. Tests skip when redis is unreachable (mirrors the store
// integration-test convention).
func redisDSN() string {
	if v := os.Getenv("REDIS_URL"); v != "" {
		return v
	}
	return "redis://localhost:6379/0"
}

func requireRedis(t *testing.T) *redis.Client {
	t.Helper()
	opt, err := redis.ParseURL(redisDSN())
	if err != nil {
		t.Fatalf("parse redis url: %v", err)
	}
	rdb := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Skipf("redis unreachable at %s — skipping events integration: %v", redisDSN(), err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

// TestRedisSink_PublishNodeRoundTrip publishes a NodeEvent and asserts a
// subscriber on ChannelRunEvents receives the JSON envelope with kind +
// ts stamped and the domain fields intact.
func TestRedisSink_PublishNodeRoundTrip(t *testing.T) {
	rdb := requireRedis(t)
	sub := requireRedis(t)

	ps := sub.Subscribe(context.Background(), events.ChannelRunEvents)
	defer ps.Close()
	// Wait for the subscription to be live so we don't race the publish.
	if _, err := ps.Receive(context.Background()); err != nil {
		t.Fatalf("subscribe handshake: %v", err)
	}
	ch := ps.Channel()

	// Unique run_id so a stray event from the live stack can't be mistaken
	// for ours (pub/sub is server-global).
	const runID = "11111111-1111-1111-1111-111111111111"
	sink := events.NewRedisSink(rdb, nil)
	started := "2026-06-09T12:00:00Z"
	sink.PublishNode(context.Background(), events.NodeEvent{
		RunID:     runID,
		NodeID:    "n1",
		NodeType:  "action.transform",
		Status:    "running",
		Attempt:   1,
		StartedAt: &started,
	})

	deadline := time.After(3 * time.Second)
	for {
		select {
		case msg := <-ch:
			var got events.NodeEvent
			if err := json.Unmarshal([]byte(msg.Payload), &got); err != nil {
				t.Fatalf("unmarshal payload: %v (raw=%q)", err, msg.Payload)
			}
			if got.RunID != runID {
				continue // a different run's event from the live stack; ignore
			}
			if got.Kind != "node" {
				t.Errorf("kind: got %q, want node", got.Kind)
			}
			if got.NodeID != "n1" || got.NodeType != "action.transform" {
				t.Errorf("identity: id=%q type=%q", got.NodeID, got.NodeType)
			}
			if got.Status != "running" {
				t.Errorf("status: got %q", got.Status)
			}
			if got.TS == "" {
				t.Error("ts not stamped")
			}
			if got.StartedAt == nil || *got.StartedAt != started {
				t.Errorf("started_at: got %v", got.StartedAt)
			}
			return
		case <-deadline:
			t.Fatal("timed out waiting for published node event")
		}
	}
}

// TestRedisSink_PublishRunRoundTrip mirrors the above for RunEvent.
func TestRedisSink_PublishRunRoundTrip(t *testing.T) {
	rdb := requireRedis(t)
	sub := requireRedis(t)

	ps := sub.Subscribe(context.Background(), events.ChannelRunEvents)
	defer ps.Close()
	if _, err := ps.Receive(context.Background()); err != nil {
		t.Fatalf("subscribe handshake: %v", err)
	}
	ch := ps.Channel()

	const runID = "22222222-2222-2222-2222-222222222222"
	sink := events.NewRedisSink(rdb, nil)
	sink.PublishRun(context.Background(), events.RunEvent{
		RunID:  runID,
		Status: "success",
	})

	deadline := time.After(3 * time.Second)
	for {
		select {
		case msg := <-ch:
			var got events.RunEvent
			if err := json.Unmarshal([]byte(msg.Payload), &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if got.RunID != runID {
				continue
			}
			if got.Kind != "run" {
				t.Errorf("kind: got %q, want run", got.Kind)
			}
			if got.Status != "success" {
				t.Errorf("status: got %q", got.Status)
			}
			if got.TS == "" {
				t.Error("ts not stamped")
			}
			return
		case <-deadline:
			t.Fatal("timed out waiting for published run event")
		}
	}
}
