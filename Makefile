##──────────────────────────────────────────────────────────────────────────────
## ZoikoNex · Root Makefile
## Run `make help` to see all available targets.
##──────────────────────────────────────────────────────────────────────────────

# ── Settings ──────────────────────────────────────────────────────────────────


COMPOSE      := docker compose
ENV_FILE     := .env.docker
COMPOSE_OPTS := --env-file $(ENV_FILE)

# Detect if .env.docker exists; warn if missing
ifeq (,$(wildcard $(ENV_FILE)))
  $(warning ⚠  '$(ENV_FILE)' not found — run: cp .env.docker.example .env.docker)
endif

.DEFAULT_GOAL := help

# ─── Colours ──────────────────────────────────────────────────────────────────
RESET  := \033[0m
BOLD   := \033[1m
GREEN  := \033[32m
YELLOW := \033[33m
CYAN   := \033[36m

# ─────────────────────────────────────────────────────────────────────────────
# Help
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: help
help: ## Show this help message
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
	  awk 'BEGIN {FS = ":.*?## "}; {printf "$(CYAN)%-28s$(RESET) %s\n", $$1, $$2}'

# ─────────────────────────────────────────────────────────────────────────────
# Environment bootstrap
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: env-init
env-init: ## Copy .env.docker.example → .env.docker (first-time setup)
	@if [ -f $(ENV_FILE) ]; then \
	  echo "$(YELLOW)$(ENV_FILE) already exists — skipping.$(RESET)"; \
	else \
	  cp .env.docker.example $(ENV_FILE); \
	  echo "$(GREEN)Created $(ENV_FILE) — edit it with your secrets before continuing.$(RESET)"; \
	fi

# ─────────────────────────────────────────────────────────────────────────────
# Build
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: build
build: ## Build all Docker images (no cache)
	$(COMPOSE) $(COMPOSE_OPTS) build --no-cache

.PHONY: build-fast
build-fast: ## Build Docker images (using layer cache)
	$(COMPOSE) $(COMPOSE_OPTS) build

# ─────────────────────────────────────────────────────────────────────────────
# Start / Stop
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: up
up: ## Start all services (build if needed, detached)
	$(COMPOSE) $(COMPOSE_OPTS) up --build -d

.PHONY: up-infra
up-infra: ## Start infrastructure only (postgres + redis, no app)
	$(COMPOSE) $(COMPOSE_OPTS) up -d postgres redis

.PHONY: down
down: ## Stop and remove all containers (keeps volumes)
	$(COMPOSE) $(COMPOSE_OPTS) down

.PHONY: down-volumes
down-volumes: ## Stop containers AND remove volumes (full reset)
	$(COMPOSE) $(COMPOSE_OPTS) down -v --remove-orphans

.PHONY: restart
restart: ## Restart all services
	$(COMPOSE) $(COMPOSE_OPTS) restart

.PHONY: restart-app
restart-app: ## Restart the identity-tenancy service only
	$(COMPOSE) $(COMPOSE_OPTS) restart identity-tenancy

# ─────────────────────────────────────────────────────────────────────────────
# Database Migrations
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: migrate-up
migrate-up: ## Run all pending UP migrations
	$(COMPOSE) $(COMPOSE_OPTS) run --rm identity-migrate

.PHONY: migrate-down
migrate-down: ## Roll back the last migration step
	$(COMPOSE) $(COMPOSE_OPTS) run --rm identity-migrate \
	  -path=/migrations \
	  -database=$${POSTGRES_DSN} \
	  down 1

.PHONY: migrate-status
migrate-status: ## Show current migration version
	$(COMPOSE) $(COMPOSE_OPTS) run --rm identity-migrate \
	  -path=/migrations \
	  -database=$${POSTGRES_DSN} \
	  version

# ─────────────────────────────────────────────────────────────────────────────
# Logs
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: logs
logs: ## Tail logs from all services
	$(COMPOSE) $(COMPOSE_OPTS) logs -f

.PHONY: logs-app
logs-app: ## Tail logs from identity-tenancy only
	$(COMPOSE) $(COMPOSE_OPTS) logs -f identity-tenancy

.PHONY: logs-db
logs-db: ## Tail logs from postgres only
	$(COMPOSE) $(COMPOSE_OPTS) logs -f postgres

# ─────────────────────────────────────────────────────────────────────────────
# Status / Inspection
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: ps
ps: ## Show running container status
	$(COMPOSE) $(COMPOSE_OPTS) ps

.PHONY: health
health: ## Check health of all services
	@echo "$(BOLD)Container health:$(RESET)"
	@docker inspect --format '{{.Name}}: {{.State.Health.Status}}' \
	  $$($(COMPOSE) $(COMPOSE_OPTS) ps -q) 2>/dev/null || echo "No containers running."

# ─────────────────────────────────────────────────────────────────────────────
# Shell access
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: shell-app
shell-app: ## Open a shell inside the identity-tenancy container
	$(COMPOSE) $(COMPOSE_OPTS) exec identity-tenancy sh

.PHONY: shell-db
shell-db: ## Open psql inside the postgres container
	$(COMPOSE) $(COMPOSE_OPTS) exec postgres \
	  psql -U $${POSTGRES_USER:-postgres} -d $${POSTGRES_DB:-zoikonex}

.PHONY: shell-redis
shell-redis: ## Open redis-cli inside the redis container
	$(COMPOSE) $(COMPOSE_OPTS) exec redis redis-cli

# ─────────────────────────────────────────────────────────────────────────────
# Local Go (non-Docker)
# ─────────────────────────────────────────────────────────────────────────────
SERVICE_DIR := services/identity-tenancy

.PHONY: go-run
go-run: ## Run the identity-tenancy service locally (requires local postgres+redis)
	cd $(SERVICE_DIR) && go run ./cmd/server

.PHONY: go-build
go-build: ## Build the identity-tenancy binary locally
	cd $(SERVICE_DIR) && \
	  go build -ldflags="-w -s" -o ../../bin/identity-tenancy-server ./cmd/server

.PHONY: go-test
go-test: ## Run Go tests for identity-tenancy
	cd $(SERVICE_DIR) && go test ./... -v -count=1

.PHONY: go-vet
go-vet: ## Run go vet on identity-tenancy
	cd $(SERVICE_DIR) && go vet ./...

.PHONY: go-tidy
go-tidy: ## Tidy go.mod / go.sum
	cd $(SERVICE_DIR) && go mod tidy

# ─────────────────────────────────────────────────────────────────────────────
# Clean
# ─────────────────────────────────────────────────────────────────────────────
.PHONY: clean
clean: down ## Remove containers, local binaries, and build artefacts
	rm -rf bin/ dist/
	@echo "$(GREEN)Clean complete.$(RESET)"

.PHONY: clean-images
clean-images: ## Remove zoikonex Docker images
	docker rmi $$(docker images 'zoikonex/*' -q) 2>/dev/null || true
