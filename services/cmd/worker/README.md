# Helmsman worker

The worker is the Go binary that pulls node jobs from the Redis
Streams consumer group, executes them against the shared
`exec.Registry`, persists the per-node result to Postgres, and drives
the dispatcher's join semantics. Multiple workers run concurrently as
peers behind the same consumer group — `docker compose` runs three
replicas by default (S05-06).

## Status — Sprint 5 ✅

Pulls from `helmsman:jobs` (consumer group `helmsman:workers`), executes
nodes via the shared `exec.Registry`, persists results, drives the
dispatcher's join semantics (`OnNodeSuccess` / `OnNodeFailure`),
re-enqueues transient failures up to `JOB_MAX_ATTEMPTS` (default 3),
and DLQs permanent + max-attempts failures.

```bash
$ DATABASE_URL='postgresql://...' \
  REDIS_URL='redis://localhost:6380/0' \
  ./bin/worker --consumer-id worker-1 --concurrency 4
time=... level=INFO msg="health server listening" addr=:8090 role=health
time=... level=INFO msg="worker ready" consumer_id=worker-1 concurrency=4 \
   stream=helmsman:jobs group=helmsman:workers
^C
time=... level=INFO msg="worker shutting down — draining in-flight jobs"
time=... level=INFO msg="worker stopped"
```

## Layout

Per ADR-013 the worker shares the services/ Go module with the engine.
The binary's source + operational artifacts live under
`services/cmd/worker/`; shared code lives at `services/internal/`.

```
services/                          # Go module: github.com/helmsman/helmsman
└── cmd/
    └── worker/                    # this binary
        ├── main.go                # parseFlags / run / newLogger
        ├── main_test.go
        ├── Dockerfile
        ├── Dockerfile.dockerignore
        └── README.md              # this file
```

## Flags

| Flag             | Default                                       | Notes                                     |
| ---------------- | --------------------------------------------- | ----------------------------------------- |
| `--consumer-id`  | `$WORKER_CONSUMER_ID`, else hostname          | Must be stable across restarts so PEL recovery (XAUTOCLAIM) can reattribute crashed in-flight jobs. |
| `--concurrency`  | `4`                                           | Worker goroutines per process (consumed by the S05-05 loop). |
| `--version`      |                                               | Print ldflags-injected version banner.    |
| `--help`         |                                               | Show usage.                               |

## Environment variables

| Variable                  | Purpose                                                    | Default  |
| ------------------------- | ---------------------------------------------------------- | -------- |
| `DATABASE_URL`             | Postgres DSN (libpq URL). Required.                                                       | _unset_  |
| `REDIS_URL`                | Redis DSN. Required.                                                                      | _unset_  |
| `WORKER_CONSUMER_ID`       | Fallback consumer id when `--consumer-id` is empty.                                       | hostname |
| `JOB_RECLAIM_AFTER_MS`     | XAUTOCLAIM idle threshold for PEL recovery (ADR-014).                                     | `60000`  |
| `JOB_MAX_ATTEMPTS`         | Retries-per-(run,node) cap before DLQ. Per-node `config.retry.maxAttempts` overrides.     | `3`      |
| `JOB_BASE_DELAY_MS`        | Sprint 6 / ADR-018 exponential-backoff base. Curve: `min(max, base*2^(attempt-1))*jitter`. | `1000`   |
| `JOB_MAX_DELAY_MS`         | Backoff cap (wall-clock ceiling on the JITTERED output).                                  | `60000`  |
| `JOB_JITTER_MIN`           | Lower bound of the jitter window. `min == max` disables jitter.                           | `0.5`    |
| `JOB_JITTER_MAX`           | Upper bound of the jitter window.                                                         | `1.5`    |
| `JOB_SCHEDULER_INTERVAL_MS`| How often the delayed-job ZSET drainer ticks (ADR-018 scheduler).                         | `200`    |
| `JOB_SCHEDULER_BATCH`      | Max members the Lua drain script promotes per tick.                                       | `64`     |
| `WORKER_HEALTH_ADDR`       | `/health` listen address (docker compose healthcheck).                                    | `:8090`  |
| `ENGINE_LOG_FORMAT`        | `json` → slog JSON handler; anything else → text.                                         | `text`   |

## Build & run

```bash
make -C services build-worker   # → services/bin/worker
./services/bin/worker --help
make -C services test-unit
```

## Docker

The worker is a long-running service in `docker-compose.yml` — three
replicas by default (override with `WORKER_REPLICAS` env or
`--scale worker=N`):

```bash
docker compose up -d                  # boots 3 worker replicas + the rest of the stack
docker compose ps                     # helmsman-worker-1 / -2 / -3 visible
docker compose logs -f worker         # tail logs across replicas
docker compose up -d --scale worker=5 # scale to 5 at runtime
```

Healthcheck targets the embedded `/health` endpoint (Postgres + Redis
ping); compose marks the container healthy / unhealthy accordingly.

## How it relates to the engine

```
┌──────────────┐     XADD     ┌────────────────┐
│ engine run   │ ───────────▶ │ helmsman:jobs  │
│ (dispatcher) │              └────────────────┘
└──────────────┘                       │ XREADGROUP
                                       ▼
                              ┌────────────────┐
                              │ worker (× N)   │
                              │  - load DAG    │
                              │  - resolve     │
                              │  - exec        │
                              │  - persist     │
                              │  - on-success  │ ─── Lua decr_parents (ADR-015)
                              │  - on-failure  │ ─── mark skipped + finalize
                              │  - XACK        │
                              └────────────────┘
                                       │ XADD on failure-with-perm
                                       ▼
                              ┌────────────────┐
                              │ helmsman:jobs:dlq
                              └────────────────┘
```

The engine CLI creates the run skeleton, the dispatcher enqueues root
nodes, and then the engine CLI **polls Postgres** for terminal status
while workers do the actual execution.
