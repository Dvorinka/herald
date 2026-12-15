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

**Herald is the email platform you run yourself.** One Go binary and one
Postgres database give an application everything a hosted email API gives it —
send, receive, track, suppress, notify — plus the things hosted APIs never
give: the raw data, the event log, and the keys.

What it combines, and from where (ideas only — see the
[clean-room policy](docs/architecture.md#clean-room-policy)):

| From | The idea herald takes |
|---|---|
| Resend | The API contract developers already know; a migration path that is a base-URL change |
| useSend | Scope discipline: a lean sender that does a few things completely |
| Plunk | The audience layer later on: contacts, segments, broadcasts, event-triggered sends |
| Nightmail | Inbound as a first-class product: raw MIME pushed to you, Standard Webhooks signatures |
| Reloop | Bring-your-own provider per domain; `GET /:id/raw` as the inbound read primitive |
| Invico's Cloudflare Worker | Store-before-acknowledge durability: herald being down never bounces a sender |

The whole field, and where herald differs from each: [docs/competitors](docs/competitors/README.md).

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
   (Invico first) before it is tagged.
6. **Clean room, permissive license.** Original code, MIT licensed,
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

```
instance (one herald deployment)
 └─ users ─── memberships (role per project)          [v0.2]
 └─ projects (tenant boundary)
     ├─ domains           sending + receiving, DNS state, provider default
     ├─ api keys          hk_live_… / hk_test_…, scoped, hashed at rest
     ├─ ingest tokens     per inbound source, hashed at rest
     ├─ providers         ses | smtp | (later) others, credentials encrypted
     ├─ webhook endpoints url + event filter + signing secret
     ├─ emails            outbound messages + their events
     ├─ inbound messages  raw MIME + parsed metadata + their events
     ├─ suppressions      per project, optionally instance-wide
     └─ contacts / segments / broadcasts / templates   [v0.3]
```

v0.1 bootstraps a single project from env/CLI. The `projects` table exists from
the first migration so multi-project never needs a data migration.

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
- [x] Public repo, MIT license, README, architecture + API docs
- [x] Contributor surface: issue forms, PR template with license attestation,
      CONTRIBUTING, Code of Conduct, SECURITY, development guide, CI skeleton
- [x] Brand: monochrome trumpet mark, badge, lockups, hero
- [x] Agent implementation brief ([PROMPT.md](PROMPT.md))

### v0.1 — Core pipeline ✓

The smallest thing that replaces a hosted email API for a real app.
Shipped on `main` (PRs #15–#44). The 14-day Invico dogfood is deferred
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

Invico production dogfood (14-day outbound, `in.invico.org` inbound) is deferred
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
Resend swap test, 14-day Invico run on the tagged release).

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
- [x] SMTP MX listener on port 25, opt-in: store before `250`, `451` when storage fails, no relaying, recipient checks at `RCPT`, STARTTLS, SPF/DKIM/DMARC/ARC results kept as metadata (partially implemented: herald parses `Authentication-Results` headers only; a live SPF/DKIM/DMARC/ARC check moves to v1.1)
- [x] SMTP submission on 587 and 465 for apps that only speak SMTP: send-only `hk_` keys, the same path as `POST /v1/emails`
- [x] Local MTA profile in Compose (Postfix or Stalwart) behind the `smtp` provider, with herald signing DKIM, plus a guide
- [x] Inbound sources and providers managed over the API and in the dashboard, credentials encrypted and write-only

**Packaging**
- [x] Multi-arch container image (amd64, arm64) on GHCR, signed
- [x] Single static binary releases via GoReleaser
- [x] Deploy guides: Docker Compose, Railway, Fly, bare VM with systemd ([docs/deploy.md](docs/deploy.md))

**Exit criteria**
- [ ] A new operator goes from zero to verified domain + sent email using only the docs and UI (walkthrough written and locally executed: `docs/first-send.md`; real-DNS step remains)
- [ ] An existing Resend integration works against `/resend/*` with only base URL and key changed
- [ ] Invico runs on the tagged release for 14 days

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
- [x] Spam/virus verdicts surfaced from the source (SES verdict headers, Cloudflare); optional rspamd hook for the MX source — herald does not scan by itself (partially implemented: the rspamd hook is unbuilt and moves to v1.1)
- [x] Provider inbound adapters: SES (S3 + SNS, no Lambda), Mailgun, Postmark, SendGrid Inbound Parse: raw MIME, provider authenticity checked, store before `2xx`
- [x] IMAP source: pull from an existing mailbox (IDLE or polling, OAuth2 for Gmail and Microsoft 365), acknowledge after commit by flag, move or delete (partially implemented: acknowledgement is `\Seen` only; folder, move and delete actions move to v1.1)
- [x] Packaged pushers and guides: Cloudflare Worker template, SES Lambda
- [x] Inbound authentication results: parse `Authentication-Results` (SPF/DKIM/DMARC pass/fail) into metadata

**Exit criteria**
- [ ] Invico's supplier-invoice intake runs entirely on herald routing rules, no app-side mail parsing

### v0.5 — Deliverability and insight

- [x] Analytics: volume, delivery rate, bounce rate, complaint rate over time per project/domain/tag
- [x] Domain health page: DNS records live-checked daily, alerts on drift
- [x] DMARC aggregate (`rua`) report ingestion via inbound route, parsed and charted
- [x] TLS-RPT ingestion; MTA-STS policy hosting helper for receiving domains
- [x] Blocklist checks for sending domains and (if dedicated) IPs
- [x] Provider failover chains per §4.3, provider health dashboard
- [x] Provider API adapters with their native event feeds: Postmark, Mailgun, SendGrid, Brevo, Scaleway TEM, Cloudflare Email Service, Resend, SES v2, SparkPost, Mailjet
- [x] Direct delivery (`direct` provider): MX lookup, per-destination queues in Postgres, MTA-STS, herald-signed DKIM, RFC 5321 retries; `herald doctor direct` checks port 25, reverse DNS, HELO, SPF and blocklists first (partially implemented: outbound MTA-STS enforcement for direct delivery moves to v1.2; MTA-STS policy hosting for receiving domains already shipped)
- [x] Alerts: complaint rate > 0.1 %, bounce rate > 2 %, webhook endpoint failing, DNS drift —
      delivered by email (via herald), webhook, or Slack-compatible URL
- [x] Aggregate rollups for fast dashboards (`event_daily_rollups`, `GET /v1/stats/rollups`); events table partitioned monthly by `created_at` (PK `(id, created_at)`, shared `events_seq` sequence, `webhook_deliveries.event_id` FK replaced by an index — deliveries are only created for persisted events and fan out from denormalized data); the retention sweeper creates current/next-month partitions (`events_YYYY_MM`) ahead of time, with an `events_default` catch-all
- [x] Prometheus `/metrics` (per-route request counts and latency histograms, Go runtime gauges; unauthenticated like `/healthz`)
- [x] OpenTelemetry traces (opt-in)
- [x] MCP server: read-only + send tools so AI agents can use herald under an API key's scopes

### v1.0 — Production-grade *(current)*

Stable promises, not new surface.

- [x] API stability guarantee: `/v1` frozen, additive changes only, deprecation policy (6 months) — [docs/api-stability.md](docs/api-stability.md)
- [x] Semantic versioning, upgrade notes per release, migrations always forward-safe
- [x] High availability: N stateless replicas behind a load balancer, leader-free workers (claim-safe loops + PG login throttle + two-replica proof tests #276, `docker-compose.ha.yml`; Postgres itself remains a single point of failure by design)
- [x] Backup / restore guide and `herald backup verify`
- [x] Audit log UI: every admin action, by whom, from where (`GET /v1/audit-log`, admin scope, events-backed with actor and peer IP per row; Settings → Audit log)
- [x] SSO via OIDC (instance-level, env-configured issuer, authorization-code flow with PKCE; verified-email linking)
- [x] Fine-grained API key scopes per resource (41 granular `<resource>:<action>` scopes, 45 total including the 4 legacy bundles, anti-escalation `CanGrant`, #283)
- [x] Organizations above projects for agencies (billing-free — see [not planned yet](#not-planned-yet))
- [ ] External security review; published threat model (threat model published; external review pending — see [docs/threat-model.md](docs/threat-model.md))
- [x] Docs site with guides, API reference from OpenAPI, recipes — [docs/site/README.md](docs/site/README.md); build with `just docs-build`
- [x] UI accessibility (WCAG 2.2 AA) and i18n (English + Czech first)
- [ ] Load-tested targets met (see §7.4)

### Beyond 1.0 — considered, not committed

Each moves up as soon as someone needs it. Say so in a
[Discussion](https://github.com/Dvorinka/herald/discussions).

#### v1.0.x - shipped after v1.0

- [x] SMS as an additional channel behind the same event and suppression model (senders: Twilio, SNS, Vonage, generic HTTP and Android-device gateway with enrollment tokens; delivery receipts, inbound SMS with keyword opt-in/out, replies via `in_reply_to`, MMS `media_urls` on Twilio/HTTP senders, server-side resend; `POST /v1/sms/messages`, dashboard SMS screens, `android/sms-agent` app)
- [x] Push as an additional channel (WebPush with VAPID, FCM and APNs senders; subscriptions, messages, cancellation and `push.subscription_gone` handling; `POST /v1/push/messages`, dashboard Push screens)
- [x] HTML block editor with versioned blocks (blocks persisted per template version, generated HTML imported back, dashboard editor alongside code templates)

#### v1.1 - Performance, Enterprise Hardening and Transports

Additive `/v1` work. No new channel families; this release closes the
remaining v1.0 gaps (section 7.4) and hardens transports and operations.

**Performance and resource footprint**

- [x] Compact the send-accept and rate-limit paths (fewer queries and allocations per accepted message) (#333)
- [x] Bounded non-direct outbox claim, plus batch event and webhook writes instead of per-row writes (#341, #337)
- [x] Cached database, SMTP/provider connection pools and DKIM signers (no per-send setup) (#341)
- [x] Inbound zero-copy report gating (skip copies/work that a report cannot need) (#333)
- [x] N+1 list elimination on the dashboard list endpoints (#333)
- [x] pgxpool sizing exposed and documented for small hosts (`HERALD_DB_MAX_CONNS`/`HERALD_DB_MIN_CONNS`, pool gauges #335)
- [x] Lock-free fixed Prometheus metrics, plus operational gauges for queue depth, providers and pools (bounded series keys + `herald_queue_depth`/`herald_provider_*`/`herald_db_pool_*` gauges, #335)
- [x] Strip embedded `.map` source maps from the shipped dashboard and zero-copy asset serving (#333; the §7.4 constrained re-run that decides the section 7.4 targets is still owed — see §7.4)

**Enterprise security and HA**

- [x] Full netguard egress enforcement (SMS, IMAP, SMTP and redirect-following fetches ride the same guard as webhooks) (#336)
- [x] Opt-in strict provider callback authentication and SES TopicArn binding (reject unsigned/unbound callbacks when configured) (#337)
- [x] Single-owner renewable Postgres IMAP leases and fenced OAuth refresh (one replica polls a mailbox; refresh-token rotation cannot race) (#336)
- [x] Graceful shutdown drain and claim-generation outcome fencing (a stale claim cannot write outcomes for a newer claim) (HTTP drain via `http.Server.Shutdown`; `ExpectedAttempts` fencing #337)
- [x] `HERALD_SECRET_KEYS` multi-key keyring and `herald secrets rotate` (rotate the sealing key without losing stored secrets) (#336, CLI dispatch #346)
- [x] Per-IP callback and session rate limits, plus startup warnings for proxy and cookie misconfiguration (session buckets + pre-bind login throttle + posture warnings #340; per-IP callback limiter over provider feedback/inbound/SMS callbacks and token push)
- [x] OIDC (issuer, subject) binding and group-to-role mapping (#338)
- [x] API key expiry, CIDR allowlists and per-organization quotas (expiry/CIDR allowlists + org monthly message quotas)
- [x] Durable, exportable audit log (CSV/JSONL export and SIEM-friendly shape) (#338)
- [x] Go `Fuzz*` targets in CI, plus release CycloneDX SBOM, govulncheck and Cosign attestation (#336; release gate repaired #342/#343)
- [x] Helm chart, Prometheus rules and a Grafana dashboard (`deploy/helm/herald`, `deploy/monitoring/`, #337)
- [x] Contact GDPR export and erasure flows (#338)

**Connections and developer experience**

- [x] SMTP AUTH LOGIN/CRAM-MD5/XOAUTH2 (Microsoft 365 and Google Workspace) plus submission AUTH LOGIN (provider-side #337; submission LOGIN)
- [ ] SendGrid Basic Auth hardening for the event webhook, and a Generic Inbound Webhook Mapper source (SendGrid inbound Basic Auth shipped #337; generic mapper pending)
- [x] IMAP folder/move/delete actions, live MX authentication checks (SPF/DKIM/DMARC/ARC), and an optional rspamd hook; ACME for the MX listener (live MX auth + rspamd #340, wired in the binary with ACME #357)
- [x] herald-mcp v1.1 (35 scoped tools over the public API, #334)
- [x] Full-coverage Go and TypeScript SDKs, a clean-room Python SDK, and a webhook signature verifier helper (all three SDKs verify Standard Webhooks signatures, #334)
- [x] Expanded `herald` CLI (the operations the dashboard can do, from a terminal) (#334)
- [ ] `/resend/*` parity wave 2 (the remaining Resend surfaces worth mirroring) (webhooks CRUD shipped; templates/broadcasts/automations/received-emails pending)
- [x] Push payload options, plus ntfy and Gotify senders (hints #339; ntfy/Gotify wired #346)
- [x] Telnyx SMS sender (#346)
- [x] Native alert channels (Slack, Discord, Teams, Telegram) alongside email and webhook alerts (#337)

#### v1.2 - Cloud Mail APIs, Modern Pull and High-Volume Direct Delivery

Additive `/v1` work. New cloud pull APIs and high-volume direct delivery;
still one binary and one Postgres database by default.

- [x] Microsoft Graph mail (SendMail outbound, delta-query inbound pull) (outbound #344; inbound delta pull loop)
- [x] Gmail API (send outbound, history-based inbound pull) (outbound #344; inbound history pull loop)
- [x] JMAP pull source (modern mailbox pull alongside IMAP) (#345)
- [x] Azure Communication Services and MailerSend email adapters (send-side wired #344)
- [ ] Plivo and Sinch SMS senders (Plivo shipped #344; Sinch pending: its SMS API is end-of-sale for new integrations, Conversation API is the replacement)
- [x] Source-IP binding and SOCKS5/HTTP proxy support for outbound delivery (`direct` adapter #339; `HERALD_DIRECT_PROXY_URL`/`HERALD_DIRECT_LOCAL_ADDR` env wiring #346)
- [ ] IP pools and automated warm-up schedules for direct delivery (source-IP pool binding shipped: `HERALD_DIRECT_LOCAL_ADDRS` round-robin; automated warm-up schedules pending)
- [x] Outbound MTA-STS enforcement for `direct`, and ARF complaint parsing through an inbound source (MTA-STS enforce #339; ARF routing #346)
- [ ] Optional MJML pre-compile for templates
- [ ] Terraform provider and an n8n node
- [ ] Optional chat channel (Telegram, WhatsApp, Slack, Discord), gated by demand - built only if a real deployment asks

#### v2.0 - Unified Multi-Channel Core, Agency Multi-Tenancy and Scale Tier

The next major version. Anything deprecated in 1.x may be removed here
(the 6-month deprecation window in docs/api-stability.md applies).

- [ ] Post-deprecation-window cleanups (remove surfaces deprecated in the 1.x line)
- [ ] Optional channel-agnostic `/v2/messages` fallback API (one message shape over email/SMS/push where a caller wants it; `/v1` per-channel APIs remain)
- [ ] Hosted multi-tenant organization control plane (quotas, custom domains, per-org OIDC/SCIM, KMS/KEK rotation) for operators who offer herald to their clients
- [ ] Opt-in River/NATS queue driver and read-replica routing for very large deployments (zero-dependency Postgres remains the default)
---

## 6. Dashboard UI

Stack: React 19 + Vite + TypeScript strict + Tailwind v4 + shadcn/ui, built
into static assets and embedded in the Go binary (`embed.FS`). It talks only to
the public API plus session auth — no private endpoints.

Design language follows the brand: strict monochrome (`#111111` / `#FFFFFF`
plus greys), color reserved for status (delivered, bounced, failed…), dense
developer-tool layout, keyboard first, dark mode as a peer of light mode.

| Area | Screens | From |
|---|---|---|
| **Onboarding** | First-run setup, create project, add domain with DNS copy-paste + live verify, first test send | v0.2 |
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

Latest calm-window re-run (#329, 2026-12-14, 2 vCPU / 4 GB approximation):
send-accept p99 median 60.7 ms with 1 of 3 reps passing at 41.0 ms
(target p99 < 50 ms, still a MISS on the median); outbound
at 1 worker median 92.6/s with 1 of 3 reps hitting 100.0/s (target
100/s); inbound 1 MB p99 about 179 ms PASS; webhook fan-out lag
1.2-2.3 s PASS; dashboard lists PASS at 1M rows (the 10M `q` caveat
from docs/load-testing.md still applies). Earlier noisy-window runs
(#298, #310) are recorded in [docs/load-testing.md](docs/load-testing.md).
The checkbox above stays unticked until the send-accept and outbound
targets pass reliably (not just on a single rep) under the same
constraint; closing that gap with margin is v1.1 work. v1.1 landed the bounded claim (#341) and batch outcome writes
(#337) aimed at the two misses; the constrained re-run that decides
§7.4 is still owed.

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

The full target model, with the release each table arrives in. Migrations are
append-only once merged.

| Table | Purpose | From |
|---|---|---|
| `projects` | Tenant boundary | v0.1 |
| `api_keys` | Hashed keys, scopes, last used | v0.1 |
| `ingest_tokens` | Inbound push credentials | v0.1 |
| `domains` | Sending/receiving domains, DNS state, default provider | v0.1 |
| `providers` | Provider type + encrypted credentials | v0.1 (env) → v0.2 (table) |
| `inbound_sources` | Inbound transports (smtp, provider, imap) + encrypted credentials + cursor | v0.2 |
| `emails` | Outbound messages, status, provider message id | v0.1 |
| `email_recipients` | Per-recipient status (one email, many recipients) | v0.1 |
| `idempotency_keys` | Key → email id + body hash, 24 h TTL | v0.1 |
| `inbound_messages` | Envelope, parsed metadata, raw pointer, status | v0.1 |
| `suppressions` | Address/domain, reason, source event | v0.1 |
| `events` | Immutable event log | v0.1 |
| `webhook_endpoints` | URL, filter, secret(s), state | v0.1 |
| `webhook_deliveries` | Attempts, response, next retry | v0.1 |
| `users`, `sessions`, `memberships` | Dashboard auth and roles | v0.2 |
| `project_invites` | Pending invites: email, role, hashed token, expiry | v0.2 |
| `templates`, `template_versions` | Stored content | v0.2 |
| `attachments` | Object-store pointers for in/out attachments | v0.2 |
| `contacts`, `contact_properties` | Audience | v0.3 |
| `segments`, `topics`, `subscriptions` | Targeting and consent | v0.3 |
| `broadcasts` | Campaign sends | v0.3 |
| `triggers` | Event → template rules | v0.3 |
| `inbound_routes` | Ordered routing rules | v0.4 |
| `threads` | Conversation linking in/out messages | v0.4 |
| `dmarc_reports`, `tlsrpt_reports`, `domain_checks` | Deliverability data | v0.5 |
| `audit_log` | Admin actions (rows in `events` with actor + peer IP; dedicated `GET /v1/audit-log` read) | v0.2 (events) → v1.0 (events, admin read) |
| `organizations` | Grouping above projects | v1.0 |
| `sms_senders` | SMS sender rows (Twilio, SNS, Vonage, HTTP, Android) with sealed credentials | v1.0 |
| `sms_messages` | Outbound SMS outbox and statuses | v1.0 |
| `sms_inbound_messages` | Inbound SMS, keyword opt-in/out actions, MMS media URLs | v1.0 |
| `push_senders` | Push sender rows (WebPush/VAPID, FCM, APNs) with sealed credentials | v1.0 |
| `push_subscriptions` | Browser/mobile push subscriptions per project endpoint | v1.0 |
| `push_messages` | Outbound push outbox and statuses | v1.0 |
| `alert_states` | Alert episode dedupe state (one notice per breach episode) | v0.5 |
| `event_daily_rollups` | Materialized daily event rollups for fast dashboards | v0.5 |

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
| How far does v1.1 go on the section 7.4 performance items before the checkbox can tick? | Measure after each item lands; tick only on a reliable pass under the 2 vCPU / 4 GB constraint, not a single rep | v1.1 |
| Is the Helm chart the supported Kubernetes path, or stays an example? | Supported chart if a deployment needs it; Compose remains the reference | v1.1 |
| Do push payload options and ntfy/Gotify senders arrive together, or is WebPush/FCM/APNs enough? | Payload options first; extra senders on demand | v1.1 |
| Which cloud mail API comes first in v1.2: Microsoft Graph, Gmail, or both? | Whichever a real deployment needs first; both are designed pull sources, not push webhooks | v1.2 |
| Does the optional chat channel clear the demand bar? | Build only with a named deployment asking; otherwise it stays a design note | v1.2 |
| Does `/v2/messages` earn its place over the per-channel `/v1` APIs? | Only if a multi-channel caller proves the per-channel shapes are friction; otherwise v2.0 is cleanups plus the scale tier | v2.0 |
| When does Postgres need River/NATS or read replicas? | Measured load only; zero-dependency Postgres stays the default until then | v2.0 |

---

## 12. Changing this roadmap

- Propose changes in a [Discussion](https://github.com/Dvorinka/herald/discussions) first, then a PR editing this file.
- Moving something into a release needs: the user it serves, the API shape, and what it costs to maintain.
- Moving something off **Not planned yet** needs a use case and a design doc in `docs/design/`; a maintainer helps write it.
- Release scopes are frozen once their first implementation PR merges; additions go to the next release.
