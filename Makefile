# Helmsman — root Makefile.
# Cross-service orchestration. Per-service Makefiles live under services/*/.
# Targets that depend on services not yet scaffolded print a friendly notice
# instead of failing — they wire up automatically as each sprint lands.

SHELL := /bin/bash
.DEFAULT_GOAL := help

COMPOSE  := docker compose

# Per ADR-013 (Sprint 5) the engine + worker share a single Go module at
# services/. Other services keep their own per-service Makefile. The
# fan-out iterates over Makefile paths rather than sub-directory names.
SERVICE_MAKEFILES := services/frontend services/gateway services services/ai-service

# ───────── Help ─────────
.PHONY: help
help: ## Show available targets
	@awk 'BEGIN {FS = ":.*?## "; printf "\nHelmsman targets:\n\n"} \
		/^[a-zA-Z0-9_.-]+:.*?## / { printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)
	@echo ""

# ───────── Lifecycle ─────────
.PHONY: up
up: ## Start full stack via docker-compose (Sprint 1+)
	@if [ -f docker-compose.yml ]; then $(COMPOSE) up -d; \
	else echo "docker-compose.yml not yet present (lands in Sprint 1)."; fi

.PHONY: down
down: ## Stop full stack
	@if [ -f docker-compose.yml ]; then $(COMPOSE) down; \
	else echo "docker-compose.yml not yet present (lands in Sprint 1)."; fi

.PHONY: logs
logs: ## Tail compose logs
	@if [ -f docker-compose.yml ]; then $(COMPOSE) logs -f --tail=200; \
	else echo "docker-compose.yml not yet present (lands in Sprint 1)."; fi

.PHONY: clean
clean: ## Stop stack and remove volumes (DESTRUCTIVE — local data only)
	@if [ -f docker-compose.yml ]; then $(COMPOSE) down -v; \
	else echo "Nothing to clean yet."; fi

.PHONY: seed
seed: ## Seed demo user + sample workflow (Sprint 1+)
	@if [ -x scripts/seed.sh ]; then ./scripts/seed.sh; \
	else echo "scripts/seed.sh not yet present (lands in Sprint 1)."; fi

.PHONY: migrate
migrate: ## Apply any infra/postgres/init/*.sql files not yet recorded (Sprint 7+)
	@if [ -x scripts/apply-pending-migrations.sh ]; then ./scripts/apply-pending-migrations.sh; \
	else echo "scripts/apply-pending-migrations.sh not present."; fi

# ───────── Quality gates ─────────
.PHONY: lint
lint: ## Run linters across all scaffolded services
	@$(MAKE) --no-print-directory _per-service-target TARGET=lint

.PHONY: typecheck
typecheck: ## Run type checkers across all scaffolded services
	@$(MAKE) --no-print-directory _per-service-target TARGET=typecheck

.PHONY: test-unit
test-unit: ## Run unit tests across all scaffolded services
	@$(MAKE) --no-print-directory _per-service-target TARGET=test-unit

.PHONY: test-all
test-all: test-unit integration-test ## Run unit + integration tests

.PHONY: integration-test
integration-test: ## Run cross-service integration tests (Sprint 2+)
	@if [ -d tests/integration ]; then \
		echo "→ integration tests"; \
		(cd tests/integration && $(MAKE) test); \
	else echo "tests/integration not yet present."; fi

.PHONY: build-all
build-all: ## Build all service Docker images
	@if [ -f docker-compose.yml ]; then $(COMPOSE) build; \
	else echo "docker-compose.yml not yet present (lands in Sprint 1)."; fi

# ───────── Gap detection (§7.4) ─────────
.PHONY: gap-check
gap-check: ## Scan for empty files, placeholders, TODOs in committed code
	@bash scripts/gap-check.sh

# ───────── Internal: per-service fan-out ─────────
# Invokes `make $(TARGET)` inside every Makefile listed in SERVICE_MAKEFILES.
.PHONY: _per-service-target
_per-service-target:
	@found=0; \
	for s in $(SERVICE_MAKEFILES); do \
		if [ -f $$s/Makefile ]; then \
			found=1; \
			echo "──── $$s :: $(TARGET) ────"; \
			$(MAKE) -C $$s $(TARGET) || exit $$?; \
		fi; \
	done; \
	if [ $$found -eq 0 ]; then \
		echo "No service Makefiles yet — target '$(TARGET)' is a no-op until services land."; \
	fi
