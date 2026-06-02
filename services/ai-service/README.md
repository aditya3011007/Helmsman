# Helmsman AI Service

FastAPI service that executes the workflow engine's `ai.*` nodes by routing LLM
requests across **free-tier** providers with backoff, failover, and pre-emptive
near-cap skipping. The Go worker's `ai.*` executors POST here; the service tries
**Groq → Gemini → OpenRouter** in order and never crashes a workflow run — when
every provider is exhausted it returns a structured error the worker classifies
as transient (retried with backoff) and ultimately surfaces as a clean node
failure.

> **Zero-cost:** all three providers offer a free tier obtainable **without a
> credit card**. Local embeddings run fully in-process via
> `sentence-transformers`. No paid resource is ever provisioned.

## Status

| Story | Surface | State |
|---|---|---|
| S08-01 | App skeleton + `/health` + Docker + compose | ✅ |
| S08-02 | Provider abstraction + Groq/Gemini/OpenRouter | ✅ |
| S08-03 | Failover router (backoff, all-exhausted error) | ✅ |
| S08-04 | `/ai/summarize` `/ai/classify` `/ai/extract` `/ai/generate` | ✅ |
| S08-05 | `/ai/embed` (sentence-transformers, local) | ✅ |
| S08-07 | Per-provider Redis rate-limit tracking | ✅ |

## Endpoints

| Method | Path | Purpose |
|---|---|---|
| GET | `/health` | Liveness + per-provider key-presence map. No upstream calls. |
| GET | `/docs` | Auto-generated OpenAPI UI (FastAPI). |
| POST | `/ai/summarize` | Summarize `input` (optional `max_words`). |
| POST | `/ai/generate` | Free-form generation (`prompt` = system instruction). |
| POST | `/ai/classify` | Pick one of `labels` for `input`. |
| POST | `/ai/extract` | Extract JSON matching `schema` from `input`. |
| POST | `/ai/embed` | Local 384-dim embedding of `input` (sentence-transformers, $0). |

**Embeddings (`/ai/embed`)** run fully locally via `all-MiniLM-L6-v2` — no
provider, no failover, no network. The model is baked into the Docker image at
build time and warmed in the background at startup, so the first real request
answers in well under a second (a torch-less `make dev` loads it lazily on first
call instead). Request `{"input": "..."}` → `{"result": {"vector": [384 floats],
"model": "...", "dims": 384}, "provider_used": "local", "attempts": [...]}`.

> Note: `ai.embed` is intentionally NOT a workflow node type in Sprint 8 — the
> endpoint exists for Sprint 11's plugin demo (adding an `ai.embed` node via the
> plugin contract alone, no engine-core change).

### Request / response contract

Every op takes a uniform body (op-specific fields where noted) and returns
`{result, provider_used, attempts}` on success, or `{error: {code, message,
attempts}}` on failure. `attempts` is the per-provider failover trail.

**Status codes (ADR-023):** `200` success · `400` invalid_config (e.g. classify
output matches no label, extract output isn't JSON) · `422` request validation
(blank `input`, missing `labels`/`schema`) · `502` all_providers_exhausted ·
`503` no_keys_configured.

```bash
# Summarize (needs at least one provider key set)
curl -s -X POST localhost:4200/ai/summarize -H 'Content-Type: application/json' -d '{
  "prompt": "Summarize the following text.",
  "input": "Helmsman is a self-hosted AI workflow automation engine ...",
  "max_words": 50
}' | python -m json.tool

# Generate (prompt is the system instruction)
curl -s -X POST localhost:4200/ai/generate -H 'Content-Type: application/json' -d '{
  "prompt": "You are a haiku poet.", "input": "the ocean at dawn"
}'

# Classify into one of the given labels
curl -s -X POST localhost:4200/ai/classify -H 'Content-Type: application/json' -d '{
  "prompt": "Classify the sentiment.", "input": "I love this!",
  "labels": ["positive", "negative", "neutral"]
}'

# Extract structured JSON matching a schema
curl -s -X POST localhost:4200/ai/extract -H 'Content-Type: application/json' -d '{
  "prompt": "Extract the person.", "input": "Ada Lovelace, age 36",
  "schema": {"type": "object", "properties": {"name": {"type": "string"}, "age": {"type": "integer"}}}
}'

# Pin a specific provider (no failover):
#   add  "provider_preference": "gemini"   to any body above.
```

With no keys configured, every `/ai/*` call returns `503 no_keys_configured`
listing each provider as `skipped_unconfigured` — the service stays healthy.

### `GET /health`

```json
{
  "status": "ok",
  "version": "0.8.0",
  "providers_configured": { "groq": false, "gemini": false, "openrouter": false }
}
```

The booleans report whether each provider's API key env var is set and
non-empty — **not** whether the key is valid or the provider reachable (that
would make the probe slow). A provider with no key is simply skipped by the
failover router at request time, so an all-`false` map still means a *live*
service. This is why the stack comes up healthy **before** you've obtained any
keys.

## Environment variables

All names mirror the repo-root `.env.example` (Sprint 0). Every var has a safe
default so a key-less `docker compose up` boots a healthy service.

| Var | Default | Notes |
|---|---|---|
| `AI_SERVICE_PORT` | `4200` | uvicorn bind port. |
| `GROQ_API_KEY` | _(empty)_ | Free tier — see "Getting keys" below. |
| `GROQ_MODEL` | `llama-3.3-70b-versatile` | |
| `GEMINI_API_KEY` | _(empty)_ | |
| `GEMINI_MODEL` | `gemini-2.5-flash` | |
| `OPENROUTER_API_KEY` | _(empty)_ | |
| `OPENROUTER_MODEL` | `meta-llama/llama-3.1-8b-instruct:free` | A free community model. |
| `EMBEDDING_MODEL` | `sentence-transformers/all-MiniLM-L6-v2` | Local, 384-dim (S08-05). |
| `GROQ_DAILY_LIMIT` | `14400` | Soft cap hint for the rate-limit tracker (S08-07). |
| `GEMINI_DAILY_LIMIT` | `1500` | |
| `OPENROUTER_DAILY_LIMIT` | `200` | |
| `AI_PROVIDER_SAFETY_MARGIN` | `20` | Skip a provider within this many calls of its cap (S08-07). |
| `REDIS_URL` | `redis://redis:6379/9` | DB 9 — isolated from gateway/engine/worker (DB 0). Used by S08-07. |

## Getting free-tier API keys (no credit card)

| Provider | Sign-up | Free tier |
|---|---|---|
| **Groq** | <https://groq.com> → API keys | ~14,400 req/day, very fast (LPU). |
| **Google Gemini** | <https://aistudio.google.com> → Get API key | ~1,500 req/day, 1M context. |
| **OpenRouter** | <https://openrouter.ai> → Keys | Varies by model; `:free` models are $0. |

Put them in the repo-root `.env` (gitignored); `.env.example` has the
placeholders. The service reads them at request time — you can add keys and
restart just this service (`docker compose up -d ai-service`) without rebuilding.

## Local development

```bash
make -C services/ai-service install      # runtime + dev deps into your active python
make -C services/ai-service dev           # uvicorn --reload on :4200
make -C services/ai-service lint          # ruff
make -C services/ai-service typecheck     # mypy
make -C services/ai-service test-unit     # pytest
```

Or via Docker / compose (canonical):

```bash
docker compose up -d --build ai-service
curl -s localhost:4200/health | python -m json.tool
```

## Dependencies & licenses (all permissive OSS, $0)

| Package | License | Role |
|---|---|---|
| fastapi | MIT | Web framework. |
| uvicorn | BSD-3 | ASGI server. |
| httpx | BSD-3 | Async HTTP client (+ FastAPI TestClient backend). |
| pydantic | MIT | Request/response validation. |
| python-dotenv | BSD-3 | Local `.env` loading. |

Provider SDKs (`groq`, `google-generativeai`, `openai` — all Apache-2.0) arrive
in S08-02; `sentence-transformers` (Apache-2.0) + `torch` CPU wheel (BSD-3) in
S08-05; `redis` (MIT) in S08-07.

## Layout

```
services/ai-service/
├── app/
│   ├── __init__.py        # package + version
│   ├── config.py          # env snapshot + live provider-key presence
│   ├── main.py            # FastAPI app + /health
│   ├── providers/         # LLMProvider impls (S08-02 / S08-05)
│   └── routers/           # /ai/* endpoints (S08-04 / S08-05)
├── tests/
│   └── test_health.py
├── Dockerfile             # python:3.11-slim, stdlib healthcheck
├── Makefile               # install / lint / typecheck / test-unit
├── pyproject.toml         # ruff / mypy / pytest config (NO deps)
├── requirements.txt       # runtime deps (CI + image install from here)
└── requirements-dev.txt   # + pytest / ruff / mypy
```
