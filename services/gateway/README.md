# @helmsman/gateway

The Helmsman API gateway. Express 4 + Socket.io running on Node 20. Handles authentication, will proxy workflow CRUD to the engine in Sprint 3+, and fans out live-execution events over WebSocket in Sprint 10.

## What's in here as of Sprint 2

- Auth: register / login / refresh (rotation) / logout / `GET /users/me`
- JWT access (15m) + refresh (7d) — refresh tokens tracked in Redis with rotation and revocation
- Per-IP rate limiter (default 100 req/min, Redis-backed, sliding window)
- `GET /health` reporting Postgres + Redis liveness
- `GET /metrics` for Prometheus
- `X-Trace-Id` propagation + pino structured logs
- Socket.io server attached (no handlers yet — wired up in Sprint 10)

## Running

```bash
# From repo root: bring up postgres + redis (Sprint 1 infrastructure)
make up

# From this directory: install + start in watch mode
npm install
npm run dev          # tsx-watch on src/index.ts

# Or run the compiled version
npm run build && npm start
```

Default ports:
- Gateway HTTP: `http://localhost:4001` (host → container 4000)
- Health probe: `http://localhost:4001/health`
- Prometheus metrics: `http://localhost:4001/metrics`
- WebSocket (Sprint 10+): `ws://localhost:4001/ws`

## Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `POST` | `/auth/register` | — | Create account → `{user, accessToken, refreshToken, ...}` |
| `POST` | `/auth/login` | — | Exchange creds for tokens |
| `POST` | `/auth/refresh` | — | Rotate the refresh token; returns new pair |
| `POST` | `/auth/logout` | — | Revoke a refresh token (idempotent) |
| `GET` | `/users/me` | Bearer | Current user profile |
| `GET` | `/health` | — | `{status, services:{postgres, redis}}` |
| `GET` | `/metrics` | — | Prometheus exposition format |

Full request/response schemas: [`openapi.yaml`](./openapi.yaml).

## Environment

The gateway reads its config from environment variables (validated via zod on boot).
A complete reference lives in the repo-root [`.env.example`](../../.env.example);
the gateway-specific ones are:

| Var | Default | Notes |
|---|---|---|
| `GATEWAY_PORT` | `4000` | Inside the container. Host port mapping is `4001` (compose). |
| `DATABASE_URL` | `postgresql://helmsman:…@postgres:5432/helmsman` | Inside compose network. |
| `REDIS_URL` | `redis://redis:6379/0` | Inside compose network. |
| `JWT_SECRET` | _required_ | ≥ 16 chars. Generate dev value with `openssl rand -base64 32`. |
| `JWT_ACCESS_TTL` | `15m` | Format `<n><s\|m\|h\|d>` or raw seconds. |
| `JWT_REFRESH_TTL` | `7d` | Same format. |
| `RATE_LIMIT_PER_MIN` | `100` | Per-IP per-minute. |
| `LOG_LEVEL` | `info` | One of pino's levels including `silent`. |

## Testing

Tests run against the live Sprint-1 Postgres + Redis (no mocks of those — see ADR-005).

```bash
npm test                # one-shot
npm run test:watch      # watch mode
npm run test:coverage   # with v8 coverage report → coverage/
```

Coverage thresholds (enforced by vitest): 80% lines / functions / statements, 70% branches.

The auth integration tests use a unique `test+<ts>_<n>@helmsman.test` email per test;
cleanup at sprint-suite start/end removes only those synthetic rows
(`DELETE FROM users WHERE email LIKE 'test+%@helmsman.test'`).
The seeded demo user (`demo@helmsman.local`) is intentionally untouched and
used by `tests/auth.test.ts` to validate that `bcryptjs.compare` reads
pgcrypto's `$2a$` hash format.

## Quality gates (root `make` invokes these via fan-out)

```bash
make lint        # eslint, max 0 warnings
make typecheck   # tsc --noEmit
make test-unit   # vitest run
make build       # tsc → dist/
```

## Architecture notes

- **Stateless.** Every request is independently authenticated by JWT. The only shared state is Redis (refresh tokens, rate-limit counters) and Postgres.
- **`pg` over Prisma.** Schema is canonical SQL in `infra/postgres/init/`; the gateway writes hand-rolled queries through a thin `src/db/query.ts` (`query<T>`, `one<T>`, `tx<T>`). See [ADR-005](../../.helm/DECISIONS.md#adr-005-postgres-access-layer--raw-pg--thin-typed-query-helpers-not-prisma--drizzle).
- **Refresh-token rotation.** Each refresh issues a new pair and invalidates the previous `jti` in Redis. A stolen refresh token replayed after a legitimate rotation is rejected — this is the standard "refresh token reuse detection" pattern.
- **Fail-open rate limiter.** If Redis is unreachable, the limiter logs and allows the request rather than black-holing the API. The `/health` endpoint will surface the outage in parallel.
