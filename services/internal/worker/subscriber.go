package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// ChannelRunCancel is the redis pub/sub channel the gateway publishes
// run cancellations on (gateway emits `<run_uuid>` as the message
// body; workers subscribe on every replica).
//
// Stability: this string is part of the Gateway↔Worker contract.
// Renaming it requires a coordinated deploy.
const ChannelRunCancel = "helmsman:run:cancel"

// SubscribeRunCancels runs the redis SUBSCRIBE loop until ctx is
// cancelled, calling c.CancelRun for every well-formed UUID message
// it receives. Returns only when ctx is done or pubsub closes.
//
// The caller (cmd/worker/main.go) launches this in a goroutine. A
// transient redis blip (network glitch, redis restart) is logged
// and retried via go-redis's built-in reconnect.
func SubscribeRunCancels(ctx context.Context, rdb *redis.Client, c *Canceller, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	ps := rdb.Subscribe(ctx, ChannelRunCancel)
	defer ps.Close() //nolint:errcheck // best-effort close

	// Block until SUBSCRIBE is confirmed so we don't miss the first
	// message via a race with the gateway.
	if _, err := ps.Receive(ctx); err != nil {
		if ctx.Err() != nil {
			return
		}
		logger.Error("subscribe handshake failed", "channel", ChannelRunCancel, "error", err.Error())
		return
	}
	ch := ps.Channel()
	logger.Info("run-cancel subscriber ready", "channel", ChannelRunCancel)

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				if ctx.Err() != nil {
					return
				}
				logger.Warn("run-cancel pubsub channel closed unexpectedly")
				return
			}
			handleCancelMessage(msg.Payload, c, logger)
		}
	}
}

// handleCancelMessage parses the payload and dispatches to the
// canceller. Bad payloads are logged + dropped — never crash the
// subscriber loop.
func handleCancelMessage(payload string, c *Canceller, logger *slog.Logger) {
	payload = strings.TrimSpace(payload)
	runID, err := uuid.Parse(payload)
	if err != nil {
		logger.Warn("run-cancel: malformed payload (ignored)",
			"payload", payload, "error", err.Error())
		return
	}
	c.CancelRun(runID)
	logger.Info("run-cancel received", "run_id", runID.String())
}

// PublishRunCancel publishes a cancellation request for runID.
// Returns the number of subscribers reached (best-effort signal;
// 0 doesn't mean failure — workers can be slow to subscribe at boot).
//
// Used by the gateway after it transitions runs.status →
// `cancelling` in Postgres. Splitting the responsibility this way
// keeps the gateway lean (no need to track per-worker liveness) and
// lets the workers be the single source of "is this run actively
// being cancelled" truth.
func PublishRunCancel(ctx context.Context, rdb *redis.Client, runID uuid.UUID) (int64, error) {
	if runID == uuid.Nil {
		return 0, errors.New("worker.PublishRunCancel: nil runID")
	}
	n, err := rdb.Publish(ctx, ChannelRunCancel, runID.String()).Result()
	if err != nil {
		return 0, fmt.Errorf("publish run cancel: %w", err)
	}
	return n, nil
}
