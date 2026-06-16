package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/helmsman/helmsman/internal/store"
)

// EnvHealthAddr lets ops override the health-check listen address.
// docker-compose's healthcheck probes it via wget --spider.
const EnvHealthAddr = "WORKER_HEALTH_ADDR"

const defaultHealthAddr = ":8090"

// healthServer is a tiny HTTP server exposing `/health` (200 ok / 503
// degraded). Spun up in a goroutine by the worker `run` function;
// shut down when the parent context is cancelled.
type healthServer struct {
	rdb   *redis.Client
	store *store.Store
	srv   *http.Server
}

func startHealthServer(ctx context.Context, s *store.Store, rdb *redis.Client, logger *slog.Logger) *healthServer {
	addr := healthAddrFromEnvOrDefault()
	h := &healthServer{rdb: rdb, store: s}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.handleHealth)
	// Sprint 11 / S11-07: Prometheus scrape target on the same listener.
	// Exposes default Go/process metrics (→ `up{job="worker"}`) plus the
	// helmsman_dlq_depth gauge fed by startDLQDepthUpdater.
	mux.Handle("/metrics", promhttp.Handler())
	h.srv = &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 2 * time.Second,
	}
	go func() {
		logger.Info("health server listening", "addr", addr)
		if err := h.srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health server exited", "error", err.Error())
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = h.srv.Shutdown(shutdownCtx)
	}()
	return h
}

// handleHealth returns 200 + JSON body when both Postgres + Redis
// respond to a fast ping; 503 + reasons otherwise.
func (h *healthServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 1*time.Second)
	defer cancel()

	status := map[string]string{"postgres": "ok", "redis": "ok"}
	degraded := false

	if db := h.store.DB(); db != nil {
		if err := db.PingContext(ctx); err != nil {
			status["postgres"] = err.Error()
			degraded = true
		}
	} else {
		status["postgres"] = "no db handle"
		degraded = true
	}

	if err := h.rdb.Ping(ctx).Err(); err != nil {
		status["redis"] = err.Error()
		degraded = true
	}

	w.Header().Set("Content-Type", "application/json")
	if degraded {
		w.WriteHeader(http.StatusServiceUnavailable)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_ = json.NewEncoder(w).Encode(status)
}

// healthAddrFromEnvOrDefault is exported via test helpers so unit
// tests can verify env-override behavior.
func healthAddrFromEnvOrDefault() string {
	if v := os.Getenv(EnvHealthAddr); v != "" {
		return v
	}
	return defaultHealthAddr
}
