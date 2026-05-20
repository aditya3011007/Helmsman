# Helmsman worker

The worker is the Go binary that pulls node jobs from the Redis
Streams consumer group, executes them against the shared
`exec.Registry`, persists the per-node result to Postgres, and drives
the dispatcher's join semantics. Multiple workers run concurrently as
peers behind the same consumer group — `docker compose` runs three
replicas by default (S05-06).

## Status

**Sprint 5 in progress.** S05-04 ships the binary's operational shell:
flag parsing, Postgres + Redis connection, idempotent consumer-group
bootstrap, and clean SIGINT/SIGTERM shutdown. The actual consumer loop
(`Processor.Process`) lands in S05-05.

```bash
$ DATABASE_URL='postgresql://...' \
  REDIS_URL='redis://localhost:6380/0' \
  ./bin/worker --consumer-id worker-1
time=... level=INFO msg="worker ready" consumer_id=worker-1 stream=helmsman:jobs group=helmsman:workers
^C
time=... level=INFO msg="worker shutting down"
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
| `DATABASE_URL`            | Postgres DSN (libpq URL). Required.                        | _unset_  |
| `REDIS_URL`               | Redis DSN. Required.                                       | _unset_  |
| `WORKER_CONSUMER_ID`      | Fallback consumer id when `--consumer-id` is empty.        | hostname |
| `JOB_RECLAIM_AFTER_MS`    | XAUTOCLAIM idle threshold for PEL recovery (ADR-014).      | `60000`  |
| `ENGINE_LOG_FORMAT`       | `json` → slog JSON handler; anything else → text.          | `text`   |

## Build & run

```bash
make build-worker         # → services/bin/worker (per-module Makefile target lands in S05-04)
./bin/worker --help
make test-unit            # go test ./...
```

## Docker

```bash
docker compose --profile workers build worker
docker compose --profile workers run --rm worker --help
```

(Replica count + always-on service stanza land in S05-06.)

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
