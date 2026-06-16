package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/queue"
)

// Sprint 11 / S11-07: the worker exposes a Prometheus /metrics endpoint on its
// existing health server (:8090) so Prometheus can scrape it. This gives two
// alert signals that don't come from Tempo span metrics:
//
//   - `up{job="worker"}` — synthesised by Prometheus per scrape target →
//     worker-liveness alerts.
//   - `helmsman_dlq_depth` — the live length of the dead-letter stream
//     (XLEN helmsman:jobs:dlq), updated by a background ticker → DLQ-backlog
//     alerts. A non-zero DLQ means jobs have permanently failed.
var dlqDepth = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "helmsman_dlq_depth",
	Help: "Number of messages currently in the dead-letter stream (helmsman:jobs:dlq).",
})

// dlqDepthUpdateInterval is how often the gauge is refreshed. The DLQ is a
// slow-moving backlog, so a coarse interval keeps Redis load negligible.
const dlqDepthUpdateInterval = 15 * time.Second

// startDLQDepthUpdater polls XLEN on the DLQ stream and publishes it as the
// gauge until ctx is cancelled. Best-effort: a transient Redis error leaves the
// last value in place rather than zeroing it (which would mask a real backlog).
func startDLQDepthUpdater(ctx context.Context, rdb *redis.Client, logger *slog.Logger) {
	setOnce := func() {
		qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		n, err := rdb.XLen(qctx, queue.StreamDLQ).Result()
		if err != nil {
			logger.Debug("dlq depth refresh failed", "error", err.Error())
			return
		}
		dlqDepth.Set(float64(n))
	}
	setOnce() // publish an initial value immediately, before the first tick.

	ticker := time.NewTicker(dlqDepthUpdateInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			setOnce()
		}
	}
}
