#!/usr/bin/env bash
set -euo pipefail

SCYLLA_HOST="${SKYTREE_SCYLLA_HOST:-127.0.0.1}"
SCYLLA_PORT="${SKYTREE_SCYLLA_PORT:-9042}"
DOCKER_COMPOSE="${DOCKER_COMPOSE:-docker compose}"
DOCKER_COMPOSE_FILE="${DOCKER_COMPOSE_FILE:-deploy/docker/docker-compose.yml}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

port_open() {
  (echo >"/dev/tcp/${SCYLLA_HOST}/${SCYLLA_PORT}") >/dev/null 2>&1
}

start_compose_scylla_if_needed() {
  if port_open; then
    return 0
  fi

  ${DOCKER_COMPOSE} -f "${DOCKER_COMPOSE_FILE}" up -d scylla scylla-init

  local attempt
  for attempt in {1..120}; do
    if port_open; then
      return 0
    fi
    sleep 1
  done

  echo "Timed out waiting for Scylla at ${SCYLLA_HOST}:${SCYLLA_PORT}" >&2
  exit 1
}

main() {
  cd "${REPO_ROOT}"
  start_compose_scylla_if_needed
  local out
  out="$(mktemp)"
  trap 'rm -f "${out}"' RETURN

  SKYTREE_SCYLLA_INTEGRATION=1 \
    SKYTREE_SCYLLA_HOST="${SCYLLA_HOST}" \
    SKYTREE_SCYLLA_PORT="${SCYLLA_PORT}" \
    go test -tags="integration scylla" \
      -run TestScyllaBackedDeliveryStoreEndToEnd \
      -v -count=1 ./pkg/storage/delivery | tee "${out}"

  if grep -q -- "--- SKIP: TestScyllaBackedDeliveryStoreEndToEnd" "${out}"; then
    echo "Scylla integration test was skipped; failing hard gate." >&2
    exit 1
  fi
  if ! grep -q -- "--- PASS: TestScyllaBackedDeliveryStoreEndToEnd" "${out}"; then
    echo "Scylla integration test did not report PASS." >&2
    exit 1
  fi
}

main "$@"
