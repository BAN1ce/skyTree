#!/usr/bin/env bash
set -euo pipefail

if [[ "${SKYTREE_MQTT5_INTEROP:-0}" != "1" ]]; then
  echo "SKYTREE_MQTT5_INTEROP is not 1; skipping optional MQTT5 interop smoke."
  exit 0
fi

HOST="${SKYTREE_MQTT_HOST:-127.0.0.1}"
PORT="${SKYTREE_MQTT_PORT:-1883}"
TOPIC_PREFIX="${SKYTREE_MQTT5_INTEROP_TOPIC_PREFIX:-skytree/interop}"
CLIENT_PREFIX="${SKYTREE_MQTT5_INTEROP_CLIENT_PREFIX:-skytree-interop}"
START_CMD="${SKYTREE_MQTT5_INTEROP_START_CMD:-}"
STOP_CMD="${SKYTREE_MQTT5_INTEROP_STOP_CMD:-}"
REQUIRED="${SKYTREE_MQTT5_INTEROP_REQUIRED:-0}"

cleanup() {
  if [[ -n "${STOP_CMD}" ]]; then
    bash -lc "${STOP_CMD}"
  fi
}
trap cleanup EXIT

if [[ -n "${START_CMD}" ]]; then
  bash -lc "${START_CMD}"
fi

wait_for_port() {
  local deadline=$((SECONDS + 30))
  while (( SECONDS < deadline )); do
    if bash -c ":</dev/tcp/${HOST}/${PORT}" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "MQTT endpoint ${HOST}:${PORT} did not become reachable within 30s" >&2
  return 1
}

require_command() {
  local name="$1"
  if ! command -v "${name}" >/dev/null 2>&1; then
    echo "Required MQTT5 interop command not found: ${name}" >&2
    return 1
  fi
}

run_mosquitto_smoke() {
  require_command mosquitto_pub
  require_command mosquitto_sub

  local topic="${TOPIC_PREFIX}/mosquitto/$RANDOM"
  local payload="mqtt5-interop-mosquitto-$RANDOM"
  local out
  out="$(mktemp)"

  mosquitto_sub -V mqttv5 -h "${HOST}" -p "${PORT}" \
    -i "${CLIENT_PREFIX}-mosquitto-sub-$RANDOM" \
    -t "${topic}" -C 1 >"${out}" &
  local sub_pid=$!

  sleep 1
  mosquitto_pub -V mqttv5 -h "${HOST}" -p "${PORT}" \
    -i "${CLIENT_PREFIX}-mosquitto-pub-$RANDOM" \
    -t "${topic}" -m "${payload}" -q 1

  local deadline=$((SECONDS + 10))
  while kill -0 "${sub_pid}" >/dev/null 2>&1 && (( SECONDS < deadline )); do
    sleep 1
  done
  if kill -0 "${sub_pid}" >/dev/null 2>&1; then
    kill "${sub_pid}" >/dev/null 2>&1 || true
    wait "${sub_pid}" >/dev/null 2>&1 || true
  else
    wait "${sub_pid}"
  fi

  if [[ "$(cat "${out}")" != "${payload}" ]]; then
    echo "mosquitto MQTT5 smoke payload mismatch" >&2
    echo "want: ${payload}" >&2
    echo "got:  $(cat "${out}")" >&2
    rm -f "${out}"
    return 1
  fi
  rm -f "${out}"
  echo "mosquitto MQTT5 smoke passed."
}

run_paho_smoke() {
  local cmd="${SKYTREE_MQTT5_PAHO_SMOKE_CMD:-}"
  if [[ -z "${cmd}" ]]; then
    if [[ "${REQUIRED}" == "1" ]]; then
      echo "SKYTREE_MQTT5_PAHO_SMOKE_CMD is required when SKYTREE_MQTT5_INTEROP_REQUIRED=1." >&2
      return 1
    fi
    echo "SKYTREE_MQTT5_PAHO_SMOKE_CMD is not set; skipping optional Paho smoke."
    return 0
  fi
  SKYTREE_MQTT_HOST="${HOST}" \
    SKYTREE_MQTT_PORT="${PORT}" \
    SKYTREE_MQTT5_INTEROP_TOPIC_PREFIX="${TOPIC_PREFIX}" \
    SKYTREE_MQTT5_INTEROP_CLIENT_PREFIX="${CLIENT_PREFIX}" \
    bash -lc "${cmd}"
  echo "Paho MQTT5 smoke passed."
}

wait_for_port
run_mosquitto_smoke
run_paho_smoke
