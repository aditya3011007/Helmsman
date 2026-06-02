# Helmsman frontend — per-service Makefile.
# Invoked by the root Makefile's per-service fan-out (make lint / typecheck /
# test-unit). Workspace-aware: deps hoist to the repo-root node_modules, so
# every target installs from the root (mirrors the gateway, ADR-008 / BUG-002).

SHELL := /bin/bash
.DEFAULT_GOAL := help

NPM ?= npm

.PHONY: help install dev build start lint typecheck test-unit clean

help:
	@echo "frontend targets: install dev build start lint typecheck test-unit clean"

# shared-types must be built before the frontend type-checks against its dist/.
install:
	cd ../.. && $(NPM) install && $(NPM) run build:shared-types

dev: install
	$(NPM) run dev

build: install
	$(NPM) run build

start:
	$(NPM) start

lint: install
	$(NPM) run lint

typecheck: install
	$(NPM) run typecheck

test-unit: install
	$(NPM) test

clean:
	rm -rf .next node_modules
