# Helmsman engine

The engine is the Go binary that takes a saved workflow (a DAG of nodes)
and executes it end-to-end, writing one `runs` row and one `node_runs`
row per node-attempt to Postgres. Sprint 4 ships the engine as an
on-demand CLI; Sprint 5 will lift the inner execution loop into a Redis
Streams job queue + worker pool without changing the
`Executor` / `Runner` / `Store` contracts.

## Status — Sprint 4 ✅

`engine run <workflowID>` executes the requested workflow against the
Sprint-1 Postgres, dispatching each node through the executor
registry, persisting per-node input / output / timing / status, and
exiting with a status code that reflects success / node-failure /
operational-failure. Smoke test:

```bash
$ DATABASE_URL='postgresql://helmsman:helmsman_dev_only_change_me@localhost:5433/helmsman' \
  ENGINE_LOG_FORMAT=text \
  ./bin/engine run 00000000-0000-0000-0000-0000000000a0
  ✓ n1 trigger.manual ok 2ms
  ✓ n2 action.http    ok 649ms
Run <uuid> finished: success in 651ms
```

## Layout

Per ADR-013 (Sprint 5) the engine + worker share a single Go module rooted
at `services/`. The engine binary's source + operational artifacts live
under `services/cmd/engine/`; shared code lives under `services/internal/`.

```
services/                          # Go module: github.com/helmsman/helmsman
├── go.mod / go.sum
├── Makefile                       # build-engine / lint / typecheck / test / coverage
├── .golangci.yml                  # one lint config for every Go binary
├── cmd/
│   └── engine/                    # this binary
│       ├── main.go                # version / help / run dispatch
│       ├── run.go                 # `engine run <workflowID>` wiring
│       ├── *_test.go
│       ├── Dockerfile
│       ├── Dockerfile.dockerignore
│       └── README.md              # this file
├── internal/
│   ├── dag/           # DAG types, JSON Schema loader, validator, topo
│   │   ├── dag.go     #   Dag / Node / Edge / Position
│   │   ├── registry.go#   KnownNodeTypes (sync test guards drift with TS)
│   │   ├── schema.go  #   loads packages/shared-types/dist/dag-schema.json
│   │   ├── parser.go  #   ParseAndValidate w/ stable error codes
│   │   └── topo.go    #   DetectCycle + TopoLevels (Kahn)
│   ├── exec/          # Executor contract + built-ins + templating
│   │   ├── executor.go     # NodeView / Inputs / Output / Executor
│   │   ├── registry.go     # *Registry plugin seam
│   │   ├── errors.go       # PermanentError sentinel
│   │   ├── template.go     # {{nodeId.field}} resolver
│   │   ├── triggermanual.go
│   │   ├── actionhttp.go   # 4xx perm / 5xx transient / RFC-1918 guard
│   │   ├── actiontransform.go
│   │   └── builtins.go     # RegisterBuiltins(*Registry, triggerPayload)
│   ├── runner/        # Orchestrates dag + exec + store
│   │   └── runner.go  # Sequential walker over topo levels (Sprint 5 dispatcher lands beside this)
│   ├── store/         # Postgres access (database/sql + pgx/v5/stdlib)
│   │   ├── postgres.go
│   │   ├── types.go
│   │   └── runs.go    # LoadWorkflowVersion / CreateRun / UpdateNodeRun / FinishRun / LoadRun / LoadNodeRuns
│   └── version/       # ldflags-injected Version / Commit / BuildDate
├── tests/             # Cross-package integration tests
│   ├── dag_schema_contract_test.go   # cross-language JSON Schema contract
│   └── end_to_end_test.go            # full engine path against live Postgres
├── Dockerfile / Dockerfile.dockerignore
├── Makefile
└── go.mod / go.sum
```

## Run sequence (`engine run <workflowID>`)

1. **Open Postgres** (`store.OpenFromEnv` → `DATABASE_URL`).
2. **Load workflow version** (`store.LoadWorkflowVersion`; pass `--version N`, or 0 for latest).
3. **Parse + validate the DAG** (`dag.ParseAndValidate`; cross-language schema check via the shared-types artifact at `packages/shared-types/dist/dag-schema.json` or `/opt/shared-types/dist/dag-schema.json` inside the container).
4. **Create the run skeleton** in a single transaction (`store.CreateRun`): one `runs` row + N `node_runs` rows (status=pending, attempt=1).
5. **Construct the per-run registry** with the trigger payload bound to `trigger.manual` (`exec.RegisterBuiltins`).
6. **Hand off to the dispatcher** (`runner.NewDispatcher(...).Start`): initializes the per-run pending-parent counter in Redis (ADR-015), enqueues every root-level node to the Streams job queue (ADR-014), then returns. Workers (`services/cmd/worker/`) take over from here.
7. **Poll Postgres for terminal status** (`waitForRunTerminal`): every 250 ms (override via `ENGINE_RUN_POLL_MS`) reload `node_runs` and print newly-terminal rows; then check `runs.status`. Exits the loop when the run reaches a terminal status. Max wait via `ENGINE_RUN_POLL_TIMEOUT_MS` (default 5 min).

> The Sprint-4 in-process driver (`runner.RunInProcess`) is kept as a test helper — used by unit tests that don't need to spin up Redis + workers.
7. **Print summary + exit**: one line per executed node + one final run line. Exit code 0 (success), 1 (node failure), or 2 (operational).

## Build & run (host)

```bash
make build            # → bin/engine, ldflags-injected version banner
./bin/engine version
make test-unit        # go test ./...
make typecheck        # go vet ./...
make lint             # golangci-lint if present, else go vet
make test-coverage    # → coverage.out
```

## Build & run (Docker)

The engine ships as a `profiles: [tools]` service — not started by `docker compose up`. Invoke via `docker compose run`:

```bash
docker compose --profile tools build engine
docker compose run --rm engine version
docker compose run --rm engine help

# Execute the seeded demo workflow inside the container:
docker compose run --rm engine run 00000000-0000-0000-0000-0000000000a0
```

The image bakes the shared-types JSON Schema artifact in at
`/opt/shared-types/dist/dag-schema.json` so the parser doesn't need
the workspace at runtime.

## Subcommands (Sprint 7)

The engine ships two modes from the same binary:

  • **`engine run <workflowID>`** — one-shot CLI. Dispatches the
    workflow and polls `runs.status` until terminal. Exits with the
    run's outcome (0 success / 1 node failure / 2 operational).
  • **`engine serve`** — long-lived daemon (Sprint 7 / S07-03). Hosts:
      - **DispatcherConsumer** — `BLPOP helmsman:runs:pending` loop;
        drains webhook-triggered + scheduled run skeletons into
        `runner.Dispatcher.Start`.
      - **Elector** (when `ENGINE_CRON_ENABLED=true`) — competes for
        the cron-leader lease `helmsman:cron:leader` (10s TTL, 3s
        renew via Lua CAS; ADR-022).
      - **Scheduler** (Started on Promotion(true), Stopped on
        Promotion(false)) — per-schedule goroutines fire on cron
        cadence with SQL CAS-on-`next_fire_at`. Pub/sub-subscribed to
        `helmsman:schedules:changed` for live re-syncs from the
        gateway's schedule-CRUD endpoints.
      - **/health** HTTP on `:8091` reporting
        `{postgres, redis, leader, instance_id, cron_enabled}`.

In docker-compose, the `engine` service runs `engine serve` by
default; the `engine-tools` profile (under `--profile tools`) is the
ad-hoc CLI for `engine run` / `engine dlq inspect`.

## Environment variables

| Variable                    | Purpose                                                       | Default  |
| --------------------------- | ------------------------------------------------------------- | -------- |
| `DATABASE_URL`              | Postgres DSN (libpq URL). Required by every subcommand.       | _unset_  |
| `REDIS_URL`                 | Redis DSN. Required by `engine serve`.                        | _unset_  |
| `ENGINE_LOG_FORMAT`         | `json` → structured (slog), anything else → text.             | `json`   |
| `ENGINE_ALLOW_PRIVATE_HTTP` | `true` lets `action.http` call RFC-1918 / loopback (tests).   | `false`  |
| `HELMSMAN_DAG_SCHEMA_PATH`  | Explicit path to `dag-schema.json` (overrides search list).   | _unset_  |
| `ENGINE_SERVE_HEALTH_ADDR`  | Sprint 7. `engine serve` /health listen address.              | `:8091`  |
| `ENGINE_CRON_ENABLED`       | Sprint 7. `false` → dispatcher-only serve (no cron leader).   | `true`   |
| `ENGINE_DISPATCHER_BLOCK_MS`| Sprint 7. BLPOP wait on helmsman:runs:pending.                | `5000`   |
| `ENGINE_CRON_LEASE_TTL_MS`  | Sprint 7. Redis lease TTL (ADR-022).                          | `10000`  |
| `ENGINE_CRON_RENEW_MS`      | Sprint 7. Lease renewal interval.                             | `3000`   |
| `ENGINE_CRON_CANDIDATE_MS`  | Sprint 7. Non-leader acquire-attempt interval.                | `2000`   |

## Node types supported

| Type               | Category | Notes                                                                                  |
| ------------------ | -------- | -------------------------------------------------------------------------------------- |
| `trigger.manual`   | trigger  | Passes the CLI/API payload as `payload`. Sprint 7: prefers `NodeView.TriggerPayload` (sourced from `runs.trigger_payload`) when non-nil; falls back to the constructor-bound value for the `engine run --input ...` CLI path. |
| `trigger.webhook`  | trigger  | Sprint 7. Surfaces the gateway-built webhook payload as `{body, headers, query}`. Reads `NodeView.TriggerPayload`; gracefully produces the canonical 3-key shape with empty defaults when the payload is nil or non-object. |
| `action.http`      | action   | Real HTTP request. 4xx→Permanent.HTTP4xx, 5xx→Transient.HTTP5xx, network→Transient.Network, timeout→Transient.Timeout, cancel→Permanent.Cancelled. RFC-1918 guard. |
| `action.transform` | action   | Resolves a `mapping` object against upstream outputs (templating).                     |
| `action.delay`     | action   | Sprint 6. Returns `*exec.Reschedule{Delay}` until `node_runs.started_at + delayMs` has passed (yields the worker via the ZSET; no attempt burned). |

Sprint 8 adds `ai.summarize` / `ai.classify` / `ai.extract` /
`ai.generate` (via the Python ai-service). Sprint 11 adds
`action.template` as the plugin-architecture proof.

## Error classification (Sprint 6 / ADR-017)

Every executor failure carries one of eight stable class strings,
persisted on `node_runs.error_class` and routed by the processor's
retry policy.

| Failure                                       | Class       | Wrapper                |
| --------------------------------------------- | ----------- | ---------------------- |
| HTTP 5xx response                             | `http_5xx`  | `*exec.TransientError` |
| DNS / connection-refused / TLS / read-after-headers | `network`   | `*exec.TransientError` |
| Per-attempt context deadline exceeded         | `timeout`   | `*exec.TransientError` |
| Un-classified error returned to processor     | `unknown`   | (bare error; treated as transient by policy) |
| HTTP 4xx response                             | `http_4xx`  | `*exec.PermanentError` |
| Missing required config / bad URL / panic     | `config`    | `*exec.PermanentError` |
| Template references unknown node / bad path   | `template`  | `*exec.PermanentError` |
| User cancelled run (S06-06)                   | `cancelled` | `*exec.PermanentError` |

The processor's retry branch keys on `IsPermanent(err)`. Sprint 9's UI
groups runs by `error_class` for forensics; Sprint 11's SigNoz
dashboards label metrics by the same strings.

## Why a CLI in Sprint 4?

Sprint 5 introduces the Redis Streams job queue + worker pool. The
Sprint 4 engine owns both the schedule and the execution loop
in-process so the crown-jewel sprint can focus on getting DAG
semantics right before distribution semantics enter the picture. The
`Runner` and `Storer` interfaces are sized for Sprint 5's lift: the
in-process call becomes a queue producer + a worker process that wraps
the same `Executor.Execute` calls behind the consumer-group loop.

## ADRs that shape this package

- [ADR-007](../../.helm/DECISIONS.md#adr-007) — zod-source-of-truth for the DAG schema
- [ADR-009](../../.helm/DECISIONS.md#adr-009) — JSON Schema library: `santhosh-tekuri/jsonschema/v6`
- [ADR-010](../../.helm/DECISIONS.md#adr-010) — Executor interface + plugin registry
- [ADR-011](../../.helm/DECISIONS.md#adr-011) — Hand-rolled Go template engine mirroring the TS source
- [ADR-012](../../.helm/DECISIONS.md#adr-012) — `database/sql` + `pgx/v5/stdlib`, no ORM
