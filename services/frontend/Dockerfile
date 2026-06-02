# Helmsman frontend — multi-stage Next.js (standalone output).
#
# BUILD CONTEXT must be the repo root (not services/frontend/) so the build sees
# the workspace manifests + the @helmsman/shared-types package. docker-compose's
# `frontend` service sets `context: ./` accordingly.

# ─── Stage 1: build ─────────────────────────────────────────────────────────
FROM node:20-alpine AS builder
WORKDIR /app

# Workspace manifests first so the npm ci layer cache survives source edits.
COPY package.json package-lock.json* ./
COPY packages/shared-types/package.json packages/shared-types/
COPY services/frontend/package.json services/frontend/

RUN npm ci --no-audit --no-fund

# Build shared-types (the frontend imports its compiled dist/).
COPY packages/shared-types packages/shared-types
RUN npm run build -w @helmsman/shared-types

# Build the frontend (Next standalone output, traced from the repo root).
COPY services/frontend services/frontend
ENV NEXT_TELEMETRY_DISABLED=1
RUN npm run build -w @helmsman/frontend

# ─── Stage 2: runtime ───────────────────────────────────────────────────────
FROM node:20-alpine AS runtime
WORKDIR /app

ENV NODE_ENV=production \
    NEXT_TELEMETRY_DISABLED=1 \
    PORT=3000 \
    HOSTNAME=0.0.0.0

# The standalone bundle carries the server + traced node_modules + a minimal
# root package.json. Static assets + public are copied alongside.
COPY --from=builder --chown=node:node /app/services/frontend/.next/standalone ./
COPY --from=builder --chown=node:node /app/services/frontend/.next/static ./services/frontend/.next/static
COPY --from=builder --chown=node:node /app/services/frontend/public ./services/frontend/public

USER node
EXPOSE 3000

HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=5 \
  CMD wget -q -O /dev/null http://localhost:3000/api/health || exit 1

CMD ["node", "services/frontend/server.js"]
