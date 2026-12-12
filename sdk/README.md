# SDKs

Clients generated from the contract in `api/openapi.yaml` — the same spec the
dashboard and backend follow. No endpoint exists here that the spec lacks.
When the spec changes, regenerate `sdk/ts/src/schema.d.ts` in the same PR; CI
rejects a stale generated schema.

## TypeScript (`@herald/sdk`)

```bash
just sdk-generate   # regenerates sdk/ts/src/schema.d.ts from api/openapi.yaml
cd sdk/ts && pnpm install && pnpm test
```

```ts
import { Herald } from "@herald/sdk";

const herald = new Herald({ baseURL: "http://localhost:8080", apiKey: process.env.HERALD_API_KEY });
const { id } = await herald.sendEmail(
  { from: "hi@app.example", to: ["user@example.com"], subject: "Welcome", text: "…" },
  { idempotencyKey: "welcome-123" }, // honored as Idempotency-Key on POST /v1/emails
);
```

## Go

```go
import herald "github.com/Dvorinka/herald/sdk/go"

c := herald.New("http://localhost:8080", os.Getenv("HERALD_API_KEY"))
out, err := c.SendEmail(ctx, herald.SendEmailRequest{
    From: "hi@app.example", To: []string{"user@example.com"}, Subject: "Welcome", Text: "…",
}, "welcome-123")
```

Errors carry the spec's stable `code`, HTTP status and `request_id`
(`HeraldError` in TS, `*herald.Error` in Go).
