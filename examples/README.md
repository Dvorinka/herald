# Inbound pusher examples

These are the packaged pushers from
[docs/transports.md](../docs/transports.md#packaged-pushers-v04). They are
small on purpose: each one preserves raw mail outside herald first, posts
the exact RFC 822 bytes second, and fails in a way the sender or platform
retries when herald cannot store them.

| Example | Use when | Durability before herald |
|---|---|---|
| [cloudflare-email-worker](cloudflare-email-worker/) | Cloudflare Email Routing receives the domain | Cloudflare R2 object, then SMTP retry on failure |
| [ses-s3-lambda](ses-s3-lambda/) | Amazon SES receives the domain and writes to S3 | Amazon S3 object, then Lambda retry on failure |

Both support the two authenticated push shapes. The default is an `hk_`
API key with only the `inbound` scope (create it through `POST /v1/api-keys`
or the dashboard):

```http
POST /v1/inbound
Authorization: Bearer hk_...
Content-Type: application/json

{"raw":"<base64 RFC822>","recipients":["inbound@example.com"]}
```

The alternative is a managed `push` source's per-source `ins_` token
(shown once at creation or rotation), pushing the raw MIME with the
envelope recipient in a header:

```http
POST /v1/inbound-sources/{id}/push
Authorization: Bearer ins_...
Content-Type: message/rfc822
X-Herald-Rcpt-To: inbound@example.com

<raw RFC822 bytes>
```

Store either credential in the platform's secret store. Never put it in
the example source, `wrangler.toml`, Terraform, or a ticket.

Recipients stay inside the JSON array in API-key mode instead of a
comma-separated header, so an attacker-controlled recipient cannot split
or inject envelope recipients. Herald decodes the base64 body before
storage, so raw retrieval is still byte-identical. Herald commits the
bytes before it returns `202`. A duplicate retry returns the original
inbound id instead of firing the route again.

The SES example has two entry points: the SNS `Received` notification
(envelope recipients from the receipt) and an S3 `ObjectCreated` trigger
for buckets that already collect mail (recipients derived from the
message headers). If you need no Lambda, a native `ses` source receives
the SNS notification directly in herald — see
[docs/transports.md](../docs/transports.md#provider-a-providers-inbound-webhook-v04).
