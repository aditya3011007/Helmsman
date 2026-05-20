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

# The worker doesn't currently need the shared-types JSON Schema
# artifact (parsing happens engine-side at run-create time) so we don't
# bake it in. If S05-05 ends up needing to re-validate DAGs on the
# worker side, add the COPY here and un-exclude in Dockerfile.dockerignore.

USER helmsman
ENV ENGINE_LOG_FORMAT=json

ENTRYPOINT ["worker"]
