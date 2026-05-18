# Helmsman gateway — per-service Makefile.
# Invoked by the root Makefile's per-service fan-out (make lint / typecheck / test-unit).

SHELL := /bin/bash
.DEFAULT_GOAL := help

NPM ?= npm

.PHONY: help install dev build start lint lint-fix typecheck test-unit test-coverage clean

help:
	@echo "gateway targets: install dev build start lint typecheck test-unit test-coverage clean"

install: node_modules

node_modules: package.json
	$(NPM) install
	@touch node_modules  # touch to satisfy file-time prerequisite

dev: node_modules
	$(NPM) run dev

build: node_modules
	$(NPM) run build

start:
	$(NPM) start

lint: node_modules
	$(NPM) run lint

lint-fix: node_modules
	$(NPM) run lint:fix

typecheck: node_modules
	$(NPM) run typecheck

test-unit: node_modules
	$(NPM) test

test-coverage: node_modules
	$(NPM) run test:coverage

clean:
	rm -rf dist coverage .vitest
