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

> **Sprint-4 path (what actually works today):** Manual trigger only, via the engine CLI; the runner walks topo levels in-process, calls `executor.Execute` directly, and writes I/O straight to Postgres. The "enqueue → worker pool → pub/sub" lines below describe the Sprint-5+ end state; in Sprint 4 those steps collapse into one Go goroutine inside `runner.Run`.

```
User edits a workflow in the React Flow canvas
        │  (saved as DAG JSON via gateway)
        ▼
   Postgres ── workflows / workflow_versions / users
        │
A trigger fires (manual button / inbound webhook / cron tick)
        ▼
engine: validate DAG → topological sort → create `runs` row →
        enqueue all root-level ready nodes to Redis Streams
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
         OpenTelemetry → SigNoz (logs/metrics/traces)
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

schedules(id, workflow_id, cron_expr, enabled, next_fire_at)

webhooks(id, workflow_id, path_token, enabled)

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

> **Sprint 4 status:** the engine ships as an in-process **CLI** (`engine run <workflowID>`) that owns both topo walking and the inner execution loop. The contracts below are the **Sprint 5+** target shape; the Sprint-4 implementation is a single-process subset of them. The seams that Sprint 5 needs are already in place: `runner.Storer` (narrow Postgres interface — swap for "enqueue a job" + "ack a job"), `exec.Executor` (per-node-type dispatch, ready to wrap behind a worker), `exec.PermanentError` (drives the retry classifier), and `dag.TopoLevels` (level groups are the unit of parallel dispatch).

- **Queue:** Redis Streams with a single consumer group per worker type. Provides at-least-once delivery. *(Sprint 5; Sprint 4 calls `executor.Execute` in-process.)*
- **Idempotency:** Each `node_run` row has a unique `(run_id, node_id, attempt)` key. A re-delivered job for a node whose `node_run` is already in a terminal success state is acked as a no-op.
- **Join semantics:** A node is dispatched **only when all its parent nodes have succeeded** (Sprint 4 satisfies this via `dag.TopoLevels` — a node only appears in level *i* when every parent has appeared in some level < *i*; Sprint 5 satisfies it via a per-node pending-parent-counter in Redis).
- **Parallelism:** Nodes at the same topological level are dispatched simultaneously and processed by whichever workers are free. *(Sprint 4 executes within-level sequentially; the level-group abstraction is the seam Sprint 6 fans out.)*
- **Retries:** Per-node policy with exponential backoff + jitter. Transient errors (5xx, timeouts) retry; permanent errors (4xx config errors, template-resolution failures) do not. *(Sprint 4 classifies via `exec.PermanentError`; the retry loop arrives in Sprint 6.)* After max attempts, the job goes to a dead-letter stream and the `node_run` is marked failed.
- **First-failure handling (Sprint 4):** the runner persists the failing node's error onto the `runs.error` column, flips every still-pending `node_run` to `skipped` with its `finished_at` set, and returns a populated `RunResult` so the CLI can print a uniform summary even for failed runs.
- **Cancellation:** `POST /runs/:id/cancel` sets the run to `cancelling`; pending nodes are skipped, in-flight ones complete (or honor cooperative cancellation via context). *(Sprint 6.)*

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

## 10. Observability (Sprint 11)

OpenTelemetry SDKs in every service export logs, metrics, and traces to a self-hosted OTel collector → SigNoz. Dashboards: run throughput, node latency p50/p95, retry rate, per-provider AI call volume, queue depth, DLQ depth. Alerts: queue depth high, run failure rate high.

## 11. What's not in scope (v1)

- Multi-tenant org/team model (single-user app for v1).
- A node marketplace UI (the plugin architecture supports it; UI would be a v2 ask).
- Production cloud deployment (intentional — see §9).
- Workflow versions branching/merging beyond the linear PUT snapshot.
