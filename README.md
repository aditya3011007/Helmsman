# ⚓ Helmsman

> A self-hosted AI workflow automation engine — *n8n meets an AI agent*. Visual node editor in the browser, distributed Go worker pool on the back, AI nodes powered entirely by **free-tier LLM APIs**.

[![status](https://img.shields.io/badge/status-in--development-blue)](.helm/PROGRESS.md)
[![cost](https://img.shields.io/badge/runtime%20cost-%240-brightgreen)](.helm/DECISIONS.md)
[![stack](https://img.shields.io/badge/stack-TS%20%7C%20Go%20%7C%20Python-informational)](#tech-stack)

> _Demo GIF lands in Sprint 12. Until then, watch [PROGRESS.md](.helm/PROGRESS.md)._

---

## What is it?

Helmsman lets a user build **automated workflows visually**: drag nodes onto a canvas, wire them together, configure each, and run. Workflows have:

- **Triggers** — manual, webhook, cron schedule
- **Action nodes** — HTTP request, JSON transform, conditional branch, delay
- **AI nodes** — summarize, classify, extract, generate — powered by Groq / Gemini / OpenRouter with **automatic free-tier failover**: providers near their daily cap are skipped pre-emptively (Redis counters), 429/5xx fail over to the next provider, and an all-exhausted chain fails the node *cleanly* (retried with backoff, then `error_class=ai_exhausted`) — the run never crashes. Local 384-dim embeddings run in-process via `sentence-transformers` ($0)
- **Live execution** — every node lights up (pending → running → success/failed) over a WebSocket while the workflow runs

Under the hood: a **Go engine** topologically schedules a DAG of nodes, a **Redis Streams** queue feeds a pool of **stateless Go workers**, and a **Python FastAPI** service handles all LLM calls with multi-provider failover.

## Why bother building this?

A workflow engine is a real distributed-systems problem: DAG execution, parallel branches, a job queue with at-least-once delivery, retry/backoff, scheduling, idempotency, a plugin system, and live monitoring. These are the exact problems Airflow, Temporal, and n8n solve. A working miniature proves senior-level systems thinking in a way that CRUD apps and API wrappers can't.

---

## Tech stack

| Layer | Choice | Why |
|---|---|---|
| Frontend | Next.js 14 (App Router) + TypeScript + Tailwind + shadcn/ui | Mature, fast |
| Visual editor | [React Flow](https://reactflow.dev/) (`@xyflow/react`) | Purpose-built free node-graph library |
| Animation | Framer Motion | Live node-state transitions |
| API gateway | Node 20 + Express + Socket.io | Mature; WS for live execution |
| Workflow engine + workers | **Go 1.22** | Concurrency model ideal for job execution |
| AI service | Python 3.11 + FastAPI | LLM/embedding ecosystem |
| Job queue | **Redis 7** Streams + consumer groups | Self-hosted, at-least-once delivery |
| Primary DB | **PostgreSQL 16** + pgvector | Workflows, runs, users, vectors |
| LLM providers | **Groq → Gemini → OpenRouter** (failover) | All free tier; no credit card |
| Embeddings | `sentence-transformers/all-MiniLM-L6-v2` (local) | $0 forever |
| Observability | OpenTelemetry → OTel Collector → Grafana **Tempo** (traces) · Prometheus (metrics) · Loki (logs), one Grafana | Free, self-hosted |
| Containers | Docker + docker-compose | Local dev |
| Orchestration | Kubernetes via [`kind`](https://kind.sigs.k8s.io/) | Local only — never paid cloud |
| IaC | Terraform 1.6+ | Written + `plan`-clean (intentionally **never applied**) |
| CI | GitHub Actions free tier | — |

### 🟢 The zero-cost constraint

Helmsman is built under a **hard rule: no paid APIs, no paid clouds, ever.** Every component above is either self-hosted in Docker or runs on a free tier you can sign up for without a credit card. This isn't a workaround — it forces the AI layer to handle real free-tier rate limits with multi-provider failover, which is itself a resume-worthy feature. See [ADR-001](.helm/DECISIONS.md#adr-001-zero-cost-constraint-is-a-project-invariant).

---

## Architecture (one screen)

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
  OpenTelemetry traces → OTel Collector → Tempo · Prometheus (metrics) · Loki (logs) — one Grafana
```

Full deep dive: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

---

## Quick start

> **Most services land in their respective sprints (1–12). Until then, `make` targets that depend on missing services print a friendly notice instead of failing.**

```bash
git clone <repo> helmsman
cd helmsman
cp .env.example .env          # then fill in free-tier LLM keys (no card needed)
make help                     # see all targets
make up                       # (post-Sprint 1) bring up the full stack
make seed                     # (post-Sprint 1) seed a demo user + sample workflow
```

The visual editor is at `http://localhost:3000` (demo login `demo@helmsman.local` / `helmsman-demo-dev-only`).

---

## Live execution view (Sprint 10) ✨

Click **Run** on a workflow and watch it execute **node-by-node, live** — the canvas streams every state transition over a WebSocket and animates it. A 3-way fan-out lights up in parallel; the active execution front animates along the edges; clicking any node opens a drawer with its real input/output JSON.

| Parallel fan-out, mid-flight | Completed, all-green |
|---|---|
| ![fan-out](docs/demo/01-showcase-fanout.png) | ![complete](docs/demo/02-showcase-complete.png) |
| **Per-node I/O drawer** | **Resilient: live reconnect** |
| ![drawer](docs/demo/03-node-io-drawer.png) | ![reconnecting](docs/demo/04-reconnecting.png) |

**How it works (the BFF-safe path):** the worker/engine publish each node/run transition on a Redis channel (`helmsman:run:events`); the gateway runs one subscriber and fans events into a per-run Socket.io room. The browser authenticates the socket with a 60-second single-use ticket minted through the Next BFF — the JWT never leaves its httpOnly cookie ([ADR-027](.helm/DECISIONS.md) / [ADR-028](.helm/DECISIONS.md)). The "Showcase: parallel pipeline" workflow above is seeded by `make seed`.

---

## Project layout

```
helmsman/
├── .helm/                # Living memory across Claude sessions (see below)
├── services/
│   ├── frontend/         # Next.js (Sprint 9+)
│   ├── gateway/          # Express + Socket.io (Sprint 2+)
│   ├── go.mod            # Go monorepo (ADR-013, Sprint 5): one module
│   ├── cmd/              #   spanning the engine + worker binaries.
│   │   ├── engine/       #   Go: DAG dispatcher + CLI (Sprint 4+).
│   │   └── worker/       #   Go: Redis-Streams consumer + executor (Sprint 5+).
│   ├── internal/         #   Shared: dag / exec / store / runner / queue / jobs.
│   └── ai-service/       # Python FastAPI (Sprint 8+)
├── packages/
│   └── shared-types/     # DAG JSON schema (TS + Go + Py kept in sync) (Sprint 3+)
├── infra/
│   ├── k8s/              # kind manifests (Sprint 12A)
│   ├── terraform/        # written + plan-only, never applied (Sprint 12B)
│   └── observability/    # Prometheus/Loki/Grafana + Tempo + OTel Collector (Sprint 1 / 11)
├── docs/
│   └── ARCHITECTURE.md
├── scripts/
└── .github/workflows/
```

---

## How this project is built — the `.helm/` memory system

Helmsman is built across many Claude Code sessions following the contract in [`HELMSMAN_MASTER_PROMPT.md`](HELMSMAN_MASTER_PROMPT.md). To resume work in a fresh session, paste that file followed by [`SESSION_START.md`](SESSION_START.md):

```bash
cat HELMSMAN_MASTER_PROMPT.md SESSION_START.md   # copy → paste into Claude Code
```

A single Claude session is stateless and has finite context, so all project state lives in version-controlled markdown under [`.helm/`](.helm/):

| File | Purpose |
|---|---|
| [PROGRESS.md](.helm/PROGRESS.md) | Master sprint/story status board |
| [SPRINT_LOG.md](.helm/SPRINT_LOG.md) | Detailed sprint plans + user stories |
| [HANDOFF.md](.helm/HANDOFF.md) | Next-session instructions (overwritten each session) |
| [DECISIONS.md](.helm/DECISIONS.md) | Architecture Decision Records |
| [BUGS.md](.helm/BUGS.md) | Known bugs / blockers |
| [QUESTIONS.md](.helm/QUESTIONS.md) | Deferred questions for the human |
| [RETROSPECTIVE.md](.helm/RETROSPECTIVE.md) | Post-sprint reflections |
| [GAP_REPORT.md](.helm/GAP_REPORT.md) | Per-sprint gap-scan output |
| [CHANGELOG.md](.helm/CHANGELOG.md) | Human-readable changelog |
| [RUNBOOK.md](.helm/RUNBOOK.md) | How to run / inspect everything |

Every session reads PROGRESS + HANDOFF first, executes one user story at a time against a strict Definition of Done, then writes a fresh HANDOFF before ending. This is what makes a multi-month build possible.

---

## Status

See [PROGRESS.md](.helm/PROGRESS.md) for the full sprint board.

| Sprint | Status |
|---|---|
| 0 — Foundation | ✅ |
| 1 — Infrastructure | ✅ |
| 2 — Auth + gateway | ✅ |
| 3 — Workflow CRUD + DAG schema | ✅ |
| 4 — Engine: DAG execution core | ✅ |
| 5 — Redis queue + worker pool | ✅ |
| 6 — Parallelism + retries + backoff + cancellation | ✅ |
| 7 — Triggers: webhook + cron | ✅ |
| 8 — AI node service (LLM failover) | ✅ |
| 9 — Frontend: visual editor (React Flow) | ✅ |
| 10 — Live execution view (WebSocket, animated nodes) | ✅ |
| 11 — Plugin system + credentials + observability (OTel→Tempo) | ✅ |
| 12 — K8s (kind) + Terraform plan + load test + polish | ⬜ |

---

## License

TBD (defaulting to MIT once a license is added in Sprint 12).
