# Helmsman gateway — multi-stage build.
# Stage 1 installs full deps + builds TS → JS. Stage 2 is a slim runtime image
# with only prod deps. Runs as non-root.

# ─── Stage 1: build ─────────────────────────────────────────────────────────
FROM node:20-alpine AS builder
WORKDIR /app

# Install build-time deps first (better layer cache on package.json changes).
COPY package.json package-lock.json* ./
RUN npm ci --no-audit --no-fund

COPY tsconfig.json tsconfig.build.json ./
COPY src ./src
RUN npm run build

# Prune to production deps for the runtime image.
RUN npm prune --production

# ─── Stage 2: runtime ───────────────────────────────────────────────────────
FROM node:20-alpine AS runtime
WORKDIR /app

# Run as the built-in non-root `node` user.
ENV NODE_ENV=production \
    NPM_CONFIG_UPDATE_NOTIFIER=false

COPY --from=builder --chown=node:node /app/node_modules ./node_modules
COPY --from=builder --chown=node:node /app/dist ./dist
COPY --chown=node:node package.json ./

USER node

EXPOSE 4000

HEALTHCHECK --interval=10s --timeout=3s --start-period=15s --retries=5 \
  CMD wget -q -O /dev/null http://localhost:4000/health || exit 1

CMD ["node", "dist/index.js"]
