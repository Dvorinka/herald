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
  "scheduled_at": null
}
```

`202 Accepted` → `{ "id": "em_...", "status": "queued" }`

### `GET /v1/emails/:id`

`{ "id", "status", "last_event", "created_at", "sent_at", ... }`

Status enum: `queued → sent → delivered | bounced | complained | failed`

### `GET /v1/emails?limit=&cursor=`

Cursor-paginated list, newest first.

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

### `GET /v1/inbound?limit=&cursor=`

List with parsed metadata (`from`, structured `to` and `cc` address lists,
`subject`, `date`, `message-id` on detail, envelope `recipients`, size) — not bodies.

## Suppressions

- `GET /v1/suppressions?type=bounce|complaint|manual`
- `POST /v1/suppressions` — `{ "address" | "domain", "reason", "notes" }`
- `DELETE /v1/suppressions/:id`

Suppression is checked on every send; suppressed recipients fail fast with
`email.suppressed` rather than reaching the provider.

## Webhooks (outbound)

- `POST /v1/webhook-endpoints` — `{ "url", "events": ["email.*"], "description" }`
  → returns `secret` once (used to verify `Herald-Signature`)
- `GET /v1/webhook-endpoints`, `DELETE /v1/webhook-endpoints/:id`
- `POST /v1/webhook-endpoints/:id/test` — fires a `webhook.test` event

Webhook URLs must be public HTTP(S) destinations at creation time and again on
every delivery attempt. Private, loopback, link-local, metadata-service and other
non-public addresses are refused, including DNS answers that change after the
endpoint is created. Operators who deliberately send hooks inside their own
network can allow exact hostnames, IPs or CIDRs with
`HERALD_WEBHOOK_PRIVATE_ALLOWLIST`.

Signature: Standard Webhooks scheme — `webhook-id`, `webhook-timestamp`,
`webhook-signature` headers, HMAC-SHA256 over `{id}.{timestamp}.{body}`.

Retries are immediate, then 5 s, 5 m, 30 m, 2 h, 5 h, 10 h and 10 h. An
endpoint that fails continuously for five days is disabled and herald records
`webhook.endpoint_disabled` once.

Events: `email.queued|sent|delivered|bounced|complained|failed`,
`inbound.received`, `inbound.stored`, `inbound.duplicate`, `webhook.test`,
`webhook.endpoint_disabled`.

## Domains

- `GET /v1/domains` — verified state per domain
- `POST /v1/domains` — `{ "name": "invico.org" }`
- `GET /v1/domains/:id/records` — the exact SPF/DKIM/DMARC values to publish
- `POST /v1/domains/:id/verify` — re-check DNS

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

## Open questions (resolve during v0.1)

- Batch send: single `to[]` covers most cases; dedicated `/v1/emails/batch`
  only if Invico needs it
- Attachments: `attachments: [{ "filename", "content_type", "content_base64" | "url" }]`
  — decide before first implementation pass
- Rate limits / quotas: single-tenant first — env-configured limits only
