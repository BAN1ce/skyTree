---
topic: MQTT5 spec coverage
audience: developer,architect,sre
doc_type: reference
dependencies:
  - Go 1.24
  - MQTT 5.0
keywords:
  - mqtt5
  - compliance
  - coverage
  - broker
---

# SkyTree MQTT5 Spec Coverage

Date: 2026-06-29
Scope: current unreleased SkyTree broker code, covering SkyTree's MQTT5 broker role and public protocol behavior.
Status: protocol-behavior traceability baseline. This document is not a release-grade 100% MQTT5 compliance claim.

## Status Legend

| Status | Meaning |
| --- | --- |
| covered | Implementation and repeatable tests or Gardener scenarios exist for the broker protocol behavior. |
| partial | Core implementation exists, but provider integration, interop, soak, or distributed verification is still incomplete. |
| unsupported-by-policy | MQTT5 permits the feature or policy surface, but SkyTree intentionally delegates it to deployment/plugin policy. |
| release-gated | Protocol behavior is covered, but a 100% compliance claim still needs interop, distributed, or soak evidence before release. |

## Control Packets

| MQTT5 area | Status | Implementation | Verification |
| --- | --- | --- | --- |
| CONNECT | covered | `pkg/mqtt5/wire`, `internal/broker/client` | `go test ./internal/broker/client -run 'Connect|ConnAck|Session|KeepAlive|Auth|Will|PacketSize'`; `go test ./pkg/mqtt5/...`; Gardener `connect`, `session-advanced` |
| CONNACK | covered | `internal/broker/client/connack_properties.go`, `client_io.go` | `go test ./internal/broker/client -run 'ConnAck|Connect|Problem|PacketSize|SessionExpiry'` |
| PUBLISH | covered | `pkg/mqtt5/wire`, `internal/broker/client`, `internal/broker/core` | `go test ./internal/broker/client -run 'Publish|TopicAlias|ReceiveMaximum|Retain|QoS2|Payload|Expiry'`; Gardener `publish-properties`, `qos-advanced`, `protocol-negative` |
| PUBACK/PUBREC/PUBREL/PUBCOMP | covered | `pkg/mqtt5/wire`, `internal/broker/client/client_handler_qos_flow.go` | `go test ./internal/broker/client -run 'PubAck|PubRec|PubRel|PubComp|QoS2|DeliveryRunner'` |
| SUBSCRIBE/SUBACK | covered | `pkg/mqtt5/wire`, `internal/broker/client`, `internal/broker/subcenter` | `go test ./internal/broker/client -run 'Sub|SubscriptionIdentifier|Retain|NoLocal'`; `go test ./internal/broker/subcenter/...`; Gardener `subscribe`, `retain-advanced` |
| UNSUBSCRIBE/UNSUBACK | covered | `pkg/mqtt5/wire`, `internal/broker/client`, `internal/broker/subcenter` | `go test ./internal/broker/client -run 'Unsub'`; `go test ./internal/broker/subcenter/...`; Gardener `unsubscribe` scenarios |
| PINGREQ/PINGRESP | covered | `pkg/mqtt5/wire`, `internal/broker/client` | `go test ./internal/broker/client -run 'Ping|KeepAlive'`; `go test ./pkg/mqtt5/wire` |
| DISCONNECT | covered | `pkg/mqtt5/wire`, `internal/broker/client`, `internal/broker/core` | `go test ./internal/broker/client -run 'Disconnect|SessionExpiry|Problem'`; Gardener `disconnect`, `session-advanced` |
| AUTH | partial | `pkg/mqtt5/wire`, `internal/broker/client`, `internal/broker/auth` | `go test ./internal/broker/client -run Auth`; `go test ./internal/broker/auth` |

## Packet Structure

| MQTT5 rule group | Status | Implementation | Verification |
| --- | --- | --- | --- |
| Fixed header packet type and flags | covered | `pkg/mqtt5/wire/fixed_header.go` | `go test ./pkg/mqtt5/wire -run 'FixedHeader|Flags|QoS|DUP'` |
| Remaining Length VBI range and minimal encoding | covered | `pkg/mqtt5/wire/fixed_header.go`, `vbi.go` | `go test ./pkg/mqtt5/wire -run 'VariableByte|RemainingLength|VBI'` |
| Packet Identifier presence and non-zero rules | covered | `pkg/mqtt5/wire/codec.go`, `internal/broker/client/internal/packetid` | `go test ./pkg/mqtt5/wire -run PacketIdentifier`; `go test ./internal/broker/client/internal/packetid` |
| UTF-8 string validation | covered | `pkg/mqtt5/wire/cursor.go` | `go test ./pkg/mqtt5/wire -run UTF` |
| Topic name and topic filter syntax | covered | `pkg/mqtt5/topic`, `internal/broker/client` | `go test ./pkg/mqtt5/topic`; `go test ./internal/broker/client -run 'Topic|Sub|Publish'` |
| Control packet size limits | covered | `pkg/mqtt5/packetsize`, `pkg/mqtt5/wire/reader.go`, `internal/broker/client/client_io.go` | `go test ./pkg/mqtt5/packetsize`; `go test ./pkg/mqtt5/wire -run MaxPacketSize`; `go test ./internal/broker/client -run PacketSize` |

## MQTT5 Packet and Property Traceability

| Spec surface | Status | Implementation | Verification |
| --- | --- | --- | --- |
| CONNECT flags, username/password ordering, Will flags | covered | `pkg/mqtt5/wire/codec.go`, `internal/broker/client/client_handler_connect.go` | `go test ./pkg/mqtt5/wire -run Connect`; `go test ./internal/broker/client -run Connect` |
| CONNECT ClientID assignment and invalid empty persistent ClientID | covered | `internal/broker/client/client_handler_connect.go`, `connack_properties.go` | `go test ./internal/broker/client -run 'Connect|Assigned|ClientID|Session'` |
| CONNACK capability advertisement | covered | `internal/broker/client/connack_properties.go` | `go test ./internal/broker/client -run ConnAck` |
| PUBLISH topic name, wildcard rejection, alias resolution | covered | `pkg/mqtt5/wire/codec.go`, `internal/broker/client/internal/topicalias`, `client_handler_publish.go` | `go test ./pkg/mqtt5/wire -run Publish`; `go test ./internal/broker/client -run 'Publish|TopicAlias'` |
| PUBLISH QoS1/QoS2 inbound ACK behavior | covered | `internal/broker/client/client_handler_publish.go`, `client_handler_qos_flow.go` | `go test ./internal/broker/client -run 'QoS|PubAck|PubRec|PubRel|PubComp'` |
| SUBSCRIBE options NL/RAP/RH and QoS grant | covered | `pkg/mqtt5/wire/codec.go`, `internal/broker/client/client_handler_subscribe.go` | `go test ./pkg/mqtt5/wire -run Subscribe`; `go test ./internal/broker/client -run 'Sub|NoLocal|Retain'` |
| UNSUBSCRIBE filter validation and per-filter reason preservation | covered | `pkg/mqtt5/wire/codec.go`, `internal/broker/client/client_handler_subscribe.go` | `go test ./pkg/mqtt5/wire -run Unsubscribe`; `go test ./internal/broker/client -run Unsub` |
| AUTH initial and re-auth packet state machine | partial | `internal/broker/client/client_handler_auth_disconnect.go`, `internal/broker/auth` | `go test ./internal/broker/client -run Auth`; provider-backed challenge/response interop still required |
| DISCONNECT session expiry override and sender-valid reason codes | covered | `internal/broker/client/client_handler_auth_disconnect.go` | `go test ./internal/broker/client -run Disconnect` |

## Properties

| MQTT5 property group | Status | Implementation | Verification |
| --- | --- | --- | --- |
| Property placement by packet type | covered | `pkg/mqtt5/wire/properties.go` | `go test ./pkg/mqtt5/wire -run 'Property.*Allowed|Property.*Packet'` |
| Duplicate singleton property rejection | covered | `pkg/mqtt5/wire/properties.go` | `go test ./pkg/mqtt5/wire -run Duplicate` |
| Boolean byte properties | covered | `pkg/mqtt5/wire/properties.go` | `go test ./pkg/mqtt5/wire -run PropertyValue` |
| Receive Maximum and Maximum Packet Size non-zero rules | covered | `pkg/mqtt5/wire/properties.go`, `internal/broker/client` | `go test ./pkg/mqtt5/wire`; `go test ./internal/broker/client -run 'ReceiveMaximum|PacketSize'` |
| Session Expiry negotiation and CONNACK echo | covered | `internal/broker/client/client_handler_connect.go`, `connack_properties.go` | `go test ./internal/broker/client -run SessionExpiry` |
| Topic Alias up/downlink rules | covered | `internal/broker/client/internal/topicalias` | `go test ./internal/broker/client -run TopicAlias`; `go test ./internal/broker/client/internal/topicalias` |
| Payload Format Indicator validation | covered | `internal/broker/client/message_expiry.go`, `client_handler_publish.go` | `go test ./internal/broker/client -run Payload` |
| Message Expiry for retained, live, and offline delivery | covered | `internal/broker/client/message_expiry.go`, `retained_delivery.go`, `internal/broker/core` | `go test ./internal/broker/client -run Expiry`; Gardener `session-message-expiry-offline`, `will-message-expiry` |
| Problem Information preference | covered | `internal/broker/client/problem_info.go` | `go test ./internal/broker/client -run Problem` |
| User Property preservation/trimming | covered | `pkg/mqtt5/wire`, `internal/broker/client/client_io.go` | `go test ./pkg/mqtt5/wire`; `go test ./internal/broker/client -run 'Problem|User'`; Gardener `user-properties` |

## Reason Codes

| MQTT5 reason-code surface | Status | Implementation | Verification |
| --- | --- | --- | --- |
| Reason code constants | covered | `pkg/mqtt5/reason.go` | `go test ./internal/broker/client -run Reason` |
| Wire-level reason-code validation per packet | covered | `pkg/mqtt5/wire/reason.go` | `go test ./pkg/mqtt5/wire -run Reason` |
| CONNECT failure CONNACK mapping | covered | `internal/broker/client/connack_failure.go` | `go test ./internal/broker/client -run 'Connect|ConnAck|ReadPacketError'` |
| PUBLISH negative PUBACK/PUBREC behavior | covered | `internal/broker/client/client_handler_publish.go` | `go test ./internal/broker/client -run 'Publish|NotAuthorized|Payload|NoMatching'` |
| SUBACK/UNSUBACK per-filter reason codes | covered | `internal/broker/client/client_handler_subscribe.go` | `go test ./internal/broker/client -run 'Sub|Unsub'`; `go test ./pkg/mqtt5/wire -run 'Suback|Unsuback'` |
| DISCONNECT sender validity | covered | `internal/broker/client/client_handler_auth_disconnect.go` | `go test ./internal/broker/client -run Disconnect` |
| AUTH reason-code state transitions | partial | `internal/broker/client/client_handler_auth_disconnect.go` | `go test ./internal/broker/client -run Auth`; provider interop still required |

## Required Broker Behaviors

| MQTT5 behavior | Status | Implementation | Verification |
| --- | --- | --- | --- |
| Clean Start and Session Present | covered | `internal/broker/client`, `internal/broker/sessioncenter` | `go test ./internal/broker/client -run Session`; Gardener `session-present-flag`, `connect-clean-start` |
| Session Expiry and takeover cleanup | release-gated | `internal/broker/client`, `internal/broker/sessioncenter`, `internal/broker/core` | `go test ./internal/broker/client -run SessionExpiry`; Gardener `session-takeover-same-client-id`; planned `make test-distributed` before release (docker-compose, not yet implemented) |
| Keep Alive and Server Keep Alive | covered | `internal/broker/client`, `internal/broker/core` | `go test ./internal/broker/client -run KeepAlive`; `go test ./internal/broker/core -run KeepAlive` |
| QoS0/QoS1/QoS2 publish flows | covered | `internal/broker/client`, `internal/broker/core`, storage adapters | `go test ./internal/broker/client -run QoS`; Gardener `qos-matrix`, `qos-ledger`; storage-backed recovery remains release-gated |
| Receive Maximum flow control | covered | `internal/broker/client`, `delivery_runner.go` | `go test ./internal/broker/client -run ReceiveMaximum` |
| Retained message publish, delete, expiry, and replay | covered | `internal/broker/retain`, `internal/broker/client` | `go test ./internal/broker/retain`; `go test ./internal/broker/client -run Retain`; Gardener `retain-advanced`; high-cardinality soak remains release-gated |
| Will Message and Will Delay | covered | `internal/broker/client`, `internal/broker/willdelay`, `internal/broker/core` | `go test ./internal/broker/willdelay/...`; `go test ./internal/broker/client -run Will`; Gardener `will`; failover scenarios remain release-gated |
| Subscription options: NL, RAP, RH, Subscription Identifier | covered | `internal/broker/client`, `internal/broker/subcenter` | `go test ./internal/broker/client -run 'SubscriptionIdentifier|Retain|NoLocal'`; `go test ./internal/broker/subcenter/...` |
| Shared Subscription routing | release-gated | `internal/broker/sharedsubscription`, `internal/broker/subcenter` | `go test ./internal/broker/sharedsubscription/...`; Gardener `shared-subscription`; distributed failover and interop required for release |
| Enhanced Authentication | partial | `internal/broker/client`, `internal/broker/auth`, plugins | `go test ./internal/broker/client -run Auth`; production providers remain deployment policy |
| Authorization and ACL outcomes | unsupported-by-policy | `pkg/extension`, `pkg/skytree`, `internal/broker/plugin` | Provider tests define deployment-specific policy |

## Optional / Deployment-Policy Areas

| MQTT5 capability | Status | Rationale | Release note |
| --- | --- | --- | --- |
| Maximum QoS restrictions | covered | Broker advertises configured `Maximum QoS` and rejects higher QoS in PUBLISH/Will paths. | Keep capability-negative fixture and Gardener profile-gated scenarios in release validation. |
| Retain Available restrictions | covered | Broker advertises retain availability and rejects retained publish/Will when disabled. | Capacity and cleanup behavior are sizing concerns, not protocol gaps. |
| Wildcard Subscription Available | covered | Broker advertises support and rejects wildcard filters when disabled. | Covered by handler tests and capability-negative profile scenarios. |
| Subscription Identifier Available | covered | Broker advertises support and rejects subscription identifiers when disabled. | Covered by handler tests and Gardener scenarios. |
| Shared Subscription Available | covered | Broker advertises support only when configured and runtime manager exists. | Distributed shared-subscription recovery remains release-gated. |
| Response Information | covered | Broker sends Response Information only when requested by CONNECT. | Covered by CONNACK property tests. |
| Server Reference | covered | Broker attaches Server Reference only to reason codes where MQTT5 allows it. | Used by CONNACK/DISCONNECT failure paths. |
| Production authentication and ACL policy | unsupported-by-policy | Core protocol exposes hooks and packet handling; credentials, ACL sources, and provider deployment are operator policy. | Document concrete provider templates before public production claim. |

## Release Gate

Before SkyTree is described as fully MQTT5 compliant:

- Every row in this document must have a concrete implementation pointer and at least one repeatable verification command.
- All `partial` rows must either be promoted to `covered` with tests, or be explicitly accepted as deployment policy in a dated release note.
- All `release-gated` rows must pass their distributed/interop/soak checks before a public 100% compliance claim.
- `make test-mqtt5-compliance` and `make test-mqtt5-functional` must pass in CI.
- `make test-mqtt5-interop` must pass in release CI with configured third-party Mosquitto/Paho adapters.
- Distributed failover coverage must include Session takeover, Will Delay cancellation/publication, Shared Subscription requeue, and delivery cursor recovery.
