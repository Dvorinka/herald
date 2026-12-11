# Herald API — v0.1 surface

Base URL: `https://<herald-host>/v1` · Auth: `Authorization: Bearer hk_...`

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
  "scheduled_at": null,
  "attachments": [
    { "filename": "invoice.pdf", "content_type": "application/pdf", "content": "<base64>" }
  ]
}
```

Attachments: at most 10 per email, each resolving to at most 5 MiB and
10 MiB in total. Each attachment sends exactly one of `content` (base64) or
`url`; sending both or neither is `400 invalid_attachment`. `content_type`
defaults to `application/octet-stream` for base64 attachments. `filename`
must be a bare printable-ASCII name (no path separators). Bytes are stored
with the email row (in Postgres or the object store, see Body storage below)
and sent as MIME parts through the configured provider.
`GET /v1/emails/:id` returns attachment metadata (`filename`,
`content_type`, `size_bytes`) only, never the content or the source URL.

A `url` attachment is fetched once, at acceptance:

```json
{ "filename": "invoice.pdf", "url": "https://files.example.com/invoice.pdf" }
```

- http/https only, no credentials in the URL, at most 8192 characters,
  10 second timeout, at most 5 redirects. The same SSRF guard as webhook
  URLs applies (`internal/netguard`): hosts resolving to private, loopback,
  link-local or metadata addresses are blocked unless the operator
  allowlists them with `HERALD_WEBHOOK_PRIVATE_ALLOWLIST`, and every dial -
  redirects included - is revalidated. A blocked or invalid URL is
  `400 invalid_attachment_url`.
- An origin error (non-2xx, timeout, unreachable) is
  `502 attachment_fetch_failed` and creates no email, so the caller may
  retry the same `Idempotency-Key` once the origin recovers.
- The fetched bytes and size limits are the same as base64 attachments.
  When `content_type` is omitted it is taken from the origin response
  `Content-Type` header when that is a valid media type, otherwise
  `application/octet-stream`; an explicit `content_type` wins.
- Fetching happens at acceptance even for scheduled sends: the bytes are
  stored with the email and never refetched. An idempotent replay returns
  the original email without fetching, even if the origin URL is gone.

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

Status enum: `queued → sent → delivered | bounced | complained | failed`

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

### Body storage (operator setting, no API change)

Raw inbound bodies and outbound attachment bytes live either in Postgres
`bytea` (the default) or in an S3-compatible object store — AWS S3, Cloudflare
R2 or MinIO — selected with `HERALD_STORAGE=s3`, `HERALD_S3_BUCKET` and
credentials (`HERALD_S3_ACCESS_KEY_ID` / `HERALD_S3_SECRET_ACCESS_KEY`, falling
back to `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY`). Set
`HERALD_S3_ENDPOINT` for R2/MinIO/custom endpoints (path-style addressing),
`HERALD_S3_REGION` and `HERALD_S3_PREFIX` as needed; see `.env.example`.

With object storage on, new bodies are written to the store before their row
commits (the durability rule above is unchanged) and Postgres keeps only the
object key and hash. Reads verify the hash / size before returning bytes, and
`GET /v1/inbound/:id/raw` is byte-identical either way. Existing `bytea` rows
move over with `herald storage-migrate` (add `dry-run` to only count); each
row is verified, copied, then pointed at its object, so the tool is safe to
rerun and both storage modes can read a half-migrated database. A process
without object storage configured answers `503` for object-backed bodies.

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
with the v0.2 feedback ingestion paths.

## Domains

- `GET /v1/domains` — verified state per domain
- `POST /v1/domains` — `{ "name": "invico.org" }`; optional `provider` must match the instance's single v0.1 outbound provider; `region` names the SES region for setup instructions
- `GET /v1/domains/:id/records` — the DNS values herald can know locally, plus setup instructions for provider-managed records
- `POST /v1/domains/:id/verify` — re-check the DNS records herald can know locally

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

## Resend compatibility (v0.2)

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
  `202`. `Idempotency-Key` keeps herald's canonical-payload semantics; on
  `/emails/batch` the key is derived per message position, so a retried
  batch dedupes message-by-message. A batch validates every item before
  queueing any — one bad message rejects the whole request.
- List pagination matches Resend exactly: `after` takes the `id` of the
  last item (herald's cursor is the same value), `has_more` mirrors
  `next_cursor`, and `before` returns `400 unsupported_option` — herald
  pages forward only.
- Fields herald cannot honor are rejected `422 unsupported_option` rather
  than silently ignored: `template`, `topic_id`, multi-value
  `reply_to`, domain tracking options (`open_tracking`, `click_tracking`,
  `tls: enforced`, `custom_return_path`, `tracking_subdomain`,
  `capabilities.receiving`), and `domain_id` on key creation.
- `attachments` map onto herald's send attachments: Resend's `content`
  (base64) is herald's `content`, and Resend's `path` (an http/https URL)
  is herald's fetched `url` — fetched once at acceptance, SSRF-guarded and
  capped exactly like a `/v1` url attachment, then stored with the email.
  Exactly one of `content`/`path` per item, otherwise `400
  invalid_attachment`; herald's limits apply (10 per email, 5 MiB each,
  10 MiB total). `GET /resend/emails/:id` returns attachment metadata
  (`filename`, `content_type`, `size_bytes`) only, never bytes or the
  source URL.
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

## Open questions (resolve during v0.1)

- Batch send: single `to[]` covers most cases; dedicated `/v1/emails/batch`
  only if Invico needs it
- Attachments: `attachments: [{ "filename", "content_type", "content_base64" | "url" }]`
  — decide before first implementation pass
- Rate limits / quotas: single-tenant first — env-configured limits only
