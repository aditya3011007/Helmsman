<div align="center">

# ⚓ Helmsman

### A self-hosted, AI-powered workflow automation engine — *n8n meets a distributed job runner*

Build workflows visually in the browser. Run them on a distributed Go worker pool. Watch every node execute **live**. Trace a whole run across four services in **one distributed trace**. All on **free-tier infrastructure — $0, no credit card, ever.**

[![CI](https://img.shields.io/badge/CI-GitHub_Actions-2088FF?logo=githubactions&logoColor=white)](.github/workflows)
[![runtime cost](https://img.shields.io/badge/runtime_cost-%240-brightgreen)](.helm/DECISIONS.md)
[![stack](https://img.shields.io/badge/stack-TypeScript_·_Go_·_Python-informational)](#-tech-stack)
[![tracing](https://img.shields.io/badge/observability-OpenTelemetry_→_Tempo-e6522c?logo=opentelemetry&logoColor=white)](#-observability-distributed-tracing)
[![progress](https://img.shields.io/badge/sprints-11_of_12_complete-blue)](.helm/PROGRESS.md)
[![license](https://img.shields.io/badge/license-MIT-black)](LICENSE)

[**Live-execution demo**](#-the-headline-click-run-watch-it-execute-live) · [**Architecture**](#-architecture) · [**Quick start**](#-quick-start-2-minutes) · [**What makes it interesting**](#-what-makes-this-worth-a-look) · [**How it was built**](#-how-this-was-built-an-ai-agent--a-strict-contract)

</div>

---

## What is it?

Helmsman lets you build **automated workflows visually** — drag typed nodes onto a canvas, wire them into a DAG, configure each, hit **Run**, and watch it execute node-by-node in real time. It's the shape of n8n / Zapier / Temporal, rebuilt as a genuine distributed system:

- a **Go engine** topologically schedules the DAG,
- a **Redis Streams** queue fans jobs to a pool of **stateless Go workers** (at-least-once, retries, backoff, idempotency),
- a **Python FastAPI** service runs every LLM call with automatic multi-provider failover,
- a **Next.js** editor streams live execution over a WebSocket,
- and **OpenTelemetry** stitches the whole thing into one distributed trace in Grafana.

**Node types:** triggers (manual · webhook · cron) · actions (HTTP · transform · template · branch · delay) · AI (summarize · classify · extract · generate).

---

## ✨ The headline: click Run, watch it execute live

Click **Run** and the canvas streams every node transition (`pending → running → success/failed`) over a WebSocket and animates it — a 3-way fan-out lights up in parallel, the active front animates along the edges, and clicking any node opens a drawer with its **real input/output JSON**.

| Parallel fan-out, mid-flight | Completed — all green |
|---|---|
| ![fan-out](docs/demo/01-showcase-fanout.png) | ![complete](docs/demo/02-showcase-complete.png) |
| **Per-node I/O drawer** | **Resilient: live socket reconnect** |
| ![drawer](docs/demo/03-node-io-drawer.png) | ![reconnect](docs/demo/04-reconnecting.png) |

<sub>The browser authenticates the socket with a 60-second single-use ticket minted through the Next BFF — the JWT never leaves its httpOnly cookie ([ADR-027](.helm/DECISIONS.md) / [ADR-028](.helm/DECISIONS.md)). Node transitions are published from the Go store layer onto a Redis channel; one gateway subscriber fans them into a per-run Socket.io room.</sub>

---

## 🔭 Observability: one distributed trace per run

Every run emits **one OpenTelemetry trace** that crosses two process boundaries and four services — `gateway → engine → (Redis job queue) → worker → ai-service` — rendered in Grafana Tempo, alongside RED dashboards and file-provisioned alerts. The hard part — propagating trace context **across the Redis job queue** — is done by stamping a W3C `traceparent` onto the job message at a single producer choke point ([ADR-031](.helm/DECISIONS.md)).

| One trace, three services (engine → worker → ai-service) | Run-tracing / RED dashboard |
|---|---|
| ![trace](docs/demo/05-distributed-trace.png) | ![dashboard](docs/demo/06-tracing-dashboard.png) |
| **Grafana-managed alerts (provisioned)** | **Encrypted credentials (AES-256-GCM)** |
| ![alerts](docs/demo/07-alert-rules.png) | ![credentials](docs/demo/08-credentials.png) |

---

## 🎯 What makes this worth a look

This isn't a CRUD app or an API wrapper — it's a working miniature of the exact problems Airflow / Temporal / n8n solve:

- **Real DAG execution** — topological scheduling, parallel fan-out/join with a Redis-Lua atomic pending-parent counter so concurrent completions can't double-dispatch a child.
- **A real job queue** — Redis Streams consumer groups, at-least-once delivery, `XAUTOCLAIM` reclaim of crashed workers, exponential backoff with jitter, a dead-letter stream, and idempotent re-processing.
- **Distributed tracing across a message queue** — the genuinely hard observability problem, solved end-to-end (not just per-service auto-instrumentation).
- **Free-tier AI that survives real rate limits** — Groq → Gemini → OpenRouter failover: providers near their daily cap are skipped pre-emptively (Redis counters), 429/5xx fail over to the next, and an all-exhausted chain fails the *node* cleanly (`error_class=ai_exhausted`) — the **run never crashes**. Embeddings run locally via `sentence-transformers` ($0).
- **A plugin contract** — a new node type is added by touching only two surfaces (a shared-types descriptor + a Go executor); engine core never changes ([ADR-029](.helm/DECISIONS.md)).
- **Encrypted secrets** — credentials are AES-256-GCM encrypted at rest, decrypted only in the worker at execution, injected into requests, and redacted from the run record ([ADR-030](.helm/DECISIONS.md)).
- **Live execution over WebSocket** — with BFF-safe auth and automatic reconnect.
- **A hard zero-cost invariant** — no paid API, no paid cloud, ever ([ADR-001](.helm/DECISIONS.md)). That constraint is what *forces* the interesting engineering (free-tier failover, self-hosted everything, Terraform written but never applied).

---

## 🏗 Architecture

```
┌──────────────────────────────────────────────────────────┐
│           Frontend — Next.js 14 + React Flow editor       │
└───────────────┬────────────────────────┬─────────────────┘
                │ REST (BFF)              │ WebSocket (live runs)
                ▼                         ▼
┌──────────────────────────────────────────────────────────┐
│      Gateway — Express + Socket.io · JWT · rate limit     │
└──────┬────────────────────────────────────────┬──────────┘
       │ REST                                    │ Redis pub/sub
       ▼                                         ▼
┌──────────────┐    enqueue node jobs     ┌──────────────┐
│ engine (Go)  │ ───────────────────────▶ │   Redis 7    │
│ DAG scheduler│                          │ Streams + P/S│
└──────┬───────┘                          └──────┬───────┘
       │                                         │ jobs (carry W3C traceparent)
       ▼                                         ▼
┌──────────────┐      PostgreSQL 16     ┌──────────────────┐
│  run/node    │ ◀───────────────────── │  worker pool     │
│  rows        │                        │  (stateless Go×N)│
└──────────────┘                        └──────┬───────────┘
                                               │ AI node (HTTP)
                                               ▼
                                     ┌────────────────────┐
                                     │ ai-service (Python)│
                                     │ Groq→Gemini→OpenRtr│
                                     └────────────────────┘

Every service → OpenTelemetry → OTel Collector → Tempo (traces)
Metrics → Prometheus · Logs → Promtail→Loki · all in one Grafana
```

Deep dive: **[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)** · Design decisions: **[.helm/DECISIONS.md](.helm/DECISIONS.md)** (31 ADRs).

---

## 🚀 Quick start (2 minutes)

**Prerequisites:** Docker + Docker Compose. That's it — no other local toolchain needed to run it.

```bash
git clone https://github.com/aditya3011007/Helmsman.git
cd Helmsman
make up            # build + start the full stack (postgres, redis, engine, workers, gateway, frontend, observability…)
make seed          # seed a demo user + the 11-node showcase workflow (idempotent)
```

Then open **http://localhost:3000** and log in:

> **`demo@helmsman.local`** / **`helmsman-demo-dev-only`**

Open **“Showcase: parallel pipeline”**, click **Run**, and watch it animate. `make down` stops everything; `make help` lists all targets.

| Service | URL | Notes |
|---|---|---|
| Visual editor | http://localhost:3000 | demo creds above |
| Grafana (traces/metrics/logs) | http://localhost:3001 | `admin` / `admin` |
| Prometheus | http://localhost:9090 | raw metrics |
| Gateway API | http://localhost:4001 | JWT-authenticated |

**AI nodes** work with zero setup in test mode (`AI_TEST_MODE=1 docker compose up -d ai-service`), or drop free-tier keys (`GROQ_API_KEY`, `GEMINI_API_KEY`, `OPENROUTER_API_KEY`) into `.env` for real LLM output — all free tier, no card.

---

## 🧰 Tech stack

| Layer | Choice | Why |
|---|---|---|
| Frontend | Next.js 14 (App Router) · TypeScript · Tailwind · shadcn/ui | Mature, fast, typed end-to-end |
| Visual editor | [React Flow](https://reactflow.dev/) (`@xyflow/react`) + Framer Motion | Purpose-built node-graph library; live node-state animation |
| API gateway | Node 20 · Express · Socket.io | WebSocket fan-out for live execution |
| Engine + workers | **Go 1.25** | Concurrency model ideal for a job runner |
| AI service | Python 3.11 · FastAPI | LLM/embedding ecosystem |
| Job queue | **Redis 7** Streams + consumer groups | Self-hosted, at-least-once delivery |
| Primary DB | **PostgreSQL 16** + pgvector | Workflows, runs, users, vectors |
| LLM providers | **Groq → Gemini → OpenRouter** (failover) | All free tier; no credit card |
| Embeddings | `sentence-transformers/all-MiniLM-L6-v2` (in-process) | $0 forever |
| Observability | **OpenTelemetry → OTel Collector → Grafana Tempo** (traces) · Prometheus (metrics) · Loki (logs) | One Grafana pane, self-hosted |
| Containers | Docker + Docker Compose (13 services) | Local dev |
| Orchestration | Kubernetes via [`kind`](https://kind.sigs.k8s.io/) | Local only — never paid cloud *(Sprint 12)* |
| IaC | Terraform 1.6+ | Written + `plan`-clean, **intentionally never applied** *(Sprint 12)* |
| CI | GitHub Actions (free tier) | — |

---

## 📁 Project layout

```
Helmsman/
├── services/
│   ├── frontend/          # Next.js visual editor + live run view
│   ├── gateway/           # Express + Socket.io — auth, CRUD, WS fan-out
│   ├── cmd/{engine,worker}/ # Go binaries: DAG dispatcher + queue consumer
│   ├── internal/          # Go core: dag · exec · store · runner · queue · jobs · telemetry
│   └── ai-service/        # Python FastAPI — multi-provider LLM failover + embeddings
├── packages/shared-types/ # DAG JSON schema, kept in sync across TS · Go · Python
├── infra/
│   ├── observability/     # Prometheus · Loki · Grafana · Tempo · OTel Collector configs
│   ├── k8s/               # kind manifests (Sprint 12)
│   └── terraform/         # plan-only, never applied (Sprint 12)
├── docs/ARCHITECTURE.md   # the deep dive
└── .helm/                 # the project's "memory" — see below
```

---

## 🤖 How this was built: an AI agent + a strict contract

Helmsman was built end-to-end by an AI coding agent (Claude Code) across a dozen multi-session sprints, under a deliberately rigorous process — this is itself part of the experiment. Because any single agent session is stateless with finite context, **all project state lives in version-controlled markdown** under [`.helm/`](.helm/):

| File | Purpose |
|---|---|
| [PROGRESS.md](.helm/PROGRESS.md) | Master sprint/story board with per-story evidence |
| [SPRINT_LOG.md](.helm/SPRINT_LOG.md) | Detailed sprint plans + user stories + acceptance criteria |
| [DECISIONS.md](.helm/DECISIONS.md) | 31 Architecture Decision Records |
| [HANDOFF.md](.helm/HANDOFF.md) | Next-session instructions (rewritten every session) |
| [RETROSPECTIVE.md](.helm/RETROSPECTIVE.md) · [CHANGELOG.md](.helm/CHANGELOG.md) · [BUGS.md](.helm/BUGS.md) | Reflections, changelog, bug ledger |

Each session reads the board + handoff, executes **one user story at a time** against a strict Definition of Done (tests, docs, a real screenshot per UI story, no placeholders), then writes a fresh handoff. That discipline is what makes a coherent multi-month build tractable — the ADRs and retros read like a real engineering team's paper trail.

---

## 📊 Status — 11 of 12 sprints complete

| Sprint | | Sprint | |
|---|---|---|---|
| 0 — Foundation | ✅ | 6 — Parallelism · retries · backoff · cancel | ✅ |
| 1 — Infrastructure | ✅ | 7 — Triggers: webhook + cron | ✅ |
| 2 — Auth + gateway | ✅ | 8 — AI node service (LLM failover) | ✅ |
| 3 — Workflow CRUD + DAG schema | ✅ | 9 — Frontend: visual editor (React Flow) | ✅ |
| 4 — Engine: DAG execution core | ✅ | 10 — Live execution view (WebSocket) | ✅ |
| 5 — Redis queue + worker pool | ✅ | 11 — Plugins · credentials · observability | ✅ |
| | | 12 — kind · Terraform plan · load test · v1.0.0 | 🔜 |

Full board: [.helm/PROGRESS.md](.helm/PROGRESS.md).

---

## 📜 License

[MIT](LICENSE) — free to use, learn from, and build on.
