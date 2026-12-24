<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img src="assets/logo.svg" alt="herald" height="32">
  </picture>
</h1>

[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![PRs welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)](CONTRIBUTING.md)
[![release: v1.5.1](https://img.shields.io/badge/release-v1.5.1-blue.svg)](ROADMAP.md)

Self-hosted email, done properly. **Send** transactional and bulk mail through SES, any SMTP relay or the provider you already use. **Receive** inbound mail as raw RFC822, whichever way you route it: pushed over HTTPS with port 25 closed, or straight to herald on port 25. **Track** every delivery transition, and **notify** your app with signed webhooks. One Go binary and PostgreSQL, nothing else. See [how it fits together](docs/architecture.md).

![herald — the town crier for your application's mail](assets/hero.png)

## Quickstart

Install the binary (dashboard embedded; Postgres is still required — the
[compose stack](docker-compose.yml) below runs it):

```sh
# Linux/macOS
curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.ps1 | iex
```

Or with Docker Compose (Postgres included):

```sh
cp .env.example .env   # fill in HERALD_SECRET_KEY and provider credentials
docker compose up -d
```

Then open the dashboard and create the first account; herald provisions its
default workspace automatically and opens straight into Overview - no manual
project creation required. Root-level URLs (`/overview`, `/emails`, `/domains`,
`/api-keys`, ...) resolve directly into your active workspace. For an
API-first setup, use [`herald init`](docs/deploy.md) (defaults to slug
`default`, or pass `<slug> [name]`), then follow
[First send](docs/first-send.md).

Pin a version: `HERALD_VERSION=v1.5.1` before the install script, or
`install.sh --version v1.5.1` (see [`scripts/install.sh`](scripts/install.sh)).

## Start here

The latest tagged release is `v1.5.1` (after `v1.3.2`), collecting the v1.4
completion and v1.5 competitive-edge work (workspace-first UX, template
formats, MJML pre-compile, warm-up schedules, sandbox outcome simulator,
provider cost estimator, deeper analytics, API-key log filter, inbound
long-poll and expiring agent inboxes, interactive landing page with a cost
estimator) plus the send-accept round-trip reduction (calm constrained p99
23.7-26.1 ms in 3/3 reps). The full pipeline - send,
receive, cloud mail pull (IMAP, JMAP, Gmail, Microsoft Graph), generic webhook
mapper, audiences, broadcasts, templates with block editor, suppressions, SMS,
Push, OIDC SSO, granular scopes, audit export, GDPR contact flows, Prometheus
metrics, Helm chart, MCP server (39 tools), Go/TS/Python SDKs, and the
dashboard (English and Czech, WCAG 2.2 AA) - is shipped on `main`. The API contract is [`api/openapi.yaml`](api/openapi.yaml).
[First run](docs/development.md#first-run) gets a local instance up in a few
commands - `just first-send` proves the send path against a local Mailpit sink
without external credentials. [First send](docs/first-send.md) walks a new
operator from an empty machine to a verified domain and a sent email using only
the docs and the API. The fastest way in depends on who you are:

1. **Build it with an agent.** Clone the repo, open it in your coding agent, and paste:

   ```text
   Read PROMPT.md and AGENTS.md in this repository and follow them. Review
   the open items in ROADMAP.md and PROMPT.md, read the docs referenced there
   before writing code, keep the change small and clean-room, and run every
   verification gate listed there.
   ```

2. **Contribute as a human.** Pick anything unchecked in [ROADMAP.md](ROADMAP.md), or bring your own idea. Say hello in an issue so nobody builds the same thing twice; we answer every one. [CONTRIBUTING.md](CONTRIBUTING.md) has the two rules that matter: small diffs, and the clean-room license policy.

3. **Just watching.** Star the repo and check [Releases](https://github.com/Dvorinka/herald/releases) - the 1.x line is additive-only on `/v1` (see [api-stability.md](docs/api-stability.md)).

## What it does

- **Send** — `POST /v1/emails` with idempotency keys, delivered through SES or any STARTTLS/implicit-TLS relay
- **Receive** — raw RFC822 in, from whatever you point at herald: a push to `POST /v1/inbound` from a Cloudflare Email Worker, SES or a script, or herald's own MX on port 25. Stored before it is acknowledged, so it never bounces because herald was briefly down
- **Suppress** — bounce/complaint list enforced before every send, not after
- **Notify** — signed outbound webhooks (`email.*`, `inbound.*`) using the Standard Webhooks signature scheme
- **Verify** — domains with the DNS records herald can know exactly, plus provider-managed setup instructions when SES owns DKIM
- **Reach audiences** — contacts, topics, segments, broadcasts and triggered sends, with one-click unsubscribe (v0.3)
- **Measure** — per-project stats and rollups with provider/template/topic grouping, a Costs estimator over real provider volumes, domain health, DMARC/TLS-RPT reports, alerts, and Prometheus `/metrics`
- **Test safely** — test-mode keys with a Sandbox inbox, simulated `delivered`/`delayed`/`bounced`/`complained`/`failed`/`suppressed` outcomes through `POST /v1/sandbox/simulate`, and full webhook/trigger fan-out without calling a provider or writing suppressions
- **Wait for agents** — bounded `GET /v1/inbound?wait=30` long-poll and expiring agent inbox addresses (`POST /v1/inbound-addresses` with `domain`/`expires_in`), in the dashboard and MCP tools
- **Swap in for Resend** — a `/resend/*` compatibility layer, so existing Resend SDKs work by changing base URL and key
- **Text** — SMS behind the same event and suppression model (Twilio, SNS, Vonage and HTTP senders, Android-device gateway, delivery receipts, inbound texts, replies and MMS)
- **Push** — browser and mobile push behind the same event model (WebPush, FCM and APNs senders, subscriptions and cancellations)

## Your route, your choice

How mail reaches herald and how it leaves are choices, not requirements. Every transport lands in the same core, so events, suppressions, webhooks and raw retrieval work the same whichever you pick, and a domain can use more than one.

| | Ways in | Ways out |
|---|---|---|
| v0.1 | HTTPS push: Cloudflare Email Worker, SES, a script, `curl` | Amazon SES, any SMTP relay |
| v0.2 | herald as your MX on port 25; SMTP submission for apps that only speak SMTP | A local MTA (Postfix, Stalwart) through the relay path |
| v0.4 | Provider webhooks (SES via S3, Mailgun, Postmark, SendGrid); pulling from an IMAP mailbox | |
| v0.5 | | Provider APIs (Postmark, Mailgun, SendGrid, Brevo, Scaleway, Cloudflare, Resend, Mailjet, SparkPost, SES v2); direct delivery to the recipient's server |
| v1.0-v1.3 | IMAP folders/move/delete, live MX auth + rspamd + ACME; JMAP, Gmail history pull, Microsoft Graph delta pull; generic JSON webhook mapper; ARF complaints | Azure Communication Services, MailerSend, Gmail/Graph send, direct IP pool/proxy, outbound MTA-STS; SMS (Twilio, SNS, Vonage, Plivo, Telnyx, HTTP, Android) and Push (WebPush, FCM, APNs, ntfy, Gotify) behind the same core |

No port 25 needed, and port 25 if you want it. The design and the reasoning are in [docs/transports.md](docs/transports.md); something missing from the table is a [Discussion](https://github.com/Dvorinka/herald/discussions) away.

## The dashboard

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/overview-dark.webp">
  <img src="docs/web/screens/overview-light.webp" alt="The herald dashboard overview: messages sent in the last 24 hours, delivery, bounce and complaint rates, and what needs attention">
</picture>

Each screen leads with one picture of its state and keeps the raw data a click away. Everything you can click is a call to the public API, and the dashboard offers you that call as cURL. Status colour comes from heraldry: each tincture carries its own hatch, so a bounce still reads as a bounce in grayscale or to a colour-blind reader. The dashboard lives in [`web/`](web), its API client is generated from [`api/openapi.yaml`](api/openapi.yaml), and the built app is embedded in the binary and served at `/` — one container is the whole product.

<table>
  <tr>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/emails-dark.webp"><img src="docs/web/screens/emails-light.webp" alt="The emails list: a strip of the last 160 messages, status filters and the table"></picture><br><b>Emails</b>. Every message herald sent, under a strip of the last 160 where the exceptions stand out.</td>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/email-dark.webp"><img src="docs/web/screens/email-light.webp" alt="One bounced email as a journey from accepted to bounced"></picture><br><b>One email</b>. Its journey, with the provider's answer in plain words above the raw response.</td>
  </tr>
  <tr>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/inbound-raw-dark.webp"><img src="docs/web/screens/inbound-raw-light.webp" alt="Raw view of an inbound message with highlighted header lines"></picture><br><b>Inbound, raw</b>. Byte for byte, checked against the SHA-256 stored when it arrived.</td>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/domains-dark.webp"><img src="docs/web/screens/domains-light.webp" alt="Domain verification with DNS records and provider setup instructions"></picture><br><b>Domains</b>. The DNS records to publish, checked live until every one is found.</td>
  </tr>
  <tr>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/webhooks-dark.webp"><img src="docs/web/screens/webhooks-light.webp" alt="A failing webhook endpoint with a countdown before it is switched off"></picture><br><b>Webhooks</b>. A failing endpoint gets a countdown; herald keeps retrying meanwhile.</td>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/palette-dark.webp"><img src="docs/web/screens/palette-light.webp" alt="Command palette open over the emails list"></picture><br><b>Command palette</b>. Every screen and action from the keyboard, named after the API call it makes.</td>
  </tr>
  <tr>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/setup-dark.webp"><img src="docs/web/screens/setup-light.webp" alt="Setup, step 2 of 4: add the domain you send from"></picture><br><b>Setup</b>. Four steps from a fresh instance to the first delivered email, each one a public API call.</td>
    <td width="50%" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/inbound-message-dark.webp"><img src="docs/web/screens/inbound-message-light.webp" alt="An inbound message that failed to parse, with its MIME structure and the failing part marked"></picture><br><b>Inbound message</b>. One that failed to parse is still stored byte for byte, and Reprocess replays it.</td>
  </tr>
</table>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/web/screens/phones-dark.webp">
  <img src="docs/web/screens/phones-light.webp" alt="Three dashboard screens at phone width: overview, one bounced email, and a failing webhook endpoint">
</picture>

Composed for a 390 px screen, not squeezed onto one. The screens show the dashboard's development mock with fictional data; `cd web && pnpm screens` takes them again.

## What it won't do

Lose a message: inbound is stored before it is acknowledged and outbound before it is attempted. Phone home: no telemetry leaves your server. Lock you in: the code is MIT and the transport is yours to change. A few things are [not planned yet](ROADMAP.md#not-planned-yet), each with the reason; if you need one, tell us why in a Discussion, because a real use case is how things get onto the roadmap.

## The API at a glance

```http
POST /v1/emails
Authorization: Bearer hk_...
Idempotency-Key: inv-2026-014

{
  "from": "Invoices <billing@example.com>",
  "to": ["customer@example.com"],
  "subject": "Invoice INV-2026-014",
  "html": "<p>...</p>",
  "text": "..."
}
```

```http
POST /v1/inbound
Content-Type: message/rfc822
X-Herald-Rcpt-To: invoices@in.example.com
Authorization: Bearer <ingest-token>

Return-Path: <sender@example.com>
...raw RFC822, persisted before this endpoint returns 202...
```

Full contract: [docs/api.md](docs/api.md). The documentation site —
guides, the API reference generated from the OpenAPI contract, and
recipes — builds into `docs-site/dist` with `just docs-build` for any
static host; see [docs/site/README.md](docs/site/README.md).

## Docs

- [Architecture](docs/architecture.md) — positioning, clean-room policy, data model
- [Transports](docs/transports.md) - every way mail gets in and out, and how to add one
- [Inbound pusher examples](examples/) - Cloudflare Email Worker (R2-first) and SES → Lambda (S3-first)
- [Competitors](docs/competitors/README.md) - Resend, Plunk, useSend, Nightmail, Reloop and Cloudflare, and where herald differs
- [API surface](docs/api.md) - endpoints and payload shapes, current through v1.5 (including SMS, Push, cloud pull, sandbox simulation, inbound long-poll, expiring agent inboxes, audit export, GDPR, and Resend webhooks)
- [API stability](docs/api-stability.md) — the v1 guarantee: `/v1` additive-only, deprecation policy, versioning
- [Development setup](docs/development.md) — stack, layout, testing philosophy, the dashboard
- [Backup and restore](docs/backup.md) — what to back up (database, env/secrets, bucket), restore order, and `herald backup verify`
- [Design system](docs/design/system.md) and [screens](docs/design/ui.md) — what the dashboard in `web/` is built from
- [herald.tdvorak.dev](https://herald.tdvorak.dev) - the project site ([source](web/site)), built from the same tokens and devices as the dashboard
- [Roadmap](ROADMAP.md) — what ships when, and what never ships
- [PROMPT.md](PROMPT.md) — the agent brief

## Contributing

Contributions are welcome, and so are requests. We answer every issue and pull request, and most requests that come with a real use case get built. Start with [CONTRIBUTING.md](CONTRIBUTING.md). Questions and ideas go to [Discussions](https://github.com/Dvorinka/herald/discussions), bugs through the issue templates, security issues privately per [SECURITY.md](SECURITY.md).

## License

MIT — see [LICENSE](LICENSE).
