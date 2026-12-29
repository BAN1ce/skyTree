#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BROKER_HOST="${SKYTREE_MQTT5_FUNCTIONAL_HOST:-127.0.0.1}"
PORT_START="${SKYTREE_MQTT5_FUNCTIONAL_PORT_START:-18830}"
WAIT_TIMEOUT_SECONDS="${SKYTREE_MQTT5_FUNCTIONAL_WAIT_TIMEOUT:-45}"

find_free_port() {
	local start="$1"
	local end=$((start + 300))
	local port

	for port in $(seq "$start" "$end"); do
		if ! (echo >"/dev/tcp/${BROKER_HOST}/${port}") >/dev/null 2>&1; then
			printf '%s\n' "$port"
			return 0
		fi
	done

	return 1
}

wait_for_port() {
	local host="$1"
	local port="$2"
	local timeout="$3"
	local deadline=$((SECONDS + timeout))

	while ((SECONDS < deadline)); do
		if (echo >"/dev/tcp/${host}/${port}") >/dev/null 2>&1; then
			return 0
		fi
		sleep 0.5
	done

	return 1
}

MQTT_PORT="${SKYTREE_MQTT5_FUNCTIONAL_PORT:-"$(find_free_port "${PORT_START}")"}"
API_PORT="${SKYTREE_MQTT5_FUNCTIONAL_API_PORT:-"$(find_free_port "$((MQTT_PORT + 1000))")"}"
RAFT_PORT="${SKYTREE_MQTT5_FUNCTIONAL_RAFT_PORT:-"$(find_free_port "$((MQTT_PORT + 2000))")"}"
GRPC_PORT="${SKYTREE_MQTT5_FUNCTIONAL_GRPC_PORT:-"$(find_free_port "$((MQTT_PORT + 3000))")"}"
STATE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/skytree-mqtt5-functional.XXXXXX")"
CONFIG_FILE="${STATE_DIR}/config.yaml"
LOG_FILE="${STATE_DIR}/skytree.log"
BROKER_PID=""

cleanup() {
	local status=$?

	if [[ -n "${BROKER_PID}" ]] && kill -0 "${BROKER_PID}" >/dev/null 2>&1; then
		kill "${BROKER_PID}" >/dev/null 2>&1 || true
		wait "${BROKER_PID}" >/dev/null 2>&1 || true
	fi

	if [[ "${status}" -ne 0 && -f "${LOG_FILE}" ]]; then
		echo "SkyTree broker log tail:" >&2
		tail -120 "${LOG_FILE}" >&2 || true
	fi

	if [[ "${SKYTREE_MQTT5_FUNCTIONAL_KEEP_STATE:-0}" != "1" ]]; then
		rm -rf "${STATE_DIR}"
	else
		echo "kept functional test state at ${STATE_DIR}" >&2
	fi

	exit "${status}"
}
trap cleanup EXIT INT TERM

cat >"${CONFIG_FILE}" <<EOF
openapi:
  enabled: false
  addr: "127.0.0.1:${API_PORT}"
  observability:
    metrics_enabled: false
    pprof_enabled: false
broker:
  listeners:
    - "tcp://${BROKER_HOST}:${MQTT_PORT}"
  local_state:
    data_dir: "${STATE_DIR}/single"
  client_rate:
    enabled: false
  message_retry:
    interval: "1s"
    max_timeout: "10s"
    scheduler_interval: "1s"
storage:
  driver: "badger"
  badger:
    path: "${STATE_DIR}/badger"
  delivery_queue:
    driver: "single_node_badger"
  payload:
    driver: "single_node_badger"
cluster:
  enable: false
  data_dir: "${STATE_DIR}/cluster"
  local_node_address: "127.0.0.1:${RAFT_PORT}"
  grpc:
    addr: "127.0.0.1:${GRPC_PORT}"
    endpoint: "127.0.0.1:${GRPC_PORT}"
    allow_insecure: true
  health_check:
    enabled: false
console:
  enabled: false
plugins:
  auth:
    enabled: false
    allow_anonymous: true
  acl:
    enabled: false
logging:
  level: "warn"
  startup_report: false
EOF

echo "starting SkyTree MQTT5 broker at mqtt://${BROKER_HOST}:${MQTT_PORT}"
cd "${ROOT_DIR}"
go build -o "${STATE_DIR}/broker" ./cmd
"${STATE_DIR}/broker" --config "${CONFIG_FILE}" >"${LOG_FILE}" 2>&1 &
BROKER_PID=$!

if ! wait_for_port "${BROKER_HOST}" "${MQTT_PORT}" "${WAIT_TIMEOUT_SECONDS}"; then
	echo "SkyTree broker did not open MQTT port ${BROKER_HOST}:${MQTT_PORT} within ${WAIT_TIMEOUT_SECONDS}s" >&2
	exit 1
fi

cd "${ROOT_DIR}"
go run ./examples/roundtrip "mqtt://${BROKER_HOST}:${MQTT_PORT}"
