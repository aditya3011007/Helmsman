# Helmsman engine — per-service Makefile.
# Invoked by the root Makefile's per-service fan-out (make lint / typecheck / test-unit).

SHELL := /bin/bash
.DEFAULT_GOAL := help

GO ?= go
BIN_DIR := bin
BIN := $(BIN_DIR)/engine
PKG := ./...

# Build-time identification injected into internal/version.
GIT_SHA   := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TS  := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION   ?= dev
LDFLAGS   := -s -w \
	-X github.com/helmsman/engine/internal/version.Version=$(VERSION) \
	-X github.com/helmsman/engine/internal/version.Commit=$(GIT_SHA) \
	-X github.com/helmsman/engine/internal/version.BuildDate=$(BUILD_TS)

.PHONY: help build run version lint typecheck test-unit test-coverage clean tidy

help:
	@echo "engine targets: build run version lint typecheck test-unit test-coverage clean tidy"

# ───────── Build / run ─────────
build: $(BIN_DIR)
	$(GO) build -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/engine

$(BIN_DIR):
	@mkdir -p $(BIN_DIR)

run: build
	./$(BIN)

version: build
	./$(BIN) version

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
