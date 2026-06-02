# Helmsman Frontend

Next.js 14 (App Router) visual workflow editor — the browser UI for building,
saving, and (Sprint 10) watching workflows execute live.

## Status

| Story | Surface | State |
|---|---|---|
| S09A-01 | Scaffold + Tailwind + shadcn/ui + providers + landing | ✅ this story |
| S09A-02 | Auth pages + httpOnly-cookie BFF (ADR-025) | ⬜ |
| S09A-03 | App shell (sidebar / topbar / dark mode) | ⬜ |
| S09B-* | React Flow canvas + palette + config panel + round-trip | ⬜ |
| S09C-* | Workflows + Runs lists | ⬜ |

## Stack

Next.js 14 · TypeScript (strict) · Tailwind + [shadcn/ui](https://ui.shadcn.com)
· [React Flow](https://reactflow.dev) (`@xyflow/react`, Sprint 9B) · Framer Motion
· [TanStack Query](https://tanstack.com/query) (server state) · Zustand (editor
state) · next-themes (dark default) · sonner (toasts). All MIT/Apache-2.0, $0.

## Architecture notes

- **Single source of truth for node types** is `@helmsman/shared-types` (imported
  via the npm workspace). The palette, the per-node config forms, and client-side
  cycle validation all derive from its `NODE_TYPES` registry + zod schemas —
  adding a node type is a shared-types change only.
- **Auth (ADR-025):** the browser never holds the JWT. Next Route Handlers under
  `src/app/api/auth/*` proxy the gateway and set `httpOnly` cookies; a middleware
  guards the app routes. All gateway calls go browser → Next → gateway.
- **State (ADR-026):** TanStack Query owns server data; Zustand owns the React
  Flow editor working-copy. Save = serialize canvas → DAG JSON → `PUT /workflows/:id`.

## Environment

| Var | Default | Notes |
|---|---|---|
| `GATEWAY_INTERNAL_URL` | `http://gateway:4000` | Server-only base URL for BFF → gateway calls (NOT exposed to the browser). |
| `PORT` | `3000` | Next server port. |

## Develop

```bash
make -C services/frontend dev        # next dev on :3000 (builds shared-types first)
make -C services/frontend lint        # next lint
make -C services/frontend typecheck   # tsc --noEmit
make -C services/frontend test-unit   # vitest
```

Or via compose (canonical): `docker compose up -d --build frontend` then open
<http://localhost:3000>.

## Layout

```
services/frontend/
├── src/
│   ├── app/                # App Router (landing, /api/health, auth + app groups later)
│   ├── components/         # ui/ (shadcn) + providers
│   └── lib/                # utils (cn), api client (later)
├── Dockerfile              # multi-stage, Next standalone, repo-root context
├── Makefile · tailwind.config.ts · next.config.mjs · vitest.config.ts
└── package.json            # @helmsman/frontend (workspace)
```
