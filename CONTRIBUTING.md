# Contributing to SkyTree

Thanks for your interest in contributing to SkyTree! SkyTree is a distributed
MQTT 5 broker written in Go, currently in **Beta**. Contributions of all kinds
are welcome: bug reports, documentation, tests, and code.

By participating in this project you agree to abide by our
[Code of Conduct](CODE_OF_CONDUCT.md).

## Getting Started

1. Fork the repository and clone your fork.
2. Make sure you have **Go 1.27.5+** installed.
3. Build and run the broker locally:

   ```bash
   go run ./cmd/main.go --config ./etc/config.yaml
   ```

4. Create a topic branch from `main` for your change:

   ```bash
   git checkout -b feat/short-description
   ```

## Development Workflow

Run the unit-test gate before opening a pull request. This is the same gate CI
enforces on every PR:

```bash
make ci
```

`make ci` runs:

- `make test-configs` — config schema/consistency checks
- `make lint` — `golangci-lint`
- `make govulncheck` — Go vulnerability reachability checks
- `make test-unit` — unit tests
- `make test-race-core` — race detector on core packages
- `make test-mqtt5-compliance` — MQTT5 protocol/handler compliance tests

- `make test-wal-fault` and `make test-mqtt5-functional` — WAL recovery and real TCP delivery

Useful individual targets are documented in [docs/07-testing.md](docs/07-testing.md).

## Coding Conventions

- Follow standard Go style (`gofmt`/`goimports`); `make lint` must pass.
- Keep changes focused; one logical change per pull request.
- Add or update tests for behavior changes. See the testing guide for the
  must-cover scenarios.
- Update relevant docs under `docs/` when behavior changes.
- When MQTT packet handling, delivery, retain/will, shared-subscription, or auth
  behavior changes, update
  [docs/changes/2026-06-23-mqtt5-compliance-matrix.md](docs/changes/2026-06-23-mqtt5-compliance-matrix.md).
- Do not log client IDs, topics, message IDs, tokens, payloads, or other
  customer content.

## Commit Messages

Use clear, imperative commit messages. Conventional Commit prefixes
(`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`) are encouraged and
help generate the changelog.

## Pull Requests

1. Ensure `make ci` passes locally.
2. Fill in the pull request template.
3. Link any related issues.
4. A maintainer will review; please be responsive to feedback.

## Reporting Bugs and Requesting Features

Use the GitHub issue templates:

- Bug report: include version, config (with secrets redacted), and reproduction
  steps.
- Feature request: describe the problem and the proposed behavior.

## Security Issues

Please **do not** open public issues for security vulnerabilities. Follow the
process in [SECURITY.md](SECURITY.md).

## License

By contributing, you agree that your contributions will be licensed under the
[MIT License](LICENSE).
