# Helmsman worker — multi-stage Dockerfile.
#
# Build context is repo root (set in docker-compose.yml). Per ADR-013
# the worker shares the services/ Go module with the engine, so the
# build copies the whole services/ tree (filtered by the sibling
# Dockerfile.dockerignore).

# ───── Build stage ───────────────────────────────────────────────────────────
FROM golang:1.25-alpine AS build

RUN apk add --no-cache git make ca-certificates

WORKDIR /src/services

COPY services/go.mod services/go.sum* ./
RUN go mod download

COPY services/. ./

ARG VERSION=dev
ARG GIT_SHA=unknown
ARG BUILD_DATE=unknown

RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags "-s -w \
      -X github.com/helmsman/helmsman/internal/version.Version=${VERSION} \
      -X github.com/helmsman/helmsman/internal/version.Commit=${GIT_SHA} \
      -X github.com/helmsman/helmsman/internal/version.BuildDate=${BUILD_DATE}" \
    -o /out/worker ./cmd/worker

# ───── Runtime stage ─────────────────────────────────────────────────────────
FROM alpine:3.20 AS runtime

RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S helmsman \
 && adduser -S -G helmsman -h /home/helmsman helmsman

WORKDIR /app

COPY --from=build /out/worker /usr/local/bin/worker

# Shared-types DAG JSON Schema artifact. S05-05's processor re-parses
# the DAG on every job inside Processor.process so the worker needs the
# same schema artifact the engine ships. Path matches one of
# SchemaSearchPaths in internal/dag/schema.go. See BUG-003.
COPY packages/shared-types/dist/dag-schema.json /opt/shared-types/dist/dag-schema.json

USER helmsman
ENV ENGINE_LOG_FORMAT=json

ENTRYPOINT ["worker"]
