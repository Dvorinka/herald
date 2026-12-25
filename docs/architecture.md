# Herald architecture

## Positioning

Herald is **one core with interchangeable transports**. The core is the API,
durable inbound, the outbox, events, suppressions and webhooks. The
transports are how mail crosses the edge. Inbound can be an HTTPS push,
herald's own MX on port 25, a provider's webhook, or an IMAP mailbox.
Outbound can be SES, any SMTP relay, a provider's API, or herald delivering
directly. The operator chooses, per domain, and can use several at once. See
[transports.md](transports.md).

The defaults favour the least operational work, which means push in and a
provider out. Running your own deliverability stack (IP warm-up, PTR,
feedback loops, blocklist monitoring) is a real job, and providers already do
it. So direct delivery is an option with a preflight check, not the default.
Whichever transport carries the mail, herald owns the part providers don't
give you: a clean API, durable inbound, and first-party events you control.

## Clean-room policy

Herald is written from scratch. Designs are informed by existing projects;
**no code is copied**. API shapes may follow de-facto conventions because
APIs are not copyrightable — implementations must be original.

| Source | License | What we learned |
|---|---|---|
| Standard REST email conventions | industry norm | Clean JSON API shapes and idempotent sends |
| Standard Webhooks | open spec (MIT) | Signed webhook header format (`webhook-id`, `webhook-timestamp`, `webhook-signature`) |
| R2-first Cloudflare Email Worker pattern | original (MIT) | Store raw mail before acknowledging |
| Third-party mail platforms | reference only | Scope discipline, raw MIME retrieval, and per-domain provider routing concepts. Zero code copied or inspected |
| Cloudflare Email Routing / Email Service | proprietary platform | Inbound source (Worker push) and outbound provider. Integration only |
| Terraform Plugin Protocol v6 | open protocol specification | Clean-room `tfplugin6` gRPC provider server and wire codec in `integrations/terraform-provider-herald` |
| SMTP, SASL, DKIM, DMARC and Authentication-Results RFCs | open standards (IETF) | Clean-room `internal/mailproto` SMTP, SASL, DKIM, DMARC and Auth-Results implementations |

Rules:

- Nothing is vendored from AGPL or clause-restricted sources.
- If code is ever contributed back from an AGPL project, the whole repo must
  move to AGPL — do not do this silently.
- Dependency choices stay permissive (MIT/Apache/BSD/ISC) in every module,
  including nested integrations and development tooling. MPL-2.0 is not
  accepted.
- Core mail protocol primitives live in `internal/mailproto/` (SMTP, SASL,
  DKIM, DMARC, Authentication-Results); the standalone Terraform provider
  implements the protocol v6 gRPC server directly in its own `tfplugin6`
  package instead of depending on a framework.

## Components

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

Later transports are more goroutines in the same binary, not more services:
an SMTP listener for the MX and for submission (v0.2), an IMAP poller (v0.4),
and the `direct` delivery queue (v0.5). All of these ship today, alongside
the SMS senders and the Push channel behind the same event/suppression model. The loops can also run as their own
process — `herald worker` with `herald serve --no-worker` — for operators who
want the API and the workers scaled or restarted independently; claims use
`FOR UPDATE SKIP LOCKED`, so the split needs no extra coordination.

Logging: `slog` JSON. Config: env vars (`.envrc`/direnv locally, compose in
dev). Migrations: goose, embedded.

## Outbound path

```
client -> POST /v1/emails
  -> validate + suppression check
  -> row in `emails` (status=queued)
  -> worker picks it up -> provider adapter
       ses:   AWS SigV4 -> email-smtp.<region>.amazonaws.com:587 STARTTLS
       smtp:  generic relay, STARTTLS or implicit TLS (security: starttls | tls | none)
  -> provider accepts -> status=sent
  -> provider event webhook -> status=delivered | bounced | complained
  -> every transition fans out to webhook endpoints (signed)
```

Per-domain provider selection (`emails.provider_id` -> domain default ->
global default) is configurable over the API and dashboard (v0.2). Every provider type
implements the same interface (send, return the provider's id, class each
error as transient or permanent), so `http:*`, `cloudflare` and `direct`
(v0.5) slot in without touching the worker.

## Inbound path — the important one

Port 25 is optional. Senders and providers push raw RFC822 to
`POST /v1/inbound`; every other source reaches the same accept path:

```
SES receipt rule -> S3 -> SNS -> Lambda ──┐
                                         ├─> POST /v1/inbound (Bearer hk_ key)
CF Email Routing -> Worker -> R2 ────────┘        |
herald MX on :25 (v0.2) ──────────────────────────┤
provider webhook, IMAP poller (v0.4) ─────────────┤
                                                  v
                                    persist raw MIME FIRST
                                    (Postgres bytea by default, or S3-compatible object storage)
                                                  |
                                                  v
                  acknowledge: 202 · SMTP 250 · IMAP flag, only now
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
the durability pattern behind Herald's store-before-acknowledge intake.

Any provider that can POST raw MIME works: SES+Lambda, Cloudflare Email
Worker, Mailgun Routes, Purelymail forward, or a 20-line script. The
contract is the product — herald doesn't care who pushes, or whether the
mail came by push at all. Keep the persist-then-acknowledge logic in one
function that every source calls, so a new source never re-implements it.

Inbound auth in v0.1 is a per-project `hk_` API key with the `inbound` scope
(`Authorization: Bearer`). Keys are shown once and stored hashed. Reference
pushers live in [`examples/`](../examples/).

Dedupe is deliberately asymmetric. SHA-256 of the exact raw bytes is the safe
retry key. `Message-ID` is attacker-controlled, so it is never sufficient by
itself: a shifted copy dedupes only when the Message-ID and a fingerprint of
the end-to-end content (all non-transport headers plus the exact body) match.
That copy is still stored as a `duplicate` row and emits `inbound.duplicate`,
not a second logical `inbound.received`. Distinct content under the same
Message-ID is stored and processed as new mail. MIME rewrites the fingerprint
cannot prove equivalent fail open: they may double-fire, but they never suppress
the message.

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

## Not planned (v0.x)

The full list with reasons is in
[ROADMAP.md](../ROADMAP.md#not-planned-yet). In short:

- Workflow/automation engine, visual campaign builder
- Hosting mailboxes (an IMAP server, webmail). Reading from a mailbox over
  IMAP is an inbound source (v0.4); serving one is not planned
- Multi-tenant SaaS billing — single-tenant deployment first; the `projects`
  table keeps the door open without building the house
