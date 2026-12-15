# SDKs

Clients for the contract in `api/openapi.yaml` — the same spec the dashboard
and backend follow. No endpoint exists here that the spec lacks. When the
spec changes, regenerate `sdk/ts/src/schema.d.ts` in the same PR; CI rejects
a stale generated schema. All three SDKs cover the same resource groups
(emails, inbound, domains, suppressions, webhooks, templates, contacts,
broadcasts, stats, search, audit log, SMS, push), support the
`Herald-Project` header and cursor pagination (`next_cursor`), and verify
Standard Webhooks signatures. Zero runtime dependencies in each.

## TypeScript (`@herald/sdk`)

```bash
just sdk-generate   # regenerates sdk/ts/src/schema.d.ts from api/openapi.yaml
cd sdk/ts && pnpm install && pnpm test
```

```ts
import { Herald, verifyWebhookSignature } from "@herald/sdk";

const herald = new Herald({
  baseURL: "http://localhost:8080",
  apiKey: process.env.HERALD_API_KEY,
  project: "acme", // optional; sent as Herald-Project
});
const { id } = await herald.emails.send(
  { from: "hi@app.example", to: ["user@example.com"], subject: "Welcome", text: "…" },
  { idempotencyKey: "welcome-123" }, // honored as Idempotency-Key on POST /v1/emails
);
const page = await herald.emails.list({ limit: "50" }); // page.next_cursor

// Webhook verification (WebCrypto; Node 20+, Edge, browsers):
await verifyWebhookSignature(secret, msgId, timestamp, rawBody, signatureHeader);
```

Flat legacy methods (`sendEmail`, `listEmails`, …) remain available.

## Go

```go
import herald "github.com/Dvorinka/herald/sdk/go"

c := herald.NewWithOptions("http://localhost:8080", os.Getenv("HERALD_API_KEY"), herald.WithProject("acme"))
out, err := c.SendEmail(ctx, herald.SendEmailRequest{
    From: "hi@app.example", To: []string{"user@example.com"}, Subject: "Welcome", Text: "…",
}, "welcome-123")

err = herald.VerifyWebhookSignature(secret, msgID, timestamp, body, sigHeader, 5*time.Minute)
```

`New(baseURL, apiKey)` stays backwards compatible; `WithProject` is the
optional project selector.

## Python (`herald-sdk`)

```bash
cd sdk/python && python3 -m unittest discover -s tests -v
```

```python
from herald_sdk import HeraldClient, verify_webhook_signature

client = HeraldClient("http://localhost:8080", api_key="hk_live_...", project="acme")
out = client.send_email(
    {"from": "hi@app.example", "to": ["user@example.com"], "subject": "Welcome", "text": "..."},
    idempotency_key="welcome-123",
)

verify_webhook_signature(secret, msg_id, timestamp, raw_body, signature_header, tolerance=300)
```

Clean-room, MIT, Python 3.10+ standard library only.

Errors carry the spec's stable `code`, HTTP status and `request_id`
(`HeraldError` in TS/Python, `*herald.Error` in Go).
