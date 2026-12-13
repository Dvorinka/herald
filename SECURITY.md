# Security policy

## Reporting a vulnerability

**Do not open a public issue for security vulnerabilities.**

Preferred: [GitHub private vulnerability reporting](https://github.com/Dvorinka/herald/security/advisories/new)

Fallback: email `info@tdvorak.dev` with subject `[herald security]`.
PGP is not set up yet — if the report is sensitive, say so and a secure
channel will be arranged before you share details.

You can expect an acknowledgment within 72 hours and an honest assessment
within a week. If herald is affected, a fix lands before public disclosure,
and you are credited in the advisory unless you prefer otherwise.

## What counts as a vulnerability in herald

Herald handles three sensitive assets: raw inbound mail (often contains
invoices, PII, credentials-in-transit), API keys and ingest tokens, and
webhook secrets. In scope:

- Authentication or authorization bypass on any endpoint
- Access to another project's mail, keys, or configuration
- Anything that causes raw MIME to be retrievable without valid credentials
- Server-side request forgery through webhook endpoints or provider config
- Secret leakage into logs, error messages, or webhook payloads
- Supply-chain issues in herald's own dependencies

## What is out of scope

- Vulnerabilities in your own deployment (reverse proxy config, exposed
  Postgres, weak ingest tokens you chose) — deployment security is the
  operator's job; see `docs/` for hardening notes
- Issues in upstream providers (SES, SMTP relays) — report those to the provider
- Denial of service against a single-tenant self-hosted instance you don't own
- Missing security headers on the API surface alone (no browser context)
  unless they enable a concrete attack

## Supported versions

Tagged releases ship from `v0.1.0` on. The latest 1.x release line
receives fixes; older lines get fixes only for critical issues. The
`/v1` API guarantee is in [docs/api-stability.md](docs/api-stability.md).

## Operator responsibilities

Herald is self-hosted software. You are responsible for:

- TLS termination in front of the API (herald does not terminate TLS itself)
- Network isolation of Postgres and internal endpoints
- Rotating API keys and ingest tokens, storing them hashed/at-rest-encrypted
- Restricting egress if webhook SSRF matters to your threat model
- Keeping herald and its dependencies updated

Hardening guidance lives in [docs/deploy.md](docs/deploy.md) and
[docs/threat-model.md](docs/threat-model.md).
