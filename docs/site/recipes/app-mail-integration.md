# Production app mail integration (outbound + inbound)

Wire an application to Herald as its sole email platform using scoped API keys,
signed `inbound.received` webhooks, and lossless raw MIME retrieval.

## 1. Create scoped API keys

Keep credentials least-privilege by separating outbound sending from inbound
reading:

- Outbound sender key: `emails:send` (queues `POST /v1/emails`).
- Inbound reader key: `inbound:read` (reads `GET /v1/inbound/{id}`,
  `GET /v1/inbound/{id}/raw`, and `GET /v1/inbound/{id}/attachments/{part}`).
- Inbound pusher key (only if using `POST /v1/inbound` instead of built-in MX
  or a per-source `ins_` token): `inbound:write`.

## 2. Configure domains

- **Outbound domain** (for example `example.org`): add it with
  `sending: true`, publish SPF/DKIM/DMARC records, and verify it.
- **Inbound domain** (for example `in.example.org`): create it with
  `sending: false, receiving: true` when it only receives mail. With built-in
  MX enabled (`HERALD_SMTP_MX_ADDR` + `HERALD_SMTP_MX_DOMAIN`), publish the
  required `MX 10 <HERALD_SMTP_MX_DOMAIN>` record and run:

```sh
herald doctor mx --domain in.example.org
```

Without built-in MX, attach a managed `push` source (`ins_` token) or a
provider inbound source (SES, Postmark, Mailgun, SendGrid, IMAP, or JMAP) and
point `in.example.org` at that source.

## 3. Send outbound mail

Use `POST /v1/emails` with an `emails:send` key and an `Idempotency-Key` so
retries never send duplicates:

```sh
curl -sS https://herald.example.com/v1/emails \
  -H "Authorization: Bearer $HERALD_SEND_KEY" \
  -H "Idempotency-Key: inv-2026-0042" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "Billing <billing@example.org>",
    "to": ["customer@example.com"],
    "cc": ["audit@example.org"],
    "bcc": ["archive@example.org"],
    "reply_to": "replies@in.example.org",
    "message_id": "<inv-2026-0042@example.org>",
    "subject": "Invoice 2026-0042",
    "text": "Invoice attached.",
    "tags": { "kind": "invoice", "invoice_id": "2026-0042" },
    "attachments": [
      {
        "filename": "invoice.pdf",
        "content_type": "application/pdf",
        "content": "'"$(base64 -w0 invoice.pdf)"'"
      }
    ]
  }'
```

The `202` response echoes `id`, `status`, and the canonical `message_id`.
Replaying the same `Idempotency-Key` with the same body returns `200` with the
original email id; changing fields (including `message_id`) returns
`409 idempotency_conflict`. Reusing a `message_id` on a new request returns
`409 message_id_exists`.

## 4. Subscribe to `inbound.received`

Create a webhook endpoint subscribed to `["inbound.received"]` (optionally also
`["email.delivered", "email.bounced", "email.complained"]`).

Leave `inbound_include` empty (`[]`) in production. Verify the Standard
Webhooks signature (`webhook-id`, `webhook-timestamp`, `webhook-signature`)
over `{webhook-id}.{webhook-timestamp}.{raw_body}`, accepting any
space-delimited signature during rotation grace. See
[Verify a webhook signature](verify-webhook-signature.md) for Go, TypeScript,
and Python helpers.

## 5. Fetch lossless raw MIME and attachments

On `inbound.received`, read `data.subject_id` (the inbound id `in_...`) and
fetch with your `inbound:read` key:

- `GET /v1/inbound/{id}` - parsed metadata (`from`, `to`, `cc`, `recipients`,
  `subject`, `message_id`, `in_reply_to`, `reference_ids`, `replied_email_id`,
  `auth`, `verdicts`, `parts`, `headers`, `text`, `html`, `sha256`).
- `GET /v1/inbound/{id}/raw` - exact stored RFC 822 bytes
  (`Content-Type: message/rfc822`), byte-identical regardless of charset or
  size.
- `GET /v1/inbound/{id}/attachments/{part}` - transfer-decoded attachment bytes
  for any filename part listed in `parts`.

If an endpoint opts into `inbound_include: ["raw"]`, inline `data.raw` is
capped at 2 MiB (larger messages set `data.raw_truncated: true` and
`data.raw_size_bytes`), and non-UTF-8 raw messages set `data.raw_lossy: true`
alongside lossless `data.raw_base64`. Authenticated `GET /v1/inbound/{id}/raw`
avoids both payload bloat and JSON encoding edge cases.
