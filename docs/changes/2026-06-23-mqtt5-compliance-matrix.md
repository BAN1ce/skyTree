---
topic: MQTT5 compliance matrix
audience: developer,architect,sre
doc_type: reference
dependencies:
  - Go 1.27.5
  - MQTT 5.0
keywords:
  - mqtt5
  - compliance
  - broker
  - beta
---

# SkyTree MQTT5 Compliance Matrix

Baseline: 2026-06-29. Test entry points updated 2026-12-29.
Scope: Current unreleased code audit for SkyTree as an MQTT5 broker, focused on wire-level and public broker protocol behavior.
Status: Protocol-behavior coverage baseline; this is not yet a release-grade 100% MQTT5 compliance claim.

<!-- maintained-by: human+ai -->
<!-- ai-generated-start -->

## Support Levels

| Level | Meaning |
| --- | --- |
| Supported | Broker protocol behavior is implemented and covered by focused tests or Gardener scenarios with concrete MQTT assertions. |
| Partial | Core behavior exists, but at least one MQTT5 option, provider integration, interop path, or release-gate scenario is still incomplete. |
| Not supported | Intentionally unavailable or not implemented. |
| Not verified | Implementation may exist, but no reliable verification entry is identified yet. |

This matrix separates **core broker protocol support** from **release-grade compliance evidence**. SkyTree should not be marketed as 100% MQTT5 compliant until every required behavior has mapped implementation, repeatable tests, first-party Gardener network scenarios, third-party client interop, and distributed/failure-mode evidence where the behavior depends on cluster state.

## Feature Matrix

| Area | Support | Implemented behavior | Known gaps | Verification |
| --- | --- | --- | --- | --- |
| CONNECT | Supported | Protocol validation, server-assigned ClientID, Clean Start, Session Expiry negotiation/capping, Session Present, Server Keep Alive, Receive Maximum, Maximum Packet Size, Will validation, owner-token fencing, session takeover, mTLS certificate context, and initial Enhanced AUTH handoff are implemented in `internal/broker/client`. | Release-grade evidence still needs third-party client interop and distributed takeover/reconnect scenarios in CI. Production auth policy remains plugin/deployment specific. | `go test ./internal/broker/client -run 'Connect|ConnAck|Session|KeepAlive|Auth|Will|PacketSize'`, `go test ./pkg/mqtt5/...`, Gardener `connect`, `session-advanced`. |
| PUBLISH | Supported | QoS0/QoS1/QoS2 publish paths, Topic Alias in both directions, Payload Format Indicator validation, Message Expiry, Receive Maximum enforcement, Retain Available gating, Maximum QoS enforcement, No Matching Subscribers, duplicate QoS2 first-phase handling, and persistent delivery routing are implemented. | Release-grade evidence still needs third-party client interop, long-running duplicate-delivery/ordering soak, and storage-backed cursor recovery scenarios. Topic and payload authorization policy remains plugin/config dependent. | `go test ./internal/broker/client -run 'Publish|TopicAlias|ReceiveMaximum|Retain|QoS2|NoMatching|Payload|Expiry'`, `go test ./pkg/mqtt5/...`, Gardener `publish-properties`, `qos-advanced`. |
| SUBSCRIBE/UNSUBSCRIBE | Supported | Per-filter SUBACK/UNSUBACK reason codes, invalid filter preservation from wire decode to handler response, No Local, Retain As Published, Retain Handling, Subscription Identifier, wildcard capability checks, and shared subscription capability checks are implemented. | Mixed valid/invalid filter scenarios and distributed shared-group failover should keep expanding before a release-grade 100% claim. | `go test ./internal/broker/client -run 'Sub|Unsub|SubscriptionIdentifier|Retain|NoLocal'`, `go test ./internal/broker/subcenter/...`, `go test ./pkg/mqtt5/topic`, Gardener `subscribe`, `retain-advanced`. |
| AUTH | Partial | Enhanced AUTH state handling is implemented for initial authentication and re-authentication, including method matching, continue/success reason-code handling, CONNACK failure mapping, and negative-path tests. | Provider-backed challenge/response examples, secret-handling templates, and deployment policy are external to core broker protocol handling. | `go test ./internal/broker/auth`, `go test ./internal/broker/client -run Auth`. |
| ACK | Supported | PUBACK, PUBREC, PUBREL, and PUBCOMP flows are implemented for inbound and outbound QoS1/QoS2. Negative ACK reason codes complete terminal flows where applicable, and persistent outbound cursor advancement waits for terminal ACK. | Automated interop tests against third-party MQTT5 clients are still recommended before a broad compliance claim. | `go test ./internal/broker/client -run 'PubAck|PubRec|PubRel|PubComp|QoS2|DeliveryRunner|ReceiveMaximum'`. |
| Retain | Supported | Retained message store, retained publish delivery, zero-byte retained delete, retained message expiry cleanup, Retain As Published handling, retained delivery option selection, retain disabled gating, and retained QoS2 commit timing are implemented. | High-cardinality retained-topic soak and capacity tests are still needed for production sizing. | `go test ./internal/broker/retain`, `go test ./internal/broker/client -run Retain`, `go test ./internal/broker/core -run Retain`, Gardener `retain-advanced`. |
| Will | Supported | Will message conversion, Will Delay task creation, reconnect cancellation, owner-token protection, expiry validation, retain/QoS capability checks, Will properties, and delayed/immediate publish paths are implemented through `internal/broker/client`, `internal/broker/willdelay`, and session state. | Cross-node reconnect, delayed close races, and distributed failover need continuous beta and release-gating scenarios. | `go test ./internal/broker/willdelay/...`, `go test ./internal/broker/client -run Will`, `go test ./internal/broker/core -run Will`, Gardener `will`, `retain-advanced`. |
| Shared Subscription | Supported | Shared group routing, consumer assignment, pending/processing/completed task states, client-offline rollback, processing-timeout requeue, shared client task cleanup, semantic metrics, and shared subscription capability checks are implemented. | Distributed failover, long-running soak, and third-party client interop for shared subscription semantics remain required before release-grade compliance. | `go test ./internal/broker/sharedsubscription/...`, `go test ./internal/broker/client -run Shared`, Gardener `shared-subscription`, `make test-integration-scylla`, and `make test-distributed-smoke` for the cluster baseline. |

## Protocol Layer Notes

- The `pkg/mqtt5/wire` layer rejects malformed fixed header flags, non-minimal variable byte integers, invalid property placement, duplicate singleton properties, invalid property values, invalid reason codes, invalid packet identifiers, and malformed UTF-8 strings.
- `wire` intentionally preserves invalid SUBSCRIBE and UNSUBSCRIBE topic filters after structural decoding so `internal/broker/client` can return per-filter SUBACK/UNSUBACK reason codes instead of failing the whole packet at decode time.
- `make test-mqtt5-functional` uses the bundled MQTT client to verify a subscription, offline QoS 1 delivery and session recovery. Gardener references above describe historical external tests.
- Core MQTT5 protocol verification run on 2026-06-29: `go test ./pkg/mqtt5/... ./internal/broker/client -run 'Test.*(Connect|ConnAck|Publish|Sub|Unsub|Auth|Disconnect|TopicAlias|SubscriptionIdentifier|Retain|ReceiveMaximum|PacketSize|Will|QoS|PubAck|PubRec|PubRel|PubComp|Reason|Problem)'` passed.
- This matrix is scoped to MQTT 5.0. MQTT 3.x behavior is not represented as supported by this document.

## Test Quality Notes

- Protocol tests that read from `net.Pipe` should surface read errors, missing packets, and unexpected packet content on the main test goroutine; silent goroutine returns are not valid protocol assertions.
- Constant-value guards are useful only for reason-code drift detection. They do not count as protocol behavior coverage unless paired with handler or wire tests that exercise the reason code on an actual packet path.
- `internal/broker/client/internal/packetid/packet_id_test.go::TestPacketIDFactory_NextPacketID` now waits for all goroutines and verifies the expected number of unique packet identifiers.
- `pkg/retry/retry_test.go` now contains concrete coverage for `NewSchedule` options, interval normalization, and default retry strategy application.

## Compliance Gaps

| Gap | Impact | Planned follow-up |
| --- | --- | --- |
| MQTT5 spec-section mapping now has a traceability baseline in `docs/changes/mqtt5-spec-coverage.md`, but several rows remain release-gated. | It is still hard to claim exact section-level compliance until every release-gated row has interop or distributed evidence where applicable. | Keep spec rows tied to repeatable tests and promote rows only when implementation, interop, and distributed evidence exist. |
| The bundled client shares the broker codec. | Shared defects can mask interoperability errors. | Run Mosquitto and Paho in the release workflow. |
| Distributed failover and soak coverage is incomplete. | Node churn may affect Will Delay, shared subscriptions and cursor recovery. | The beta workflow tests cross-node delivery and restart. Extend coverage to leader loss and sustained traffic. |
| Production auth/ACL templates remain deployment-specific. | AUTH, CONNECT, and PUBLISH/SUBSCRIBE authorization cannot be declared production-ready from core broker code alone. | Provide mTLS, username/password, ACL, and Enhanced AUTH deployment examples. |

## Maintenance Rules

- Update this matrix whenever MQTT packet handling, delivery semantics, retain/will behavior, shared subscription behavior, or auth plugins change.
- Do not mark a feature `Supported` unless a repeatable verification entry exists and the linked tests assert observable MQTT behavior, not just constants or local struct assignments.
- Keep gaps specific to MQTT5 behavior. Cluster membership, dashboard UI, and deployment capacity belong in production-readiness docs.
- Do not add passwords, tokens, private keys, certificate secrets, payloads, or customer content to compliance logs or metrics.

<!-- ai-generated-end -->
