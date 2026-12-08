# Herald architecture

## Positioning

Herald is a **control plane, not an MTA**. It does not deliver mail itself —
it hands messages to a delivery provider (SES, SMTP relay, ...) and owns
everything around that: the API, inbound ingest, events, suppressions, and
webhooks.

This is deliberate. Running your own deliverability stack (IP warmup, PTR,
feedback loops, blocklist monitoring) is a full-time job. Providers already
solved it; Herald owns the part they don't give you — a clean API, durable
inbound, and first-party events you control.

## Clean-room policy

Herald is written from scratch. Designs are informed by existing projects;
**no code is copied**. API shapes may follow de-facto conventions because
APIs are not copyrightable — implementations must be original.

| Source | License | What we take |
|---|---|---|
| Resend | proprietary SaaS | API shape conventions (the de-facto standard) |
| Nightmail | MIT | Inbound raw-MIME webhook shape, Standard Webhooks signatures |
| CF Email Worker pattern | ours (Invico) | R2-first durability: store raw mail before acknowledging |
| useSend | AGPL-3.0 | Scope discipline — lean sender baseline. Reference only, no code |
| Plunk | AGPL-3.0 | v0.2+ roadmap reference only. No code |
| Reloop | Apache-2.0 + non-compete clause | BYO-SMTP-provider abstraction, `GET /messages/:id/raw` pattern. No code — their clause bans competing products |

Rules:

- Nothing is vendored from AGPL or clause-restricted sources.
- If code is ever contributed back from an AGPL project, the whole repo must
  move to AGPL — do not do this silently.
- Dependency choices stay permissive (MIT/Apache/BSD).

## Components (v0.1)

One Go service (`api`) + PostgreSQL. No message queue, no cache, no second
service — a `deliveries` outbox table drained by a worker goroutine is enough
at this scale. Upgrade path if throughput demands it: NATS or River.

```
client ──HTTPS──> api (Gin) ──> Postgres (goose migrations, pgx/v5)
                     │
                     ├─ outbound worker ──> provider adapter (ses | smtp)
                     ├─ webhook dispatcher ──> signed POSTs to endpoints
                     └─ inbound ingest ──> raw MIME store + event
```

Logging: `slog` JSON. Config: env vars (`.envrc`/direnv locally, compose in
dev). Migrations: goose, embedded.

## Outbound path

```
client -> POST /v1/emails
  -> validate + suppression check
  -> row in `emails` (status=queued)
  -> worker picks it up -> provider adapter
       ses:   AWS SigV4 -> email-smtp.<region>.amazonaws.com:587 STARTTLS
       smtp:  generic relay, STARTTLS (security: starttls | none)
  -> provider accepts -> status=sent
  -> provider event webhook -> status=delivered | bounced | complained
  -> every transition fans out to webhook endpoints (signed)
```

Per-domain provider selection (`emails.provider_id` -> domain default ->
global default) is modeled now, configurable in v0.2.

## Inbound path — the important one

No port 25 anywhere. Senders and providers push raw RFC822 to
`POST /v1/inbound`:

```
SES receipt rule -> S3 -> SNS -> Lambda ──┐
                                         ├─> POST /v1/inbound (HMAC auth)
CF Email Routing -> Worker -> R2 ────────┘        |
                                                  v
                                    persist raw MIME FIRST
                                    (DB bytea in v0.1, object storage later)
                                                  |
                                                  v
                              route by envelope recipient -> domain/project
                                                  |
                                                  v
                            emit `inbound.received` webhook + store metadata
```

**Durability rule:** the raw message is persisted before the endpoint returns
2xx. If downstream processing fails, the message is replayable — it is never
bounced back at the sender because herald was briefly unavailable. This is
the pattern that made the CF-worker intake in Invico more durable than the
hosted provider it replaced.

Any provider that can POST raw MIME works: SES+Lambda, Cloudflare Email
Worker, Mailgun Routes, Purelymail forward, or a 20-line script. The
contract is the product — herald doesn't care who pushes.

Inbound auth: per-project ingest token (`Authorization: Bearer` or
`X-Herald-Signature` HMAC). Tokens are shown once, stored hashed.

## Data model (sketch)

- `projects` — tenant boundary; owns domains, keys, endpoints
- `domains` — sending domains + published DNS records (SPF/DKIM/DMARC state)
- `api_keys` — hashed `hk_...` keys, scoped to a project
- `emails` — outbound messages + status + provider message id
- `inbound_messages` — raw MIME metadata + storage pointer + parsed headers
- `suppressions` — address/domain suppressions (bounce, complaint, manual)
- `webhook_endpoints` — URL + event filter + secret
- `webhook_deliveries` — attempt log, retries, last response
- `events` — unified event log everything else references

## Non-goals (v0.x)

- Own MTA / direct MX delivery — providers do the last mile
- Workflow/automation engine, visual campaign builder
- IMAP access, mailbox UI
- Multi-tenant SaaS billing — single-tenant deployment first; the `projects`
  table keeps the door open without building the house
