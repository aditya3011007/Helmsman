# Helmsman gateway — multi-stage build.
#
# IMPORTANT: this Dockerfile expects the BUILD CONTEXT to be the repo root,
# not `services/gateway/`. The gateway depends on the `@helmsman/shared-types`
# workspace (ADR-008), so the build needs visibility into both
# `services/gateway/` and `packages/shared-types/`. docker-compose.yml's
# `gateway` service sets `context: ./` accordingly.
#
# Stage 1 installs all workspace deps + builds shared-types + builds gateway.
# Stage 2 is a slim runtime image with pruned prod deps.

# ─── Stage 1: build ─────────────────────────────────────────────────────────
FROM node:20-alpine AS builder
WORKDIR /app

# Workspace manifests first so npm ci layer cache survives source edits.
COPY package.json package-lock.json* ./
COPY packages/shared-types/package.json packages/shared-types/
COPY services/gateway/package.json services/gateway/

RUN npm ci --no-audit --no-fund

# Build shared-types first (the gateway imports its compiled output).
COPY packages/shared-types packages/shared-types
RUN npm run build -w @helmsman/shared-types

# Now build the gateway.
COPY services/gateway services/gateway
RUN npm run build -w @helmsman/gateway

# Prune to production deps across all workspaces.
RUN npm prune --omit=dev

# ─── Stage 2: runtime ───────────────────────────────────────────────────────
FROM node:20-alpine AS runtime
WORKDIR /app

ENV NODE_ENV=production \
    NPM_CONFIG_UPDATE_NOTIFIER=false

# Workspace layout: gateway needs the root node_modules (with hoisted deps)
# AND the shared-types dist/ available at @helmsman/shared-types.
COPY --from=builder --chown=node:node /app/node_modules ./node_modules
COPY --from=builder --chown=node:node /app/packages/shared-types/dist ./packages/shared-types/dist
COPY --from=builder --chown=node:node /app/packages/shared-types/package.json ./packages/shared-types/
COPY --from=builder --chown=node:node /app/services/gateway/dist ./services/gateway/dist
COPY --from=builder --chown=node:node /app/services/gateway/package.json ./services/gateway/
COPY --chown=node:node package.json ./

USER node

WORKDIR /app/services/gateway

EXPOSE 4000

HEALTHCHECK --interval=10s --timeout=3s --start-period=15s --retries=5 \
  CMD wget -q -O /dev/null http://localhost:4000/health || exit 1

# --import loads the OTel SDK before app code so ESM auto-instrumentation can
# hook module loads (Sprint 11 / S11-05, ADR-031).
CMD ["node", "--import", "./dist/tracing.js", "dist/index.js"]
