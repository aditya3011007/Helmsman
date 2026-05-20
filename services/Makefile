# Helmsman — Go monorepo Makefile.
#
# Single Go module at services/ (module path github.com/helmsman/helmsman)
# spans every Go binary under cmd/. See ADR-013 for the layout rationale.
# Invoked by the root Makefile's per-service fan-out (make lint /
# typecheck / test-unit / build-all).

SHELL := /bin/bash
.DEFAULT_GOAL := help

GO ?= go
BIN_DIR := bin
PKG := ./...

# Build-time identification injected into internal/version.
GIT_SHA   := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TS  := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION   ?= dev
LDFLAGS   := -s -w \
	-X github.com/helmsman/helmsman/internal/version.Version=$(VERSION) \
	-X github.com/helmsman/helmsman/internal/version.Commit=$(GIT_SHA) \
	-X github.com/helmsman/helmsman/internal/version.BuildDate=$(BUILD_TS)

.PHONY: help build build-engine build-worker run-engine version \
        lint typecheck test-unit test-coverage clean tidy

help:
	@echo "Go monorepo targets:"
	@echo "  build           Build every binary under cmd/"
	@echo "  build-engine    Build cmd/engine → bin/engine"
	@echo "  build-worker    Build cmd/worker → bin/worker"
	@echo "  lint            golangci-lint (if installed, else go vet)"
	@echo "  typecheck       go vet ./..."
	@echo "  test-unit       go test ./..."
	@echo "  test-coverage   go test with coverage → coverage.out"
	@echo "  tidy            go mod tidy"
	@echo "  clean           rm bin/ + coverage.out"

# ───────── Build ─────────
# `build` builds every binary present under cmd/.
build: build-engine build-worker

build-engine: $(BIN_DIR)
	$(GO) build -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/engine ./cmd/engine

build-worker: $(BIN_DIR)
	$(GO) build -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/worker ./cmd/worker

$(BIN_DIR):
	@mkdir -p $(BIN_DIR)

run-engine: build-engine
	./$(BIN_DIR)/engine

version: build-engine
	./$(BIN_DIR)/engine version

# ───────── Quality gates ─────────
lint:
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run $(PKG); \
	else \
		echo "→ golangci-lint not installed locally; falling back to 'go vet'."; \
		$(GO) vet $(PKG); \
	fi

typecheck:
	$(GO) vet $(PKG)

test-unit:
	$(GO) test -count=1 $(PKG)

test-coverage:
	$(GO) test -count=1 -covermode=atomic -coverprofile=coverage.out $(PKG)
	@$(GO) tool cover -func=coverage.out | tail -1

tidy:
	$(GO) mod tidy

clean:
	rm -rf $(BIN_DIR) coverage.out
