# Helmsman engine — multi-stage Dockerfile.
#
# Build context is repo root (set in docker-compose.yml) so the engine can
# read packages/shared-types/dist/dag-schema.json without juggling
# parent-of-context paths. Per the Sprint-5 monorepo layout (ADR-013) the
# Go module rooted at services/ spans every binary under cmd/.

# ───── Build stage ───────────────────────────────────────────────────────────
FROM golang:1.25-alpine AS build

RUN apk add --no-cache git make ca-certificates

WORKDIR /src/services

# Copy module manifest first so dependency layers cache independently.
COPY services/go.mod services/go.sum* ./
RUN go mod download

# Engine + shared internal/ + tests/. The .dockerignore beside this file
# excludes the other services (gateway/frontend/ai-service) and the worker
# (which builds via its own Dockerfile) from the build context.
COPY services/. ./

ARG VERSION=dev
ARG GIT_SHA=unknown
ARG BUILD_DATE=unknown

RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags "-s -w \
      -X github.com/helmsman/helmsman/internal/version.Version=${VERSION} \
      -X github.com/helmsman/helmsman/internal/version.Commit=${GIT_SHA} \
      -X github.com/helmsman/helmsman/internal/version.BuildDate=${BUILD_DATE}" \
    -o /out/engine ./cmd/engine

# ───── Runtime stage ─────────────────────────────────────────────────────────
FROM alpine:3.20 AS runtime

RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S helmsman \
 && adduser -S -G helmsman -h /home/helmsman helmsman

WORKDIR /app

COPY --from=build /out/engine /usr/local/bin/engine

# Shared-types DAG JSON Schema artifact. The engine looks for it at this
# path (one of SchemaSearchPaths in internal/dag/schema.go). The build
# context MUST include packages/shared-types/dist — Dockerfile.dockerignore
# explicitly un-excludes it.
COPY packages/shared-types/dist/dag-schema.json /opt/shared-types/dist/dag-schema.json

USER helmsman
ENV ENGINE_LOG_FORMAT=json

ENTRYPOINT ["engine"]
CMD ["help"]
