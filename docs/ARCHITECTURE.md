# Helmsman — Architecture (v1)

> First-pass architecture, written at the end of Sprint 0. Updated at every major sprint boundary; final pass in Sprint 12C.

---

## 1. The problem we're solving

A workflow automation engine that lets a user **build, run, and observe** automated multi-step workflows visually — comparable in shape (not scale) to n8n / Zapier / Airflow / Temporal. Workflows are directed acyclic graphs (DAGs) of typed **nodes**: triggers (manual / webhook / cron), actions (HTTP / transform / branch / delay), and AI nodes (summarize / classify / extract / generate).

The interesting parts are all in the engine layer: topological scheduling, parallel branch execution, a job queue with at-least-once delivery, retries with exponential backoff, idempotency, scheduling, a plugin system for new node types, and real-time per-node execution updates pushed to the UI.

## 2. Components

| Service | Language | Responsibility |
|---|---|---|
| `frontend` | TypeScript / Next.js 14 | Visual editor (React Flow), dashboard, run viewer |
| `gateway` | TypeScript / Express + Socket.io | REST API, JWT auth, rate limiting, WebSocket fan-out of run events |
| `engine` | Go 1.22 | DAG validation, topological sort, run lifecycle, scheduler (cron), job dispatcher to Redis queue |
| `worker` | Go 1.22 | Stateless job consumer; executes one node per job; reports state back via Postgres + Redis pub/sub |
| `ai-service` | Python 3.11 / FastAPI | AI node execution — multi-provider failover (Groq → Gemini → OpenRouter), local embeddings |
| Postgres + pgvector | — | Source of truth for workflows, versions, runs, node_runs, users, schedules, webhooks, credentials, embeddings |
| Redis 7 | — | Job queue (Streams + consumer groups), live pub/sub, rate-limit counters |
| SigNoz (OTel) | — | Logs, metrics, distributed traces |

## 3. Data flow

### 3.1 Trigger taxonomy (Sprint 7)

Three trigger paths converge on a single dispatch pipeline:

- **manual** — `engine run <workflowID>` CLI (Sprint 4) creates the
  run skeleton in-process and starts the dispatcher inline.
- **webhook** — `POST /hooks/:token` on the gateway (Sprint 7 /
  S07-01). The path token (32-char base64url, ~190 bits) IS the
  auth. The gateway creates the run skeleton with
  `trigger_payload = {body, headers, query}` and `RPUSH`es the run
  id onto `helmsman:runs:pending`.
- **schedule** — the cron scheduler inside `engine serve` (Sprint
  7 / S07-03). On each due `next_fire_at`, the leader-elected
  scheduler issues a SQL CAS (ADR-022) and, on win, creates the
  run skeleton with `trigger_payload = {scheduled_at, schedule_id,
  cron_expr}` and `RPUSH`es onto the same list.

The **`engine serve`** daemon's dispatcher consumer drains
`helmsman:runs:pending` via `BLPOP` and hands each run to
`runner.Dispatcher.Start`. **One dispatch path for all triggers.**

### 3.2 Per-run flow

```
User edits a workflow in the React Flow canvas
        │  (saved as DAG JSON via gateway)
        ▼
   Postgres ── workflows / workflow_versions / users
        │
A trigger fires (manual CLI / inbound webhook / cron tick)
   → run skeleton (runs + node_runs) created in one tx
   → run_id RPUSHed onto helmsman:runs:pending  (webhook + cron)
        ▼
engine serve · dispatcher consumer:
   BLPOP helmsman:runs:pending → LoadRun → ParseAndValidate →
   LoadNodeRuns → Dispatcher.Start (enqueues root-ready nodes)
        ▼
worker pool (N Go workers, single consumer group):
   pull node job → execute via the node-type executor:
      • trigger.manual / trigger.webhook → pass-through trigger payload
      • action.http      → outbound HTTP request
      • action.transform → resolve `{{nodeId.field}}` templates → mapping
      • logic.branch     → evaluate condition expression
      • action.delay     → re-enqueue with delayed visibility
      • ai.*             → POST to ai-service (Groq → Gemini → OpenRouter)
   write node_run result (input/output/status/timing) → Postgres
   publish node state-change → Redis pub/sub channel `run:<run_id>`
   enqueue newly-ready downstream nodes (DAG dep + join semantics:
     a node runs only when ALL its parents have succeeded)
        ▼
gateway subscribes to `run:*` pub/sub → emits over Socket.io to the
   browser room for that run_id
        ▼
frontend canvas: each node animates pending → running → success/failed
   live; clicking a node opens its input/output/timing/attempts.
```

## 4. Architecture diagram (ASCII)

```
┌──────────────────────────────────────────────────────────┐
│        Frontend (Next.js + React Flow editor)            │
└───────────────┬──────────────────────┬───────────────────┘
                │ REST                 │ WebSocket (live runs)
                ▼                      ▼
┌──────────────────────────────────────────────────────────┐
│         Gateway (Express + Socket.io) · JWT · RL          │
└──────┬───────────────────────────────────┬───────────────┘
       │ REST                               │ pub/sub
       ▼                                    ▼
┌──────────────┐                     ┌──────────────┐
│ engine (Go)  │── enqueue jobs ───▶ │  Redis       │
│ DAG+scheduler│                     │ queue+pubsub │
└──────┬───────┘                     └──────┬───────┘
       │                                    │ jobs
       ▼                                    ▼
┌──────────────┐  PostgreSQL  ◀──── ┌──────────────┐
│  (run rows)  │◀───────────────────│ worker pool  │
└──────────────┘                    │   (Go × N)   │
                                     └──────┬───────┘
                                            │ AI node
                                            ▼
                                  ┌────────────────────┐
                                  │ ai-service (Python) │
                                  │ Groq→Gemini→OR      │
                                  └────────────────────┘
  OpenTelemetry traces → OTel Collector → Tempo · metrics → Prometheus · logs → Loki · all in Grafana (ADR-031)
```

## 5. Data model (Postgres) — initial

```sql
users(id, email, password_hash, created_at)

workflows(id, user_id, name, created_at, updated_at)

workflow_versions(id, workflow_id, version, dag_json, created_at)
  -- DAG stored as JSONB; one row per save (immutable snapshots).

runs(id, workflow_id, version_id, status, trigger_type,
     started_at, finished_at, error)

node_runs(id, run_id, node_id, node_type, status,
          input_json, output_json, attempt,
          started_at, finished_at, error)
  -- One row per (run, node, attempt). Unique key supports
  -- exactly-once semantics on retry/redelivery.

runs.trigger_payload jsonb  -- Sprint 7. Webhook stamps
                              -- {body, headers, query}; schedule
                              -- stamps {scheduled_at, schedule_id,
                              -- cron_expr}; manual leaves null.

schedules(id, workflow_id, cron_expr, enabled, next_fire_at,
          last_fire_at, catchup_policy)
  -- Sprint 7 / ADR-021: catchup_policy ∈ {skip_missed, run_once}.
  -- last_fire_at distinguishes "ran late then bounced" from
  -- "never ran" for the run_once policy. ADR-022 uses
  -- next_fire_at as the SQL-CAS column that makes the cron
  -- scheduler exactly-once even during split-brain windows.

webhooks(id, workflow_id, path_token, enabled,
         created_at, last_triggered_at)
  -- Sprint 7. created_at backs list ordering;
  -- last_triggered_at powers the "webhook health" UI in Sprint 9+.

credentials(id, user_id, name, type, encrypted_value)
  -- AES-GCM encryption at rest (Sprint 11).
```

## 6. DAG JSON schema (the cross-language contract)

The DAG is the canonical contract between the frontend (React Flow), the gateway (validator), and the engine (Go executor). It lives in **`packages/shared-types/`** with **zod as the source of truth** (ADR-007): zod schemas in `src/dag.ts` + the node-type registry in `src/registry.ts` produce a JSON Schema artifact at `dist/dag-schema.json` via `zod-to-json-schema`. The gateway and Sprint 9 frontend consume the zod module directly; the Sprint 4 Go engine and Sprint 8 Python ai-service consume the JSON Schema file.

```json
{
  "nodes": [
    { "id": "n1", "type": "trigger.manual",
      "position": {"x": 0, "y": 0}, "config": {} },
    { "id": "n2", "type": "action.http",
      "config": {"method": "GET", "url": "https://example.com/api"} },
    { "id": "n3", "type": "ai.summarize",
      "config": {"prompt": "Summarize this:", "input": "{{n2.body}}"} },
    { "id": "n4", "type": "logic.branch",
      "config": {"condition": "{{n3.length}} > 100"} }
  ],
  "edges": [
    { "source": "n1", "target": "n2" },
    { "source": "n2", "target": "n3" },
    { "source": "n3", "target": "n4" }
  ]
}
```

**Templating:** `{{nodeId.field}}` references upstream node outputs. The engine resolves templates against the in-memory run state before invoking a node's executor. Resolution failures (unknown node id, missing field) classify as permanent errors.

## 7. Concurrency, delivery, and idempotency contracts

- **Queue:** Redis Streams with a single consumer group per worker type (`helmsman:jobs` / `helmsman:workers`). Provides at-least-once delivery. PEL (pending-entries-list) lets a crashed worker's in-flight jobs get reclaimed by peers via `XAUTOCLAIM`. (ADR-014.)
- **Idempotency:** Each `node_run` row has a unique `(run_id, node_id, attempt)` key. A re-delivered job for a node whose `node_run` is already in a terminal state (`success` / `failed` / `skipped` / `cancelled`) is acked as a no-op by the worker processor. Sprint 6 S06-07 added test coverage for every terminal status plus the inverse (`delayed` MUST NOT short-circuit — it re-enters the executor so an action.delay node's wait can resolve).
- **Join semantics:** A node is dispatched **only when all its parent nodes have succeeded** — enforced by a per-run pending-parent counter in Redis (`helmsman:run:<run_id>:pending`, ADR-015) decremented atomically via a Lua script. Concurrent parent completions can't both observe their decrement as "the last one" — Redis's single-threaded Lua execution guarantees exactly one decrement returns the child as ready.
- **Parallelism:** Nodes at the same topological level enter the queue simultaneously and are processed by whichever workers are free. The worker count is set via compose `deploy.replicas` (default 3) and scaled at runtime with `docker compose up --scale worker=N`. Verified end-to-end by Sprint 6 S06-01's `TestParallelBranches_FourWayFanOutAcrossThreeReplicas` (`services/tests/parallel_branches_test.go`): a 4-way fan-out (`a → {b,c,d,e}` where each leaf is a 200ms HTTP call) completes in ≤ 600ms wall-clock (vs ~800ms serial) and the work distributes across ≥ 2 distinct worker IDs from the 3-replica fleet.
- **Per-worker concurrency:** Each worker process runs N consumer goroutines (`--concurrency` flag, default 4) that each pull one delivery at a time. Per-attempt context timeout configurable via `WORKER_NODE_TIMEOUT_MS` (default 60s); panicking executors are recovered to transient errors.
- **Error taxonomy (Sprint 6 / ADR-017):** every executor failure carries one of eight stable class strings — `network` / `http_5xx` / `timeout` / `unknown` (transient) or `http_4xx` / `config` / `template` / `cancelled` (permanent). Persisted on `node_runs.error_class`. The processor's retry decision keys on `IsPermanent(err)`; the UI + future SigNoz dashboards key on the class.
- **Retries (Sprint 6 / ADR-018):** transient executor failures re-enqueue via `Producer.EnqueueAfter` with delay `= min(maxDelay, base * 2^(attempt-1)) * jitter`, jitter `~Uniform[0.5, 1.5)`. Defaults: base 1s, maxDelay 60s. Per-node override via `config.retry` (`{maxAttempts, baseDelayMs, maxDelayMs}`); worker-global override via env (`JOB_BASE_DELAY_MS`, etc.). The future-ready jobs sit in a Redis ZSET `helmsman:jobs:delayed`; a per-worker `Scheduler` goroutine drains due entries onto the main stream via an atomic Lua script (ZREM-then-XADD makes multiple schedulers safe). Each retry inserts a new `node_runs` row at `attempt = N+1` (race-safe via the unique constraint).
- **Action.delay (Sprint 6 / ADR-019):** the `action.delay` executor yields the worker via `*exec.Reschedule{Delay}` returned through the error slot. The processor stamps the row `delayed`, re-enqueues the SAME attempt via EnqueueAfter, and acks — no attempt burned. On re-delivery the executor reads `node_runs.started_at` from `NodeView.StartedAt`; if `now - started >= delayMs` it returns success.
- **Dead-letter:** Permanent failures + max-attempts-exhausted messages land on `helmsman:jobs:dlq` with a reason field; `engine dlq inspect` reads them.
- **First-failure handling:** the dispatcher's `OnNodeFailure` marks every still-pending node_run as `skipped`, deletes the pending-parent hash, and finalizes `runs.status = failed` with the offending node's error captured in `runs.error`.
- **Cron scheduler (Sprint 7 / ADR-021 + ADR-022):** the `engine serve` daemon hosts a Redis-leased leader-election loop (`helmsman:cron:leader`, 10s TTL, 3s renew via Lua CAS) gating a per-schedule goroutine pool. Each goroutine sleeps until its `next_fire_at`, then issues a SQL compare-and-set on `schedules.next_fire_at` — Postgres serialises concurrent UPDATEs, so even if two engines briefly believe they're leader during a network partition, exactly one fire is created per `(schedule_id, next_fire_at)` tuple. **Postgres is the source of truth for fire ordering; the Redis lease is the contention-reduction optimisation.** Catch-up policy (ADR-021) is per-schedule: `skip_missed` (default) advances `next_fire_at = cron.Next(now)` and drops missed fires on engine boot; `run_once` fires exactly ONE catch-up if `last_fire_at < next_fire_at`. Unbounded backfill is rejected for v1. Gateway-side schedule CRUD publishes on `helmsman:schedules:changed`; the engine subscribes and calls `Scheduler.Refresh(id)` which cancel-and-respawns the per-schedule goroutine — sub-second latency from create-or-toggle to scheduler-state.
- **Cancellation (Sprint 6 / ADR-020):** `POST /runs/:id/cancel` compare-and-sets `runs.status` → `cancelling` and PUBLISHes the run UUID on the redis channel `helmsman:run:cancel`. Every worker process runs a `SubscribeRunCancels` goroutine that relays the signal into a per-process `Canceller`, which fans cancellation to every in-flight `WatchRun(parent, runID)` context. Ctx-aware executors (`action.http`) abort with `context.Canceled`, classified as `Permanent.Cancelled`, routed into `cancelNodeAndFinalize` — the node row becomes `cancelled` (NOT `failed`), and `Dispatcher.OnRunCancel` marks every pending/running/delayed node `cancelled`, purges the delayed-jobs ZSET of entries for the run, and sets `runs.status` → `cancelled`. End-to-end verified at 80–107 ms wall-clock by `services/tests/cancel_test.go` (3 stable runs).
- **AI node execution (Sprint 8 / ADR-023 + ADR-024):** the `ai.{summarize,classify,extract,generate}` executors live in `internal/ai` and self-register into the worker registry via `ai.RegisterExecutors` — the exec core carries no AI dependency (plugin seam, ADR-010). Each executor resolves its templated config and POSTs to the Python ai-service (`POST /ai/{op}` on `AI_SERVICE_URL`), which routes **Groq → Gemini → OpenRouter** free tiers: it skips an unconfigured provider, skips a provider within its safety margin of the daily cap (per-provider Redis counters, DB 9, fail-open — ADR-024), and fails over on 429/5xx/network, recording a per-attempt `{provider, status, code, duration_ms}` trail. The Go client maps the HTTP outcome onto the exec taxonomy (ADR-017): **502 all_providers_exhausted → `Transient(ai_exhausted)`** (retried under the standard backoff to `JOB_MAX_ATTEMPTS`, then the run fails cleanly with `node_runs.error_class = "ai_exhausted"` — never a crash); 400/422/503 → `Permanent(config)`; 5xx/network → `Transient(ai_unavailable)`; a user cancel is preserved for the ADR-020 path. Verified end-to-end against live Postgres+Redis by `services/tests/ai_failover_test.go` (success + all-exhausted-fails-cleanly). Embeddings (`POST /ai/embed`, `all-MiniLM-L6-v2`, 384-dim) run fully in-process — local, $0, no failover — and are baked into the image at build time + warmed at startup.

## 7b. Frontend (Sprint 9 / ADR-025 + ADR-026)

The browser UI is a **Next.js 14 (App Router)** app (`services/frontend`, `:3000`) — a visual workflow editor built on **React Flow**.

- **BFF auth (ADR-025).** The browser never holds the JWT and never calls the gateway directly. Next.js Route Handlers (`/api/auth/*`, `/api/workflows/*`, `/api/runs/*`) proxy the gateway server-side, attaching the bearer read from an `httpOnly` cookie; a middleware guards the app routes and transparently refreshes the 15m access token from the 7d refresh cookie. Browser → Next → gateway.
- **State (ADR-026).** TanStack Query owns server state (workflows, runs); Zustand owns the React Flow editor working-copy (nodes/edges/selection/dirty). Save = serialize the canvas → DAG JSON → `PUT /workflows/:id`.
- **Registry-driven editor.** The node palette, the per-node config side-panel (a zod→form-field mapper introspects each type's `configSchema`), and client-side cycle warning (`detectCycle`) all derive from the **`@helmsman/shared-types` registry** — the single source of truth shared with the gateway validator and the Go executors. Adding a node type stays a shared-types-only change (the plugin spirit, §8).
- **DAG round-trip.** The canvas serializes to the exact `dagSchema` shape and reloads identically; the gateway's server-side validator remains authoritative on save. New in Sprint 9: gateway `GET /runs` + `GET /runs/:id` back the Runs list + detail.
- The manual **Run** button + live per-node execution view (WebSocket) landed in Sprint 10 — see §7c.

## 7c. Live execution / event bus (Sprint 10 / ADR-027 + ADR-028)

Clicking **Run** executes the workflow and the canvas animates every node transition live. The path keeps the gateway the only public surface (the BFF principle extends to WebSockets).

```
 worker / engine                gateway                         browser (Next app)
 ───────────────                ───────                         ──────────────────
 store.UpdateNodeRun ┐
 store.FinishRun     ├─PUBLISH─► subscribeRunEvents ──io.to(   POST /api/ws-ticket ──► (BFF) ──► POST /auth/ws-ticket
   (every status      │  helmsman   (1 per gateway)   run:<id>)                                  mint 60s single-use
    transition)       │  :run:events                   .emit  ◄─Socket.io(/ws)── useRunSocket    ticket in Redis
                      │                                'run:event'   auth:{ticket}  (GETDEL handshake)
 POST /workflows/:id/run ─create skeleton + RPUSH helmsman:runs:pending─► engine `serve` dispatcher drains it
```

- **Trigger (`POST /workflows/:id/run`).** Reuses the Sprint-7 dispatch seam verbatim: create the run skeleton (`runs` + `node_runs`) + `RPUSH helmsman:runs:pending`; the engine `serve` dispatcher (already `BLPOP`-ing that list for webhook/cron) drains it. No new execution path.
- **Event bus (ADR-028).** Every node/run status write funnels through `store.UpdateNodeRun` / `store.FinishRun`, which `RETURNING` the row and emit a JSON envelope on the Redis pub/sub channel `helmsman:run:events` (worker = node events incl. `skipped`; dispatcher = run terminal). Publishing from the store gives **exactly-once** capture with zero changes to the processor/dispatcher. It is **best-effort**: a dropped event never affects the committed row — the gateway replays a **snapshot** of current state when a client subscribes (and again on reconnect), so any gap self-heals.
- **Fan-out + rooms.** The gateway runs one `subscribeRunEvents` loop and re-emits each envelope into the Socket.io room `run:<run_id>`. A client `subscribe`s to a run after the gateway authorizes ownership (`getRunForUser`; cross-user → `subscribe:error`, no existence leak), then receives `run:snapshot` followed by live `run:event` deltas.
- **WS auth (ADR-027).** The browser can't attach the httpOnly JWT to a cross-origin handshake, so it mints a **60-second single-use ticket** through the Next BFF (`POST /api/ws-ticket` → gateway `POST /auth/ws-ticket`, `requireAuth`), stored in Redis and consumed via atomic `GETDEL` in the Socket.io handshake middleware. Reconnects re-mint (socket.io function-`auth`), so the JWT never enters JS — preserving ADR-025.
- **Frontend.** The run view **reuses** the editor canvas read-only (`RunCanvas` + `WorkflowNode` + `dagToFlow`), overlaying per-node status from a Zustand run store (Framer-Motion pulse/green/red; animated edges on the active front). A node-click drawer shows real `input_json`/`output_json` (backfilled from `GET /runs/:id`, which also returns the run's pinned-version DAG for layout). Finished runs render statically with an optional deterministic **Replay**; non-terminal runs open the socket.

## 8. Plugin architecture

A node type is fully defined by three pieces, all on the plugin surface — adding a new one must not touch engine core:

1. **Registry entry** in `packages/shared-types/` declaring the type id, display metadata, and config schema.
2. **Config form schema** consumed by the frontend's dynamic side panel.
3. **Go executor** implementing the `NodeExecutor` interface (`Execute(ctx, node, inputs) (output, error)`) and registering itself in the worker's executor registry.

Sprint 11 enforces this by adding a new `action.template` node end-to-end touching only these three surfaces and proving the engine core was not modified.

## 9. The zero-cost constraint as an architectural force

This is treated as a first-class architectural invariant ([ADR-001](../.helm/DECISIONS.md#adr-001-zero-cost-constraint-is-a-project-invariant)), not a deployment afterthought. It shapes:

- **Multi-provider LLM failover** — because no single free tier is reliable, the AI service routes Groq → Gemini → OpenRouter with backoff, per-provider rate-limit tracking, and a clean structured error if all are exhausted. The workflow run does not crash on provider failure; the AI node simply fails with the provider error captured. This pattern is identical to production multi-provider resilience.
- **Local embeddings** — `sentence-transformers` runs in-process inside the AI service. No vector DB API; pgvector handles storage.
- **`kind` for orchestration evidence** — Kubernetes manifests are written and verified on a local `kind` cluster. Real-cloud Kubernetes is out of scope by policy.
- **Terraform plan-only** — IaC is written for `vpc / eks / rds / elasticache` and validated via `terraform validate` + `terraform plan` (with example tfvars and a local state backend). `terraform apply` is explicitly forbidden — documented as an intentional choice, not a missing capability.

## 10. Observability (Sprint 11 / ADR-031)

One Grafana pane of glass for **metrics + logs + traces**, all self-hosted and free:

- **Metrics** — Prometheus scrapes per-service `/metrics` (gateway `:4000`, worker fleet `:8090` via DNS-SD). The worker exposes `helmsman_dlq_depth` (live `XLEN` of the dead-letter stream) alongside default Go/process metrics.
- **Logs** — Promtail ships container logs → Loki. A Loki→Tempo `derivedField` on `trace_id` jumps from a log line to its trace.
- **Traces** — **OpenTelemetry** SDKs in all four services export OTLP/gRPC to **one OTel Collector** (`:4317`), which forwards spans to **Grafana Tempo** (local-disk block store). This realizes ADR-003's deferred "add Tempo at Sprint 11" note — it **amends, not supersedes**, the Prometheus/Loki/Grafana stack. Tempo's metrics-generator remote-writes span RED + service-graph metrics back into Prometheus, which feed the provisioned trace dashboards.

**Cross-boundary trace propagation** is the headline. A run is a single distributed trace that crosses two process boundaries:

```
gateway HTTP span          engine: "dispatch run"  (trace root)
  (own trace)                 │  injects W3C traceparent onto each node job
                              ▼  (jobs.Job.TraceParent, via the queue producer —
                       Redis Streams                the single stamping choke point)
                              │
                              ▼  worker extracts it → "execute <node>" span (child)
                    worker: execute n1 ─► execute n2 ─► …   + otelsql DB spans
                              │  otelhttp injects traceparent on the ai call
                              ▼
                    ai-service: "POST /ai/generate"  (FastAPI span, continues the trace)
```

The job field is **optional** (`omitempty`) so `jobs.SchemaVersion` stays 1 — a tracing-disabled producer emits byte-identical jobs, and a worker that receives no traceparent simply starts a root span.

**Instrumentation:** gateway `@opentelemetry/sdk-node` (auto-instr http/express/ioredis/pg) loaded via `node --import` before app code; engine + worker share an `internal/telemetry` package (OTLP exporter + W3C propagator) plus `XSAM/otelsql` and manual `dispatch run` / `execute <node>` spans; ai-service `opentelemetry-instrumentation-fastapi` + `-httpx`.

**Dashboards** (provisioned JSON): run dispatch rate/latency p50/p95/p99, per-node `execute` throughput + p95, service RED (rate/latency/errors). **Alerts** (Grafana-managed, file-provisioned, no external Alertmanager): run-failure-rate, gateway 5xx (both off Tempo span metrics), DLQ depth (off `helmsman_dlq_depth`), worker `up` (off the scrape) — routed to a no-op contact point (a real channel is a prod concern).

## 11. What's not in scope (v1)

- Multi-tenant org/team model (single-user app for v1).
- A node marketplace UI (the plugin architecture supports it; UI would be a v2 ask).
- Production cloud deployment (intentional — see §9).
- Workflow versions branching/merging beyond the linear PUT snapshot.
