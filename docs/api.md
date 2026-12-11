# Herald API — v0.1 surface

Base URL: `https://<herald-host>/v1` · Auth: `Authorization: Bearer hk_live_...`
(or `hk_test_...` for test-mode keys, see below)

Conventions: JSON in/out · idempotency via `Idempotency-Key` header on POST ·
errors as `{ "error": { "code": "...", "message": "..." } }` · all timestamps
RFC 3339.

The machine-readable contract is [`api/openapi.yaml`](../api/openapi.yaml)
(OpenAPI 3.1). It also carries the endpoints the dashboard needs beyond v0.1;
each operation says which with `x-herald-since: v0.1` or `proposed`. The
dashboard's TypeScript client is generated from it, never written by hand.

## Outbound

### `POST /v1/emails`

```json
{
  "from": "Invoices <billing@invico.org>",
  "to": ["customer@example.com"],
  "subject": "Invoice INV-2026-014",
  "html": "<p>...</p>",
  "text": "...",
  "reply_to": "faktury@invico.org",
  "headers": { "In-Reply-To": "<...>" },
  "tags": { "invoice": "INV-2026-014" },
  "scheduled_at": null
}
```

`202 Accepted` → `{ "id": "em_...", "status": "queued" }`

When every recipient is already suppressed the email is still durably recorded,
but its initial status is `suppressed` and it never enters the outbox.

An idempotent retry returns `200 OK` with the original email id and its current
status.

At least one of `html` or `text` must be non-empty. Empty `html`, `text` or
`reply_to` values are treated as omitted. Custom headers may supplement but never
replace herald-controlled fields (`From`, `To`, `Cc`, `Bcc`, `Subject`, `Date`,
`Message-ID`, `Reply-To`, `MIME-Version`, `Content-Type`,
`Content-Transfer-Encoding`, `DKIM-Signature`).

`Idempotency-Key` is unique per project for 24 hours. Comparison uses the
canonical effective payload rather than raw JSON bytes: recipient order,
recipient-address case and duplicate recipient entries do not matter; omitted
and empty `cc`, `bcc`, `headers` or `tags` are equivalent; empty `html`, `text`
or `reply_to` is the same as omitted. Repeating that payload returns the
original email id and its current status; no duplicate is created. A changed
effective payload returns `409 idempotency_conflict`.

### `GET /v1/emails/:id`

`{ "id", "status", "last_event", "created_at", "sent_at", ... }`

Status enum: `queued → sent → delivered | bounced | complained | failed`, plus
`scheduled`, `sending`, `suppressed`, `canceled`, and `test` (test-mode sends
only; terminal, never delivered). Every email also carries `mode`: `live` or
`test`.

### `GET /v1/emails?limit=&cursor=&status=&tag=&to=&after=&before=&q=`

Cursor-paginated list, newest first. Filters combine with AND:

- `status` — exact lifecycle status
- `tag` — exact tag pair as `key=value` (the first `=` separates key and value)
- `to` — exact recipient mailbox in the To list, case-insensitive
- `after` / `before` — `created_at` bounds; `after` is inclusive, `before`
  exclusive. Each accepts an RFC 3339 timestamp or `YYYY-MM-DD`, which means
  UTC midnight.
- `q` — simple substring match over recipient, sender, subject or tag value
- `mode` — `live` or `test`. Omitted means live mail only; `mode=test` is the
  sandbox inbox (email accepted with a test-mode key). Any other value is
  `400 invalid_filter`, like the other filters.

Malformed filters return `400` with code `invalid_filter`; an unknown cursor
returns `invalid_cursor`.

### Test-mode keys

Mint one with `POST /v1/api-keys` and `"mode": "test"`; the key starts
`hk_test_...` and its record carries `"mode": "test"` (live keys carry
`"mode": "live"`). A send with a test-mode key is validated,
suppression-checked, persisted and idempotency-recorded exactly like a live
send, and the `202` response is `{ "id", "status": "test", "mode": "test" }`.
The email records one `email.test` event (plus `email.suppressed` for dropped
recipients) and is **never handed to a provider** — the worker never claims
it, and a future `scheduled_at` does not queue it either. If every recipient
is suppressed the status is `suppressed` instead, with `mode` still `test`.
Sandbox mail is read with `GET /v1/emails?mode=test`; the default list and
`mode=live` exclude it, while `GET /v1/emails/:id` returns it with its mode.
Test-mode keys keep their scopes for sending and reading, but they cannot
manage API keys or push inbound mail: both answer
`403 test_mode_forbidden`, so a sandbox credential cannot mint a live key or
inject mail into the live inbound log.

## Inbound

### `POST /v1/inbound`

Authenticated push of a raw message. Two accepted shapes:

- `Content-Type: message/rfc822` — raw MIME body, recipients in
  `X-Herald-Rcpt-To` header (comma-separated envelope recipients)
- `application/json` — `{ "raw": "<base64 RFC822>", "recipients": ["a@b.c"] }`

Auth: `Authorization: Bearer hk_...` with the `inbound` scope (per-project,
shown once). Reference pushers live in [`examples/`](../examples/).

`202 Accepted` → `{ "id": "in_...", "duplicate": false }`. Raw MIME is persisted
**before** this response — durability rule from architecture.md. Byte-identical
retries are deduplicated by SHA-256 and return the existing id. A transport-shifted
copy is stored as a duplicate row only when its Message-ID and end-to-end content
fingerprint (non-transport headers plus exact body bytes) both match; the response
then carries the copy's `id`, `duplicate: true`, and `duplicate_of` for the canonical
message. Distinct content under the same Message-ID is accepted and processed as new mail.

Messages are limited to 40 MiB by default. Operators can tune the byte limit
with `HERALD_INBOUND_MAX_BYTES`. A push accepts at most 100 envelope recipients.

When every recipient domain is registered in the project with receiving
disabled (see Domains), the push is refused
`403 domain_receiving_disabled` before anything is stored; the pusher
retains the message and can retry it after the operator re-enables
receiving. A message with at least one recipient outside a disabled domain
is stored normally.

### `GET /v1/inbound/:id/raw`

Returns the stored RFC822 verbatim (`message/rfc822`).

### `GET /v1/inbound?limit=&cursor=`

List with parsed metadata (`from`, structured `to` and `cc` address lists,
`subject`, `date`, `message-id` on detail, envelope `recipients`, size) — not bodies.

## Events

### `GET /v1/events?subject_id=&limit=&cursor=`

Project-scoped event log, cursor-paginated. With `subject_id` events return
oldest first for that subject; without it they return newest first. The public
row carries `detail` and the verbatim `response` when one exists; webhook
payloads carry the full event fields.

## Suppressions

- `GET /v1/suppressions?type=bounce|complaint|manual`
- `POST /v1/suppressions` — `{ "type"?, "address" | "domain", "reason", "notes"? }`;
  `type` defaults to `manual`
- `DELETE /v1/suppressions/:id`

Entries are project-scoped. Addresses are normalized to their lowercase mailbox.
A domain entry matches that recipient domain exactly; subdomains are separate
domains. Suppression is checked when a send is accepted and again immediately
before provider handoff. Suppressed recipients are dropped and recorded with
`email.suppressed` rather than reaching the provider; other recipients still
send. When the SMTP provider permanently rejects one envelope recipient during
handoff, herald records a `bounce` suppression for that address before marking
the email failed, so later sends never hand that address to the provider again.
Automatic complaint and soft-bounce suppression from provider feedback starts
when feedback ingestion ships in v0.2; v0.1 operators create other entries
manually, using the `bounce` and `complaint` types for imported or historical
feedback.

## Webhooks (outbound)

- `POST /v1/webhook-endpoints` — `{ "url", "events": ["email.*"], "description" }`
  → returns `secret` once, for verifying `webhook-signature`
- `GET /v1/webhook-endpoints`, `GET /v1/webhook-endpoints/:id`,
  `DELETE /v1/webhook-endpoints/:id`
- `PATCH /v1/webhook-endpoints/:id` — partial update of `url`, `events` and
  `description` (maximum 1024 characters); a changed URL passes the same SSRF
  validation as creation
- `POST /v1/webhook-endpoints/:id/rotate-secret` — returns the replacement
  `secret` once and keeps every replaced secret as an additional signature for
  24 h
- `POST /v1/webhook-endpoints/:id/test` — fires a `webhook.test` event
- `GET /v1/webhook-endpoints/:id/deliveries` — delivery log, newest first
- `POST /v1/webhook-deliveries/:id/replay` — deliver the same event again

Endpoint updates do not rewrite history. Event-filter changes affect only
events fanned out after the update. A queued delivery keeps the event body fixed
when it was created, but uses the endpoint URL and signing state visible when
the delivery is claimed.

Webhook URLs must be public HTTP(S) destinations at creation or update time and
again on every delivery attempt. Private, loopback, link-local, metadata-service
and other non-public addresses are refused, including DNS answers that change
after the endpoint is created. Operators who deliberately send hooks inside
their own network can allow exact hostnames, IPs or CIDRs with
`HERALD_WEBHOOK_PRIVATE_ALLOWLIST`.

Signature: Standard Webhooks scheme — `webhook-id`, `webhook-timestamp`,
`webhook-signature` headers, HMAC-SHA256 over `{id}.{timestamp}.{body}`.
During a rotation grace, `webhook-signature` carries the current signature
first, followed by every unexpired replaced secret's signature as one
space-delimited list. That is normally two signatures; back-to-back rotations
can produce more so no already advertised grace is shortened. Consumers accept
the request when any signature verifies. The endpoint's
`old_secret_expires_at` is the latest active rotation expiry and null when no
rotation is active. Secrets are encrypted at rest and never returned after the
create or rotate response.

Retries are immediate, then 5 s, 5 m, 30 m, 2 h, 5 h, 10 h and 10 h. An
endpoint that fails continuously for five days is disabled and herald records
`webhook.endpoint_disabled` once.

v0.1 events: `email.queued|attempted|suppression_checked|sent|failed|suppressed`,
`inbound.stored|duplicate|received|failed`, `domain.verified|failed`,
`webhook.test`, and `webhook.endpoint_disabled`. Provider feedback events
(`email.delivered`, `email.delayed`, `email.bounced`, `email.complained`) arrive
with the v0.2 feedback ingestion paths. `email.test` (test-mode sends) also
arrives in v0.2; webhook endpoints may subscribe to it like any `email.*`
event.

## Domains

- `GET /v1/domains` — verified state per domain
- `POST /v1/domains` — `{ "name": "invico.org" }`; optional `provider` must match the instance's single v0.1 outbound provider; `region` names the SES region for setup instructions
- `POST /v1/domains` with `provider_id` (v0.2) — select a provider row in this project instead of the instance provider; its type becomes the domain's provider. An unknown id is `400 invalid_provider_id`; a `provider` string disagreeing with the row's type is `422 provider_mismatch`
- `PATCH /v1/domains/:id` (v0.2, admin) — partial update; at least one field must be present and omitted fields keep their values. `{ "provider_id": "pv_..." }` selects a provider row, `{ "provider_id": null }` clears back to the instance provider (omitted keeps the selection). Selecting an `smtp` provider for a domain with no herald DKIM key generates one; any selection change resets the domain to `pending` until DNS is re-checked. `{ "sending": false }` stops the domain sending live mail: a live-key send whose `from` domain is registered with sending disabled is refused `422 domain_sending_disabled` with no email created, and mail already queued or scheduled fails permanently at provider handoff with a `domain_sending_disabled` failure detail; test-mode sends are exempt (sandbox only, never delivered) and unregistered sender domains are unaffected. `{ "receiving": false }` stops pushed inbound for the domain: a push whose envelope recipients are all on receiving-disabled domains is refused `403 domain_receiving_disabled` before anything is stored, so the pusher keeps the message and can retry after re-enabling; any recipient outside a disabled domain stores normally. The domain `name` cannot be changed
- `GET /v1/domains/:id/records` — the DNS values herald can know locally, plus setup instructions for provider-managed records
- `POST /v1/domains/:id/verify` — re-check the DNS records herald can know locally

Which provider delivers a domain's mail: the domain's selected provider row
when it has one, otherwise this instance's `HERALD_OUTBOUND_PROVIDER`. The
events for a handoff carry `data.provider` (the type) and, for a selected
row, `data.provider_id`. A domain with neither selection nor instance
provider fails its sends permanently with a "no usable outbound provider"
failure event — configure a selection or the env default.

For `smtp`, herald generates an RSA DKIM key, stores the private key encrypted, and signs before handoff. For `ses`, SES owns domain identity verification and Easy DKIM: create the domain identity with Easy DKIM and publish the three CNAME records shown by the SES console or control-plane API. herald uses only the SES SMTP interface in v0.1, cannot know those tokens, stores no DKIM key for the domain, and does not add its own DKIM signature before the SES handoff. A `verified` herald status means the locally knowable required records resolve; it does not prove the SES identity or Easy DKIM setup is complete.

## Providers (v0.2)

Outbound transports configured per project. Credentials are encrypted at
rest with `HERALD_SECRET_KEY` (AES-GCM) and write-only: responses carry
routing fields plus `credentials_set`, never the secrets.

- `POST /v1/providers` (admin) — `{ "name", "type": "ses" | "smtp", ... }` → `201`.
  For `ses`, `region`, `access_key_id` and `secret_access_key` are required.
  For `smtp`, `host` is required; `port` (default 587), `username`,
  `password`, `security` (`starttls` | `tls` | `none`, default `starttls`)
  and `helo` are optional. Duplicate names in a project are
  `409 provider_exists`
- `GET /v1/providers`, `GET /v1/providers/:id` (read) — without credentials
- `PATCH /v1/providers/:id` (admin) — partial update of name, routing fields
  and credentials; omitted fields keep their values, an empty `password` or
  `username` clears it. The `type` cannot be changed
- `DELETE /v1/providers/:id` (admin) — `204`; a provider a domain still
  selects is `409 provider_in_use`

An `smtp` provider may point at an internal relay (for example a local MTA
on loopback): provider configuration is admin-only operator configuration,
like the env SMTP settings it replaces per domain, so no SSRF destination
guard applies to it.

## API keys

Keys are per-project bearer tokens. The plaintext is shown once — in the
create response or the `herald init` output — and herald stores only its
SHA-256 hash. Scopes are `send`, `read`, `inbound` and `admin`; `admin`
passes every scope check and is required for key management.

- `POST /v1/api-keys` — `{ "name", "scopes": ["send", "read"], "mode"? }` → `201`
  with `key: "hk_..."` once. `name` must be non-blank and at most 120 characters;
  `scopes` must be non-empty and contain only the four documented values;
  `mode` is `live` (the default when omitted) or `test` for a test-mode key
  (`hk_test_...`, see Test-mode keys above). Requires `admin` on a live key.
- `GET /v1/api-keys` — active and revoked keys in the key's own project,
  with metadata and display prefixes only, never secrets or hashes. Requires
  `admin`.
- `DELETE /v1/api-keys/:id` — revokes the key without deleting its audit row
  and returns `204`. Unknown, foreign-project and already-revoked ids are
  `404`. The key making the request cannot revoke itself
  (`400 cannot_revoke_current_key`). Requires `admin`.

## Open questions (resolve during v0.1)

- Batch send: single `to[]` covers most cases; dedicated `/v1/emails/batch`
  only if Invico needs it
- Attachments: `attachments: [{ "filename", "content_type", "content_base64" | "url" }]`
  — decide before first implementation pass
- Rate limits / quotas: single-tenant first — env-configured limits only
