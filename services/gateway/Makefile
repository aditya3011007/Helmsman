# Helmsman gateway — per-service Makefile.
# Invoked by the root Makefile's per-service fan-out (make lint / typecheck / test-unit).
#
# Under the npm-workspaces layout (ADR-008) the gateway's deps are hoisted
# to the repo-root node_modules; the local `services/gateway/node_modules`
# is normally absent. The previous `node_modules: package.json` + `touch`
# stamp logic created a zero-byte FILE at that path under workspaces,
# colliding with Vitest's mkdir of `node_modules/.vite/...` (BUG-002,
# resolved in S04-12). The `install` target now delegates to npm from
# the repo root; npm's own up-to-date check covers the redundancy.

SHELL := /bin/bash
.DEFAULT_GOAL := help

NPM ?= npm

.PHONY: help install dev build start lint lint-fix typecheck test-unit test-coverage clean

help:
	@echo "gateway targets: install dev build start lint typecheck test-unit test-coverage clean"

# Workspace-aware install: runs `npm install` from the repo root so npm
# hoists into root node_modules. PHONY (no stamp file) to avoid the
# collision with services/gateway/node_modules that Vitest expects to
# be a directory.
install:
	cd ../.. && $(NPM) install

dev: install
	$(NPM) run dev

build: install
	$(NPM) run build

start:
	$(NPM) start

lint: install
	$(NPM) run lint

lint-fix: install
	$(NPM) run lint:fix

typecheck: install
	$(NPM) run typecheck

test-unit: install
	$(NPM) test

test-coverage: install
	$(NPM) run test:coverage

clean:
	rm -rf dist coverage .vitest
