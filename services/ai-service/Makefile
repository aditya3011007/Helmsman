# Helmsman ai-service — per-service Makefile.
# Invoked by the root Makefile's per-service fan-out (make lint / typecheck /
# test-unit). Mirrors the gateway's convention: each quality gate depends on
# `install` so a fresh checkout (or CI) is self-bootstrapping. pip's own
# up-to-date check makes the repeated install cheap.

SHELL := /bin/bash
.DEFAULT_GOAL := help

PY  ?= python3
PIP ?= $(PY) -m pip

.PHONY: help install dev lint lint-fix typecheck test-unit test-coverage clean

help:
	@echo "ai-service targets: install dev lint lint-fix typecheck test-unit test-coverage clean"

# Installs runtime + dev deps (requirements-dev.txt pulls in requirements.txt).
install:
	$(PIP) install -r requirements-dev.txt

dev: install
	$(PY) -m uvicorn app.main:app --reload --host 0.0.0.0 --port $${AI_SERVICE_PORT:-4200}

lint: install
	$(PY) -m ruff check app tests

lint-fix: install
	$(PY) -m ruff check --fix app tests

typecheck: install
	$(PY) -m mypy

test-unit: install
	$(PY) -m pytest

test-coverage: install
	$(PY) -m pytest --cov=app --cov-report=term-missing

clean:
	rm -rf .pytest_cache .mypy_cache .ruff_cache app/__pycache__ tests/__pycache__ app/**/__pycache__
