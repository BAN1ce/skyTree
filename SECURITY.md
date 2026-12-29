# Security Policy

## Supported Versions

SkyTree is currently in **Beta**. Security fixes are provided for the latest
released `0.x` line only.

| Version | Supported |
| --- | --- |
| Latest `0.x` Beta | Yes |
| Older pre-releases | No |

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues.**

Report privately via [GitHub Security Advisories](https://github.com/BAN1ce/skyTree/security/advisories/new).

Please include:

- A description of the vulnerability and its impact.
- Steps to reproduce or a proof of concept.
- Affected version/commit and configuration (redact secrets, tokens, keys,
  payloads, and customer content).

## Response Process

- We aim to acknowledge new reports within **3 business days**.
- We will work with you to validate the issue and determine severity.
- We will prepare a fix and coordinate a disclosure timeline with you.
- Once a fix is released, we will credit reporters who wish to be acknowledged.

## Disclosure Policy

We follow coordinated disclosure. Please give us a reasonable window to release
a fix before any public disclosure. We will keep you informed of progress
throughout.

## Scope and Hardening Notes

SkyTree's production authentication and ACL policy is plugin/deployment driven.
When deploying, review the Beta hardening requirements (mTLS `ca_file`, no
`cluster.grpc.allow_insecure=true`, explicit Console credentials) documented in
the deployment and runbook docs.
