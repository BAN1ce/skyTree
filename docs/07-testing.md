# Testing SkyTree

Run from a fresh checkout with Go 1.27.5+. Set `GOWORK=off` when testing independently inside a larger Go workspace.

| Command | Evidence |
| --- | --- |
| `make ci` | Config validation, lint, govulncheck, unit tests, core race checks, WAL faults, MQTT protocol and real TCP checks |
| `make test-mqtt5-functional` | Starts a temporary broker on loopback and verifies QoS 1 offline delivery after session recovery |
| `make test-beta-assets` | Validates the beta profile and builds the console with npm |
| `make test-integration-scylla` | Exercises real delivery tasks, cursor checkpoints, stale session rejection and shared assignments |
| `make test-distributed-smoke` | Starts a temporary Compose project, checks Scylla and delivers across three different nodes before and after restarting node 3 |
| `make beta-check` | Runs CI, beta assets and the distributed smoke test |
| `make test-distributed-full` | Optional external fault suite. Requires a separate compatible runner at GARDENER_DIR. |

Use a dedicated Docker host for distributed tests. The stack needs the 172.28.0.0/16 subnet, ports 1883, 9526 and 9042 plus the direct node ports in [the CI overlay](../deploy/docker/docker-compose.ci.yml). The smoke script removes its project volumes on exit. Never point integration tests at shared storage. The standalone Scylla target uses an existing CQL listener if present and otherwise starts the Compose database.

For independent clients, start a disposable broker and install Mosquitto clients and Python paho-mqtt. Run the following with the broker on loopback port 1883.

~~~sh
SKYTREE_MQTT5_INTEROP=1 SKYTREE_MQTT5_INTEROP_REQUIRED=1 \
SKYTREE_MQTT5_PAHO_SMOKE_CMD='python3 scripts/paho_mqtt5_smoke.py' make test-mqtt5-interop
~~~

A passing round trip verifies the specified session and payload. It does not establish conformance, leader failover or sustained capacity. See [the coverage matrix](changes/2026-06-23-mqtt5-compliance-matrix.md).
