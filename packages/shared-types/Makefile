# Helmsman shared-types — per-package Makefile.
# Invoked by the root Makefile's per-service fan-out.
# (The fan-out walks services/* — but Make-level targets here let us also
# build/test shared-types directly via the root-level npm scripts.)

SHELL := /bin/bash
.DEFAULT_GOAL := help

NPM ?= npm

.PHONY: help install build typecheck lint test-unit test-coverage clean

help:
	@echo "shared-types targets: install build typecheck lint test-unit test-coverage clean"

install:
	$(NPM) install --workspaces=false || true   # workspace install happens at repo root

build:
	$(NPM) run build

typecheck:
	$(NPM) run typecheck

lint:
	$(NPM) run lint

test-unit:
	$(NPM) test

clean:
	rm -rf dist coverage
