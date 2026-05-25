package cron

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Sprint 7 / S07-04 — schedules-changed pub/sub subscriber.
//
// Whenever the gateway mutates a schedule (create / patch /
// delete) it PUBLISHes the schedule id on
// helmsman:schedules:changed. The engine subscribes here and
// calls into Scheduler.Refresh(id) to apply the change without a
// full re-scan.

// SchedulesChangedChannel matches the gateway's publish target.
// Stable string — part of the gateway↔engine contract.
const SchedulesChangedChannel = "helmsman:schedules:changed"

// RunSchedulesChangedSubscriber blocks until ctx is cancelled,
// SUBSCRIBing to SchedulesChangedChannel and invoking
// scheduler.Refresh(id) for every received message.
//
// Errors are logged + swallowed — the subscriber re-subscribes via
// the go-redis client's built-in reconnect loop, which calls our
// handler on every healthy message after recovery. A missed
// publish is not catastrophic: the gateway's row is in Postgres
// (SoT) and the scheduler's periodic full re-sync (Sprint 11+
// belt-and-suspenders) would catch up.
func RunSchedulesChangedSubscriber(ctx context.Context, rdb *redis.Client, scheduler *Scheduler, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	logger = logger.With("component", "cron-subscriber", "channel", SchedulesChangedChannel)

	pubsub := rdb.Subscribe(ctx, SchedulesChangedChannel)
	defer func() { _ = pubsub.Close() }()

	// Wait for SUBSCRIBE confirmation so Receive doesn't immediately
	// return the subscription-acknowledged message.
	if _, err := pubsub.Receive(ctx); err != nil {
		if ctx.Err() != nil {
			return
		}
		logger.Warn("initial Receive failed; subscriber exiting", "error", err.Error())
		return
	}

	ch := pubsub.Channel()
	logger.Info("subscriber listening")

	for {
		select {
		case <-ctx.Done():
			logger.Info("subscriber shutting down")
			return
		case msg, ok := <-ch:
			if !ok {
				logger.Info("pubsub channel closed; subscriber exiting")
				return
			}
			scheduleID, err := uuid.Parse(msg.Payload)
			if err != nil {
				logger.Warn("non-uuid payload on schedules:changed; ignoring", "payload", msg.Payload)
				continue
			}
			if err := scheduler.Refresh(ctx, scheduleID); err != nil && !errors.Is(err, context.Canceled) {
				logger.Warn("scheduler refresh errored", "schedule_id", scheduleID, "error", err.Error())
			}
		}
	}
}
