# Helmsman engine

The engine is the Go binary that takes a saved workflow (a DAG of nodes) and
executes it end-to-end, writing one `runs` row and one `node_runs` row per
node-attempt to Postgres.

## Status

Sprint 4 in progress — see [`.helm/SPRINT_LOG.md`](../../.helm/SPRINT_LOG.md#sprint-4--go-engine-dag-execution-core--).
Only the `version` subcommand is wired in the current build; the `run`
subcommand lands in story **S04-09** once the DAG parser (S04-02), executor
interface (S04-05), and built-in executors (S04-06) are in place.

## Layout

```
services/engine/
├── cmd/engine/        # CLI entry point. Subcommands dispatched from main.go.
├── internal/
│   └── version/       # Build-time identity (Version, Commit, BuildDate via -ldflags).
├── Dockerfile         # Multi-stage build → alpine runtime, non-root user.
├── Makefile           # build / lint / typecheck / test-unit / test-coverage / tidy / clean.
├── go.mod             # module github.com/helmsman/engine — Go 1.22.
└── README.md          # this file.
```

Subsequent Sprint 4 stories add:

| Story  | Adds                                                              |
| ------ | ----------------------------------------------------------------- |
| S04-02 | `internal/dag/` — DAG parser + JSON Schema validation             |
| S04-03 | `internal/dag/topo.go` — topological sort + level grouping        |
| S04-04 | `internal/store/` — Postgres access (runs + node_runs lifecycle)  |
| S04-05 | `internal/exec/` — Executor interface + registry (plugin seam)    |
| S04-06 | `internal/exec/{triggermanual,actionhttp,actiontransform}.go`     |
| S04-07 | `internal/exec/template.go` — `{{nodeId.field}}` resolver         |
| S04-08 | `internal/exec/runner.go` — sequential execution loop             |
| S04-09 | `engine run <workflowID>` CLI subcommand                          |

## Build & run (host)

```bash
make build              # → bin/engine, ldflags-injected version banner
./bin/engine version
make test-unit          # go test ./...
make typecheck          # go vet ./...
make lint               # golangci-lint if present, else go vet
```

## Build & run (Docker)

The engine ships as a `profiles: [tools]` service in the root
`docker-compose.yml` — it is **not** started by `docker compose up`. Use
`docker compose run --rm` to invoke the CLI:

```bash
docker compose --profile tools build engine
docker compose run --rm engine version
docker compose run --rm engine help
```

When story S04-09 lands, `docker compose run --rm engine run <workflowID>`
will execute a workflow end-to-end against the Sprint-1 Postgres.

## Environment variables

| Variable                      | Purpose                                                     | Default  |
| ----------------------------- | ----------------------------------------------------------- | -------- |
| `DATABASE_URL`                | Postgres DSN. Used from S04-04 onward.                      | _unset_  |
| `ENGINE_LOG_FORMAT`           | `json` for structured logs (slog), anything else → text.    | `json`   |
| `ENGINE_ALLOW_PRIVATE_HTTP`   | `true` lets `action.http` call RFC-1918 / loopback (tests). | `false`  |

## Why a CLI in Sprint 4?

Sprint 5 introduces the Redis Streams job queue + worker pool. The Sprint 4
engine owns *both* the schedule and the execution loop in-process so the
crown-jewel sprint can focus on getting DAG semantics right before
distribution semantics enter the picture. The `Runner` interface in
`internal/exec/runner.go` (lands in S04-08) is the seam Sprint 5 lifts out
into a queue producer + a worker that wraps the same `Execute` calls.
