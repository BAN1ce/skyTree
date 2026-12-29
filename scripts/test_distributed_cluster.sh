#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

DOCKER_COMPOSE="${DOCKER_COMPOSE:-docker compose}"
COMPOSE_PROJECT_NAME="${SKYTREE_COMPOSE_PROJECT_NAME:-skytree-ci-$$}"
COMPOSE_FILE_MAIN="${SKYTREE_COMPOSE_FILE_MAIN:-deploy/docker/docker-compose.yml}"
COMPOSE_FILE_CI="${SKYTREE_COMPOSE_FILE_CI:-deploy/docker/docker-compose.ci.yml}"
GARDENER_DIR="${GARDENER_DIR:-../gardener}"
DISTRIBUTED_TAG="${SKYTREE_DISTRIBUTED_TAG:-distributed-smoke}"
LOG_DIR="${SKYTREE_DISTRIBUTED_LOG_DIR:-logs/distributed}"

compose_args=(
  -f "${COMPOSE_FILE_MAIN}"
  -f "${COMPOSE_FILE_CI}"
  -p "${COMPOSE_PROJECT_NAME}"
)

run_compose() {
  ${DOCKER_COMPOSE} "${compose_args[@]}" "$@"
}

capture_logs() {
  mkdir -p "${LOG_DIR}"
  run_compose ps >"${LOG_DIR}/compose-ps.txt" 2>&1 || true
  run_compose logs --no-color >"${LOG_DIR}/compose.log" 2>&1 || true
}

cleanup() {
  local status=$?
  if (( status != 0 )); then
    capture_logs
  fi
  run_compose down --remove-orphans --volumes >/dev/null 2>&1 || true
  exit "${status}"
}


wait_for_http() {
  local url="$1"
  local deadline=$((SECONDS + 180))
  while (( SECONDS < deadline )); do
    if curl -fsS "${url}" >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "Timed out waiting for ${url}" >&2
  return 1
}

wait_for_tcp() {
  local host="$1"
  local port="$2"
  local deadline=$((SECONDS + 180))
  while (( SECONDS < deadline )); do
    if bash -c ":</dev/tcp/${host}/${port}" >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "Timed out waiting for ${host}:${port}" >&2
  return 1
}

main() {
  cd "${REPO_ROOT}"
  if [[ -n "$(run_compose ps -aq)" ]]; then
    echo "Choose an unused SKYTREE_COMPOSE_PROJECT_NAME" >&2
    exit 1
  fi
  trap cleanup EXIT

  # Only tear down resources for this isolated run.
  run_compose up -d --build

  wait_for_tcp 127.0.0.1 1883
  wait_for_http http://127.0.0.1:9526/health/readiness
  wait_for_http http://127.0.0.1:19526/health/readiness
  wait_for_http http://127.0.0.1:29526/health/readiness
  wait_for_http http://127.0.0.1:39526/health/readiness

  SKYTREE_SCYLLA_HOST=127.0.0.1 SKYTREE_SCYLLA_PORT=9042 SKYTREE_SCYLLA_KEYSPACE=skytree bash scripts/test_scylla_integration.sh
  mkdir -p "${LOG_DIR}"
  go run ./examples/roundtrip mqtt://127.0.0.1:11883 mqtt://127.0.0.1:21883 mqtt://127.0.0.1:31883
  if [[ "${DISTRIBUTED_TAG}" == distributed-smoke ]]; then
    run_compose stop skytree-node3
    run_compose start skytree-node3
    wait_for_http http://127.0.0.1:39526/health/readiness
    go run ./examples/roundtrip mqtt://127.0.0.1:31883 mqtt://127.0.0.1:11883 mqtt://127.0.0.1:21883
    return 0
  fi
  make -C "${GARDENER_DIR}" cluster-run-compose \
    BROKER=mqtt://127.0.0.1:1883 \
    COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME}" \
    COMPOSE_FILES="${REPO_ROOT}/${COMPOSE_FILE_MAIN},${REPO_ROOT}/${COMPOSE_FILE_CI}" \
    CLUSTER_TAG="${DISTRIBUTED_TAG}" \
    OUTPUT="${REPO_ROOT}/${LOG_DIR}/gardener-${DISTRIBUTED_TAG}.json"
}

main "$@"
