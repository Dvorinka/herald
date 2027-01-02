# Changelog

All notable changes to herald are documented in this file. The `/v1` HTTP API
follows the additive-only compatibility policy in
[docs/api-stability.md](docs/api-stability.md).

## [Unreleased]

## [v1.19.0] - 2027-01-02

Single release covering the v1.17, v1.18 and v1.19 workstreams (enterprise
post-quantum hardening, settings sovereignty, scale and conversations, OAuth
2.1 MCP, Dashboard 2, agent-grade CLI, connectors and one-click deployments).

### Added
- **v1.17 Post-quantum security & enterprise hardening**:
  - Go 1.27 stdlib-only post-quantum cryptography (`internal/pqc/`): hybrid PQ TLS (`HERALD_TLS_PQ_MODE=hybrid|strict|classic`), `herald_tls_handshakes_total` Prometheus metric, `herald secrets pq-keygen`, `herald backup seal|open` (`MLKEM768X25519` HPKE), and `herald doctor pq`.
  - RFC 5869 HKDF per-tenant/per-purpose `v2:` keyring sealing with `v1:`/legacy fallback.
  - FIPS 204 ML-DSA-65 dual-signed webhooks (`webhook-signature-pq`, `webhook-signature-pq-key-id`, `GET /v1/webhook-endpoints/public-keys`, `GET /.well-known/herald-webhook-keys.json`) with Go, TypeScript, and Python SDK verifiers.
  - ML-DSA-65 signed audit log checkpoints (`GET /v1/audit-log/checkpoint`, `herald audit verify-checkpoint`) and checkpoint validation in `GET /v1/audit-log/verify`.
  - Opt-in `hbenc1:` body encryption at rest for inbound raw MIME (bytea and S3) and outbound email bodies (`HERALD_ENCRYPT_BODIES_AT_REST`, per-project `encrypt_bodies_at_rest`).
  - Project security policy (`GET/PATCH /v1/settings/security`): `require_totp` enforcement (leaving `/v1/me*` open for enrollment) and background SIEM audit webhook forwarder (`internal/auditforwarder/`) via `netguard`.
- **Settings Sovereignty (`S11.1`-`S11.5`)**:
  - Typed 91-setting instance registry (`internal/settings/`), `instance_settings` migration, precedence resolver (`override > env > default`), atomic mode-`0600` `HERALD_ENV_FILE` writeback with flock and backups, hot reload (`tls_pq_mode`, `encrypt_bodies_at_rest`), REST endpoints (`/v1/settings/{schema,instance,instance/:key,instance/sync}`), `herald settings` CLI parity, MCP `settings` actions + `herald://settings/schema`, Settings **Instance** & **Security** tabs, and deployment runbooks naming the managed ENV path.
- **v1.18 Scale, unified conversations, OAuth 2.1 MCP & Dashboard 2**:
  - Materialized `conversations` table with transactional upserts, unread counts, `POST /v1/sms/conversations/{number}/read`, normalized phone search, contact names, bidirectional cursor pagination, and template picker.
  - Rollup-backed `90d` analytics stats, delivery latency percentiles (`p50`/`p95`/`p99`), mailbox-provider breakdown, `GET /v1/stats/export` (CSV/JSON), and `mode=live|test` filtering across stats/events/voice.
  - Consolidated `GET /v1/dashboard/bootstrap` endpoint and shared SSE-first React Query cache sync with polling fallback.
  - MCP OAuth 2.1 with PKCE (S256), RFC 7591 dynamic client registration, RFC 9728/8414 metadata, `/oauth/consent` UI, and active grant revocation.
  - Dashboard 2 completion (`H1`-`H16`): persistent `ui_prefs`, Overview customization, honest Test mode guards, sidebar pin/hide + mobile bottom tab bar, compact density tokens + Appearance tab, own accessible `Checkbox`/`NumberField`/`Disclosure` controls with static guard, Cloudflare DNS sync, mailbox OAuth PKCE consent, sender credential reuse, clean-room Android QR pairing, Emails saved filters, route/Czech i18n audits, and `aria-label`/WCAG target-size polish.
- **v1.19 Agent-grade CLI, connectors & one-click deployments**:
  - Agent-grade CLI output/control flags (`--output json|jsonl|table|yaml`, `--fields`, `--quiet`, `--all`/`--max-pages`), `herald schema`, `herald status`, `herald setup`, and `herald webhooks listen --forward`.
  - AWS SNS two-way inbound SMS webhook (`POST /v1/sms-gateway/sns/{sender_id}`) with signature verification, `topic_arn` pinning, `SubscriptionConfirmation`, and persist-before-200 keyword opt-out/in.
  - Native webhook payload formatters (`herald|slack|discord|teams|pagerduty`) signed over formatted bytes, plus sealed write-only custom headers (max 20, reserved-header rejection) across backend, OpenAPI, UI, mock, and Czech i18n.
  - Go, TypeScript, and Python SDK helpers for security settings, instance settings (`PATCH /v1/settings/instance` with `{"values": ...}`), and SMS conversation read-state; expanded `integrations/n8n-nodes-herald` and clean-room zero-MPL `integrations/terraform-provider-herald` (`herald_security_settings` + webhook connector attributes).
  - One-click production manifests (`docker-compose.prod.yml` with optional Caddy TLS 1.3 profile, `deploy/caddy/Caddyfile`, `deploy/nginx/herald.conf`, `render.yaml`, `deploy/railway/railway.json`, `deploy/coolify/docker-compose.yml`, `deploy/dokploy/docker-compose.yml`, `deploy/digitalocean/app.yaml`), Helm `NetworkPolicy`/env-file/`HERALD_TLS_PQ_MODE: hybrid`, and upgraded `scripts/install-app.sh` (`--image`, `--build`, `--caddy --domain`, `--ha`).

### Fixed
- Fixed `.pick` CSS selectors for custom `Checkbox` (`[aria-checked="true"]` and stacking above stretched `label::before`), WCAG 24px minimum target heights on `Customize` and `Inspect posture`, scroll-free sidebar height at `1440x900`, `aria-label` on the Mailbox providers table, `data-testid="ops-latency"` on the horizontal Live Ops Pulse bar, and `?project=` handling on mock `GET /v1/events/stream`.
- Fixed SDK `UpdateInstanceSetting` contract mismatch to call `PATCH /v1/settings/instance` with `{"values": {key: value}}`.
- Fixed the release cross-build: `internal/settings` locked the managed ENV file with Unix-only `syscall.Flock`, which failed the Windows targets in `goreleaser`. The lock is now platform-split (`syscall.Flock` on unix, `golang.org/x/sys/windows` `LockFileEx` on Windows) and CI cross-builds the release platforms (`GOOS=windows|darwin`) so a platform break fails in CI rather than at release time.

### Changed
- Paid AWS CloudWatch/SNS/SES monitoring calls removed in `v1.16.1` remain permanently absent.

## [v1.16.0] - 2027-01-01

### Added
- Live Amazon SES quota and usage monitoring on Costs:
  `GET /v1/providers/{id}/monitoring` reads the provider's SESv2 account
  quota, sending/production flags and enforcement status plus the current
  UTC month's CloudWatch `AWS/SES` `Send` sum using sealed SigV4
  credentials. The Costs card shows live sends, an estimated month-to-date
  cost using the editable email rate, 24-hour quota usage, max send rate and
  production access; `herald providers monitoring <id>` exposes the same
  data in the CLI. Requires `ses:GetAccount` and
  `cloudwatch:GetMetricStatistics` on the provider IAM principal.
- Per-message overviews on Sent and Received lists: provider, attempts and
  estimated cost for outbound mail; transport, SPF/DKIM/DMARC verdicts and
  route rule for inbound mail, visible on desktop and mobile. Email list
  summaries carry `provider`, `attempts` and `sent_at`; inbound summaries
  carry `auth` and `route_rule_id`.
- Costs provider rows link to the Emails list filtered to that provider.

### Changed
- Dashboard feedback polish: clearer DNS drift copy for MX records pointing
  at another host, a `records matched` seal and `Needs update` summary;
  Overview hero counts email and SMS sends; Costs adds an Email messages
  card and send-test action, formatted per-unit rates, labeled mobile cost
  tables and scrollable charts; SMS lookup explains offline validation and
  updates its example number; Providers shows the built-in MX listener; SNS
  monitoring mentions `sms-voice:DescribeSpendLimits`; domain sending-address
  placeholders are marked as examples.
- Mobile card headers wrap cleanly and live monitoring cards span the full
  width when a single provider is configured.

## [v1.15.0] - 2026-12-31

### Added
- Live AWS SNS spending and delivery monitoring for SNS SMS senders:
  `GET /v1/sms/senders/{id}/monitoring` reads `MonthlySpendLimit` and
  `DefaultSMSType` from SNS account attributes plus CloudWatch
  `SMSMonthToDateSpentUSD` and `AWS/SMSVoice` month-to-date sent/delivered
  text-message parts with the sender's stored SigV4 credentials; the Costs
  dashboard renders a live spend/limit and delivery card per SNS sender with
  80%/100% spend warnings, and `herald sms senders monitoring <id>` exposes
  the same data in the CLI.

### Changed
- License moved to FSL-1.1-ALv2 with commercial licensing options.

## [v1.14.0] - 2026-12-30

### Added
- Mailgun Inbox Placement runner (`HERALD_MAILGUN_INBOX_*`): periodic seed
  tests stored as `seed` deliverability snapshots with inbox/spam/missing
  breakdown and optional seed list; unified provider machine-open flags
  (`bot`/`machine_kind`) for Mailgun, SendGrid, Postmark, and Resend opens and
  clicks.
- Multiple sending addresses per project (`/v1/senders`) with default fallback
  on `POST /v1/emails`, live domain verification status, dashboard management,
  and quick-pick sender chips in the test-email dialog.
- Configurable alert minimum sample size (`alert_min_sample_size`, default 50)
  and automatic exclusion of `@simulator.amazonses.com` outbound traffic from
  rate alerts, plus simulator tagging and safe cleanup in Suppressions.
- Built-in SMTP MX posture metadata, `herald doctor mx`, hot-reloading TLS
  certificates, `8BITMIME` support, and receiving-only domain MX verification
  without requiring SES sending records.
- Spend snapshot on Overview, projected 30-day total and effective email rate
  hero cards, 30-day spend mix bar, and provider stack presets on Costs.
- Clean-room client marks for Claude Code, Codex, Cursor, OpenCode, and VS Code
  on the Connect page, with both Project scope and Account scope configs.
- Quick-setup callout and always-visible Add/Manage sender controls on SMS.
- In-dashboard changelog viewer (`GET /v1/instance/changelog`) opened from the
  sidebar version badge, plus `scripts/release-notes.sh` to publish matching
  `CHANGELOG.md` sections to GitHub Releases.

### Changed
- Inbound messages now include a direct Connect & route action; inbound address
  creation supports permanent named and catch-all addresses alongside expiring
  agent inboxes, and Route/Setup forms honor pre-filled query parameters.
- Domain verification guidance highlights missing required records and explains
  apex domains alongside verified sibling subdomains.

### Fixed
- Go, TypeScript, and Python SDK parity and webhook signature rotation response
  handling; `POST /v1/emails` custom `message_id`, attachments, and inbound raw
  MIME fidelity covered end-to-end.

## [v1.13.0] - 2026-12-30

### Added
- Privacy-first engagement tracking across email, SMS, and push: granular
  default-off open, click, plaintext, and metadata controls; per-message
  narrowing via `tracking` and `X-Herald-Track`; consent ledger
  (`contact_consents`) with a `tracking_require_consent` gate; server-side
  `tracking_links` and click stats; HTML button/link and plaintext rewriting;
  SMS/push click redirects; and `sms.read`/`sms.delivery_unknown` states.
- Per-domain tracking overrides and custom tracking host with CAA visibility
  on tracking-domain verification.
- Deliverability snapshots (`GET/POST /v1/deliverability/reports`) plus a
  Google Postmaster Tools API v2 poller using operator OAuth credentials,
  idempotent daily snapshots, and dashboard Deliverability views.
- Dashboard Tracking settings, Domain tracking controls, and Analytics
  tracked-link/deliverability tables; OpenAPI, TypeScript SDK, mock API, CLI
  and MCP coverage updated.

### Security
- Hardened SSRF/egress controls, mail protocol parsing, API authentication and
  rate limiting, cryptographic key separation, webhook callback authentication,
  MCP path/header safety, deployment defaults, and durable audit records.

### Fixed
- TOTP lifecycle changes revoke other live sessions while preserving the
  current session and appending audit records.
- Live email, opt-in, and trigger sends enforce verified project-owned sender
  domains after the latest security fixes.

## [v1.12.1] - 2026-12-30

### Fixed
- Live email sends require `From` and `Reply-To` domains owned by the
  caller's project in a verified, sending-enabled state
  (`422 domain_not_owned`, `422 domain_not_verified`,
  `422 domain_sending_disabled`); test-mode sandbox sends remain exempt.
- Sending-domain names are normalized (trimmed, lowercase, trailing dot
  removed, IDNA labels converted to punycode) and globally unique across
  projects, rejecting cross-tenant duplicate claims with `409 domain_exists`.
- `POST /resend/emails/batch` shares its first item's `Idempotency-Key`
  namespace with single sends, so retries replay across routes and changed
  payloads conflict instead of double-sending.
- Double opt-in confirmation tokens are single-use and bound to the pending
  subscription transition, rejecting replays after confirmation or
  unsubscribe while fresh opt-in requests still confirm normally.
- Confirming TOTP enrollment, rotating recovery codes and disabling TOTP
  revoke every other live session (the current session stays signed in) and
  append durable `auth.totp.*` audit records.
- Daily-cap SMS and voice deferral tests assert the next UTC-day boundary,
  removing a last-hour-before-UTC-midnight CI failure.

## [v1.12.0] - 2026-12-29

### Added
- Integrated Costs view with automatic provider usage, manual recurring monthly
  costs, charts, and SMS lookup checks.
- Resend-compatible API honors custom `Message-ID` headers and exposes
  `message_id` in email events.

### Fixed
- Lowercased repository reference in release image metadata for OCI tools.
- Guarded keyless Cosign image signing and attestation when OIDC is unavailable.

## [v1.11.0] - 2026-12-29

### Added
- Campaign compliance settings (`/v1/settings/campaigns`): legal sender name,
  postal address, privacy link and footer language, an automatic
  identity-and-unsubscribe footer, a per-contact frequency cap, a reputation
  guard and required checks. New projects start with the footer and the guard
  on; existing projects keep their current output until they opt in.
- Broadcast preflight: audience size, who is left out and why, and legal,
  sender and content checks before anything is sent.
- Broadcast insights: engagement timeline, top links, mailbox providers,
  skipped contacts, unique opens and clicks, automated hits counted apart.
- Broadcast test sends, draft editing (`PATCH /v1/broadcasts/{id}`), UTM link
  tags and hourly pacing.
- The reputation guard pauses a running broadcast whose complaint or bounce
  rate passes the project's alert thresholds and says why (`pause_reason`,
  `broadcast.paused`).
- Contacts carry a project-wide `unsubscribed` flag.
- Full broadcast lifecycle and campaign settings in the CLI, MCP and the Go,
  TypeScript and Python SDKs.
- Project usage guardrails (`GET`/`PATCH /v1/settings/usage-limits`): a
  project monthly live-email cap enforced on single sends, batches and
  broadcast fan-out (`project_quota_exceeded`), per-project SMS and voice
  daily caps that lower the instance ceilings, and a monthly usage alert
  percentage evaluated through the existing alert email/webhook targets.
  Settings -> Limits edits them, Costs shows the project cap, and the CLI,
  MCP and all three SDKs expose them.
- SES inbound source probe (`POST /v1/inbound-sources/{id}/test`): checks the
  configured receipt bucket with a signed HEAD request using the stored
  credentials, with a Test action on the Providers -> Inbound screen.
- SMS message and inbound searches accept a case-insensitive `q` substring
  over the number, body and sender name, and the dashboard SMS lists page
  further results through `next_cursor`.
- Broadcast state transitions now keep `409 broadcast_state_conflict` ahead
  of campaign preflight checks when the requested transition is invalid.

### Fixed
- One-click unsubscribe had no effect in projects without topics, and a
  segment-only broadcast still mailed people who had unsubscribed. Both now
  stop marketing mail project-wide; contacts who had already left every topic
  are opted out by the migration.
- `unsubscribed: true` set through the Resend-compatible API is honored by
  broadcasts.
- Unsubscribe and preference links are no longer rewritten by click tracking.
- Event filters accept `contact.unsubscribed`.

### Changed
- Dashboard visual identity: an ink frame around an inset page, heraldic
  section banners with their own tincture and edge, blazons on records,
  hatched figure tiles and a three-step campaign composer.
- Dashboard charts share one cell-based language: terrain charts with a live
  readout, cell meters and gauges, a strip of the latest items on list screens
  and composition bars for contacts, segments and suppressions.
- Settings use a side rail, and retention, tracking, rate limits and alerts
  show what the typed values do before saving.
- No browser-drawn controls are left: custom tooltips, number steppers, audio
  player, switches, disclosures and scrollbars. New sign-in, invite and 404
  screens.
- Dashboard sidebar reduced from 38 entries to 16 hub entries that fit without
  scrolling at 1440x900. Sub-pages move into hub tabs under the topbar (Mail,
  Audience, SMS, Push, Voice, Insights, Connect); every route and shortcut
  keeps working.
- Overview is more visual and action-oriented: clickable outcome facts, a
  cross-channel snapshot with Email, Inbound, SMS and Voice cards, and the
  setup/attention list moved above the operational panels.
- Fixed the active sidebar entry on hub sub-pages, replaced raw record ids in
  the breadcrumb trail with their resource names, and added Czech labels for
  the previously untranslated Calls, Inbound calls and Lookup entries.

## [v1.9.0] - 2026-12-28

### Added
- Caller-supplied RFC 5322 `message_id` on `POST /v1/emails` (and batch
  items), echoed in `SendEmailResponse` and exposed by CLI (`herald send
  --message-id`), MCP and SDKs. Delivery feedback events now carry the
  email's `tags` map so callers can correlate receipts without Herald
  internal ids.
- Combined SPF records (for example a sending domain that also keeps its
  mailbox provider's `include:`) satisfy Herald's SES/SESv2 domain
  verification and health checks as long as they contain the provider
  include. Printable UTF-8 attachment filenames are accepted and encoded
  with RFC 2231; downloads return safe Content-Disposition headers.
- `List-Unsubscribe-Post: List-Unsubscribe=One-Click` (RFC 8058 standard
  spelling) is accepted alongside the legacy `List-Unsubscribe=One`.
- Amazon SNS SMS origination numbers now use the current
  `AWS.MM.SMS.OriginationNumber` message attribute required by AWS End User
  Messaging SMS (retaining `AWS.SNS.SMS.SenderID` for alphanumeric sender IDs).
- The Costs view shows SMS segments, voice activity, daily caps, allowed
  destinations and monthly email limits according to the caller's scopes.
  Settings supports delivery alert recipients and thresholds.
- Go, TypeScript and Python SDKs can manage inbound sources and retention,
  configure alerts and download outbound attachments.
- Project admins can opt into expiring outbound attachments with bodies.
  The setting defaults to off. Enabling it includes existing files.

### Fixed
- SES receipt sources support SNS topic and S3 bucket restrictions. Feedback
  checks recipients and ignores ambiguous live matches. Delivery retries
  preserve tags without duplicating SES events.
- Credentials and signed links continue to work across staged key rotation.
  Backup verification checks decryption samples and rotation includes Web
  Push subscriptions and previous webhook secrets.
- Batch sends account for remaining monthly quota. Broadcasts pause at
  the limit. Test keys cannot mutate project configuration.
- The mobile dashboard keeps audit filters, selected tabs and SMS sender
  controls visible. DNS setup offers a merged SPF value where appropriate.

## [v1.8.1] - 2026-12-27

### Documentation
- Documented settings parity and the Dashboard 2 roadmap.

## [v1.8.0] - 2026-12-26

### Added
- Programmable voice (`/v1/voice/*`): Twilio, Telnyx, Plivo and self-hosted
  HTTP SIP bridge senders, outbound TTS/audio calls, DNC suppression checks
  before every dial, forward-only call state, recording proxy and inbound call
  logs; CLI, task-shaped MCP server (32 tools with 71 legacy aliases), Go/TypeScript/Python SDKs and dashboard UI.
- Cross-channel OTP verifications (`/v1/verifications`) over email, SMS and
  voice with transactionally enforced burst/daily destination limits, salted
  HMAC code digests, expiries and attempt lockouts, plus dashboard inspector.
- Live platform posture (`GET /v1/instance/posture`), Settings -> Sovereignty
  self-hosting advisor, test-mode multi-channel playground, `?` hotkey sheet,
  and `HERALD_AIRGAP=true` restricted-egress mode.
- Outbound abuse limits: `HERALD_ALLOWED_DESTINATION_PREFIXES`,
  `HERALD_SMS_DAILY_CAP` (default 5000/project/UTC day) and
  `HERALD_VOICE_DAILY_CAP` (default 500), enforced at accept and before
  provider handoff.
- External dependency map in [docs/dependencies.md](docs/dependencies.md).

### Changed
- Provider delivery is more measurable and safer: inbound forwarding skips
  auto-replies/DSNs/bulk mail and already-forwarded copies, MIME building
  rejects newlines in Reply-To, voice recording fetches carry provider
  credentials only to the configured origin or official provider domains, and
  the SMS worker rides the operator-configured netguard client.
- Test infrastructure reuses reset scratch databases, pre-compresses embedded
  dashboard assets once per process and answers `/readyz` migration state with
  a direct version query, cutting the `internal/api` suite and `/readyz`
  latency substantially.
- Replaced the Terraform provider's MPL-2.0 HashiCorp framework dependencies
  with a clean-room Terraform plugin protocol v6 gRPC server and wire codec
  under `integrations/terraform-provider-herald`, leaving only permissive
  dependencies in that module.
- Replaced the emersion go-msgauth, go-sasl and go-smtp dependencies with
  original MIT-licensed implementations under `internal/mailproto/` for SMTP,
  SASL, DKIM (RSA and Ed25519), DMARC and RFC 8601 Authentication-Results;
  removed the emersion modules from the root module graph.

## [v1.6.0] - 2026-12-25

### Added
- Two-way SMS conversations API: `GET /v1/sms/conversations` and
  `GET /v1/sms/conversations/{number}`, merging outbound and inbound SMS with
  suppression state and optional `sender_id` / `q` filtering.
- `sms.received` event emitted transactionally for every inbound SMS source
  (alongside `sms.opted_out` and `sms.opted_in` on keyword hits).
- Bounded `?wait=0..30` long-poll on `GET /v1/sms/inbound`.
- Verified inbound and delivery-receipt webhook routes for Vonage, Plivo
  (V2/V3 HMAC + MMS), Telnyx (Ed25519 + optional callback secret + MMS), and
  generic HTTP gateways under `/v1/sms-gateway/{provider}/{sender_id}`.
- Expanded MMS support across `twilio`, `plivo`, `telnyx`, and `http` senders.
- Dashboard `/p/:project/sms/conversations` two-pane inbox with inline reply,
  live GSM-7/UCS-2 segment counter, Telnyx sender creation/test form, Edit
  Sender dialog, and copyable Webhook URLs dialog.
- Six new MCP tools in `cmd/herald-mcp` (`get_sms`, `cancel_sms`, `resend_sms`,
  `list_sms_senders`, `list_sms_conversations`, `get_sms_conversation`, plus
  `wait` on `list_sms_inbound`) - 45 tools total.
- Studio-framed dark and light showcase graphics (`assets/hero-showcase-*.webp`,
  `docs/web/showcase/*`), full `README.md` showcase overhaul, and updated
  landing page tabs for SMS and Costs.

### Changed
- Fixed HTTP SMS sender UI auth configuration (`bearer` / `basic`, `api_key`,
  optional `callback_secret`) and updated `defaultReplySender` in Conversations
  to skip disabled senders.
- Cleaned stale prototype/competitor docs (`docs/competitors/`,
  `docs/design/prototype/`, `docs/design/screens/`, `render.sh`, `shrink.py`),
  neutralized private project references, aligned `n8n-nodes-herald` Node pin
  to `>=24`, documented `HERALD_BOOTSTRAP_TOKEN` and `HERALD_OPERATOR_TOKEN`
  in `.env.example`, and brought `docsync check` to zero findings.

## [v1.5.1] - 2026-12-24

### Changed
- Reduced `POST /v1/emails` accept-path round trips via combined `SendPreflight`
  read and pipelined transaction batching, passing calm constrained send p99
  targets (`23.7-26.1 ms`, 3/3 reps) without weakening durability.
- Cloudflare provider verification now supports account-owned tokens and
  `cf-bounce.<domain>` SPF checks; dashboard provider dialog reaches parity
  across Cloudflare, Resend, SendGrid, SESv2, and Direct.

## [v1.5.0] - 2026-12-24

### Added
- Sandbox outcome simulator (`POST /v1/sandbox/simulate`) and dashboard controls.
- Provider `/costs` estimator over `/v1/stats?group_by=provider`.
- Deeper analytics grouping (`provider`, `template`, `topic`) and `api_key_id`
  filtering on `GET /v1/emails`.
- Inbound long-poll (`GET /v1/inbound?wait=`) and expiring agent inbox
  addresses (`POST /v1/inbound-addresses`) with dashboard dialog, MCP tools,
  and Go/TS/Python SDK helpers.
- Interactive landing page channel switcher, theme toggle, swipe tabs, and
  cost estimator.

## [v1.4.0] - 2026-12-23

### Added
- Workspace-first (Resend-style) dashboard UX with auto-provisioned personal
  workspaces (`EnsurePersonalProject`) and root-level URLs.
- Resend receiving emails/attachments parity and conformance suite.
- Per-IP and per-domain warm-up schedules for direct delivery.
- Opt-in MJML template compilation.
- Standalone Terraform provider (`integrations/terraform-provider-herald`) and
  zero-dependency n8n community node (`integrations/n8n-nodes-herald`).

## [v1.3.0] - 2026-12-18

### Added
- IMAP folders/move/delete, JMAP source, Gmail history pull, Microsoft Graph
  delta pull, generic JSON webhook mapper, and ARF complaint ingestion.
- Azure Communication Services, MailerSend, Gmail/Graph send, direct IP
  pool/proxy support, and outbound MTA-STS enforcement.
- Expanded SMS (`plivo`, `telnyx`) and Push (`ntfy`, `gotify`) transports.

## [v1.0.0] - 2026-12-14

### Added
- Contract-frozen `/v1` API with 6-month deprecation guarantee.
- OIDC SSO, granular API key scopes, expiry/CIDR restrictions, organizations,
  monthly quotas, hash-chained audit export, GDPR export/erasure.
- SMS and Push channels sharing the core event log and suppression engine.
- Stdio MCP server (`herald-mcp`), Go/TypeScript/Python SDKs, Helm chart,
  Prometheus/Grafana monitoring manifests, EN + CS WCAG 2.2 AA dashboard.

## [v0.5.0] - 2026-12-12

### Added
- Deliverability analytics, domain health checks, DMARC `rua` and TLS-RPT
  ingestion, MTA-STS policy hosting, blocklist checks, provider failover
  chains, HTTP provider API adapters, and direct port 25 delivery.

## [v0.4.0] - 2026-12-11

### Added
- Inbound addresses, catch-all/plus-addressing, ordered routing rules,
  MIME tree parser, reply threading, provider inbound webhooks (SES S3+SNS,
  Mailgun, Postmark, SendGrid), IMAP poller, and `Authentication-Results`
  parsing.

## [v0.3.0] - 2026-12-10

### Added
- Contacts, dynamic segments, subscription topics, double opt-in, hosted
  preference center, RFC 8058 one-click unsubscribe, throttled broadcasts,
  event-triggered sends, and opt-in open/click tracking with bot filtering.

## [v0.2.0] - 2026-12-10

### Added
- Embedded React dashboard, session auth, roles, TOTP 2FA, Resend
  compatibility layer (`/resend/*`), SES SNS and DSN feedback, batch sends,
  attachments, versioned templates, S3-compatible object storage, multi-project
  tenancy, scheduled sends, rate limits, retention sweeper, OpenAPI 3.1 spec,
  SMTP MX and submission listeners, local MTA profile, SDKs, CLI, containers,
  and GoReleaser packaging.

## [v0.1.0] - 2026-12-09

### Added
- Single Go binary with PostgreSQL outbox, `POST /v1/emails` with
  `Idempotency-Key`, persist-before-202 `POST /v1/inbound`, raw RFC822 byte
  retrieval, suppressions, Standard Webhooks signing and retries, domain DNS
  verification, scoped `hk_` API keys, and reference inbound pushers.
