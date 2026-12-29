# SkyTree

[简体中文](README.zh-CN.md) · [Protocol coverage](docs/changes/2026-06-23-mqtt5-compliance-matrix.md) · [Changelog](CHANGELOG.md) · [MIT](LICENSE)

SkyTree is an MQTT 5 broker written in Go. Run a single node with local storage or use three brokers with Raft and ScyllaDB. Embed the broker in a Go application to supply your own authentication and topic permissions.

**Beta** — Test your clients and failure scenarios before deployment. Full MQTT 5 conformance and in-place upgrades from Alpha have not been verified.

## Try offline delivery

Use Go 1.27.5 or later. From the repository root, start a development broker in a fresh directory tree with ports 1883 and 9526 free.

~~~sh
go run ./cmd --config etc/config.yaml
~~~

In another terminal in the same checkout, run the [MQTT client example](examples/roundtrip/main.go).

~~~sh
curl -fsS http://127.0.0.1:9526/health/readiness
go run ./examples/roundtrip mqtt://localhost:1883
~~~

The subscriber requests QoS 1 and disconnects. A second client publishes while the subscriber is offline. The subscriber reconnects with Clean Start disabled and checks the session flag, topic, payload and QoS.

~~~text
PASS: SUBACK, PUBACK, session present, matching offline QoS 1 delivery
~~~

Stop the broker with Ctrl+C. Local data lives under `./data`. For a temporary broker on dynamically selected ports, run `make test-mqtt5-functional`.

## How delivery works

~~~mermaid
flowchart LR
  P[Publisher] --> B[MQTT broker]
  B --> S[Sessions and subscriptions]
  S --> Q[Delivery queue]
  B --> M[Message payloads]
  Q --> D[Delivery worker]
  M --> D
  D --> C[Subscriber]
  C -->|Acknowledgment| D
  D -->|Checkpoint| Q
~~~

| Area | Implementation |
| --- | --- |
| MQTT | QoS 0/1/2, retained messages, shared subscriptions, Last Will and session expiry |
| Single node | Badger queues and payloads, local state under `broker.local_state.data_dir` |
| Cluster | Dragonboat Raft, ScyllaDB delivery storage and gRPC notifications |
| Operations | HTTP health probes, metrics and an optional [web console](web/console/README.md) |

## Run a local cluster

With Docker Compose and ports 1883, 9526 and 9042 free, start the [three-node stack](deploy/docker/README.md). Stop the standalone broker first.

~~~sh
docker compose -f deploy/docker/docker-compose.yml up -d --build
curl -fsS http://127.0.0.1:9526/health/readiness
go run ./examples/roundtrip mqtt://127.0.0.1:1883
docker compose -f deploy/docker/docker-compose.yml down
~~~

Wait for readiness before running the example. The gateway fronts three brokers backed by a single ScyllaDB instance with replication factor 1. The example uses development credentials, anonymous MQTT and plaintext internal traffic. Keep it on an isolated machine.

## Configure and extend

Start with [the minimal config](etc/config.yaml). See [annotated fields](etc/config.example.yaml) and the [cluster profile](deploy/docker/config/skytree.cluster.yaml). Protect the management listener and configure TLS before allowing remote access.

Use [pkg/skytree](pkg/skytree/app.go) with implementations of [the provider interfaces](pkg/extension). The application supplies the topic ACL policy.

~~~go
app := skytree.NewApp().WithConfigFile("etc/config.yaml").
    WithAuthProvider(auth).WithACLProvider(acl)
return app.Run(ctx)
~~~

## Development

Run `make ci` for config checks, lint, vulnerability scanning, unit and race tests, WAL fault tests and MQTT checks. See [testing](docs/07-testing.md), [benchmark results](docs/benchmarks.md), [contributing](CONTRIBUTING.md) and [private vulnerability reporting](SECURITY.md).
