# Roadmap

This is the whole plan for herald: what it is for, how it works underneath,
what ships in which release, and what it will never become. It is the document
to read before proposing a feature, and the document a PR should point at.

**Legend:** `[x]` shipped · `[ ]` planned · **Exit criteria** = the release is
not done until every line is true, regardless of how many boxes are checked.

Contents:
[Vision](#1-vision) ·
[Principles](#2-principles) ·
[Who it is for](#3-who-it-is-for) ·
[How it works](#4-how-it-works) ·
[Releases](#5-releases) ·
[Dashboard UI](#6-dashboard-ui) ·
[Cross-cutting tracks](#7-cross-cutting-tracks) ·
[Data model](#8-data-model) ·
[Event catalog](#9-event-catalog) ·
[Not planned yet](#not-planned-yet) ·
[Open questions](#11-open-questions) ·
[Changing this roadmap](#12-changing-this-roadmap)

---

## 1. Vision

**Herald is the self-hosted messaging platform you run yourself.** One Go
binary and one Postgres database give an application transactional email, raw
inbound MIME, two-way SMS, push notifications, tracking, suppression, and
signed webhooks - plus the things hosted APIs never give: the raw data, the
event log, and the keys.

Designed from first principles under the FSL-1.1-ALv2 license (see the
[clean-room policy](docs/architecture.md#clean-room-policy)), herald combines:

- **Predictable API-first contract** - OpenAPI 3.1 drives backend validation,
  the dashboard client, Go/TS/Python SDKs, CLI, and 45 MCP tools.
- **Store-before-acknowledge durability** - raw inbound email and inbound SMS
  are persisted in Postgres (or S3-compatible storage) before returning 2xx.
- **Any transport, one core** - swap providers per domain, run direct port 25
  delivery, or stay HTTPS-only behind Cloudflare Workers.
- **Unified multi-channel engine** - transactional email, audiences,
  broadcasts, two-way SMS/MMS conversations, and push share one event log and
  suppression system.

**North star:** a team replaces Resend with herald in an afternoon, and a year
later still has every message, every event, and no surprise invoice.

---

## 2. Principles

Every roadmap decision is tested against these. When two conflict, the earlier
one wins.

1. **Never lose mail.** Inbound is persisted before it is acknowledged.
   Outbound is persisted before it is attempted. Every state change is an
   append to the event log. A crash at any point is recoverable.
2. **Any transport, one core.** How mail gets in and out is the operator's
   choice: HTTPS push or herald's own port 25, SES, any relay, a provider's
   API or direct delivery. Every transport lands in the same core, so events,
   suppressions and webhooks never depend on which one carried the mail.
   Defaults favour the least operational work: push in, a provider out. See
   [docs/transports.md](docs/transports.md).
3. **One binary, one database.** No Redis, no queue broker, no second service
   until measured load proves Postgres can't do the job. The dashboard and the
   SMTP and IMAP listeners run in the same binary.
4. **API first, UI second, both complete.** Every UI action is an API call a
   user could make themselves. Nothing is UI-only.
5. **Dogfood before release.** Every release is proven in a production app
   before it is tagged.
6. **Clean room, source-available license.** Original code, FSL-1.1-ALv2 licensed,
   permissive dependencies only. See [CONTRIBUTING.md](CONTRIBUTING.md).
7. **Boring and complete beats clever and partial.** A feature ships with
   its API, docs, tests, events and UI — or not at all. No stubs.
8. **Privacy by default.** Open and click tracking are off unless turned on.
   No telemetry phones home. Raw mail stays on the operator's infrastructure.

---

## 3. Who it is for

| Persona | Needs | First served in |
|---|---|---|
| **App developer** | Send transactional mail, receive replies and inbound documents, webhooks into their app | v0.1 |
| **Self-hosting operator** | Easy deploy, backups, upgrades, metrics, nothing that pages at 3 a.m. | v0.2 |
| **Migrating Resend user** | Change base URL and API key, keep their SDK and code | v0.2 |
| **Product / marketing person** | Contacts, segments, broadcasts, unsubscribe handling, simple triggered sends | v0.3 |
| **Agency / multi-app owner** | Many projects, many domains, per-project keys and providers, team access | v0.2 → v1.0 |

---

## 4. How it works

The core logic, written down once so every release builds on the same model.

### 4.1 Tenancy

Herald uses a Resend-style **workspace-first** UX on top of a real tenant
boundary (`projects`). A newly signed-in dashboard account automatically gets
an ordinary personal workspace (`EnsurePersonalProject`), root-level URLs
(`/overview`, `/emails`, `/domains`, `/api-keys`, ...) resolve directly into
the active workspace, and API keys infer their workspace without requiring
`Herald-Project`. Multi-project and organization management remain available
as optional surfaces for agencies and multi-app operators.

```
instance (one herald deployment)
 └─ users ─── memberships (role per project)          [v0.2]
 └─ organizations (optional agency grouping)          [v1.0]
 └─ projects (workspaces; tenant boundary)
     ├─ domains           sending + receiving, DNS state, provider default
     ├─ api keys          hk_live_… / hk_test_…, scoped, hashed at rest
     ├─ ingest tokens     per inbound source, hashed at rest
     ├─ providers         ses | smtp | http:* | cloudflare | direct
     ├─ webhook endpoints url + event filter + signing secret
     ├─ emails            outbound messages + their events
     ├─ inbound messages  raw MIME + parsed metadata + their events
     ├─ suppressions      per project, optionally instance-wide
     ├─ contacts / segments / broadcasts / templates   [v0.3]
     └─ sms / push        additional channels on the same core  [v1.0]
```

`herald init` defaults to slug `default` when invoked with no arguments;
dashboard-first deployments need no CLI bootstrap step at all.

### 4.2 Outbound lifecycle

```
          POST /v1/emails
                │
        validate ─┴─ idempotency check ── duplicate? → return original (200)
                │
        suppression check ── suppressed? → status=suppressed, event, done
                │
     scheduled_at in future? → status=scheduled ──(time reached)──┐
                │                                                  │
                ▼                                                  ▼
          status=queued  ◄──────────────────────────────────────────┘
                │   worker claims row (FOR UPDATE SKIP LOCKED)
                ▼
          status=sending ── provider rejects (4xx-class)  → failed
                │            provider/transient error      → queued (+backoff)
                │            attempts exhausted            → failed
                ▼
           status=sent  (provider message id stored)
                │   provider feedback (v0.2: SES SNS / bounce mailbox / DSN)
                ├────────► delivered
                ├────────► bounced     (hard → auto-suppress)
                ├────────► complained  (→ auto-suppress)
                └────────► delayed     (soft, stays open)
          later, optional: opened · clicked  (tracking on only)
```

Rules:

- **Status only moves forward.** Late or out-of-order provider events are
  stored as events but never regress status (`delivered` after `bounced`
  is recorded, status stays `bounced`).
- **Retry schedule** for transient provider errors: 30 s, 2 m, 10 m, 30 m,
  2 h, 6 h — then `failed`. Configurable per instance.
- **Idempotency:** `Idempotency-Key` is unique per project for 24 h. A retry
  with the same canonical effective payload returns the original email with
  `200`; a changed payload returns `409 idempotency_conflict`. Recipient order,
  recipient-address case and duplicate entries do not affect the payload hash;
  omitted and empty `cc`, `bcc`, `headers` or `tags` are equivalent, as are
  omitted and empty `html`, `text` or `reply_to`.
- **Batch** sends are N independent emails created in one transaction; each
  gets its own id, status, and events.

### 4.3 Provider routing

Resolution order for which provider delivers a message:

1. `provider` field on the request (only if the key has `providers:override`)
2. sending domain's default provider
3. project default provider
4. instance default provider (from env)

A provider is any outbound transport: `ses`, `smtp` (any relay, or a local
MTA), `http:<provider>` (v0.5), `cloudflare` (v0.5) or `direct` (v0.5, herald
delivers to the recipient's MX). The resolution order and failover treat them
all the same. See [docs/transports.md](docs/transports.md#outbound-providers).

**Failover** (v0.5): a domain may list an ordered fallback chain. A provider
that returns transient errors for N consecutive attempts is marked degraded
for a cool-down window and the next provider in the chain is used. Hard
rejections never fail over — they are the message's fault, not the
provider's.

### 4.4 Inbound lifecycle

```
any source: HTTPS push (v0.1) · herald's MX on :25 (v0.2)
            provider webhook (v0.4) · IMAP mailbox (v0.4)
        │
        ▼
  size + auth check ── fail → refused (4xx / SMTP 5xx), nothing stored
        │
  persist raw MIME + envelope  ─── COMMIT ───►  acknowledge
        │                                       (202 · SMTP 250 · IMAP flag)
        │   (everything below is async and replayable)
        ▼
  parse headers → match recipient → domain → project → route
        │
  exact SHA-256 retries dedupe; shifted copies dedupe only when Message-ID
  and the end-to-end content fingerprint match (pushers retry; herald must not double-fire)
        │
  thread: In-Reply-To / References → link to outbound email if ours   [v0.4]
        │
  route rules: webhook · forward · store-only · drop             [v0.4]
        ▼
  status=processed, inbound.received event → webhooks
```

Rules:

- **Durability rule:** the acknowledgement is sent only after the raw bytes
  are committed. The source retries on anything else: a pusher on a non-2xx,
  a sending MTA on a `451`, the IMAP poller by leaving the message unflagged.
  The CF Worker pattern additionally writes to its own R2 first, so herald
  being down means delay, never loss.
- Every source goes through the same accept path, so dedupe, routing and
  events never depend on how the message arrived. `data.source` on the event
  names it.
- Processing failures leave `status=failed` with the error; `POST
  /v1/inbound/:id/reprocess` replays from the stored raw message.
- Raw MIME is stored verbatim — byte-identical retrieval is a tested invariant.

### 4.5 Event model

Everything that happens is an immutable row in `events`
(`id, project_id, type, subject_type, subject_id, data, created_at`). Webhook
payloads expose that instant as `occurred_at`. In the
outbound worker, `email.attempted` is the claim into `sending`; a due
scheduled email first writes `email.queued` in that same claim transaction. A
transient provider failure returns to `queued` as an `email.queued` event
carrying the provider error. `email.delayed` is reserved for provider-side
soft-failure feedback, never for herald's own retry backoff. Provider handoff
events carry `data.provider`. The event log is the single source of truth for:

- the message timeline in the UI,
- webhook fan-out (dispatcher reads events, not handler code paths),
- analytics (aggregates are derived from events, never counted separately),
- audit (who did what, from which key or user).

### 4.6 Webhook delivery semantics

- **At-least-once.** Consumers dedupe on `webhook-id`.
- **No ordering guarantee** across events; each payload carries `occurred_at`
  and the subject's current status.
- Signed with the Standard Webhooks scheme (`webhook-id`,
  `webhook-timestamp`, `webhook-signature`, HMAC-SHA256). Secret rotation
  keeps the old secret valid for 24 h, both signatures sent meanwhile.
- Retry schedule: immediately, 5 s, 5 m, 30 m, 2 h, 5 h, 10 h, 10 h
  (~1.2 days total). Endpoint auto-disabled after 5 days of continuous
  failure, with an event and a UI banner.
- Any delivery can be replayed manually; a time range can be replayed in bulk.

### 4.7 Suppression logic

Checked on every recipient (to, cc, bcc) at send acceptance and again before every provider handoff:

```
instance-wide domain block (later) → project exact-domain block → exact address suppression
→ (v0.3) contact unsubscribed for this topic → allowed
```

- v0.1 entries are project-scoped. Operators create them manually, and a
  permanent recipient rejection observed during SMTP handoff creates a
  `bounce` entry automatically. Provider feedback ingestion ships in v0.2:
  asynchronous hard bounces and complaints suppress immediately; soft bounces
  suppress after 3 in 7 days (configurable).
- One suppressed recipient does not fail the whole message while other
  recipients remain deliverable — suppressed recipients are dropped and
  recorded rather than sent to the provider.
- Transactional vs. marketing (v0.3): unsubscribes block marketing topics only;
  bounces and complaints block everything.

### 4.8 Storage

| Data | v0.1 | v0.2+ |
|---|---|---|
| Raw inbound MIME | Postgres `bytea` | S3-compatible object store (S3, R2, MinIO), Postgres keeps pointer + hash |
| Outbound bodies | Postgres | same, with configurable body retention (metadata kept) |
| Attachments | — | object store, referenced by id |
| Events | Postgres | Postgres, partitioned by month in v0.5 |

Retention is per project: raw inbound default 90 days, outbound bodies 30
days, metadata and events kept until deleted. A nightly sweeper enforces it.

### 4.9 Background work

All async work is Postgres-backed: outbox tables drained by worker goroutines
using `FOR UPDATE SKIP LOCKED`. That makes multiple herald replicas safe
without a broker (v1.0 HA). If measured throughput ever outgrows this, the
upgrade path is River (Postgres-native) before anything external.

---

## 5. Releases

### v0.0 — Foundations ✓

- [x] Name, positioning, clean-room license analysis
- [x] Public repo, README, architecture + API docs (license now FSL-1.1-ALv2; foundational release was MIT)
- [x] Contributor surface: issue forms, PR template with license attestation,
      CONTRIBUTING, Code of Conduct, SECURITY, development guide, CI skeleton
- [x] Brand: monochrome trumpet mark, badge, lockups, hero
- [x] Agent implementation brief ([PROMPT.md](PROMPT.md))

### v0.1 — Core pipeline ✓

The smallest thing that replaces a hosted email API for a real app.
Shipped on `main` (PRs #15–#44). The 14-day production dogfood is deferred
past v0.1 by decision (#39, see exit criteria below).

**Skeleton**
- [x] Go module, Gin, `slog` JSON, env config, `GET /healthz` + `GET /readyz`
- [x] goose embedded migrations, pgx/v5, `just` tasks, Docker Compose dev stack
- [x] Single-project bootstrap: `herald init` CLI creates project + first API key

**Send**
- [x] `POST /v1/emails` — to/cc/bcc, html/text, reply_to, headers, tags
- [x] `Idempotency-Key` semantics per §4.2
- [x] `GET /v1/emails/:id`, `GET /v1/emails` (cursor pagination, filters: status, tag, to, date)
- [x] Outbox worker with retry schedule and `SKIP LOCKED` claiming
- [x] Provider adapters: `ses` (SMTP interface, SigV4-derived credentials) and `smtp` (STARTTLS / implicit TLS)

**Receive**
- [x] `POST /v1/inbound` — `message/rfc822` and JSON/base64 shapes, `hk_` key with `inbound` scope
- [x] Persist-before-202, size limit (default 40 MB), safe dedupe: exact SHA-256 retries collapse; transport-shifted copies require Message-ID plus the end-to-end content fingerprint and are stored as duplicate rows
- [x] Minimal header parse: from, to, cc, subject, date, message-id, in-reply-to, size
- [x] `GET /v1/inbound/:id`, `GET /v1/inbound/:id/raw` (byte-identical), `GET /v1/inbound`
- [x] `POST /v1/inbound/:id/reprocess`
- [x] Reference pushers in `examples/`: Cloudflare Email Worker (R2-first) and SES → Lambda, both using recipient-safe JSON pushes

**Protect and notify**
- [x] Suppressions: manual CRUD plus SMTP hard-bounce auto-suppression, enforced per §4.7 (complaint and soft-bounce automation are v0.2); the list is cursor-paginated (newest first) with server-side per-type facet counts (`type_counts`, honouring `q`, ignoring the `type` filter)
- [x] Event log (`events`) written for every transition
- [x] Webhook endpoints CRUD, event filters, Standard Webhooks signing, retry schedule per §4.6
- [x] Webhook endpoint auto-disable after 5 days of continuous failure with `webhook.endpoint_disabled`
- [x] `POST /v1/webhook-endpoints/:id/test`, delivery log per endpoint

**Domains and keys**
- [x] Domains: SPF include, DKIM (provider-managed for SES, generated key for SMTP), DMARC suggestion
- [x] `GET /v1/domains/:id/records`, `POST /v1/domains/:id/verify` (live DNS check)
- [x] API keys `hk_…`: hashed, shown once, scopes `send` · `read` · `inbound` · `admin`

**Exit criteria**
- [x] `go vet`, `go test -race` green in CI against real Postgres; goose up/down clean
- [x] `docker compose up` to first sent email in under 10 minutes following the README

Production dogfood (14-day outbound and inbound run) is deferred
until after v0.1; it is not a v0.1 exit criterion.

### v0.2 — Operator experience

Herald becomes something a stranger can deploy, operate, and migrate to.

**Status (2026-12-12):** shipped as `v0.2.0`. The full stack merged to
`main`: dashboard, session auth, Resend compatibility, delivery feedback,
batch/templates/attachments, object storage, multi-project, rate limits,
retention and its blob GC, SMTP submission and the MX listener, the local
MTA profile, CLI/SDKs, stats, alert thresholds, the stored-fact reads, the
SSE event stream, email-detail completion, and packaging. Exit criteria
below are post-release verification (docs-only operator run with real DNS,
Resend swap test, 14-day production dogfood run on the tagged release).

**Dashboard (first version — see §6)**
- [x] Users, email+password login with sessions, invite flow, optional TOTP 2FA (TOTP enrollment and login shipped; password change and session revoke shipped; invites remain; `GET /v1/me` carries user and per-project `created_at` and per-membership `joined_at`)
- [x] Project roles: `owner` · `admin` · `developer` · `viewer`
- [x] React app embedded in the Go binary, served at `/`
- [x] Screens: overview, emails, inbound, domains, API keys, webhooks, suppressions, settings

**Resend compatibility**
- [x] `/resend/*` compatibility layer: Resend's public API shapes for emails, batch,
      domains, API keys — existing Resend SDKs work by changing base URL and key
- [x] Migration guide: Resend → herald, including DNS cut-over and webhook re-pointing
- [x] Importer: pull domains from a Resend account via its API (`herald import resend <slug>`); audience list import lands with the v0.3 audience tables

**Delivery feedback**
- [x] SES feedback ingestion (SNS HTTPS subscription, signature-verified) → delivered/bounced/complained
- [x] DSN parsing for SMTP providers: bounce mailbox inbound route → bounce events
- [x] Bounce classification (hard / soft / block / unknown) with reason codes
- [x] Automatic suppression from provider feedback: complaints, soft-bounce
      thresholds and asynchronous hard bounces per §4.7

**Content**
- [x] `POST /v1/emails/batch` — up to 100 messages, one transaction
- [x] Attachments: base64 or URL fetch on send, size limits (10 files, 5 MiB each, 10 MiB total), stored with the email row / object store
- [x] Templates: stored HTML+text with `{{variables}}`, versioned (version list cursor-paginated newest first), preview + test send,
      `template_id` + `variables` on send
- [x] Per-message `List-Unsubscribe` header passthrough

**Platform**
- [x] Object storage backend (S3/R2/MinIO) for raw MIME and attachments, migration tool from bytea and back (`herald storage-migrate reverse`)
- [x] Multi-project management in API and UI
- [x] Per-domain provider selection and provider credentials stored encrypted (AES-GCM, key from env)
- [x] Scheduled sends (`scheduled_at`, cancel while scheduled)
- [x] Rate limits per API key and per project (token bucket in Postgres)
- [x] Retention settings + nightly sweeper per §4.8 (expired inbound objects are deleted from object storage too; orphaned objects swept by `herald storage-gc`)

**Developer experience**
- [x] OpenAPI 3.1 spec as the source of truth, served at `/openapi.json`
- [x] Generated TypeScript SDK (`@herald/sdk`) and Go client package
- [x] `herald` CLI: config check, send, SSE-streaming tail events, replay webhooks, manage keys
- [x] Test-mode keys (`hk_test_…`): accepted and evented, never delivered — sandbox visibility via `GET /v1/emails?mode=test`, with the dashboard Live/Test switch (`?mode=test`, hatched test band) and Sandbox screen against it (see §6)


**Transports** ([docs/transports.md](docs/transports.md))
- [x] SMTP MX listener on port 25, opt-in: store before `250`, `451` when storage fails, no relaying, recipient checks at `RCPT`, STARTTLS, SPF/DKIM/DMARC/ARC results kept as metadata (live SPF/DKIM/DMARC/ARC checks completed in v1.1/v1.3)
- [x] SMTP submission on 587 and 465 for apps that only speak SMTP: send-only `hk_` keys, the same path as `POST /v1/emails`
- [x] Local MTA profile in Compose (Postfix or Stalwart) behind the `smtp` provider, with herald signing DKIM, plus a guide
- [x] Inbound sources and providers managed over the API and in the dashboard, credentials encrypted and write-only

**Packaging**
- [x] Multi-arch container image (amd64, arm64) on GHCR, signed
- [x] Single static binary releases via GoReleaser
- [x] Deploy guides: Docker Compose, Railway, Fly, bare VM with systemd ([docs/deploy.md](docs/deploy.md))

**Exit criteria**
- [ ] A new operator goes from zero to verified domain + sent email using only the docs and UI (walkthrough written: `docs/first-send.md`; 2026-12-24 scratch walkthrough completed bootstrap -> provider -> domain verified against live DNS -> test send via Cloudflare Email Service with `sent` status; inbox receipt and a human new-operator run remain)
- [x] An existing Resend integration works against `/resend/*` with only base URL and key changed
- [ ] First production deployment runs on the tagged release for 14 days

### v0.3 — Audience

The Plunk-shaped layer: people, lists, and sending to many of them responsibly.

**Contacts**
- [x] Contacts with custom properties (JSONB), import CSV, export, API CRUD
- [x] Lists and dynamic segments (filter on properties and events: "opened in last 30 days")
- [x] Subscription topics (newsletter, product updates…) with per-topic consent
- [x] Double opt-in flow with confirmation template
- [x] Hosted preference center and unsubscribe page (themable, per project)
- [x] One-click unsubscribe (RFC 8058 `List-Unsubscribe-Post`) on every marketing send

**Broadcasts**
- [x] Broadcast = template + segment + topic + schedule
- [x] Throttled fan-out (per-provider send rate), pause / resume / cancel
- [x] Per-broadcast stats: sent, delivered, bounced, complained, unsubscribed, (opt-in) opened/clicked
- [x] Send-time guardrails: block if domain not DMARC-aligned, warn on segment size spikes

**Triggered sends** (simple, not a workflow engine)
- [x] `POST /v1/events` — app reports `user.signed_up`, `invoice.overdue`…
- [x] Trigger rule = event name + optional filter + delay + template → one email
- [x] Contact timeline in UI: events received, emails sent, subscription changes

**Tracking (off by default)**
- [x] Open pixel and click redirect, per project opt-in, per message opt-out
- [x] Custom tracking domain (CNAME) with TLS
- [x] Bot/prefetch filtering (Apple MPP, security scanners) flagged, not counted as human

**Exit criteria**
- [x] Gmail/Yahoo bulk-sender requirements met by default: SPF+DKIM+DMARC alignment,
      one-click unsubscribe, complaint-rate visibility
- [x] A 50k-contact broadcast completes without blocking transactional sends (executable proof: `scripts/broadcast-load`, measured run in [docs/broadcast-load-proof.md](docs/broadcast-load-proof.md))

### v0.4 — Inbound power

Inbound stops being "a stored blob + webhook" and becomes routable mail.

- [x] Inbound addresses: explicit addresses, wildcard / catch-all per domain, plus-addressing (`invoices+acme@`)
- [x] Routing rules (ordered, first match): match on recipient, sender, subject, header → action
- [x] Actions: webhook (with parsed JSON), forward (re-send via provider with SRS-safe envelope), store-only, drop
- [x] Full parse on request: text/html bodies, inline images (attachments are listed in the detail read's MIME tree and downloadable individually)
- [x] `include: ["raw" | "parsed" | "attachments"]` on inbound webhooks
- [x] Threading: link replies to the outbound email they answer; conversation view in UI
- [x] Reply detection event `email.replied` on the original outbound message
- [x] Spam/virus verdicts surfaced from the source (SES verdict headers, Cloudflare); optional rspamd hook for the MX source - herald does not scan by itself (rspamd hook completed in v1.1/v1.3)
- [x] Provider inbound adapters: SES (S3 + SNS, no Lambda), Mailgun, Postmark, SendGrid Inbound Parse: raw MIME, provider authenticity checked, store before `2xx`
- [x] IMAP source: pull from an existing mailbox (IDLE or polling, OAuth2 for Gmail and Microsoft 365), acknowledge after commit by flag, move or delete (folder, move and delete actions completed in v1.3)
- [x] Packaged pushers and guides: Cloudflare Worker template, SES Lambda
- [x] Inbound authentication results: parse `Authentication-Results` (SPF/DKIM/DMARC pass/fail) into metadata

**Exit criteria**
- [ ] Production supplier-invoice intake runs entirely on herald routing rules, no app-side mail parsing

### v0.5 — Deliverability and insight

- [x] Analytics: volume, delivery rate, bounce rate, complaint rate over time per project/domain/tag
- [x] Domain health page: DNS records live-checked daily, alerts on drift
- [x] DMARC aggregate (`rua`) report ingestion via inbound route, parsed and charted
- [x] TLS-RPT ingestion; MTA-STS policy hosting helper for receiving domains
- [x] Blocklist checks for sending domains and (if dedicated) IPs
- [x] Provider failover chains per §4.3, provider health dashboard
- [x] Provider API adapters with their native event feeds: Postmark, Mailgun, SendGrid, Brevo, Scaleway TEM, Cloudflare Email Service, Resend, SES v2, SparkPost, Mailjet
- [x] Direct delivery (`direct` provider): MX lookup, per-destination queues in Postgres, MTA-STS, herald-signed DKIM, RFC 5321 retries; `herald doctor direct` checks port 25, reverse DNS, HELO, SPF and blocklists first (outbound MTA-STS enforcement completed in v1.2; MTA-STS policy hosting for receiving domains shipped in v0.5)
- [x] Alerts: complaint rate > 0.1 %, bounce rate > 2 %, webhook endpoint failing, DNS drift —
      delivered by email (via herald), webhook, or Slack-compatible URL
- [x] Aggregate rollups for fast dashboards (`event_daily_rollups`, `GET /v1/stats/rollups`); events table partitioned monthly by `created_at` (PK `(id, created_at)`, shared `events_seq` sequence, `webhook_deliveries.event_id` FK replaced by an index — deliveries are only created for persisted events and fan out from denormalized data); the retention sweeper creates current/next-month partitions (`events_YYYY_MM`) ahead of time, with an `events_default` catch-all
- [x] Prometheus `/metrics` (per-route request counts and latency histograms, Go runtime gauges; unauthenticated like `/healthz`)
- [x] OpenTelemetry traces (opt-in)
- [x] MCP server: read-only + send tools so AI agents can use herald under an API key's scopes

### v1.0 - Production-grade (shipped)

Stable promises, not new surface.

- [x] API stability guarantee: `/v1` frozen, additive changes only, deprecation policy (6 months) - [docs/api-stability.md](docs/api-stability.md)
- [x] Semantic versioning, upgrade notes per release, migrations always forward-safe
- [x] High availability: N stateless replicas behind a load balancer, leader-free workers (claim-safe loops + PG login throttle + two-replica proof tests #276, `docker-compose.ha.yml`; Postgres itself remains a single point of failure by design)
- [x] Backup / restore guide and `herald backup verify`
- [x] Audit log UI: every admin action, by whom, from where (`GET /v1/audit-log`, admin scope, events-backed with actor and peer IP per row; Settings -> Audit log)
- [x] SSO via OIDC (instance-level, env-configured issuer, authorization-code flow with PKCE; verified-email linking)
- [x] Fine-grained API key scopes per resource (41 granular `<resource>:<action>` scopes, 45 total including the 4 legacy bundles, anti-escalation `CanGrant`, #283)
- [x] Organizations above projects for agencies (billing-free - see [not planned yet](#not-planned-yet))
- [ ] External security review; published threat model (threat model published; external review pending - see [docs/threat-model.md](docs/threat-model.md))
- [x] Docs site with guides, API reference from OpenAPI, recipes - [docs/site/README.md](docs/site/README.md); build with `just docs-build`
- [x] UI accessibility (WCAG 2.2 AA) and i18n (English + Czech first)
- [x] Load-tested targets met (see §7.4 - all five pass in the 2026-12-25 Proxmox CT constrained 3-rep full suite; 10M lists pass with first/deep/status p95 4.9-8.0 ms and `q` search p95 140.6 ms)

### v1.0.x - Multi-channel expansion (shipped)

- [x] SMS as an additional channel behind the same event and suppression model (senders: Twilio, SNS, Vonage, generic HTTP and Android-device gateway with enrollment tokens; delivery receipts, inbound SMS with keyword opt-in/out, replies via `in_reply_to`, MMS `media_urls` on Twilio/HTTP senders, server-side resend; `POST /v1/sms/messages`, dashboard SMS screens, `android/sms-agent` app)
- [x] Push as an additional channel (WebPush with VAPID, FCM and APNs senders; subscriptions, messages, cancellation and `push.subscription_gone` handling; `POST /v1/push/messages`, dashboard Push screens)
- [x] HTML block editor with versioned blocks (blocks persisted per template version, generated HTML imported back, dashboard editor alongside code templates)

### v1.1 - Performance, Enterprise Hardening and Transports (shipped)

Additive `/v1` work closing hardening, observability, SDK, CLI, and transport
gaps (tagged `v1.1.0`-`v1.1.2`).

**Performance and resource footprint**

- [x] Compact the send-accept and rate-limit paths (fewer queries and allocations per accepted message) (#333)
- [x] Bounded non-direct outbox claim, plus batch event and webhook writes instead of per-row writes (#341, #337)
- [x] Cached database, SMTP/provider connection pools and DKIM signers (no per-send setup) (#341)
- [x] Inbound zero-copy report gating (skip copies/work that a report cannot need) (#333)
- [x] N+1 list elimination on the dashboard list endpoints (#333)
- [x] pgxpool sizing exposed and documented for small hosts (`HERALD_DB_MAX_CONNS`/`HERALD_DB_MIN_CONNS`, pool gauges #335)
- [x] Lock-free fixed Prometheus metrics, plus operational gauges for queue depth, providers and pools (bounded series keys + `herald_queue_depth`/`herald_provider_*`/`herald_db_pool_*` gauges, #335)
- [x] Strip embedded `.map` source maps from the shipped dashboard and zero-copy asset serving (#333)

**Enterprise security and HA**

- [x] Full netguard egress enforcement (SMS, IMAP, SMTP and redirect-following fetches ride the same guard as webhooks) (#336)
- [x] Opt-in strict provider callback authentication and SES TopicArn binding (reject unsigned/unbound callbacks when configured) (#337)
- [x] Single-owner renewable Postgres IMAP leases and fenced OAuth refresh (one replica polls a mailbox; refresh-token rotation cannot race) (#336)
- [x] Graceful shutdown drain and claim-generation outcome fencing (a stale claim cannot write outcomes for a newer claim) (HTTP drain via `http.Server.Shutdown`; `ExpectedAttempts` fencing #337)
- [x] `HERALD_SECRET_KEYS` multi-key keyring and `herald secrets rotate` (rotate the sealing key without losing stored secrets) (#336, CLI dispatch #346)
- [x] Per-IP callback and session rate limits, plus startup warnings for proxy and cookie misconfiguration (session buckets + pre-bind login throttle + posture warnings #340; per-IP callback limiter #353)
- [x] OIDC (issuer, subject) binding and group-to-role mapping (#338)
- [x] API key expiry, CIDR allowlists and per-organization quotas (expiry/CIDR allowlists #354; org monthly message quotas #363)
- [x] Durable, exportable audit log (CSV/JSONL export, hash-chained `audit_records`, SIEM-friendly shape) (#338)
- [x] Go `Fuzz*` targets in CI, plus release CycloneDX SBOM, govulncheck and Cosign attestation (#336; release gate repaired #342/#343/#367/#368)
- [x] Helm chart, Prometheus rules and a Grafana dashboard (`deploy/helm/herald`, `deploy/monitoring/`, #337)
- [x] Contact GDPR export and erasure flows (#338)

**Connections and developer experience**

- [x] SMTP AUTH LOGIN/CRAM-MD5/XOAUTH2 (Microsoft 365 and Google Workspace) plus submission AUTH LOGIN (provider-side #337; submission LOGIN #356)
- [x] SendGrid Basic Auth hardening for the event webhook, and a Generic Inbound Webhook Mapper source (#337, #366)
- [x] IMAP folder/move/delete actions, live MX authentication checks (SPF/DKIM/DMARC/ARC), and an optional rspamd hook; ACME for the MX listener (live MX auth + rspamd #340, ACME wired #358, IMAP folders #357)
- [x] herald-mcp v1.1 (35 scoped tools over the public API, #334)
- [x] Full-coverage Go and TypeScript SDKs, a clean-room Python SDK, and a webhook signature verifier helper (all three SDKs verify Standard Webhooks signatures, #334)
- [x] Expanded `herald` CLI (the operations the dashboard can do, from a terminal) (#334)
- [x] `/resend/*` webhooks CRUD over herald endpoints (#362; remaining wave 2 endpoints tracked in v1.4)
- [x] Push payload options, plus ntfy and Gotify senders (hints #339; ntfy/Gotify wired #346)
- [x] Telnyx SMS sender (#346)
- [x] Native alert channels (Slack, Discord, Teams, Telegram) alongside email and webhook alerts (#337)

### v1.2 - v1.3 - Cloud Mail APIs, Modern Pull and Release Hardening (shipped)

Tagged `v1.2.0` through `v1.3.2`.

- [x] Microsoft Graph mail (SendMail outbound #344, delta-query inbound pull #359)
- [x] Gmail API (send outbound #344, history-based inbound pull #360)
- [x] JMAP pull source (modern mailbox pull alongside IMAP) (#345)
- [x] Azure Communication Services and MailerSend email adapters (send-side wired #344)
- [x] Plivo SMS sender (#344)
- [x] Source-IP binding, round-robin IP pool (`HERALD_DIRECT_LOCAL_ADDRS`), and SOCKS5/HTTP proxy support for outbound `direct` delivery (#339, #346, #364)
- [x] Outbound MTA-STS enforcement for `direct`, and ARF complaint parsing through an inbound source (MTA-STS enforce #339; ARF routing #346)
- [x] Materialized candidate set for email/inbound search facet counts (#355)
- [x] Bootstrap page five-step redesign (#348) and automatic personal workspace provisioning (#372)
- [x] Release workflow split & graceful GHCR degrade when package ACL denies push (#367, #368)

### v1.4 - Remaining v1.x Completion & Resend Parity *(shipped in v1.4.0)*

Shipped in `v1.4.0`; [PROMPT.md](PROMPT.md) carries the historical S1-S10
slice queue and the remaining external/measurement gates.

**Workspace-first UX (Resend-aligned)**

- [x] Auto-provisioned default workspace (`#372`), 4-step project-free onboarding, root-level dashboard URLs (`/overview`, `/emails`, `/domains`, ...), zero-arg `herald init`
- [x] Single-workspace sidebar polish (hide unnecessary `Instance` chrome when a user has only one workspace and zero organizations, while keeping `/projects` and `/organizations` routes reachable)

**`/resend/*` parity wave 2** (webhooks CRUD already shipped `#362`; Automations excluded per Not Planned Yet)

- [x] `PATCH /resend/emails/:email_id` (reschedule scheduled email) and `PATCH /resend/domains/:domain_id` (update domain settings/tracking)
- [x] `/resend/templates` CRUD + publish/preview over herald templates
- [x] `/resend/audiences`, `/resend/audiences/:id/contacts`, and `/resend/contacts` CRUD over herald topics/segments/contacts
- [x] `/resend/broadcasts` CRUD + send over herald broadcasts
- [x] `/resend/emails/receiving` (list/get received emails + attachments) over herald inbound messages
- [x] Automated Resend compatibility conformance test suite verifying official Resend API shapes against `/resend/*` in CI

**Direct delivery automated warm-up schedules**

- [x] Per-IP / per-domain warm-up schedules (migration + daily cap ramp schedule + outbox enforcement + CRUD API + dashboard controls + CLI)

**Optional MJML pre-compile for templates**

- [x] Opt-in MJML template compilation (permissive clean-room implementation or documented external compiler bridge; opt-in `format: "mjml"` preserving existing HTML/text templates unchanged)

**Ecosystem integrations**

- [x] Terraform provider (`integrations/terraform-provider-herald`) covering domains, providers, API keys, webhook endpoints, inbound routes, templates, suppressions
- [x] n8n community node (`integrations/n8n-nodes-herald`) covering Send Email, Send SMS, Send Push, and Herald Webhook Trigger

**Performance (§7.4 closure)**

- [x] Optimize `POST /v1/emails` send-accept p99 below 50 ms on 2 vCPU / 4 GB (`just load-test-constrained`) without weakening durability, and record a calm multi-rep pass + 10M-row list evidence in `docs/load-testing.md` (2026-12-25 Proxmox CT 903 constrained 3-rep suite: all five targets pass in all 3 reps, send-accept p99 21.8-45.2 ms; 10M list all four subpaths pass, `q` search p95 140.6 ms)

### External / Operator Verification & Demand-Gated Items

Do **not** fake-tick these items or start demand-gated work without explicit
direction from the maintainer:

- External/operator exit criteria: real-DNS walkthrough (`v0.2`; live-DNS UI send done 2026-12-24, inbox receipt + human new-operator run pending), 14-day production dogfood (`v0.2`), production supplier-invoice routing cut-over (`v0.4`), external third-party security review (`v1.0`).
- Deferred / demand-gated: Sinch legacy SMS API (end-of-sale for new integrations; Conversation API is the replacement), optional chat channel (Telegram, WhatsApp, Slack, Discord - only if a named deployment asks).

### v1.5 - Competitive edge *(shipped in v1.5.0)*

- [x] Sandbox outcome simulator (`POST /v1/sandbox/simulate`) and Sandbox screen *Simulate an outcome* form: records test-mode emails and simulated `email.*` outcome events for webhooks and triggers without calling a provider or writing suppressions
- [x] Provider cost estimator page (real `/v1/stats?group_by=provider` volumes with editable per-provider rates and a hosted-benchmark comparison)
- [x] Deeper analytics grouping (provider, template and topic) and API-key filter on the email log
- [x] Inbound long-poll (`GET /v1/inbound?wait=`) and expiring agent inbox addresses

### v1.6 - Two-way SMS parity, showcase, and documentation overhaul *(shipped in v1.6.0)*

- [x] `sms.received` event emission for all inbound SMS sources (alongside `sms.opted_out` / `sms.opted_in`) and bounded `?wait=0..30` long-poll on `GET /v1/sms/inbound`
- [x] Two-way SMS conversations API (`GET /v1/sms/conversations`, `GET /v1/sms/conversations/{number}`) merging outbound and inbound history with suppression state, plus responsive `/sms/conversations` inbox UI with inline reply
- [x] Verified inbound and DLR webhook routes for Vonage, Plivo (V2/V3 HMAC + MMS), Telnyx (Ed25519 + optional callback secret + MMS), and HTTP gateways
- [x] Expanded MMS support across `twilio`, `plivo`, `telnyx`, and `http` senders
- [x] Dashboard SMS sender upgrades (Telnyx form, HTTP auth/callback secret fixes, Edit Sender and copyable Webhook URLs dialogs) and live GSM-7/UCS-2 segment counter
- [x] Six new MCP SMS tools (`cmd/herald-mcp` expanded from 39 to 45 tools)
- [x] Studio-framed heraldic showcase graphics (`assets/hero-showcase-*.webp`, `docs/web/showcase/*`), `README.md` showcase overhaul, `CHANGELOG.md`, stale docs cleanup, and zero-finding `docsync check`

### v1.7 - Scale, SMS phase 2, voice, verification, and clean-room ownership *(complete)*

- [x] Close §7.4 10M-row `GET /v1/emails?q=` search miss (sampled trigram-window prefilter on the existing pg_trgm indexes; no schema or durability change; 10M list `q` search p95 140.6 ms)
- [x] SMS phase 2: SMS templates/variables, scheduled SMS (`scheduled_at`), bulk/batch SMS (`POST /v1/sms/batch`), SMS broadcasts, quiet hours and per-sender throughput pacing, carrier number lookup
- [x] Voice / programmable phone calls (`/v1/voice/*`): outbound TTS/audio playback, call state webhooks (Twilio/Telnyx/Plivo/HTTP), inbound call logs, recording retrieval, DNC suppression check before every dial, dashboard Calls UI, MCP tools, and SDKs *(completed across `feat/v1-7-continuation` and `feat/v1-8-deep-overhaul`: CLI, MCP tools, Go/TS/Python SDKs, Voice dashboard, E.164 DNC, test-mode isolation and webhook/state hardening)*
- [x] Cross-channel verification / OTP (`/v1/verifications`): unified send + verify over Email, SMS, or Voice with rate limiting, attempt tracking, expiry, and dashboard inspector
- [x] Clean-room module ownership: replace MPL-2.0 Terraform framework deps with a zero-MPL tfplugin6 gRPC server and replace `github.com/emersion/{go-sasl,go-msgauth,go-smtp}` with `internal/mailproto`

### v1.8 - Sovereignty, second-wave speed, modular refactor, and heraldic UX overhaul *(complete)*

Design and execution brief: [docs/design/v1.8-deep-overhaul.md](docs/design/v1.8-deep-overhaul.md).

- [x] Track A (Backend, speed wave 2 & sovereignty): finish Voice CLI/MCP/Go+Python SDKs, Voice test-mode isolation (mode column/`voice.test`, never dial test keys, no-sender test calls), fail-closed voice webhooks + direction-gated inbound + explicit status map + forward-only status transitions + recording content-type allowlist + worker netguard allowlist wiring + full idempotency hash + voice queue metrics, verification burst/ordering/idempotency fixes, pre-compress embedded `web/dist/` assets with per-encoding ETags/Vary + immutable cache headers, replace regex HTML rewriter (`internal/outbox/tracking.go`) with `x/net/html`, bounded parallel attachment blob puts (`internal/store/emails.go`), `HERALD_AIRGAP=true` & `doctor direct --offline`, tenant-safe bounded `observed_external_hosts` egress telemetry in `/v1/instance/posture` + bounded Prometheus counters, dashboard reserved `/feedback`/`/metrics`, `deploy/voice-bridge/` self-hosted SIP bridge reference, modularize oversized Go files, verify/harden MTA-STS TTL + negative cache + single-flight
- [x] Track B (Frontend speed wave 2 & refactor): migrate to `<LazyMotion features={domAnimation}>` + `m.*`, lazy-load `CommandPalette`, >60% Vitest speedup (`vmThreads` / node env), `tsc -b` incremental caching + split `web/src/api/queries.ts` into domain modules, split `web/mock/plugin.ts` into domain routers, virtualize raw MIME viewer in `web/src/routes/inbound-message.tsx`
- [x] Track C (Voice UI & heraldic UX elevation): fix baseline typecheck (voice event summaries, suppression type/counts, mock `type_counts`), complete Voice dashboard screens (`voice.tsx`, `voice-call.tsx`, `voice-senders.tsx`, `voice-inbound.tsx`), Voice DNC in `suppressions.tsx` + CSV import, scopes/status/TS SDK/mock/EN+CS i18n/docs, plus Overview Live Ops Pulse, Self-Hosting Migration Advisor in Settings -> Sovereignty, Interactive Test-Mode Multi-Channel Playground, `?` Hotkey Cheat-Sheet overlay, and responsive 390px card layouts
- [x] Track D (Adversarial re-audit & full QA): independent critique/redo of all `1b7149e2`..HEAD changes + deep-audit findings (test-mode isolation, webhook fail-closed/forward-only state, idempotency, cross-tenant egress scoping, ETag/Vary correctness, clean-room/SSRF/DNC/i18n/backup/zero-warning verification), full sequential gates (`just check`, SDKs, `just web-check`, `just docs-build`), live local embedded binary smoke + before/after benchmark table + Playwright visual QA at 1440x900 and 390x844 (light and dark)

### v1.9 - Deep review follow-through *(in progress)*

Exit criteria: every checked line is proven by a test or a command recorded in the PR, the PR is green apart from the known Mira service failure, and the external-dependency page matches what the binary actually sends. Static-review findings that were already enforced were verified and kept, not reimplemented.

- [x] P0 land: merge `origin/main` without rewriting history, push, open PR #412.
- [x] P0 CI root causes: concurrent organization owner-removal loser now re-checks membership and answers 404 (`organizations.go`); `cmd/herald` e2e HTTP client timeout raised from 2 s to 15 s under race/Postgres contention; both fixes cherry-picked to #411's branch.
- [x] P0 test runtime: `internal/testdb` reuses scratch databases through FK-ordered deletes, embedded dashboard assets are gzipped once per process, and `migrations.Pending` reads goose state directly; `internal/api -race` measured 997 s in #411 CI / 604 s timeout locally before -> 283 s locally after (-72% vs the 997 s CI reading).
- [x] P0 CI stability: wall-clock concurrency assertions in alerts/pushworker/smsworker/store-retention/domainhealth tests replaced by their existing structural max-in-flight checks; IMAP lease-loss test waits up to 20 s for lease acquisition/IDLE and explicitly waits for IDLE entry; e2e template assertions scoped to the create dialog or editor and sandbox preview console-block line ignored as the expected sandbox guard.
- [x] P1 OTP abuse: burst check moved inside the create transaction under a per-destination advisory lock, plus a 24 h per-recipient cap; concurrent burst and daily-cap tests.
- [x] P1 toll fraud: `HERALD_ALLOWED_DESTINATION_PREFIXES` allowlist for live SMS/voice/OTP; `HERALD_SMS_DAILY_CAP` (default 5000/project/UTC day) and `HERALD_VOICE_DAILY_CAP` (default 500) enforced at accept and before worker handoff (over-cap SMS deferred, over-cap voice calls requeued to the next UTC day); config/API/worker tests.
- [x] P1 recording access: provider/bridge credentials are attached only when the recording URL matches the configured base origin or an official HTTPS provider domain; other hosts get an unauthenticated GET; test.
- [x] P1 SMS worker rides the operator-configured netguard HTTP client (allowlist and egress observer wired from main) instead of a private default client.
- [x] P1 mail loops: inbound forwarding skips auto-submitted, bulk/list, auto-responder, DSN, empty Return-Path and already-forwarded copies; route failure recorded; test.
- [x] P1 header injection defense in depth: `BuildMIME` rejects newlines in Reply-To as well as From/Subject/To; test.
- [x] P1 verified existing controls (kept, not reimplemented): `needLiveKey` blocks test keys from SMS/probes; voice test mode rows are `mode=test` and never claimed/dialed; voice webhooks fail closed; SMS/voice status updates are forward-only; MTA-STS negative/TTL/single-flight; DKIM signer cache keyed by encrypted blob hash and bounded; IMAP/JMAP message-size, per-poll and concurrency caps; delivery rejection suppression.
- [x] P1 upgrade path: populated v1.6.0 schema (last migration `20261224170000`) migrates forward, keeps existing rows and API key, and accepts plus idempotently replays a send.
- [x] P1 voice inbound callbacks are forward-only too: late/out-of-order callbacks no longer regress a terminal inbound call's status; store test added.
- [x] P1 send path speed measured at 1/10/50 clients (`just` loadtest send phase): under the shared heavy wrapper p50 ~27-29 ms, sustained 28/s at 1 client, 237/s at 10, 976/s at 50 (0 errors); single durable transaction + commit fsync dominates, and the prior v1.5/v1.8 SendPreflight/fast-transaction work already removed avoidable round trips, so no safe 50% cut without weakening the persist-before-ack durability rule.
- [x] P1 large-list speed: measured `scripts/loadtest -only list -list-seed 1000000 -list-reps 8`: first page p50 6.7 ms / p95 8.9 ms, deep cursor 6.6 / 8.4 ms, status filter 7.0 / 8.1 ms, `q` search 22.7 / 32.1 ms (all PASS under 300 ms); plans show `emails_pkey` index scans, `emails_project_mode_status` index-only counts and `emails_subject_trgm` bitmap search with no seq scan on `emails`.
- [x] P1 dashboard chunks: removed the `@/api/queries` barrel imports so route chunks load only their own hooks; `button` chunk 92.9 KB -> 46.6 KB raw (25.4 -> 16.9 KB gzip), initial preload raw net -32 KB; Czech catalogue stays a lazy chunk (192 KB raw / 62 KB gzip) loaded only when switching locale.
- [x] P2 deliverability page: Domains already shows what is wrong, every exact DNS record with copy buttons, a zone-file copy, and live Check now plus auto re-check; verified in `domains.tsx`/`dns-records.tsx`.
- [x] P2 message detail: provider/SMTP conversation panel, plain-language failure reason from SMTP codes, and localized strings; unit test `email-reason.test.ts` and fresh screenshots.
- [x] P2 first-send walkthrough: run from an empty scratch database through migrate/init/serve/domain/verify/send with a local SMTP sink (DKIM-signed delivery, full event chain), recorded in `docs/first-send.md`.
- [x] P2 external dependencies page (`docs/dependencies.md`) covering required Postgres, optional transports, build-time images, third-party endpoints, what leaves, failure mode and off switch; README refreshed (current screenshot, MCP tool count, quick start); air-gap zero optional outbound calls covered by `TestAirgapEnvMakesZeroOptionalOutboundCalls` and existing config/doctor/DNSBL/posture tests.
- [x] Full gates: local `just check` (format, vet, build, full `-race` test suite), Go/TypeScript/Python SDK tests, `just web-check` (generated client, oxlint, types, Vitest 280, production build, Playwright 368), `just docs-build` and `git diff --check` all pass; PR checks green except the known Mira service failure.

### v1.10 - Phase 2 complete agentic surface (CLI + MCP) *(complete)*

Exit criteria: every API operation has a generated, CI-enforced CLI/MCP/exclusion coverage decision; CLI covers every non-excluded operation with profiles, login, completion, doctor, `--json`, `--yes`/`--dry-run` and streaming; MCP exposes 20-40 task-shaped tools over stdio and streamable HTTP with legacy aliases, resources, prompts, annotations, previews/confirm for risky actions and untrusted-data marking; read-only and cross-tenant safety are proven through CLI and both MCP transports; `mcp install`, Connect UI, docs, and automated real-server E2E tests pass.

- [x] Gzip panic guard: `gzipMiddleware` restores `c.Writer = orig` and re-panics without `gw.finish()`, discarding buffered bytes and recycling pooled writers; recovery clears cache/entity headers and sets `Cache-Control: no-store` on the 500; `internal/api/gzip_panic_test.go` + extended `gzip_test.go` cover partial/header/empty/cache-header panics, HEAD, SSE bypass, pre-set `Cache-Control`/`Content-Encoding`/`Vary` and pool reuse; the already-flushed (>512 compressed or bypass) status limitation is documented in `gzip.go`.
- [x] API coverage map generated from `api/openapi.yaml` with CI check: `internal/surface/coverage.yaml` maps all 328 operations (261 non-excluded: 261 CLI decisions to 212 unique commands, 248 MCP decisions to 201 unique tool/action pairs, 13 MCP-excluded; 67 explicit exclusions); `TestAPICoverageComplete`, `TestEveryCoverageCLICommandHasImplementation`, MCP registry validation and `internal/agentdocs` docs-sync test fail on any unmapped new operation; `docs/api-coverage.md` generated by `just coverage`. Three Resend-only operations (`domains get`, `emails update`, `broadcasts update`) are API-key-only shared mappings through `/resend/*`, not distinct reachable native operations; `resendGetReceivedEmailAttachment` is CLI-shared with native `getInboundAttachment` and MCP-excluded in favor of the native binary action.
- [x] Human-grade CLI: 212 canonical `<noun> <verb>` commands from the OpenAPI metadata, `--json` everywhere, exit codes 0-5, actionable errors, non-interactive, `login`/`profiles` with env-overridable `0600` storage and stdin tokens (no `--token`), bash/zsh/fish completion, side-effect-free `--help`/`-h` everywhere, `doctor` server+auth checks, `--yes`/`--dry-run` with masked previews, SSE `events tail`, raw MIME streaming, and uncapped binary/CSV/NDJSON downloads (base64 in `--json` with content type, byte count and filename) rejecting error JSON instead of truncating at 1 MiB.
- [x] Task-shaped MCP server: 32 advertised tools (from 71 endpoint tools) over stdio (`herald-mcp`, `herald mcp serve`) and streamable HTTP `POST /mcp` behind the same `authenticate` middleware; all 71 legacy names hidden aliases; `readOnlyHint`/`destructiveHint`/titles, action enums and examples, resources/resources templates/prompts, UI links, bounded pagination and truncation hints with typed `limit`/`cursor`/selector fields, 2 MiB request cap (413 JSON-RPC envelope), raw preview + `herald://inbound/{id}/raw` resource, native base64 `inbound/attachment` action, Resend-only action UI links and API-key-only session limitation; serialized tool list 34,252 B (~8,563 tokens) -> 33,827 B (~8,457 tokens).
- [x] Safety: API key creation defaults to `[read]` (writes opt-in), read-only tokens refused writes through CLI, HTTP MCP and stdio MCP, cross-project reads/listings refused through all three, risky actions preview + require `--yes`/`confirm`, untrusted mail/inbound/SMS/voice/webhook/event/search/contact payloads marked in MCP text/structured fields, secrets/raw keys/tokens/credentials masked or secret-returning operations excluded from MCP, every mutating CLI/MCP call writes `agent.write` audit rows with token identity/actor IP/client (tested in `internal/api/mcp_test.go` and E2E).
- [x] Onboarding: `herald mcp install claude|codex|cursor|opencode|vscode` previews a masked diff, atomically merges existing JSON/TOML configs (mode `0600`), `--dry-run`/`--json`; Connect page at `/connect` creates a scoped token (default read), copies five client configs and shows last agent connection (`last_mcp_at`) and key list; verified at 1440x900 and 390x844 in light/dark with zero overflow, DOM/a11y checks on desktop and mobile (including Connect at 390px in light/dark) plus manual screenshot inspection of the Connect desktop/mobile captures; generated `docs/cli.md`, `docs/mcp.md`, `docs/api-coverage.md`, `llms.txt`, docs site pages; README/dependencies refreshed.
- [x] Real E2E proofs (`cmd/herald/phase2_e2e_test.go`) against scratch Postgres + loopback SMTP sink using only CLI, only streamable HTTP MCP and only stdio MCP: verify domain, send test-mode email, trace event chain, check audit; sink connection count asserted zero. Metrics: MCP advertised tools 71 -> 32; serialized tools/list 34,252 B (~8,563 tokens) -> 33,827 B (~8,457 tokens); surface decisions before ~66/328 (~20.1%) -> 261/328 non-excluded (79.6%) with 261 CLI decisions / 212 unique CLI commands, 248 MCP decisions / 201 unique tool/action pairs, 13 MCP-excluded, 67 explicit exclusions, shared Resend aliases not counted as distinct operations, and a checked-in decision map + CI gate.

### v1.11.0 - v1.16.1 - Shipped release history *(shipped)*

Tagged releases on `main` recorded in [CHANGELOG.md](CHANGELOG.md); the
Dashboard 2 (`H1`-`H16`) and Settings sovereignty (`S11.1`-`S11.5`)
workstreams remain tracked separately below.

- [x] `v1.11.0`-`v1.11.1`: Campaign compliance (`/v1/settings/campaigns`, preflight, insights, pacing, reputation guard), dashboard cell-based restyle, hub navigation, project usage guardrails (`/v1/settings/usage-limits`), SES inbound source probe, SMS `q` search/pagination, and Resend custom `Message-ID` compatibility.
- [x] `v1.12.0`-`v1.12.1`: Integrated Costs view with automatic provider usage and manual recurring monthly costs, verified project-owned sender domain gates, global domain uniqueness, shared batch idempotency namespace, single-use double opt-in tokens, and TOTP session revocation.
- [x] `v1.13.0`: Privacy-first engagement tracking across email/SMS/push (`contact_consents`, `tracking_links`, domain tracking overrides), deliverability snapshots + Google Postmaster Tools API v2 poller, and security hardening across netguard, mailproto, auth, key separation, strict callback auth, OIDC, and security telemetry.
- [x] `v1.14.0`: Mailgun Inbox Placement runner, unified machine-open flags, multi-sender identities (`/v1/senders`), alert minimum sample size + SES simulator exclusion, built-in SMTP MX posture & `herald doctor mx` & TLS hot-reload, Spend snapshot on Overview, Connect client marks, and in-dashboard changelog viewer.
- [x] `v1.15.0`: FSL-1.1-ALv2 licensing transition and initial SMS spending monitoring release.
- [x] `v1.16.0`-`v1.16.1`: Per-message overviews on Sent/Received lists, dashboard feedback polish, and removal of paid AWS CloudWatch/SNS/SES monitoring calls and polling (monitoring endpoints return `410 monitoring_disabled`; local-data Costs view).

### v1.11 - Dashboard 2: ten pages, one-press connections *(active)*

From the 2026-12-27 examination of every page. Evidence, screens, page map and
acceptance checks are in the [Dashboard 2 plan](docs/dashboard-2-plan.md).
Sub-parts already landed on `main` are noted honestly; checkboxes stay open
until every acceptance line passes.

- [ ] [H1](docs/dashboard-2-plan.md#h1-correct-the-active-menu-entry-and-the-trail) Correct the active menu entry and the trail *(note: `activeNavKey` and `crumbLeaf` landed; exhaustive route-walk test remains)*
- [ ] [H2](docs/dashboard-2-plan.md#h2-messages-that-can-be-found-and-read) Messages that can be found and read *(note: viewer read scopes and SMS `q` substring match landed; normalized phone search, bidirectional UI pagination, and shared mock/real contract suite remain)*
- [ ] [H3](docs/dashboard-2-plan.md#h3-conversations) Conversations
- [ ] [H4](docs/dashboard-2-plan.md#h4-menu-and-shell) Menu and shell
- [ ] [H5](docs/dashboard-2-plan.md#h5-overview) Overview
- [ ] [H6](docs/dashboard-2-plan.md#h6-spacing-that-can-be-seen) Spacing that can be seen
- [ ] [H7](docs/dashboard-2-plan.md#h7-test-mode-that-means-it) Test mode that means it
- [ ] [H8](docs/dashboard-2-plan.md#h8-connections-from-one-field) Connections from one field
- [ ] [H9](docs/dashboard-2-plan.md#h9-agents-sign-in-through-the-browser) Agents sign in through the browser
- [ ] [H10](docs/dashboard-2-plan.md#h10-own-controls) Own controls
- [ ] [H11](docs/dashboard-2-plan.md#h11-the-landing-pages-character-inside) The landing page's character inside
- [ ] [H12](docs/dashboard-2-plan.md#h12-fewer-and-lighter-requests) Fewer and lighter requests
- [ ] [H13](docs/dashboard-2-plan.md#h13-page-by-page-repairs) Page-by-page repairs
- [ ] [H14](docs/dashboard-2-plan.md#h14-czech-everywhere) Czech everywhere
- [ ] [H15](docs/dashboard-2-plan.md#h15-make-it-yours) Make it yours
- [ ] [H16](docs/dashboard-2-plan.md#h16-first-message-in-five-minutes) First message in five minutes

**Exit criteria:** every acceptance line in the plan has a test or a recorded
run; no old address is broken; the public API stays compatible; both languages
and both themes pass browser QA at 390 and 1440 px.

### v1.12 - Settings sovereignty: app, CLI and MCP over ENV *(planned)*

Contract: [settings contract](docs/settings-contract.md). Every runtime setup
option must work from Settings, `herald` CLI, and MCP; persisted settings win
over ENV and update the managed ENV file. Bootstrap-only values stay ENV-only.

- [x] **S11.1 Instance settings registry and schema.** Map every non-bootstrap
  `HERALD_*` setting in `cmd/herald/config.go` to one typed registry entry
  (type, default, ENV variable, secret flag, scope, validation, hot/restart,
  bootstrap-only) and expose it through `GET /v1/settings/schema`. Cover SMTP,
  S3, OIDC, VAPID, providers, direct/MTA, DNSBL, rate limits, retention,
  tracking defaults, operator tokens, and observability. Done when registry
  parity tests fail on any missing or unknown `HERALD_*` setting and reject
  writes to bootstrap-only keys.
- [x] **S11.2 Database overrides and effective resolver.** Add the next
  timestamped migration after `migrations/20261226000000_api_key_last_mcp.sql` for
  instance setting overrides (sealed secrets, revision, updated_by, audit) and
  resolve effective values as persisted override > ENV > default. Refactor
  `cmd/herald/config.go` and runtime consumers to read effective settings.
  Done when precedence, secret sealing, drift, unset, hot-reload, and
  restart-required tests pass.
- [x] **S11.3 Instance settings API, ENV writeback, and dashboard.** Add
  instance settings GET/PATCH/reset/sync routes and atomic `HERALD_ENV_FILE`
  writeback (default `/etc/herald/herald.env`, mode 0600, comments/order
  preserved, lock, backup, drift repair, explicit `env_sync` status). Extend
  `web/src/routes/settings.tsx` with a schema-driven Instance sections area
  exposing source badges, reset, sync, restart markers, and write-only secrets.
  Done when browser E2E configures SMTP/S3/OIDC/provider setup without ENV
  edits and existing project settings tabs share the same source semantics.
- [x] **S11.4 CLI and MCP parity.** Extend the `herald settings` noun to
  `list|get|set|unset|sync|diff|schema` and add MCP read/write settings tools
  (preview first, explicit confirm, same scopes/RBAC/redaction/audit). Generate
  CLI/MCP docs and keep `instance` posture read-only where appropriate. Done
  when CLI, MCP, and UI complete the same setup flow with identical audit and
  managed ENV state and read-only tokens cannot write.
- [ ] **S11.5 End-to-end proof and docs.** Remove hand-edited env steps from
  deployment/provider docs for all non-bootstrap setup, leave only bootstrap
  and topology env in runbooks, and add an E2E for UI + CLI + MCP setup,
  restart persistence, ENV drift/sync, unset fallback, and secret redaction.
  Done when the settings contract acceptance gates pass in CI and the Helm,
  Compose, Fly/Railway, and systemd docs name the managed ENV path. (Partial: systemd/settings-contract docs and API round-trip tests done; Compose/Helm/Fly/Railway manifests + browser E2E scheduled for Slices 8-9.)

### v1.17 - Post-Quantum Security & Enterprise Hardening *(active)*

- [x] Hybrid post-quantum TLS (`HERALD_TLS_PQ_MODE=hybrid|strict|classic`, Go 1.27 stdlib `X25519MLKEM768` / `SecP256r1MLKEM768` / `SecP384r1MLKEM1024`) across all HTTP/SMTP/IMAP/netguard clients and listeners, PQ handshake Prometheus metrics (`herald_tls_handshakes_total`), and `herald doctor pq`.
- [x] RFC 5869 HKDF per-tenant/per-purpose key separation (`v2:` keyring format with AAD binding and legacy/`v1:` fallback) and hybrid PQ HPKE (`MLKEM768X25519`) offline backup seal/open (`herald secrets pq-keygen`, `herald backup seal|open`).
- [x] FIPS 204 ML-DSA-65 dual-signed webhooks (`webhook-signature-pq`, `webhook-signature-pq-key-id`, `GET /v1/webhook-endpoints/public-keys`, `GET /.well-known/herald-webhook-keys.json`) plus Go/TS/Python SDK verification helpers.
- [x] ML-DSA-65 signed audit log checkpoints (`GET /v1/audit-log/checkpoint`, `herald audit verify-checkpoint`) and checkpoint check in `GET /v1/audit-log/verify`.
- [x] Opt-in application-level encryption at rest (`hbenc1:`) for inbound raw MIME (bytea and S3) and outbound email bodies (`HERALD_ENCRYPT_BODIES_AT_REST`, per-project `encrypt_bodies_at_rest`).
- [x] Project security policy (`GET/PATCH /v1/settings/security`): `require_totp` enforcement on project routes (keeping `/v1/me*` open for enrollment), background SIEM audit forwarder via `netguard`, and clean `sessionRateLimit` wiring through `Deps`.

### v1.18 - Scale, Unified Conversations, OAuth 2.1 MCP & Deeper Analytics *(active)*

- [x] Materialized `conversations` table with transactional upserts, unread count, `POST /v1/sms/conversations/{number}/read`, normalized phone search (`"777 000"` matches `+420777000123`), contact names, bidirectional cursor pagination, and shared mock/real contract suite (`H2` + `H3`).
- [x] Rollup-backed fast `EmailStats` for `7d`/`30d`/`90d` windows, `mode=live|test` on events/voice/stats (`H7`), delivery latency percentiles (`p50`/`p95`/`p99`), mailbox-provider breakdown, and `GET /v1/stats/export` (CSV/JSON).
- [x] Consolidated `GET /v1/dashboard/bootstrap` endpoint with true server counts plus shared SSE-first React Query cache sync with automatic polling fallback (`H5` + `H12`).
- [x] MCP OAuth 2.1 + PKCE (S256) + RFC 7591 Dynamic Client Registration + RFC 9728 protected-resource metadata + consent screen + active grants revocation (`H9`).
- [x] Dashboard 2 completion: real system-wide density tokens & Appearance tab (`H6`), persistent `ui_prefs` customization (`H15`), zero raw native controls with static guard (`H10`), exhaustive route & Czech i18n parity audits (`H1` + `H14`), mobile bottom bar & nav pin/hide (`H4`), smart one-field connections + QR pairing + OAuth mailbox consent (`H8`), page-by-page polish + inbound `status_counts` + keyboard route reordering + font preloads (`H11` + `H13` + `H16`).

### v1.19 - Agent-Grade CLI, Connectors & One-Click Deployments *(complete)*

- [x] Agent-grade CLI: `--output json|jsonl|table|yaml`, `--fields` dot-path projection, `--quiet`, `--all`/`--max-pages` auto-pagination, `herald schema [noun] [verb]`, `herald status`, `herald setup`, and `herald webhooks listen --forward`.
- [x] Connectors: AWS SNS two-way inbound SMS (`POST /v1/sms-gateway/sns/:sender_id`), native webhook payload formatters (`herald|slack|discord|teams|pagerduty`) with sealed write-only custom headers, expanded `integrations/n8n-nodes-herald` and zero-MPL `integrations/terraform-provider-herald` resources, and Go/TS/Python SDK parity.
- [x] One-click deployments: `docker-compose.prod.yml` with optional Caddy PQ TLS 1.3 profile, `deploy/caddy/Caddyfile`, `deploy/nginx/herald.conf`, `render.yaml`, `deploy/railway/railway.json`, `deploy/coolify/docker-compose.yml`, `deploy/dokploy/docker-compose.yml`, `deploy/digitalocean/app.yaml`, Helm `NetworkPolicy`/env-file/PQ defaults, and upgraded `scripts/install-app.sh` (`--image`, `--build`, `--caddy --domain`, `--ha`).

### Beyond 1.x (v2.0 - do not start until explicitly opened)

The next major version. Anything deprecated in 1.x may be removed here
(the 6-month deprecation window in docs/api-stability.md applies).

- [ ] Post-deprecation-window cleanups (remove surfaces deprecated in the 1.x line)
- [ ] Optional channel-agnostic `/v2/messages` fallback API (one message shape over email/SMS/push where a caller wants it; `/v1` per-channel APIs remain)
- [ ] Hosted multi-tenant organization control plane (quotas, custom domains, per-org OIDC/SCIM, KMS/KEK rotation) for operators who offer herald to their clients
- [ ] Opt-in River/NATS queue driver and read-replica routing for very large deployments (zero-dependency Postgres remains the default)
---

## 6. Dashboard UI

> The table below describes the dashboard as shipped. The next layout, with ten
> destinations, is in the [Dashboard 2 plan](docs/dashboard-2-plan.md).

Stack: React 19 + Vite + TypeScript strict + Tailwind v4 + shadcn/ui, built
into static assets and embedded in the Go binary (`embed.FS`). It talks only to
the public API plus session auth — no private endpoints.

Design language follows the brand: strict monochrome (`#111111` / `#FFFFFF`
plus greys), color reserved for status (delivered, bounced, failed…), dense
developer-tool layout, keyboard first, dark mode as a peer of light mode.

| Area | Screens | From |
|---|---|---|
| **Onboarding** | 4-step first-run setup (owner account, domain, DNS copy-paste + live verify, test send); no manual project creation step | v0.2 -> v1.3 |
| **Overview** | Volume and health at a glance (range, domain and tag filters and grouping), recent failures, setup checklist | v0.2 |
| **Emails** | Searchable log, filters (status/tag/domain/date), live-arrivals bar over the SSE event stream, message detail with event timeline, per-recipient status, rendered preview, raw headers, resend, cancel while scheduled, body-retention fact and swept-body notice | v0.2 |
| **Inbound** | Log with live-arrivals bar over the SSE event stream, message detail with parsed view (MIME tree with charset and per-part errors) / raw MIME viewer (wrap, go-to-line) / attachments, all-fields aside (pusher key and peer IP, envelope recipients, Message-ID), whose timeline follows the same stream live, reprocess, route that matched, raw-retention fact | v0.2 → v0.4 |
| **Domains** | List, DNS records with copy buttons, verification state, provider per domain, sending/receiving switches, health | v0.2 → v0.5 |
| **API keys & ingest tokens** | Create (shown once), scopes, last used, revoke | v0.2 |
| **Webhooks** | Endpoints, event filters, delivery log with request/response, replay, secret rotation, actor fields in event payloads | v0.2 |
| **Suppressions** | List by reason, add/remove, bulk import, CSV export, J/K selection and Enter remove/R refresh keyboard | v0.2 |
| **Templates** | Editor with preview (desktop/mobile width), variables panel, versions list, test send, delete | v0.2 |
| **Providers** | Outbound providers and inbound sources, credentials (write-only, connection test), per-domain selection on Domains, project-default provider, setup snippets, health | v0.2 → v0.5 |
| **Contacts** | Table with property columns, contact timeline, import wizard | v0.3 |
| **Segments & topics** | Filter builder with live count, topic management | v0.3 |
| **Broadcasts** | Composer (template + segment + topic + schedule), progress, results | v0.3 |
| **Triggers** | Event → template rules, recent firings | v0.3 |
| **Routes** | Inbound rules editor with test-against-a-sample-message | v0.4 |
| **Analytics** | Charts by project/domain/tag, DMARC reports | v0.5 |
| **Settings** | Project, members & roles, account security (password, sessions with sign-in provenance), retention, tracking, rate limits (per-project overrides over the instance sizes, edited in the Settings tab), audit log, personal preferences (theme/density/time zone) | v0.2 → v1.0 |
| **Sandbox** | Test-mode inbox showing what would have been sent, with clear (stored attachment objects included) | v0.2 |
| **Command palette** | Jump to any email, inbound message, event, webhook delivery, contact, domain or provider by id, address or subject; actions include Add webhook endpoint | v0.2 |
| **Organizations** | Organizations above projects, members and project assignment | v1.0 |
| **Projects** | Project list and management (create, rename, delete with protections) | v0.2 → v1.0 |
| **Events** | Event log inspector by id, type and subject, deep-linked from the command palette | v0.2 → v1.0 |
| **SMS** | Senders (Twilio, SNS, Vonage, generic HTTP, Android device), messages, inbound texts, resend and replies/MMS | v1.0 |
| **Push** | Subscriptions, senders (WebPush, FCM, APNs), messages and sender lifecycle | v1.0 |

---

## 7. Cross-cutting tracks

These run through every release rather than landing once.

### 7.1 Security

- Secrets (API keys, ingest tokens, webhook secrets) hashed or encrypted at rest; shown once
- Provider credentials and DKIM private keys encrypted with an env-supplied key, write-only via API
- Session auth: HttpOnly + SameSite cookies, CSRF tokens, Argon2id password hashing
- SSRF protection on webhook URLs at creation and dispatch time (private ranges blocked unless explicitly allowed); attachment URL fetch uses the same guard
- Request size limits everywhere; MIME parser fuzzed in CI
- Audit events for every key, member, provider and domain change
- Dependency scanning and SBOM per release; responsible disclosure per [SECURITY.md](SECURITY.md)

### 7.2 Observability

- Structured `slog` JSON with request id and project id on every line
- `/healthz` (process) and `/readyz` (DB + migrations + object store)
- Prometheus metrics: queue depth, send latency, provider error rate, webhook backlog (v0.5)
- Optional OpenTelemetry tracing across API → worker → provider (v0.5)

### 7.3 Testing

- Unit tests for parsing, signing, state machine transitions, idempotency, suppression precedence
- Integration tests against real Postgres and a real local SMTP sink — no mocks of herald's own code
- Byte-identical inbound round-trip test on a corpus of real-world `.eml` files
- Fuzzing: MIME parser, header parser, webhook signature verifier
- UI: component tests + Playwright end-to-end for onboarding, send, inbound, webhooks
- A skipped test counts as a failure

### 7.4 Performance targets (v1.0, 2 vCPU / 4 GB, Postgres on same host)

| Path | Target |
|---|---|
| `POST /v1/emails` accept latency | p99 < 50 ms (provider time excluded) |
| Sustained outbound throughput | 100 messages/s, bounded by provider rate |
| `POST /v1/inbound` 1 MB message | p99 < 200 ms to 202 |
| Webhook fan-out lag | p95 < 5 s from event to first attempt |
| Dashboard list views | < 300 ms on 10 M emails |

Latest constrained 3-rep re-run (2026-12-15, v1.1.1 code, 2 vCPU / 4 GB
approximation, `-outbox-workers 1 -list-seed 1000000`):
outbound at 1 worker **PASSES** every rep (158/s, 123/s, 150/s vs >= 100/s,
up from #329's 92.6/s median after the #341 bounded claim); dashboard lists
at 1M rows **PASS** (first/deep/status <= 7 ms; `q` search improved from
~542 ms to p95 103 ms after #355 materialized the candidate set, with the
10M caveat still noted in [docs/load-testing.md](docs/load-testing.md));
inbound 1 MB and webhook lag passed in the calm #329 window (179 ms p99,
1.2-2.3 s p95) and spiked under CI contention in the 2026-12-15 run.
**`POST /v1/emails` send-accept p99 < 50 ms remains the sole consistent
constrained miss** (294/1073/1359 ms under contention; 77.7 ms in the calmer
single rep). The checkbox stays unticked until send-accept passes reliably
without weakening durability; closing that gap is slice S10 in v1.4.

Latest re-run (2026-12-24, S10 accept-path trims, shared-host load 16-21):
all three completed reps missed send-accept (p99 618-2940 ms, p50
27-46 ms), and inbound, outbound and webhook also missed under that
contention; dashboard lists passed at 1M (first/deep/status <= 11.5 ms,
`q` p95 104-134 ms). Raw lines are in
[docs/load-testing.md](docs/load-testing.md).

Follow-up same day (2026-12-24, plain-send round-trip reduction: combined
preflight read + pipelined accept transaction, durability unchanged):
send-accept **passes 3/3 calm reps on two physical cores** (p50 9.0-9.4 ms,
p99 23.7-26.1 ms vs 50 ms, 1509-1616 accepted/s, 0 errors) in a quiet
window; raw lines and method are in [docs/load-testing.md](docs/load-testing.md).

Same day on Proxmox CT 903 (2 pinned physical cores, 3 GiB Postgres + 1 GiB
harness), a constrained 3-rep full suite **passes all five §7.4 targets**:
send-accept p99 21.0-49.3 ms, inbound 1 MiB p99 75.0-82.3 ms, outbound at
1 worker 602.6-632.4/s, webhook p95 0.34-1.37 s, and 1M lists all subpaths
< 100 ms. A separate 10M-row list run on the same CT measured first page,
deep cursor and status filter p95 3.9-4.1 ms (PASS) but `q` search p95
9234.8 ms (MISS). The checkbox stays unticked on that 10M `q` miss; raw
lines and host details are in [docs/load-testing.md](docs/load-testing.md).

Latest run (2026-12-25, sampled trigram-window prefilter for `q`, no schema
or durability change): on Proxmox CT 903 (CPUs 6,10 pinned, 3 GiB Postgres
+ 1 GiB harness) the constrained 3-rep full suite **passes all five §7.4
targets in every rep** (send-accept p99 21.8-45.2 ms, inbound 1 MiB p99
73.8-83.6 ms, outbound at 1 worker steady 611.3-648.6/s, webhook p95
0.34-1.36 s, 1M lists all subpaths p95 <= 32.6 ms) and the separate
10M-row list run **passes all four subpaths** (first/deep/status p95
4.9-8.0 ms, `q` search p95 140.6 ms). Raw lines and method are in
[docs/load-testing.md](docs/load-testing.md).

### 7.5 Developer experience

- OpenAPI is the contract; SDKs and docs generate from it
- Error format stable: `{ "error": { "code", "message", "field"?, "docs_url" } }`
- Every error code documented with cause and fix
- Copy-paste examples in curl, TypeScript, Go, Python for every endpoint

### 7.6 Packaging and operations

- One binary: `herald serve`, `herald migrate`, `herald init`, `herald worker` (optional split; shipped in v0.2 — `herald worker` runs the background loops alone, `herald serve --no-worker` runs the API alone)
- Config via env only; `herald config check` validates it
- Zero-downtime upgrades: migrations backwards-compatible with the previous release
- Reference deployments maintained and tested per release

### 7.7 Documentation

- README (pitch) → docs/ (architecture, API, development) → docs site at v1.0
- Every feature PR updates docs in the same PR
- Guides: migrate from Resend, receive mail with Cloudflare, receive mail with SES, DNS setup, going to production

### 7.8 Community and governance

- Small-diff, squash-merge workflow per [CONTRIBUTING.md](CONTRIBUTING.md)
- `good first issue` and `help wanted` labels curated each release
- Release notes credit contributors
- Design docs (`docs/design/`) required for anything touching the data model or public API
- Maintainer decisions recorded in the open-questions log below

---

## 8. Data model

The full shipped core schema (58 tables matching `coreTables` in
`cmd/herald/backup.go`). Migrations are append-only once merged.

| Table | Purpose | From |
|---|---|---|
| `projects` | Workspaces / tenant boundary | v0.1 |
| `api_keys` | Hashed keys, scopes, expiry, CIDR allowlists, last used | v0.1 -> v1.3 |
| `domains` | Sending/receiving domains, DNS state, default provider, failover chain | v0.1 -> v0.5 |
| `providers` | Provider type + sealed credentials | v0.1 (env) -> v0.2 (table) |
| `inbound_sources` | Inbound transports (push, smtp, ses, mailgun, postmark, sendgrid, imap, jmap, gmail, graph, webhook) + sealed credentials + cursor/lease | v0.2 -> v1.3 |
| `inbound_addresses` | Explicit/wildcard/plus-address receiving rules | v0.4 |
| `inbound_routes` | Ordered inbound routing rules | v0.4 |
| `emails` | Outbound messages, status, provider message id, threading | v0.1 -> v0.4 |
| `email_recipients` | Per-recipient status (one email, many recipients) | v0.1 |
| `email_attachments` | Stored/object-store pointers for outbound attachments | v0.2 |
| `idempotency_keys` | Key -> email id + body hash, 24 h TTL | v0.1 |
| `inbound_messages` | Envelope, parsed metadata, raw pointer/bytea, hash, status | v0.1 |
| `suppressions` | Address/domain/SMS suppressions, reason, source event | v0.1 -> v1.0 |
| `events` | Immutable event log (monthly RANGE partitioned) | v0.1 -> v0.5 |
| `event_daily_rollups` | Materialized daily event rollups for fast dashboards | v0.5 |
| `audit_records` | Durable, hash-chained admin audit log (exportable JSONL/CSV) | v1.1 |
| `webhook_endpoints` | URL, filter, secret(s), state | v0.1 |
| `webhook_endpoint_previous_secrets` | Old signing secrets retained 24 h during rotation | v0.1 |
| `webhook_deliveries` | Attempts, response, next retry | v0.1 |
| `rate_limit_buckets` | Postgres token buckets for API keys, sessions, and callbacks | v0.2 -> v1.3 |
| `users` | Dashboard accounts (Argon2id hashes, TOTP state) | v0.2 |
| `sessions` | Hashed session & CSRF tokens, sign-in provenance | v0.2 |
| `user_recovery_codes` | Hashed one-time TOTP recovery codes | v0.2 |
| `user_preferences` | Per-user theme, density, locale, time zone | v0.2 |
| `user_oidc_identities` | Bound OIDC (issuer, subject) identities | v1.1 |
| `project_memberships` | User roles per workspace/project | v0.2 |
| `project_invites` | Pending invites: email, role, hashed token, expiry | v0.2 |
| `organizations` | Optional grouping above projects + monthly message quotas | v1.0 -> v1.3 |
| `organization_memberships` | Organization-level roles | v1.0 |
| `templates`, `template_versions` | Stored HTML/text/block content and versions | v0.2 -> v1.0.x |
| `contacts` | Audience contacts with JSONB custom properties | v0.3 |
| `topics`, `subscriptions`, `segments` | Consent topics, subscriptions, dynamic segments | v0.3 |
| `broadcasts`, `broadcast_sends` | Campaign sends and per-recipient fan-out rows | v0.3 |
| `triggers` | Event -> template rules | v0.3 |
| `dmarc_reports` | Parsed DMARC aggregate (`rua`) reports | v0.5 |
| `tlsrpt_reports` | Parsed TLS-RPT reports | v0.5 |
| `domain_health_checks` | Daily DNS drift and blocklist check snapshots | v0.5 |
| `alert_states` | Alert episode dedupe state (one notice per breach episode) | v0.5 |
| `sms_senders`, `sms_messages`, `sms_inbound_messages` | SMS senders (sealed creds), outbox, inbound & keyword actions | v1.0 -> v1.3 |
| `push_senders`, `push_subscriptions`, `push_messages` | Push senders (sealed creds), subscriptions, outbox | v1.0 -> v1.3 |
| `verifications` | Cross-channel OTP challenges (salted HMAC-SHA256 digests, never plaintext) | v1.7 |
| `voice_senders`, `voice_calls`, `voice_inbound_calls` | Voice senders (sealed creds), outbound call outbox, inbound call logs | v1.7 |

---

## 9. Event catalog

Every event is stored, shown in the UI timeline, and deliverable by webhook.

| Event | When | From |
|---|---|---|
| `email.queued` | Accepted by API, became due, or returned to the outbox for retry | v0.1 |
| `email.scheduled` | Accepted with future `scheduled_at` | v0.2 |
| `email.attempted` | Worker claimed the email for a provider handoff (`sending`) | v0.1 |
| `email.suppression_checked` | Suppression check passed before a provider handoff | v0.1 |
| `email.sent` | Provider accepted | v0.1 |
| `email.delivered` | Provider confirmed delivery | v0.2 |
| `email.delayed` | Soft failure, still retrying at provider | v0.2 |
| `email.bounced` | Provider feedback reports a hard or soft bounce | v0.2 |
| `email.complained` | Provider feedback reports a spam complaint | v0.2 |
| `email.failed` | Herald gave up (retries exhausted, rejected) | v0.1 |
| `email.suppressed` | Recipient blocked by suppression | v0.1 |
| `email.test` | Accepted with a test-mode key; recorded in the sandbox, never handed to a provider | v0.2 |
| `email.canceled` | Scheduled email canceled before send | v0.2 |
| `email.opened` / `email.clicked` | Tracking enabled only | v0.3 |
| `email.replied` | Inbound reply matched to this email | v0.4 |
| `inbound.received` | Raw stored and processed | v0.1 |
| `inbound.stored` | Raw committed before the source was acknowledged | v0.1 |
| `inbound.duplicate` | Shifted copy stored without firing a second logical receive | v0.1 |
| `inbound.failed` | Processing failed (raw still stored) | v0.1 |
| `inbound.routed` | Route rule matched and action ran | v0.4 |
| `inbound.route_failed` | A matched route action failed | v0.4 |
| `contact.created` / `contact.updated` / `contact.deleted` | Audience changes | v0.3 |
| `contact.subscribed` / `contact.unsubscribed` | Consent changes per topic | v0.3 |
| `broadcast.started` / `broadcast.completed` | Campaign lifecycle | v0.3 |
| `domain.verified` | Required DNS records were found | v0.1 |
| `domain.failed` | A DNS verification check did not find all required records | v0.1 |
| `domain.degraded` | A previously verified domain later loses required DNS records | v0.5 |
| `webhook.test` | Manual test fire | v0.1 |
| `webhook.endpoint_disabled` | Auto-disabled after failures | v0.1 |
| `member.invited` | Invite created for a project member | v0.2 |
| `member.joined` | Invite accepted; membership granted | v0.2 |
| `member.invite_revoked` | Pending invite revoked | v0.2 |
| `member.role_changed` | Member role changed | v0.2 |
| `member.removed` | Member removed from a project | v0.2 |
| `apikey.created` / `apikey.revoked` | API key minted / revoked | v1.0 |
| `project.created` / `project.updated` | Project created / settings or default provider changed (deletion cascades the log with the project) | v1.0 |
| `domain.created` / `domain.updated` / `domain.deleted` | Domain registered / switches or MTA-STS changed / removed | v1.0 |
| `domain.provider_changed` | Domain provider selection or failover chain changed | v1.0 |
| `inbound_source.created` / `.updated` / `.deleted` / `.token_rotated` | Inbound source lifecycle and token rotation | v1.0 |
| `webhook_endpoint.created` / `.updated` / `.deleted` / `.secret_rotated` | Webhook endpoint lifecycle and secret rotation | v1.0 |
| `provider.created` / `provider.updated` / `provider.deleted` | Outbound provider lifecycle | v1.0 |
| `settings.retention_changed` / `.tracking_changed` / `.rate_limits_changed` / `.alert_thresholds_changed` | Project settings changed | v1.0 |

| `email.failover` | Provider failover to the next provider in a domain chain after transient failures | v0.5 |
| `sms.queued` / `sms.sent` / `sms.delivered` / `sms.failed` / `sms.suppressed` / `sms.canceled` | SMS message lifecycle | v1.0 |
| `sms.opted_out` / `sms.opted_in` | Inbound SMS keyword opt-out / opt-in processed | v1.0 |
| `sms_sender.created` / `.updated` / `.deleted` / `.token_rotated` | SMS sender lifecycle and Android device token rotation | v1.0 |
| `push.queued` / `push.sent` / `push.failed` / `push.canceled` | Push message lifecycle | v1.0 |
| `push.subscription_gone` | Push provider reported the subscription endpoint gone (410-class) | v1.0 |
| `push_subscription.created` / `.updated` / `.deleted` | Push subscription lifecycle | v1.0 |
| `push_sender.created` / `.updated` / `.deleted` | Push sender lifecycle | v1.0 |
| `verification.created` / `.verified` / `.failed` / `.expired` / `.canceled` | Cross-channel OTP verification lifecycle | v1.7 |
| `voice.queued` / `.scheduled` / `.dialing` / `.ringing` / `.in_progress` / `.completed` / `.busy` / `.no_answer` / `.failed` / `.suppressed` / `.canceled` / `.inbound` | Outbound and inbound programmable voice call lifecycle | v1.7 |
| `voice_sender.created` / `.updated` / `.deleted` | Voice sender lifecycle | v1.7 |
| `agent.write` | Mutating CLI or MCP API call, audited with the token identity, client, method, path and status (audit view only; fan-out suppressed) | v1.10 |

Transports add no event types. `data.source` on `inbound.*` and
`data.provider` on `email.*` say which transport carried the message.

---

## Not planned yet

Herald says yes to most requests, and the issue tracker is where they start.
This is the short list of things it isn't building, each with the reason. A
real use case is how something moves off this list: open a
[Discussion](https://github.com/Dvorinka/herald/discussions), and a
maintainer will help write the design doc.

**Never**, because they break a principle rather than a schedule:
- **Losing a message to save work.** Store before acknowledging, always (principle 1).
- **Phone-home telemetry.** No usage data leaves an operator's instance (principle 8).
- **Copied code from AGPL, clause-restricted or proprietary projects.** See the clean-room policy.

**Not planned, and why:**
- **Visual workflow builder.** Triggered sends (v0.3) are one event → one email; multi-step journeys usually belong in the app that owns the user.
- **Hosting mailboxes for people** (an IMAP/POP/JMAP server, webmail). Herald reads mailboxes (v0.4) and keeps inbound as a message log; mail servers such as Stalwart host mailboxes well already.
- **SaaS billing, plans, metering.** Herald is software you run. A hosted multi-tenant mode is listed beyond 1.0.
- **A/B testing, send-time optimisation, predictive analytics.**
- **A template marketplace.**

---

## 11. Open questions

Decisions still open, with the current leaning. The resolved v0.1-v0.5
questions are archived here as settled decisions (handwritten pgx queries;
SES via SMTP first with SES v2 shipped alongside; Mustache-style template
variables with an optional MJML pre-compile planned for v1.2; own sessions
plus optional OIDC; same binary with `herald worker` and
`herald serve --no-worker` shipped; free JSONB contact properties; the
operator's proxy documented for tracking-domain TLS; certificate files
first for the MX listener with ACME planned for v1.1; no built-in spam
scanning, with an optional rspamd hook planned for v1.1; the RFC 5321
retry schedule for `direct`). Active questions for v1.1 and later:

| Question | Leaning | Decide by |
|---|---|---|
| How do we bring `POST /v1/emails` send-accept p99 under 50 ms on 2 vCPU / 4 GB without weakening durability? | Profile commit/index overhead in slice S10; never disable `synchronous_commit` | v1.4 |
| Should `integrations/terraform-provider-herald` isolate MPL-2.0 (`terraform-plugin-framework`) in its own module/repo or use a permissive alternative? | Resolved: clean-room zero-MPL tfplugin6 gRPC server in the provider module; no MPL dependency remains | v1.7 |
| Which MJML compilation path should slice S8 take? | Permissive library or opt-in external compiler bridge (`netguard`-guarded); never AGPL | v1.4 |
| Does the optional chat channel clear the demand bar? | Build only with a named deployment asking; otherwise leave deferred | demand |
| Does `/v2/messages` earn its place over the per-channel `/v1` APIs? | Only if a multi-channel caller proves the per-channel shapes are friction; otherwise v2.0 is cleanups plus the scale tier | v2.0 |
| When does Postgres need River/NATS or read replicas? | Measured load only; zero-dependency Postgres stays the default until then | v2.0 |

---

## 12. Changing this roadmap

- Propose changes in a [Discussion](https://github.com/Dvorinka/herald/discussions) first, then a PR editing this file.
- Moving something into a release needs: the user it serves, the API shape, and what it costs to maintain.
- Moving something off **Not planned yet** needs a use case and a design doc in `docs/design/`; a maintainer helps write it.
- Release scopes are frozen once their first implementation PR merges; additions go to the next release.
