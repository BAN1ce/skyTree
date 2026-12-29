GARDENER_DIR ?= ../gardener
GOLANGCI_LINT ?= golangci-lint
GOVULNCHECK ?= govulncheck
DOCKER_COMPOSE ?= docker compose
DOCKER_COMPOSE_FILE ?= deploy/docker/docker-compose.yml

.PHONY: test test-unit test-race-core test-wal-fault test-configs test-beta-assets lint govulncheck docker-build docker-up docker-rebuild docker-down docker-logs test-integration-scylla test-mqtt5-compliance test-mqtt5-functional test-mqtt5-interop test-distributed-smoke test-distributed-full beta-check ci

test:
	go test ./...

test-unit:
	go test ./...

test-race-core:
	go test -race ./internal/broker/core/... ./internal/broker/delivery/... ./internal/broker/sessioncenter/... ./internal/broker/subcenter/... ./internal/broker/willdelay/... ./pkg/cluster/raft

test-wal-fault:
	go test -race -count=1 ./internal/localstate/walsm/...

test-configs:
	bash ./scripts/validate_configs.sh

test-beta-assets:
	bash ./scripts/check_beta_artifacts.sh

lint:
	@if command -v "$(GOLANGCI_LINT)" >/dev/null 2>&1; then \
		"$(GOLANGCI_LINT)" run ./...; \
	else \
		go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest run ./...; \
	fi

govulncheck:
	@if command -v "$(GOVULNCHECK)" >/dev/null 2>&1; then \
		"$(GOVULNCHECK)" ./...; \
	else \
		go run golang.org/x/vuln/cmd/govulncheck@latest ./...; \
	fi

docker-build:
	bash ./scripts/test-build.sh

# Basic Docker Compose 3-node cluster (gateway + 3 skytree nodes + scylla).
# Always tears down the previous containers first, then rebuilds the image
# from the latest source (Go binary + console frontend) before starting.
# Docker layer cache means unchanged sources are reused; changed sources are
# recompiled, so the running containers always reflect the latest code.
docker-up:
	$(DOCKER_COMPOSE) -f $(DOCKER_COMPOSE_FILE) down --remove-orphans
	$(DOCKER_COMPOSE) -f $(DOCKER_COMPOSE_FILE) up -d --build

# Force a clean rebuild ignoring the Docker layer cache (slower: re-runs
# npm ci / go mod download / full compile from scratch).
docker-rebuild:
	$(DOCKER_COMPOSE) -f $(DOCKER_COMPOSE_FILE) down --remove-orphans
	$(DOCKER_COMPOSE) -f $(DOCKER_COMPOSE_FILE) build --no-cache
	$(DOCKER_COMPOSE) -f $(DOCKER_COMPOSE_FILE) up -d

docker-down:
	$(DOCKER_COMPOSE) -f $(DOCKER_COMPOSE_FILE) down --remove-orphans

docker-logs:
	$(DOCKER_COMPOSE) -f $(DOCKER_COMPOSE_FILE) logs -f

test-integration-scylla:
	bash ./scripts/test_scylla_integration.sh

test-mqtt5-compliance:
	go test ./pkg/mqtt5/... ./internal/broker/client/... ./internal/broker/core ./internal/broker/retain ./internal/broker/willdelay/... ./internal/broker/sharedsubscription/...

test-mqtt5-functional:
	bash ./scripts/test_mqtt5_functional.sh

test-mqtt5-interop:
	bash ./scripts/mqtt5_interop_smoke.sh

test-distributed-smoke:
	SKYTREE_DISTRIBUTED_TAG=distributed-smoke bash ./scripts/test_distributed_cluster.sh

test-distributed-full:
	SKYTREE_DISTRIBUTED_TAG=distributed-full bash ./scripts/test_distributed_cluster.sh

# Release gate. Requires Docker: Scylla integration plus a 3-node compose cluster
# for distributed-smoke (cross-node offline delivery and session recovery).
# test-distributed-full stays opt-in and is not part of this gate.
beta-check: ci test-beta-assets test-distributed-smoke

ci: test-configs lint govulncheck test-unit test-race-core test-wal-fault test-mqtt5-compliance test-mqtt5-functional
