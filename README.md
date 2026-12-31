<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img src="assets/logo.svg" alt="herald" height="34">
  </picture>
</h1>

[![License: FSL-1.1-ALv2](https://img.shields.io/badge/license-FSL--1.1--ALv2-blue.svg)](LICENSE)
[![Latest release](https://img.shields.io/github/v/release/Dvorinka/herald)](CHANGELOG.md)
[![Go: 1.27+](https://img.shields.io/badge/go-1.27%2B-00ADD8.svg)](go.mod)
[![OpenAPI: 3.1](https://img.shields.io/badge/OpenAPI-3.1-6BA539.svg)](api/openapi.yaml)
[![PRs welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)](CONTRIBUTING.md)

**Self-hosted messaging, done properly.** Send and receive transactional email,
raw RFC822 inbound, two-way SMS and MMS conversations, and push notifications
through one Go binary and PostgreSQL. Every inbound message is persisted before
acknowledgement, every outbound send checks suppressions before provider
handoff, and every state transition fans out as a signed Standard Webhooks
event.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/hero-showcase-dark.webp">
  <img src="assets/hero-showcase-light.webp" alt="herald v1.12 studio showcase: Overview, Two-Way SMS Conversations, and mobile email timeline">
</picture>

## Why herald

- **One binary, one database.** Go + Gin + pgx/v5 + PostgreSQL with embedded
  goose migrations and an embedded React 19 dashboard. No Redis, no external
  queue broker, no second service required.
- **Durability by construction.** Inbound email (`POST /v1/inbound`, port 25
  MX, IMAP, JMAP, Gmail, Graph, provider webhooks) and inbound SMS are stored
  before any 2xx or SMTP 250. Outbound sends honor `Idempotency-Key` and check
  suppressions prior to handoff.
- **Bring your own transport.** Route per domain across SES, SES v2, SMTP
  relays, Postmark, Mailgun, SendGrid, Brevo, Scaleway, Cloudflare Email
  Service, Resend, Mailjet, SparkPost, Azure Communication Services,
  MailerSend, Gmail, Graph, or direct port 25 delivery with warm-up schedules.
- **Full two-way SMS and MMS.** Seven sender kinds (`twilio`, `plivo`,
  `telnyx`, `vonage`, `sns`, `http`, and the Kotlin Android gateway), unified
  `sms.received` events, bounded `?wait=` long-poll, verified inbound/DLR
  webhooks, conversations API and inbox UI, keyword opt-out/opt-in handling,
  and live GSM-7/UCS-2 segment counting.
- **API-first and agent-ready.** OpenAPI 3.1 drives backend route tests, the
  dashboard client, zero-dependency Go/TypeScript/Python SDKs, the `herald`
  CLI, and a task-shaped MCP server (32 tools over stdio and streamable HTTP
  `POST /mcp`, with the 71 Phase 1 tool names kept as aliases), a standalone
  Terraform provider, and an n8n community node.
- **Programmable voice and cross-channel OTP.** Outbound text-to-speech or
  audio calls (`/v1/voice/*`) with Twilio, Telnyx, Plivo or a self-hosted HTTP
  SIP bridge, DNC checks before every dial, forward-only call state, recording
  proxying, and `/v1/verifications` over email, SMS or voice with expiries,
  attempt limits and destination caps.
- **Sovereignty by construction.** `GET /v1/instance/posture` reports which
  subsystems run self-hosted versus external; `HERALD_AIRGAP=true` disables
  optional external helpers such as DNSBL lookups and public-IP discovery.
  See [docs/dependencies.md](docs/dependencies.md) for every outside service
  and how to turn it off or replace it.
- **Workspace-first UX, accessible by default.** New dashboard accounts land
  directly in an auto-provisioned workspace with root-level URLs (`/overview`,
  `/emails`, `/domains`, `/sms/conversations`, `/costs`). English and Czech,
  WCAG 2.2 AA, light and dark themes with Petra Sancta heraldic hatching that
  stays readable in grayscale.

## Showcase

Every visual below is captured directly from the live React dashboard build
(`cd web && pnpm screens`) in both dark and light themes.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/showcase/overview-dark.webp">
  <img src="docs/web/showcase/overview-light.webp" alt="Overview showcase: 24-hour delivery volume, bounce and complaint rates, and attention notices">
</picture>

**01 - Overview.** 24-hour delivery volume, bounce and complaint rates, and
attention notices on one calm monochrome surface. Exceptions carry heraldic
hatching so they remain legible without color.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/showcase/email-inbound-dark.webp">
  <img src="docs/web/showcase/email-inbound-light.webp" alt="Email and Inbound Raw showcase: delivery journey alongside byte-for-byte RFC822 MIME verified against SHA-256">
</picture>

**02 - Email and Inbound Raw.** Full outbound transition timeline alongside the
verbatim RFC822 inbound message verified against the SHA-256 digest stored
before returning 202.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/showcase/sms-dark.webp">
  <img src="docs/web/showcase/sms-light.webp" alt="Two-Way SMS showcase: conversations inbox with opt-out guard and multi-provider SMS senders">
</picture>

**03 - Two-Way SMS and MMS.** Merged outbound and inbound SMS threads grouped by
number, suppression warning, inline reply with live GSM-7/UCS-2 segment
counter, and seven configurable sender kinds with copyable webhook URLs.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/showcase/deliverability-costs-dark.webp">
  <img src="docs/web/showcase/deliverability-costs-light.webp" alt="Deliverability and Costs showcase: live DNS verification paired with editable provider cost modeling">
</picture>

**04 - Deliverability and Costs.** Live SPF, DKIM, DMARC, and return-path DNS
verification paired with automatic email and SMS volume, manual monthly
costs, a cost-over-time chart and Invico reference rates.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/showcase/webhooks-palette-dark.webp">
  <img src="docs/web/showcase/webhooks-palette-light.webp" alt="Webhooks and Command Palette showcase: retry countdown and keyboard-first API command palette">
</picture>

**05 - Webhooks and Command Palette.** Standard Webhooks HMAC delivery with a
5-day retry countdown and auto-disable event, plus a `Ctrl+K` command palette
that names the exact API call behind every action.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/showcase/voice-verifications-dark.webp">
  <img src="docs/web/showcase/voice-verifications-light.webp" alt="Voice, Verifications and Sovereignty showcase: voice call table, verification challenges and self-hosted posture score">
</picture>

**06 - Voice, Verifications and Sovereignty.** Programmable calls with DNC
guards and recording proxying, email/SMS/voice OTP verification challenges,
and the live self-hosting posture inspector.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/showcase/mobile-dark.webp">
  <img src="docs/web/showcase/mobile-light.webp" alt="Mobile showcase: Overview, Email journey, and SMS Conversations composed for 390 px screens">
</picture>

**07 - Mobile (390 px).** Overview, Email detail, and SMS Conversations
composed for touch screens rather than squeezed down from desktop.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/connect-dark.webp">
  <img src="docs/web/screens/connect-light.webp" alt="Connect showcase: scoped agent token, client config snippets and last agent connection">
</picture>

**08 - Connect.** One page creates a read-only-default scoped token, copies the
client config for Claude Code, Codex, Cursor, OpenCode or VS Code, and shows
when an agent last connected (with MCP writes audited as `agent.write`).

## Quickstart

Install the single binary (dashboard embedded; PostgreSQL 16+ required):

```sh
# Linux / macOS
curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.sh | sh

# Pin a specific release
curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.sh | sh -s -- --version v1.8.1
```

```powershell
# Windows (PowerShell)
irm https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.ps1 | iex
```

Or launch the full self-hosted app with Docker Compose (PostgreSQL included) using the installer, which downloads a release checkout and generates `HERALD_SECRET_KEY`:

```sh
curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install-app.sh | bash
```

Manual Compose from a checkout still works:

```sh
cp .env.example .env   # set HERALD_SECRET_KEY (openssl rand -base64 32)
docker compose up -d
```

Open `http://localhost:8080`, create your first account, and herald
automatically provisions your workspace and opens straight into Overview. For
credential-free local verification against Mailpit, run `just first-send`. For
API-first bootstrap, run `herald init` and follow
[First send](docs/first-send.md).

Connect an AI agent after the server is running (or use Developers -> Connect
in the dashboard):

```sh
herald login --url http://localhost:8080   # token from HERALD_API_KEY or stdin
herald mcp install claude                  # also codex, cursor, opencode, vscode
herald domains list --json
```

The `main` branch also carries the next, unreleased wave (programmable voice,
cross-channel OTP verifications, sovereignty posture, and the v1.8 speed and
UX overhaul). Build from source or run the Docker image from `main` to try
those before the next tagged release. Every external service the binary can
contact is listed in [docs/dependencies.md](docs/dependencies.md); PostgreSQL
is the only required one.

## Capabilities

| Area | Included on `main` |
|---|---|
| **Email outbound** | `POST /v1/emails`, batch sends (up to 100), attachments, scheduled sends, server-side resend, `Idempotency-Key`, templates (HTML/text/block editor/opt-in MJML), sandbox simulator |
| **Email inbound** | Persist-before-2xx `POST /v1/inbound`, byte-identical `GET /:id/raw`, port 25 MX (STARTTLS/ACME/rspamd/live SPF-DKIM-DMARC), IMAP, JMAP, Gmail, Graph, provider webhooks, ordered routing rules, reply threading, `?wait=` long-poll, expiring agent inboxes |
| **Two-way SMS & MMS** | `twilio`, `plivo`, `telnyx`, `vonage`, `sns`, `http`, `android` gateway; `sms.received`; `?wait=` long-poll; `/v1/sms/conversations`; verified inbound/DLR webhooks; MMS on `twilio`/`plivo`/`telnyx`/`http`; STOP/START suppression; GSM-7/UCS-2 counter |
| **Push notifications** | `webpush` (VAPID), `fcm`, `apns`, `ntfy`, `gotify`; subscription management and gone-device retirement |
| **Voice & OTP** | Programmable calls across `twilio`, `telnyx`, `plivo` and self-hosted HTTP SIP bridges; DNC checks, forward-only state, recording proxy; cross-channel verification challenges (`/v1/verifications`) over email, SMS and voice |
| **Audiences & broadcasts** | Contacts, dynamic segments, subscription topics, double opt-in, preference center, RFC 8058 one-click unsubscribe, throttled broadcasts, event-triggered sends, opt-in open/click tracking with bot filtering |
| **Deliverability & insight** | Live DNS verification, DMARC `rua` and TLS-RPT ingestion, MTA-STS hosting and outbound enforcement, blocklist checks, provider failover chains, warm-up schedules, `/costs` estimator, Prometheus `/metrics`, OTLP traces |
| **Security & ops** | OIDC SSO, TOTP 2FA, 50 granular API key scopes with expiry/CIDR limits, optional organizations and monthly quotas, destination allowlists and daily SMS/voice caps, `internal/netguard` SSRF guard, hash-chained audit export, GDPR export/erasure, S3/R2/MinIO storage, `herald backup verify`, Helm chart, [external dependency map](docs/dependencies.md) |
| **Ecosystem** | `/resend/*` compatibility layer, `herald` CLI (profiles, completion, `mcp install`), task-shaped MCP server (`herald-mcp` / `herald mcp serve` and streamable HTTP `POST /mcp`, 71 tool aliases), Connect page in the dashboard, Go/TS/Python SDKs, `integrations/terraform-provider-herald`, `integrations/n8n-nodes-herald`, `android/sms-agent` |

## API at a glance

Send an email with idempotency protection:

```http
POST /v1/emails
Authorization: Bearer hk_live_...
Idempotency-Key: inv-2026-014

{
  "from": "Billing <billing@example.com>",
  "to": ["customer@example.com"],
  "subject": "Invoice INV-2026-014",
  "html": "<p>Your invoice is ready.</p>",
  "text": "Your invoice is ready."
}
```

Ingest raw inbound RFC822 (stored before returning 202):

```http
POST /v1/inbound
Content-Type: message/rfc822
X-Herald-Rcpt-To: invoices@in.example.com
Authorization: Bearer <ingest-token>

Return-Path: <sender@example.com>
...raw RFC822 persisted before 202...
```

Send SMS and read merged two-way conversations:

```http
POST /v1/sms/messages
Authorization: Bearer hk_live_...
Idempotency-Key: otp-2026-014

{
  "to": "+420777123456",
  "body": "Your verification code is 482910."
}
```

```http
GET /v1/sms/conversations/+420777123456
Authorization: Bearer hk_live_...
```

## Transport matrix

Every transport lands in the same core, event log, and suppression engine:

| Direction | Supported transports |
|---|---|
| **Email in** | HTTPS push (`POST /v1/inbound`), Port 25 MX, SES (S3+SNS), Mailgun, Postmark, SendGrid, generic JSON webhook mapper, IMAP (folders/move/delete/OAuth2), JMAP, Gmail history pull, Microsoft Graph delta pull |
| **Email out** | Amazon SES, SES v2, SMTP relay (STARTTLS/implicit TLS), Postmark, Mailgun, SendGrid, Brevo, Scaleway TEM, Cloudflare Email Service, Resend, Mailjet, SparkPost, Azure Communication Services, MailerSend, Gmail, Graph, Direct port 25 (warm-up, IP pool, proxy, MTA-STS) |
| **SMS in / out** | Twilio, Plivo (V2/V3 HMAC + MMS), Telnyx (Ed25519 + MMS), Vonage, Amazon SNS (outbound), generic HTTP gateway (MMS), Android SMS gateway app |
| **Voice out** | Twilio, Telnyx, Plivo, self-hosted HTTP SIP bridge (`deploy/voice-bridge/`) |
| **Verification** | Cross-channel OTP over email, SMS or voice (`/v1/verifications`) |
| **Push out** | WebPush (VAPID), FCM, APNs, ntfy, Gotify |

Full guide and checklists for adding transports: [docs/transports.md](docs/transports.md).

## Documentation

- [Changelog](CHANGELOG.md) - release notes and upgrade guidance
- [Architecture](docs/architecture.md) - core design, durability rule, clean-room policy
- [Transports](docs/transports.md) - every email, SMS, and push transport
- [API guide](docs/api.md) and [OpenAPI 3.1 contract](api/openapi.yaml)
- [API stability](docs/api-stability.md) - `/v1` additive-only promise and deprecation window
- [First send](docs/first-send.md) - empty machine to verified domain and sent email
- [Deploy](docs/deploy.md) - Docker Compose, systemd, Fly, Railway, HA replicas, Helm
- [Backup and restore](docs/backup.md) - database, env/secrets, object store, `herald backup verify`
- [MCP server](docs/mcp.md) - task-shaped stdio and streamable HTTP MCP server, resources, prompts and safety
- [CLI](docs/cli.md) - profiles, `<noun> <verb>` commands, JSON output, `mcp install`, completion, doctor
- [API coverage map](docs/api-coverage.md) - every API operation mapped to CLI, MCP or an explicit exclusion
- [llms.txt](llms.txt) - compact map of the docs for AI tools
- [External dependencies](docs/dependencies.md) - required Postgres, optional providers and every third-party endpoint
- [Migrating from Resend](docs/migrating-from-resend.md) - drop-in `/resend/*` guide
- [Development setup](docs/development.md) - Go, Postgres, dashboard, testing
- [Design system](docs/design/system.md) and [UI spec](docs/design/ui.md)
- [Security threat model](docs/threat-model.md) and [SECURITY.md](SECURITY.md)
- [Load testing](docs/load-testing.md) and [Broadcast load proof](docs/broadcast-load-proof.md)
- [Examples](examples/) - Cloudflare Email Worker and SES Lambda pushers
- [Project site](https://herald.tdvorak.dev) ([source](web/site))
- [Roadmap](ROADMAP.md) and [PROMPT.md](PROMPT.md)

## Contributing

Contributions and use-case reports are welcome. Read
[CONTRIBUTING.md](CONTRIBUTING.md) for the workflow and clean-room permissive
license rules. Questions go to
[Discussions](https://github.com/Dvorinka/herald/discussions); security reports
go privately per [SECURITY.md](SECURITY.md).

## License

FSL-1.1-ALv2 - source-available, free for internal use and self-hosting; competing commercial use requires a commercial license. See [LICENSE](LICENSE) and [LICENSING.md](LICENSING.md). Each release converts to Apache-2.0 after two years.
