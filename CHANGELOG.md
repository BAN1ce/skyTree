# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Broker and tooling

- Persist publish plans, batch queue decisions through Raft and checkpoint contiguous Scylla acknowledgments by session epoch.
- Preserve retained flags and in-flight replay across persistent reconnects. Reduce Badger contention on a standalone node.
- List active local connections, purge retired sessions and close the MQTT client message channel on disconnect.
- Run the MQTT 5 offline delivery example in CI and across the Compose cluster.
- Build with Go 1.27.5 or newer. Rehearse upgrades on a copy of existing data. In-place migration from Alpha has not been validated.

### Added

- `$SYS` client lifecycle events: the broker can publish client online/offline
  events to industry-standard reserved topics
  `$SYS/brokers/{node}/clients/{clientID}/connected|disconnected` (EMQX-aligned
  payload), enabling external control planes to track device presence by simply
  subscribing. Generic broker capability with no business semantics; gated by the
  `plugins.sys_topic` config block (disabled by default, zero overhead when off).
  Events are emitted asynchronously through a bounded queue (drop-on-full with
  metrics) so the data plane is never blocked. Disconnect reasons cover normal,
  keepalive_timeout, session_takeover, kicked, and server_shutdown. New metrics:
  `skytree_sys_events_published_total`, `skytree_sys_events_dropped_total`,
  `skytree_sys_event_publish_duration_seconds`.
- Reserved-topic enforcement: client PUBLISH to any `$`-prefixed topic is now
  rejected per MQTT spec (root wildcard `#`/`+` already excludes `$` topics).
- Open-source repository governance: `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`,
  `SECURITY.md`, this `CHANGELOG.md`, GitHub issue/PR templates.
- Release engineering: GoReleaser configuration producing multi-platform
  binaries and multi-arch container images, SHA256 checksums, and cosign
  keyless signatures.
- `release.yml` workflow that gates releases on `make ci` and publishes signed
  artifacts on `v*` tags.
- `--version` flag on the broker binary and build-time version injection via
  `-ldflags` (git commit, release date, build metadata).

### Changed

- README repositioned from Alpha preview to Beta, with a capability matrix link,
  quick-start, and limitations section.

## [0.1.0-alpha] - 2025

Initial alpha preview.

[Unreleased]: https://github.com/BAN1ce/skyTree/compare/v0.1.0-alpha...HEAD
[0.1.0-alpha]: https://github.com/BAN1ce/skyTree/releases/tag/v0.1.0-alpha
