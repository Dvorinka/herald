# Inbound pusher examples

These are the v0.1 reference pushers for `POST /v1/inbound`. They are small on
purpose: each one preserves raw mail outside herald first, posts the exact RFC
822 bytes second, and fails in a way the sender or platform retries when herald
cannot store them.

| Example | Use when | Durability before herald |
|---|---|---|
| [cloudflare-email-worker](cloudflare-email-worker/) | Cloudflare Email Routing receives the domain | Cloudflare R2 object, then SMTP retry on failure |
| [ses-s3-lambda](ses-s3-lambda/) | Amazon SES receives the domain | Amazon S3 object, then Lambda retry on failure |

Both need a herald API key with only the `inbound` scope. Create it through
`POST /v1/api-keys` or the dashboard and store it in the platform's secret
store. Never put the key in the example source, `wrangler.toml`, Terraform, or
a ticket.

The push contract is the same in both examples:

```http
POST /v1/inbound
Authorization: Bearer hk_...
Content-Type: application/json

{"raw":"<base64 RFC822>","recipients":["inbound@example.com"]}
```

Recipients stay inside the JSON array instead of a comma-separated header, so
an attacker-controlled recipient cannot split or inject envelope recipients.
Herald decodes the base64 body before storage, so raw retrieval is still
byte-identical. Herald commits the bytes before it returns `202`. A duplicate
retry returns the original inbound id instead of firing the route again.
