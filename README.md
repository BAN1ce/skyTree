# SkyTree

[简体中文](README.zh-CN.md) · [MQTT 5 coverage](docs/changes/2026-06-23-mqtt5-compliance-matrix.md) · [Benchmarks](docs/benchmarks.md) · [Changelog](CHANGELOG.md) · [MIT](LICENSE)

SkyTree is an MQTT 5 broker written in Go. Run it on one machine with Badger, distribute sessions and delivery across a Raft cluster, or embed it in a Go service that supplies its own authentication and topic permissions.

**Beta** · Full MQTT 5 conformance and in-place upgrades from Alpha remain unverified. Test upgrades on a copy of your data.

## Try offline delivery

Use Go 1.27.5 or newer and curl 7.71 or newer. Run commands from the repository root. The [minimal configuration](etc/config.yaml) needs three free TCP ports on loopback.

| Port | Service |
| --- | --- |
| 1883 | MQTT on localhost |
| 9526 | HTTP readiness and metrics on 127.0.0.1 |
| 53001 | Internal gRPC on 127.0.0.1, also started in standalone mode |

Start the broker in the first terminal.

~~~sh
go run ./cmd --config etc/config.yaml
~~~

In another terminal, wait for readiness and run the [MQTT client](examples/roundtrip/main.go). Look for the PASS line.

~~~sh
curl -fsS --retry 60 --retry-delay 2 --retry-all-errors --max-time 5 http://127.0.0.1:9526/health/readiness &&
  go run ./examples/roundtrip mqtt://localhost:1883
~~~

~~~text
PASS: SUBACK, PUBACK, session present, matching offline QoS 1 delivery
~~~

The subscriber requests QoS 1 with a 120-second session expiry, then disconnects. Another client publishes. The subscriber reconnects with the same client ID and Clean Start disabled. The example checks Session Present, the topic, the payload and QoS. Stop the broker with Ctrl+C. Local state and messages live under `./data`.

If 53001 is busy, use this alternative startup command. For a disposable test with automatically selected ports, run `make test-mqtt5-functional`.

~~~sh
CLUSTER_GRPC_ADDR=127.0.0.1:53002 go run ./cmd --config etc/config.yaml
~~~

**Upgrading an existing configuration?** The default gRPC bind address changed from `0.0.0.0:53001` to `127.0.0.1:53001`. Explicit `cluster.grpc.addr` settings still apply and `CLUSTER_GRPC_ADDR` takes precedence. Update old wildcard bindings manually. Standalone gRPC uses plaintext by default. For cross-host clusters, configure a private listener and a peer-reachable `cluster.grpc.endpoint` per node, restrict network access and enable TLS.

## How delivery works

### Single node

~~~mermaid
flowchart LR
    P[Publisher] --> B[MQTT broker]
    B --> R[Subscription matching]
    R --> J[Publish plan]
    J --> Q[Badger delivery queue]
    B --> M[Badger payload store]
    Q --> W[Delivery worker]
    M --> W
    W --> S[Subscriber]
    S -->|PUBACK| W
    W -->|Checkpoint| Q
    B <--> L[Session and subscription WAL]
~~~

For a matching QoS 1 publish, SkyTree records the delivery targets. At startup it can replay unfinished plans with the original target IDs. A publisher's PUBACK does not confirm subscriber processing. On the receiving side, the broker checkpoints acknowledged progress. QoS 1 permits redelivery, so make application side effects idempotent.

### Three-node example

~~~mermaid
flowchart TB
    C[MQTT clients] --> H[HAProxy]
    H --> A[Broker 1]
    H --> B[Broker 2]
    H --> D[Broker 3]
    A <--> R[Dragonboat Raft groups]
    B <--> R
    D <--> R
    A -->|gRPC notification| B
    B -->|gRPC notification| D
    A <--> S[ScyllaDB queues and payloads]
    B <--> S
    D <--> S
~~~

Each broker participates in Raft groups for shared state such as sessions and subscriptions. gRPC notifications prompt the connected node to read pending deliveries. A reconnect can land on a different broker. Session epochs prevent stale operations from changing a replacement session. The arrows show example notifications. With optional `storage.cassandra.inline_qos1`, eligible small, single-target QoS 1 messages can travel inside the queue task.

## Run the cluster locally

Stop the standalone broker first. Use [Docker Compose](deploy/docker/README.md) with ports 1883, 9526 and 9042 free and subnet `172.28.0.0/16` available. The command retries the gateway readiness probe before launching the client. An empty response or HTTP 503 can appear during startup. Wait for the PASS line. A successful probe describes the responding broker. Use `make test-distributed-smoke` on a separate, idle Docker host to test each node and restart node 3.

~~~sh
docker compose -f deploy/docker/docker-compose.yml up -d --build &&
  curl -fsS --retry 60 --retry-delay 2 --retry-all-errors --max-time 5 http://127.0.0.1:9526/health/readiness &&
  go run ./examples/roundtrip mqtt://127.0.0.1:1883
~~~

The [cluster profile](deploy/docker/config/skytree.cluster.yaml) uses internal gRPC port 8091, anonymous MQTT, sample console credentials and plaintext node traffic. The three brokers share **one ScyllaDB instance with replication factor 1**. Use this stack only for isolated development. Stop it without deleting named volumes.

~~~sh
docker compose -f deploy/docker/docker-compose.yml down
~~~

## MQTT 5 support

| Area | Status | Scope |
| --- | --- | --- |
| CONNECT and sessions | Supported | Clean Start, expiry, session resumption and Last Will |
| Publishing | Supported | QoS 0/1/2, retained messages and message expiry |
| Subscriptions | Supported | Wildcards, shared subscriptions and subscription identifiers |
| Enhanced AUTH | Partial | Protocol handling is available. The deployment supplies the authentication provider and policy. |

See the [protocol matrix](docs/changes/2026-06-23-mqtt5-compliance-matrix.md) for tests and limitations. The project makes no MQTT 3.x compatibility claim.

## Embed in Go

Stop any running example first. Save this complete program as `embed_demo.go` in the checkout root and run `go run embed_demo.go`. Repeat the offline delivery check in another terminal.

~~~go
package main

import (
    "context"
    "log"

    "github.com/BAN1ce/skyTree/pkg/skytree"
)

func main() {
    app := skytree.NewApp().WithConfigFile("etc/config.yaml")
    if err := app.Run(context.Background()); err != nil {
        log.Fatal(err)
    }
}
~~~

The example uses the local development configuration. To supply your own policies, call `WithAuthProvider` and `WithACLProvider` on [the builder](pkg/skytree/app.go) before `Run`. Implement [these interfaces](pkg/extension/provider.go) for CONNECT authentication and topic authorization. See [configuration fields](etc/config.example.yaml) and the [web console](web/console/README.md).

## Standalone performance

[Historical measurements](docs/benchmarks.md) · One 2 vCPU, 4 GiB broker and a separate load generator of the same size. Each MQTT 5 client sent a 256-byte QoS 1 message to its own subscription at a target of one per second, without TLS.

| Clients | Sent | PUBACK | Unique deliveries | End-to-end p99 |
| ---: | ---: | ---: | ---: | ---: |
| 1,000 | 120,000 | 120,000 | 120,000 | 56.10 ms |
| 10,000 · A | 129,727 | 129,727 | 129,727 | 14.31 s |
| 10,000 · B | 130,540 | 130,540 | 130,540 | 14.95 s |

At 10,000 connections the two 125-second send windows averaged 1,038 and 1,044 publishes/s, below the 10,000/s target. Delivery totals include drain time. These results apply to the tested standalone setup.

## Roadmap and development

Planned validation includes broader client interoperability, Raft leader loss during delivery, long-running workloads and Alpha upgrade rehearsals. These are open test goals.

Run `make ci` for configuration checks, lint, vulnerability scanning, unit and race tests, WAL fault tests and MQTT checks. See [testing](docs/07-testing.md), [contributing](CONTRIBUTING.md) and [private security reports](SECURITY.md).
