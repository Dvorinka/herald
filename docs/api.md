# Herald API — v0.1 surface

Base URL: `https://<herald-host>/v1` · Auth: `Authorization: Bearer hk_...`

Conventions: JSON in/out · idempotency via `Idempotency-Key` header on POST ·
errors as `{ "error": { "code": "...", "message": "..." } }` · all timestamps
RFC 3339.

The machine-readable contract is [`api/openapi.yaml`](../api/openapi.yaml)
(OpenAPI 3.1). A running herald serves the same contract unauthenticated at
`/openapi.json`. It also carries the endpoints the dashboard needs beyond v0.1;
each operation says which with `x-herald-since: v0.1` or `proposed`. The
dashboard's TypeScript client is generated from it, never written by hand.
Like `/healthz` and `/readyz`, the dashboard itself is not an operation in
the spec (see below).

## Dashboard

The same binary serves the dashboard at `/` from the assets embedded at
build time (`web/dist`, via `web/webui.go`); the Docker image builds them
in. Extensionless `GET` paths (`/`, `/p/<project>/emails`, ...) answer
`index.html` so the SPA router owns deep links, hashed files under
`/assets/` are cached as immutable, and everything else is untouched:
`/v1/*`, `/resend/*`, `/healthz` and `/readyz` keep their JSON behaviour,
unknown API paths and missing asset files answer `404 not_found` in the
error shape above, and only `GET`/`HEAD` are served.

A binary built from a tree where the dashboard was never built
(`just web-build`, or the Docker build) serves a short notice page at `/`
instead of the app; the API under `/v1` works either way.

## Rate limits

Every authenticated `/v1` request spends one token from the API key's bucket
and one from the project's bucket (Postgres token buckets, refilled
continuously). Bucket sizes are requests per minute — both the sustained
rate and the burst — controlled by `HERALD_RATE_LIMIT_KEY_PER_MINUTE`
(default 600) and `HERALD_RATE_LIMIT_PROJECT_PER_MINUTE` (default 3000);
set either to `0` to disable that bucket. `/healthz` and `/readyz` are not
limited.

An empty bucket returns `429` with code `rate_limited` and a `Retry-After`
header (whole seconds until a token is available). A rejected request
consumes nothing from either bucket.
## Dashboard sessions (proposed v0.2)

The draft session contract in `api/openapi.yaml` has three operations:
`POST /v1/auth/bootstrap`, `POST /v1/auth/login` and `POST /v1/auth/logout`.
Bootstrap is the only user-creating call that can run without a session, and
only while the instance has no users. A fresh instance with no projects needs no
credential. When a v0.1 deployment already has a project, the call must carry
that project's admin API key as `Authorization: Bearer hk_...`; the first user
then becomes its owner. That keeps a public upgrade deployment from handing the
existing project to whoever reaches the setup form first. On an instance with
no users, `GET /v1/me` answers `401 bootstrap_required` rather than the
ordinary `401 unauthorized`, so the first-run UI knows to offer account
creation instead of login.

Successful bootstrap and login responses return the `GET /v1/me` shape and set
two cookies: `herald_session` (`HttpOnly`, `SameSite=Lax`) and `herald_csrf`
(`SameSite=Strict`, deliberately not `HttpOnly` so the same-origin dashboard can
read it). Both are `Secure` when herald is served over HTTPS. A
mutating session-authenticated call sends the CSRF cookie's value back in the
`X-Herald-CSRF` header, and herald accepts it only when it matches the CSRF
token bound to that session. Passwords are stored only as Argon2id hashes. The
login request already reserves `totp_code` for accounts with TOTP enabled;
TOTP enrollment and invite-management operations are separate proposed v0.2
slices.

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
  "scheduled_at": null,
  "attachments": [
    { "filename": "invoice.pdf", "content_type": "application/pdf", "content": "<base64>" }
  ]
}
```

Attachments: at most 10 per email, each decoding from base64 to at most
5 MiB and 10 MiB in total (`content_type` defaults to
`application/octet-stream`). `filename` must be a bare printable-ASCII name
(no path separators). Bytes are stored with the email row and sent as MIME
parts through the configured provider. `GET /v1/emails/:id` returns
attachment metadata (`filename`, `content_type`, `size_bytes`) only, never
the content. URL-fetched attachments are not supported.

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

Per-message `List-Unsubscribe` passes through verbatim to the provider handoff:
send it as a header, e.g. `"List-Unsubscribe": "<https://app.example/unsubscribe?u=42>"`
(RFC 2369 — a comma-separated list of `<absolute-uri>` values). The RFC 8058
one-click companion `"List-Unsubscribe-Post": "List-Unsubscribe=One"` passes
through the same way. Malformed values for either header are rejected with
`400 invalid_header`; herald never generates or rewrites them. Unsubscribes
arriving at those URLs are the caller's to handle until the v0.3 audience
layer owns them.

`Idempotency-Key` is unique per project for 24 hours. Comparison uses the
canonical effective payload rather than raw JSON bytes: recipient order,
recipient-address case and duplicate recipient entries do not matter; omitted
and empty `cc`, `bcc`, `headers` or `tags` are equivalent; empty `html`, `text`
or `reply_to` is the same as omitted. Repeating that payload returns the
original email id and its current status; no duplicate is created. A changed
effective payload returns `409 idempotency_conflict`.

### `POST /v1/emails/batch`

Up to 100 emails in one transaction, each item following the single-send
rules above:

```json
{
  "emails": [
    { "from": "…", "to": ["…"], "subject": "…", "text": "…", "idempotency_key": "…" },
    { "from": "…", "to": ["…"], "subject": "…", "html": "…" }
  ]
}
```

`202 Accepted` → `{ "data": [ … ] }` with one result per requested email, in
request order. A created (or idempotent-duplicate) item is
`{ "id": "em_…", "status": "queued" }`; a fully suppressed item reports
status `suppressed`, exactly as in single sends. A rejected item is
`{ "error": { "code": "…", "message": "…" } }` carrying the single-send
error code (`invalid_subject`, `idempotency_conflict`, …) and never blocks
its neighbours: valid items commit, invalid ones create nothing. Per-item
idempotency uses the item's `idempotency_key` field with the same
canonical-payload comparison as the header. An empty batch or one with more
than 100 items is rejected wholesale with `400 invalid_request`.

### `GET /v1/emails/:id`

The summary fields plus `reply_to`, `scheduled_at`, `sent_at`, `provider`,
`provider_message_id`, `headers` (name/value pairs, in order), `html`, `text`,
`template_id`/`template_version`/`variables` when the send used a template,
`attachments` metadata (filename, content type, size — never the content),
`bounce` (`{ type, smtp_code, diagnostic, suppressed }` or null),
`body_retention_days` (the project's outbound retention window at read time)
and `body_present` (`false` once the retention sweeper has nulled html and
text; metadata, recipients and events are kept), and
`recipients`: the envelope recipients herald holds for this email, each
`{ kind: "to" | "cc" | "bcc", address, status }` with a per-recipient status
(`queued` until the provider accepts the message, then `sent`, following
provider feedback to `delivered`, `bounced` or `complained`; `suppressed`
when the address was dropped before handoff). Addresses dropped as suppressed
at acceptance are not listed — the `email.suppressed` events returned by
`GET /v1/events?subject_id=` say which ones and why. `attempts` counts the
provider handoff attempts claimed so far, `idempotency_key` is the key the
send carried (null when none, or once it has expired), and `size_bytes` is
the stored body size (html + text + attachment sizes). `api_key_id` and
`api_key_name` name the API key that sent the email (the name resolves at
read time and survives revocation); both are null for dashboard-session
sends and for rows stored before the fields existed.

Status enum (the contract's `EmailStatus`): `scheduled`, `queued`, `sending`, `sent`, `delayed`, `delivered`, `bounced`, `complained`, `failed`, `suppressed`, `canceled`.

### `GET /v1/emails?limit=&cursor=&status=&tag=&to=&after=&before=&q=`

Cursor-paginated list, newest first. Filters combine with AND:

- `status` — exact lifecycle status
- `tag` — exact tag pair as `key=value` (the first `=` separates key and value)
- `to` — exact recipient mailbox in the To list, case-insensitive
- `after` / `before` — `created_at` bounds; `after` is inclusive, `before`
  exclusive. Each accepts an RFC 3339 timestamp or `YYYY-MM-DD`, which means
  UTC midnight.
- `q` — simple substring match over recipient, sender, subject or tag value

Malformed filters return `400` with code `invalid_filter`; an unknown cursor
returns `invalid_cursor`.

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

### `GET /v1/inbound/:id/raw`

Returns the stored RFC822 verbatim (`message/rfc822`).

### Inbound detail parts and attachment downloads

`GET /v1/inbound/:id` carries the message's MIME tree in `parts` (path,
content type, decoded size, depth, filename), walked from the stored raw
message at read time; when the sweeper has nulled the raw body the list is
empty and `raw_present` is false. The same read derives the first
`text/plain` and first `text/html` leaf bodies (transfer-decoded) into
`text` and `html`; each is empty when the message has no such part, the part
exceeds 2 MiB, or the raw body was swept. The same read derives `auth`
(spf/dkim/dmarc) from the stored message's `Authentication-Results`
header(s) — first verdict per method, `none` when absent or outside the
`pass|fail|softfail` vocabulary — and reports `none` across the board once
the raw body was swept.
`GET /v1/inbound/:id/attachments/:part` returns one attachment part — a
part carrying a filename, addressed by its tree path (e.g. `2`, `1.2`) —
transfer-decoded, with the part's content type and a `Content-Disposition`
naming the file. A path with no filename (or no such part) is a 404; a
swept raw body is `410 raw_expired`, as on the raw read.

### `GET /v1/inbound?limit=&cursor=`

List with parsed metadata (`from`, structured `to` and `cc` address lists,
`subject`, `date`, `message-id` on detail, envelope `recipients`, size) — not bodies.

## Events

### `GET /v1/events?subject_id=&limit=&cursor=`

Project-scoped event log, cursor-paginated. With `subject_id` events return
oldest first for that subject; without it they return newest first. The public
row carries `detail` and the verbatim `response` when one exists; webhook
payloads carry the full event fields, actor included (shape under Webhooks).
Each row also carries `actor_api_key_id`
and `actor_api_key_name`, or `actor_user_id` and `actor_user_name`, naming who
performed the action the event records: the identity is snapshotted onto the
event when it is written (email acceptance, suppression drops at acceptance
and scheduled-email cancellation), the names resolve at read time and survive
key revocation, and system events — worker claims and outcomes, provider
feedback — carry nulls rather than an identity derived from the subject.
Webhook payloads carry the same four actor fields in `data`; there the names
resolve when the delivery is queued, inside the event transaction, so a
later key or user rename does not rewrite a queued body.

## Stats

### `GET /v1/stats?range=24h|7d|30d`

Project-scoped sending outcomes aggregated from the immutable event log for the
dashboard overview. `24h` returns 24 UTC hourly buckets ending with the current
hour; `7d` and `30d` return UTC daily buckets ending with the current day. Each
count is distinct email subjects with that event in the bucket: `sent` counts
`email.sent`, while `delivered`, `bounced`, `complained`, `failed` and
`suppressed` count their matching outcome events. Repeated recipient-level
suppression events on one email therefore count once. `received` counts logical
`inbound.received` events in the whole range; exact and shifted duplicates do
not fire a second one. The response also carries the dashboard alert thresholds
(`bounce_rate: 0.02`, `complaint_rate: 0.001`).

## Suppressions

- `GET /v1/suppressions?type=bounce|complaint|manual&q=<substring>` — `q` matches the
  address or domain, case-insensitively, and combines with `type`
- `POST /v1/suppressions` — `{ "type"?, "address" | "domain", "reason", "notes"? }`;
  `type` defaults to `manual`
- `POST /v1/suppressions/import` — `{ "entries": [ { "type"?, "address" | "domain", "reason", "notes"? }, … ] }`,
  up to 1000 entries; returns `{ "created", "existing", "invalid": [{ "index", "code", "message" }] }`.
  Entries already suppressed are counted as `existing` and left unchanged, invalid entries are
  reported by index, and valid new entries are committed regardless, so an import can be retried safely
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

## Inbound addresses (v0.4)

Registered receiving addresses for a project. Three forms are stored
lowercase:

- a full address (`invoices@example.com`) — matches only itself
- a plus-addressing base (`invoices@example.com`) — also matches tagged
  plus forms (`invoices+acme@example.com`)
- a wildcard (`*@example.com`) — matches any address on the domain

- `POST /v1/inbound-addresses` — `{ "address" }`; the domain must be a
  receiving domain in the project, or creation answers
  `400 invalid_request`. Display-name forms, bare domains and values over
  320 characters are likewise rejected. A duplicate in the project answers
  `409 inbound_address_exists`
- `GET /v1/inbound-addresses` — every registered address, newest first
- `GET /v1/inbound-addresses/:id`
- `DELETE /v1/inbound-addresses/:id` — `204` on success

Recipient matching resolves exact address first, then plus-addressing base,
then wildcard. Reads need the `read` scope; creates and deletes need
`admin`. Routing rules that act on a match arrive in a later v0.4 slice.

## Contacts (v0.3)

- `GET /v1/contacts?cursor=<id>&limit=<n>&q=<substring>` — newest first, cursor-paged;
  `q` matches the email address case-insensitively. `?format=csv` instead returns every
  matching contact oldest-first as `text/csv` (`id,email_address,properties,created_at,updated_at`,
  with `properties` as its compact JSON form) for export
- `POST /v1/contacts` — `{ "email_address", "properties"? }`; `properties` must be a JSON
  object (default `{}`). A duplicate address in the project answers `409 contact_exists`
- `GET /v1/contacts/:id`
- `PATCH /v1/contacts/:id` — `{ "email_address"?, "properties"? }`; properties merge
  shallowly and a key set to `null` is removed
- `DELETE /v1/contacts/:id`
- `POST /v1/contacts/import` — either `{ "entries": [ { "email_address", "properties"? }, … ] }`
  (up to 1000, JSON) or a `text/csv` body whose header row contains an `email_address`
  column (every other non-empty column becomes a string property). Returns
  `{ "created", "existing", "invalid": [{ "index", "code", "message" }] }`; existing
  contacts are left unchanged and valid new entries commit regardless, so an import can
  be retried safely. For CSV uploads the index is the zero-based data-row number

Contacts are project-scoped and the address is normalized to its lowercase mailbox.
Reads need the `read` scope; writes and imports need `admin`. Every create/update/delete
writes a `contact.created` / `contact.updated` / `contact.deleted` event (with the
webhook fan-out that implies) in the same transaction as the change.

- `GET /v1/topics`, `POST /v1/topics`, `GET/PATCH/DELETE /v1/topics/:id` — subscription
  topics, names unique per project (`409 topic_exists`). Deleting a topic removes its
  subscription rows; contacts are kept
- `GET /v1/contacts/:id/subscriptions` — the contact's explicit per-topic states
  (`subscribed` / `unsubscribed`); a topic with no row is unset, which is neither
- `PUT /v1/contacts/:id/subscriptions/:topic_id` — `{ "status": "subscribed" | "unsubscribed" }`;
  idempotent, and an actual change writes `contact.subscribed` / `contact.unsubscribed`
- `GET /v1/segments`, `POST /v1/segments`, `GET/PATCH/DELETE /v1/segments/:id` — saved
  contact filters, names unique per project (`409 segment_exists`); reads carry the live
  `contact_count` the definition currently matches
- `POST /v1/segments/preview` — `{ "definition", "limit"? }` → `{ "count", "contacts" }`:
  evaluates an unsaved definition (the live count a filter builder shows)
- `GET /v1/segments/:id/contacts` — cursor-paged contacts matching the segment now

A segment definition is `{ "email_contains"?, "properties"?, "topic"?, "event"? }` and every
present condition must hold: `email_contains` is a case-insensitive address substring;
`properties` maps a key to exactly one of `{ "equals": <value> }` or
`{ "exists": true|false }`; `topic` is `{ "topic_id", "status" }` and matches only
contacts with an explicit subscription row in that state (an unsubscribe condition
never matches contacts that simply have no row); `event` is
`{ "type", "within_days"? }` and matches contacts with at least one such event —
directly on the contact (app events) or on an email sent to their address — where
bot-flagged opens/clicks never count. Unknown keys or operators answer
`400 invalid_request`. Segment/topic writes need `admin`; reads and previews need `read`.

- `GET /v1/broadcasts`, `POST /v1/broadcasts`, `GET /v1/broadcasts/:id` — a broadcast is
  `{ "name", "template_id", "from", "segment_id"?, "topic_id"?, "scheduled_at"? }`
  (at least one audience required). The `from` domain must be a verified, sending-enabled
  domain in the project, or creation answers `422 domain_not_verified`. When the segment
  currently matches more than twice the largest previous broadcast audience for that
  segment, the created broadcast carries a `warning` saying so. Reads carry live
  stats: recipients reached, suppressed, failed-to-render, queued/sent/delivered/
  bounced/complained counts from the ledger and email statuses, recipients now holding
  an unsubscribed row, and human (non-bot) opened/clicked event counts
- `POST /v1/broadcasts/:id/start|pause|resume|cancel` — `409 broadcast_state_conflict`
  when the action does not fit the current status. Pausing or canceling stops fan-out
  between batches; emails already queued still send

Broadcasts fan out in batches through the same send path as `POST /v1/emails`: suppressed
contacts are recorded without an email, each send renders the template's current version
with the contact's properties (plus `email`) as variables, and a contact missing a
variable is recorded as a failed send instead of blocking the batch. Broadcast emails
carry the tag `broadcast` set to the broadcast id and the `X-Herald-Broadcast-ID` header.
Fan-out runs in small batches on a one-second loop, so transactional sends are never
queued behind a whole broadcast. `broadcast.started` fires when fan-out begins (manual
start or the scheduled time) and `broadcast.completed` when the audience is exhausted.

- `POST /v1/contacts/:id/subscriptions/:topic_id/optin-request` — `{ "template_id", "from" }`;
  starts double opt-in: the subscription goes `pending` and a confirmation email renders the
  template with `email`, `topic`, and `confirm_url` variables. Re-requesting while pending
  re-sends; when already subscribed it answers `409 already_subscribed`

Public contact pages (no API key or session; the signed token in the path is the
credential, minted over the instance secret and expiring — confirmation 7 days,
preference links in mail 90 days). All need `HERALD_PUBLIC_URL` set on the instance:

- `GET /optin/confirm/:token` — confirms a double opt-in; sets the subscription to
  `subscribed` and writes `contact.subscribed`
- `GET /preferences/:token` / `POST /preferences/:token` — the hosted preference center:
  one checkbox per topic for that contact; saving writes subscribed/unsubscribed rows
  per topic (with events on change only)
- `POST /unsubscribe/:token` — the RFC 8058 one-click endpoint: with a broadcast's
  topic-scoped token it unsubscribes that topic, with a topic-less token every topic
- `GET /unsubscribe/:token` — redirects to the preference center for humans following
  the `List-Unsubscribe` link

Broadcast sends include `List-Unsubscribe` (one-click URL) and
`List-Unsubscribe-Post: List-Unsubscribe=One-Click` headers when `HERALD_PUBLIC_URL`
is set, plus an `unsubscribe_url` template variable; without it, no headers are added.

- `POST /v1/events` — `{ "name", "contact_id" | "email_address", "properties"? }` (send
  scope). Records an app event such as `user.signed_up` on the contact's timeline
  (identifying by email creates the contact on first sight and merges properties),
  then evaluates enabled triggers and answers `202 { "id", "contact_id", "triggered" }`.
  Names are dotted lowercase identifiers; herald's reserved system prefixes
  (`email.`, `inbound.`, `contact.`, `broadcast.`, `webhook.`, `domain.`) are rejected
- `GET /v1/triggers`, `POST /v1/triggers`, `GET/PATCH/DELETE /v1/triggers/:id` — rules of
  `{ "name", "event_name", "filter"?, "template_id", "from", "topic_id"?, "delay_seconds"?,
  "enabled"? }`; names unique per project. A rule fires when the event name matches and
  every `filter` entry equals the event property; with `topic_id` set the contact must be
  explicitly subscribed to that topic. Rendering uses contact properties overlaid by event
  properties (plus `email`); a render failure skips that send without failing the ingest.
  `delay_seconds` schedules the send instead of queueing it immediately
- `GET /v1/triggers/:id/firings` — cursor-paged emails the trigger has sent, newest first

## Tracking (v0.3, off by default)

- `GET /v1/settings/tracking` / `PATCH /v1/settings/tracking` — `{ "tracking_enabled": bool }`
  for the project (admin). Nothing is tracked until this is on and `HERALD_PUBLIC_URL`
  is set; the public URL doubles as the custom tracking domain when it points at this
  instance (CNAME it to the host and terminate TLS at your proxy — no extra config)
- When enabled, the outbound worker rewrites `http(s)` links in HTML mail through
  `/t/c/:token` (302 to the original URL) and appends a 1px open pixel (`/t/o/:token.gif`)
  at handoff time; the stored email keeps the sender's original HTML. A message opts out
  per-send with the `X-Herald-No-Track: 1` header (stripped before provider handoff)
- Hits write `email.opened` / `email.clicked` events with `data.bot` set from a
  user-agent heuristic (empty UA, or bot/crawler/scanner/preview/monitor markers):
  bot hits are flagged on the event, never silently dropped, and sophisticated
  prefetch that looks like a real client is counted as human. Tokens are signed
  and expire after 180 days

- `GET /v1/contacts/:id/timeline?cursor=<cursor>&limit=<n>` — the contact's unified
  timeline, newest first: contact-scoped events (app events, subscription changes,
  lifecycle) merged with emails sent to the contact's address (`kind` is `event` or
  `email`; email items carry sender/subject/current status). Cursor-paged with
  `next_cursor`; open an email item for its own event-by-event timeline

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

Payload: `{ "type", "occurred_at", "data": { "event_id", "subject_type",
"subject_id", "actor_api_key_id", "actor_api_key_name", "actor_user_id",
"actor_user_name", "fields" } }`. `fields` is the event's stored data object.
The actor fields name who performed the action the event records - the API
key or dashboard user behind the request that wrote it - with the name
resolved when the delivery was queued; all four are null for system events
(worker claims and outcomes, provider feedback, `webhook.test` and
`webhook.endpoint_disabled`).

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
with the v0.2 feedback ingestion paths.

## Domains

- `GET /v1/domains` — verified state per domain
- `POST /v1/domains` — `{ "name": "invico.org" }`; optional `provider` must match the instance's single v0.1 outbound provider; `region` names the SES region for setup instructions
- `GET /v1/domains/:id/records` — the DNS values herald can know locally, plus setup instructions for provider-managed records
- `POST /v1/domains/:id/verify` — re-check the DNS records herald can know locally
- `DELETE /v1/domains/:id` — remove the domain and its herald DKIM key material (admin scope); `204` on success. Past emails and events keep their history and the name can be registered again with a fresh key. While mail from the domain is still `scheduled`, `queued` or `sending`, the delete is refused with `409 domain_in_use` so in-flight mail does not lose its DKIM signature

For `smtp`, herald generates an RSA DKIM key, stores the private key encrypted, and signs before handoff. For `ses`, SES owns domain identity verification and Easy DKIM: create the domain identity with Easy DKIM and publish the three CNAME records shown by the SES console or control-plane API. herald uses only the SES SMTP interface in v0.1, cannot know those tokens, stores no DKIM key for the domain, and does not add its own DKIM signature before the SES handoff. A `verified` herald status means the locally knowable required records resolve; it does not prove the SES identity or Easy DKIM setup is complete.

## API keys

Keys are per-project bearer tokens. The plaintext is shown once — in the
create response or the `herald init` output — and herald stores only its
SHA-256 hash. Scopes are `send`, `read`, `inbound` and `admin`; `admin`
passes every scope check and is required for key management.

- `POST /v1/api-keys` — `{ "name", "scopes": ["send", "read"] }` → `201`
  with `key: "hk_..."` once. `name` must be non-blank and at most 120 characters;
  `scopes` must be non-empty and contain only the four documented values. Requires `admin`.
- `GET /v1/api-keys` — active and revoked keys in the key's own project,
  with metadata and display prefixes only, never secrets or hashes. Requires
  `admin`.
- `DELETE /v1/api-keys/:id` — revokes the key without deleting its audit row
  and returns `204`. Unknown, foreign-project and already-revoked ids are
  `404`. The key making the request cannot revoke itself
  (`400 cannot_revoke_current_key`). Requires `admin`.

## Resend compatibility (proposed v0.2)

`/resend/*` is a translation surface, not herald's native API. It accepts
Resend's public request and response shapes so an existing Resend
integration migrates by changing only the base URL and the key — herald
`hk_` keys go in `Authorization: Bearer` exactly like `re_` keys do on
Resend. Dashboard sessions are not accepted here.

Covered: `POST /resend/emails`, `GET /resend/emails`,
`GET /resend/emails/:email_id`, `POST /resend/emails/batch` (≤100),
`GET`/`POST /resend/domains`, `GET`/`DELETE /resend/domains/:domain_id`,
`POST /resend/domains/:domain_id/verify`, and `GET`/`POST`/`DELETE`
`/resend/api-keys(/:api_key_id)`. Everything else Resend exposes —
receiving/inbox endpoints, templates, contacts, segments, broadcasts,
automations, metrics, OAuth — is out of scope and returns `404`.

Differences an integrator should know:

- Errors use Resend's shape `{ "statusCode", "name", "message" }`; `name`
  is herald's stable error code (`not_found`, `unsupported_option`, …),
  not Resend's error names.
- `POST /resend/emails` answers `200 { "id" }` like Resend, not herald's
  `202`. `Idempotency-Key` keeps herald's canonical-payload semantics.
- List pagination matches Resend exactly: `after` takes the `id` of the
  last item (herald's cursor is the same value), `has_more` mirrors
  `next_cursor`, and `before` returns `400 unsupported_option` — herald
  pages forward only.
- Fields herald cannot honor are rejected `422 unsupported_option` rather
  than silently ignored: `template`, `attachments`, `topic_id`, multi-value
  `reply_to`, domain tracking options (`open_tracking`, `click_tracking`,
  `tls: enforced`, `custom_return_path`, `tracking_subdomain`,
  `capabilities.receiving`), `domain_id` on key creation, and `before` on
  the paginated email list.
- `tags` travel as Resend's `[{name, value}]` array and map onto herald's
  `key=value` tag map. `last_event` maps herald statuses onto Resend's
  event names (`delayed` → `delivery_delayed`, `sending` → `queued`;
  `clicked`/`opened` never occur without tracking).
- Domain `records` follow Resend's record shape with one herald
  extension: `record: "DMARC"`, since Resend has no DMARC record type.
  `capabilities.receiving` is always `disabled` — herald inbound is not
  bound to domain verification in v0.2.
- Timestamps are RFC 3339 (herald's convention), not Resend's
  `YYYY-MM-DD HH:MM:SS.ffffff+00` rendering; both are opaque strings to
  SDKs.
- `POST /resend/api-keys` returns the plaintext `hk_` key once as `token`.
  `permission: sending_access` maps to the `send` scope only;
  `full_access` maps to all four scopes.

## Provider feedback

Delivery status comes back two ways, both landing on the same
`email.delivered`, `email.delayed`, `email.bounced` and `email.complained`
events:

- **SES over SNS** — `POST /feedback/ses` is the HTTPS subscription target
  for the SES event topic (`HERALD_SES_SNS_TOPIC_ARN` names the accepted
  topic). It takes no API key: SNS `SignatureVersion` 1 and 2 signatures
  are verified against the certificate at `SigningCertURL`, only
  `*.amazonaws.com` hosts are fetched, and `SubscriptionConfirmation`
  messages are confirmed automatically. SES `Delivery`, `Bounce` and
  `Complaint` notifications map onto the events above; the email is matched
  by the RFC `Message-ID` in `mail.commonHeaders` (which herald sets to the
  email id), falling back to the provider message id.
- **DSNs through inbound** — a `multipart/report; report-type=delivery-status`
  message accepted by any inbound source is parsed for `Final-Recipient`,
  `Action`, `Status` and `Diagnostic-Code`, and the original `Message-ID`
  from the returned headers part finds the email. Non-DSN inbound is
  untouched.

Status only moves forward: a `delivered` email can still go `bounced` (a
late DSN), but `bounced`, `complained`, `failed`, `canceled` and
`suppressed` are terminal — later events are stored, never applied.
Recipient rows follow the same vocabulary.

Suppression follows ROADMAP §4.7: complaints and hard bounces suppress the
address immediately; a `block`-class bounce (policy rejections, provider
suppression lists) suppresses too; soft bounces suppress after
`HERALD_SOFT_BOUNCE_THRESHOLD` (default 3) inside 7 days.


## Templates (v0.2)

Stored subject/html/text with `{{variable}}` placeholders, versioned. A send
renders one version into the email row itself, so edits never rewrite sent
mail.

- `POST /v1/templates` — `{ "name", "subject", "html"?, "text"? }` → `201` at
  version 1. Requires `admin`, like other project configuration. `name` is
  unique per project (`409 template_exists`); at least one of `html`/`text`
  must be non-empty; each body part is at most 1 MiB. Placeholder syntax is
  validated at save time (`400 invalid_template`).
- `GET /v1/templates` — summaries (id, name, current version, subject,
  variable names), newest first. Requires `read`.
- `GET /v1/templates/:id` — the current version with content.
- `PATCH /v1/templates/:id` — `{ "subject"?, "html"?, "text"? }`; omitted
  fields inherit the current version, an empty `html`/`text` clears that
  part. Every update appends a new version; earlier versions are never
  rewritten. Requires `admin`.
- `GET /v1/templates/:id/versions` — every version, newest first, with
  content.
- `DELETE /v1/templates/:id` — deletes the template and its versions.
  Already-sent emails keep their rendered content and `template_id` /
  `template_version` snapshot. Requires `admin`.
- `POST /v1/templates/:id/preview` — `{ "variables"?, "version"? }` → the
  rendered subject/html/text. Creates no email. Requires `read`.
- `POST /v1/templates/:id/test-send` — `{ "from", "to", "cc"?, "bcc"?,
  "reply_to"?, "headers"?, "tags"?, "variables"?, "version"? }` → `202`.
  Renders and queues a real email through the normal send path, suppression
  checks included. Requires `send`.

Rendering: `{{name}}` and `{{ name }}` substitute a flat string variable;
in HTML bodies the double-brace form HTML-escapes the value and the
triple-brace form `{{{name}}}` inserts it raw, while the subject and text
body always insert the raw value. There are no loops, conditionals or
nested lookups. A literal `{{` in a body is rejected as malformed at save
time — there is no escaping syntax in v0.2. Every placeholder in the rendered parts must have a value —
extra variables are ignored, missing ones fail with `400
missing_variables` naming them. Variable names match
`[A-Za-z_][A-Za-z0-9_]*`, at most 100 entries.

Sending with a template — `POST /v1/emails` gains three optional fields:

- `template_id` — a template in this project. The template provides
  `html`/`text` (sending your own alongside is a `400`), and its subject
  unless you pass `subject`, which is itself rendered with `variables` and
  overrides the template subject.
- `template_version` — pin a version instead of the current one.
- `variables` — the values. Without `template_id` this is a `400`.

The email stores the rendered subject/body plus `template_id`, the resolved
`template_version` and the `variables`, visible on `GET /v1/emails/:id`.
Unknown template or version is a `404`; a variable value that puts a newline
in the rendered subject is a `400 invalid_subject`. Idempotency hashes the
client fields (`template_id`, `template_version`, `variables`) before
rendering, so an idempotent replay returns the original email even if the
template has since changed or been deleted.


### `POST /v1/emails/:id/cancel`

Cancels a still-`scheduled` email: `200` with `{ "id", "status": "canceled" }`
and an `email.canceled` event. Any other status returns
`409 email_not_cancellable`; an unknown or cross-project id returns
`404 not_found`. Requires the `send` scope.

## Open questions (resolve during v0.1)

- Batch send: single `to[]` covers most cases; dedicated `/v1/emails/batch`
  only if Invico needs it
- Attachments: `attachments: [{ "filename", "content_type", "content_base64" | "url" }]`
  — decide before first implementation pass
- Rate limits / quotas: single-tenant first — env-configured limits only

## Retention settings

`GET`/`PATCH /v1/settings/retention` (`admin` scope) read and change a project's body-retention windows: raw inbound MIME (default 90 days) and outbound html/text bodies (default 30 days), each 0-36500 days (`0` expires on the next sweep). A nightly sweeper in `herald serve` nulls expired bodies and keeps metadata, hashes, recipients and events; emails still `scheduled`/`queued`/`sending` are never nulled. A nulled raw message answers `410 raw_expired` from `GET /v1/inbound/:id/raw` and reprocess. The detail reads report the windows and what is still stored: `GET /v1/emails/:id` carries `body_retention_days`/`body_present` and `GET /v1/inbound/:id` carries `raw_retention_days`/`raw_present`, so clients can tell a swept body from one that was never there. New projects inherit `HERALD_RETENTION_INBOUND_DAYS`/`HERALD_RETENTION_OUTBOUND_DAYS` from `herald init`.
