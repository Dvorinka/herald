# Roadmap

## v0.1 — core pipeline (current)

The smallest thing that replaces a hosted email API for a real app.

- [ ] `POST /v1/emails` — send single + batch, idempotency keys
- [ ] `GET /v1/emails/:id` — status lookup
- [ ] Outbound adapters: `ses` (AWS SigV4) + `smtp` (STARTTLS)
- [ ] `POST /v1/inbound` — HMAC-authenticated raw RFC822 ingest
- [ ] `GET /v1/inbound/:id/raw` — retrieve stored raw message
- [ ] Suppression list enforced before every send
- [ ] Signed outbound webhooks (`email.*`, `inbound.*` events)
- [ ] Domain verification records (SPF / DKIM / DMARC)
- [ ] goose migrations, pgx/v5, single Go service + Postgres
- [ ] Dogfood: Invico inbound off Resend, outbound through herald

## v0.2 — platform basics

- [ ] Contacts, lists, basic segments
- [ ] Templates + campaign send
- [ ] Per-domain provider selection
- [ ] OpenAPI-generated TS client
- [ ] Minimal admin/dashboard UI (React)

## v0.3 — maybe later

- [ ] Own-MTA evaluation (KumoMTA as commodity delivery engine) — only if a
      real need appears; delivery stays on providers by default
- [ ] Scheduled sends, retry policies, per-message webhooks
- [ ] Multi-project API keys with scopes

## Non-goals

Deliberately out of scope — these are where email platforms go to die:

- Workflow / visual automation engine
- IMAP access or mailbox UI
- Multi-tenant SaaS billing / control plane
- Template marketplace, A-B testing, advanced analytics
