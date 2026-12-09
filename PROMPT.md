# Herald — agent kickoff prompt

You are building **herald**, an open-source, self-hosted email platform.
This repo is `github.com/Dvorinka/herald`. Before writing any code, read
`README.md`, `docs/architecture.md`, `docs/api.md`, and `ROADMAP.md` in full —
they are the contract. This prompt is the mission brief; the docs are the spec.

## What herald is

An email platform with a fixed core and interchangeable transports. Clients
call a clean REST API to send mail and to receive raw RFC822 inbound mail.
Herald owns: API, persistence, suppressions, delivery events, and signed
outbound webhooks. How mail crosses the edge is the operator's choice
(`docs/transports.md`). In v0.1 mail comes in by HTTPS push (SES+Lambda,
Cloudflare Email Worker, Mailgun Routes — anything that can POST) and goes
out through SES or any SMTP relay. Later releases add herald's own MX on
port 25, SMTP submission, provider webhooks, IMAP polling, provider APIs and
direct delivery. Build v0.1 so those plug in without touching the core: one
inbound accept function every source calls, one provider interface every
outbound transport implements.

## Why it exists

Replacing Resend for a real production app (Invico). The evaluation already
happened — do not re-litigate provider choices. Design decisions are recorded
in `docs/architecture.md`, including the clean-room policy: **no code copied
from Resend, Plunk, useSend, Reloop, or Nightmail**. API shapes may follow
de-facto conventions; all implementations must be original. MIT license.

## Stack (locked)

- Go 1.2x + Gin, `slog` JSON logging, small packages, CGO-free
- PostgreSQL + goose (embedded migrations) + pgx/v5 (handwritten queries or
  sqlc — pick one, stay consistent)
- Docker Compose for dev (postgres + api only)
- justfile for tasks (`just dev`, `just test`, `just migrate`)
- `.envrc`/direnv for local config
- No frontend in v0.1 — API-first, dogfooded by an existing app

## First milestone — v0.1 core pipeline

Implement in this order, each step compiling and tested before the next:

1. **Skeleton** (done): module layout, config from env, slog, `GET /healthz`
   and `GET /readyz`, goose migration runner, a base migration with the
   tables every step shares (`projects`, `api_keys`, `events`), API-key auth
   middleware, `herald init`. Each step below adds its own tables in its own
   migration (`AGENTS.md`, "Parallel tracks").
2. **Send API**: `POST /v1/emails` (single; `to` array; idempotency key),
   `GET /v1/emails/:id`, `GET /v1/emails` — persist `queued`, return 202.
3. **Outbound worker**: outbox drain loop → provider interface with `ses`
   (AWS SigV4, STARTTLS :587) and `smtp` (generic STARTTLS) adapters →
   `sent`/`failed` transitions + events. The interface returns the
   provider's message id and classes every error as transient (retry with
   backoff) or permanent (`failed`); later providers implement the same one.
4. **Inbound ingest**: `POST /v1/inbound` (Bearer ingest token OR
   `message/rfc822` body + `X-Herald-Rcpt-To`), persist raw MIME **before**
   returning 202 (bytea column is fine for v0.1), parse minimal headers,
   emit `inbound.received` event. Put persist-then-acknowledge in one
   function the handler calls, not in the handler, so the SMTP and IMAP
   sources in later releases reuse it.
5. **Inbound read**: `GET /v1/inbound/:id/raw` (verbatim RFC822),
   `GET /v1/inbound` (metadata list).
6. **Suppressions**: `emails`/`inbound` tables + suppression check in the
   send path (fail fast with `email.suppressed`), CRUD endpoints.
7. **Outbound webhooks**: `webhook_endpoints` + `webhook_deliveries`,
   dispatcher with exponential backoff, Standard Webhooks signature headers
   (`webhook-id`, `webhook-timestamp`, `webhook-signature`, HMAC-SHA256).
8. **Domain records**: `domains` table + `GET /v1/domains/:id/records`
   returning SPF/DKIM/DMARC values to publish + `POST /:id/verify` DNS check.
9. **Auth**: `hk_...` keys (hashed at rest, shown once), Bearer middleware
   with scopes, per-project scoping and the `herald init` bootstrap exist
   since the skeleton. What remains is managing keys over the API, once the
   spec has those operations.

## Hard rules

- **No fakes**: every shipped endpoint works end-to-end or does not exist.
  No stub handlers, no TODO-shaped routes.
- **Durability**: inbound raw MIME persisted before 2xx. Outbound rows are
  the outbox — a crash mid-send must not lose a queued email.
- **Suppressions are mandatory**, not advisory: check before provider handoff.
- **Idempotency**: `Idempotency-Key` on `POST /v1/emails` — same key returns
  the same email, never a duplicate send.
- **Secrets**: env only, `.env` gitignored, never logged. DKIM private keys
  and webhook secrets are write-only after creation.
- **Small diffs**: ponytail discipline — stdlib first, no speculative
  abstraction, no framework-itis. If a dependency earns its place, justify
  it in the PR description.
- **Migrations are append-only** once merged — never edit a shipped goose file.

## Verification before "done"

- `go build ./...` clean, `go vet ./...` clean
- `go test ./...` green — unit tests for MIME parsing, signatures, idempotency;
  integration test for send→worker→adapter path with a stub SMTP server
  (e.g. a test-only listener, not a mock of our own code)
- `goose up` + `goose down` clean on a scratch database
- Manual smoke: `POST /v1/inbound` a real `.eml` file → `GET .../raw` returns
  it byte-identical; `POST /v1/emails` against the smtp adapter → message
  lands in a local sink

## Explicitly out of scope for v0.1

Dashboard/UI, contacts/campaigns, workflows, multi-tenant billing, scheduled
sends, attachments (design the column now, implement in v0.2), rate limiting
beyond a simple env-configured cap, and every transport beyond push, `ses` and
`smtp`. The SMTP listeners, IMAP polling, provider APIs and direct delivery
come later: keep the two seams above and build nothing for them.

## When stuck

Check `docs/api.md` "Open questions" — make the smallest reasonable decision,
note it in the PR description, move on. Do not expand scope to resolve
ambiguity.
