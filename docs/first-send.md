# First send, end to end

> **Status note:** this is the operator walkthrough (written for v0.2, still accurate at v1.3; server-side resend is `POST /v1/emails/{id}/resend`). Dashboard-first setup needs no CLI `init` step - the first account gets its default workspace automatically. Every curl below was
> run against a local binary on a scratch database with a local SMTP sink; the
> one step that cannot be executed locally is real DNS verification of a real
> domain, and this guide says so where it happens instead of pretending.

From an empty machine to a sent email, using only this guide, the dashboard,
and the public API. You need: Docker (for Postgres), `curl`, and a domain you
control DNS for. No cloud credentials are needed to reach the last step but
one — a local SMTP sink stands in for your provider until you point herald at
a real one ([docs/transports.md](transports.md) covers SES and SMTP relays).

## 1. Start herald

```bash
git clone https://github.com/Dvorinka/herald.git && cd herald
cp .env.example .env            # then set HERALD_SECRET_KEY (next line)
openssl rand -base64 32         # paste into .env as HERALD_SECRET_KEY
just db                         # Postgres in Docker
just migrate                    # goose up
just init                   # optional API-first workspace ("default"); prints hk_live_... once
just dev                        # API on :8080 (HERALD_ADDR)
curl localhost:8080/readyz      # {"status":"ready"}
```

Keep the `hk_live_...` key `init` printed — it is shown once. Everything
below uses it as `$HERALD_KEY`:

```bash
export HERALD_KEY=hk_live_...   # the key from `just init`, admin scope
```

Prefer containers? `docker compose up --build` boots Postgres, a one-shot
migrate and the API; run `init` inside the api container
(`docker compose exec api /herald init acme`). The credential-free one-shot
proof is `just first-send` — it does steps 1–2 and a send against a Mailpit
sink for you ([docs/development.md](development.md#first-run)).

## 2. Add your sending domain

```bash
curl -s -X POST localhost:8080/v1/domains \
  -H "Authorization: Bearer $HERALD_KEY" -H 'Content-Type: application/json' \
  -d '{"name":"example.com"}'
```

The response is the domain with `status: "pending"`, herald-generated DKIM
values, and `records_required`. Ask for the records to publish:

```bash
curl -s localhost:8080/v1/domains/dom_.../records \
  -H "Authorization: Bearer $HERALD_KEY"
```

Publish every record exactly as returned (DKIM TXT, MX, SPF TXT, DMARC TXT)
at your DNS host. With the SES provider, DKIM is provider-managed instead:
herald stores no key and the response's `instructions` carry the AWS-side
steps — follow those in the SES console, then come back here.

## 3. Verify

```bash
curl -s -X POST localhost:8080/v1/domains/dom_.../verify \
  -H "Authorization: Bearer $HERALD_KEY"
```

herald looks the records up live. `records_found` counts what it can see;
when every required record resolves, `status` becomes `"verified"`. DNS
propagation is the only slow step in this guide and the only one herald
cannot hurry — re-run verify until it flips. The dashboard's Domains screen
shows the same state per record.

## 4. Send the first email

```bash
curl -s -X POST localhost:8080/v1/emails \
  -H "Authorization: Bearer $HERALD_KEY" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: welcome-1' \
  -d '{"from":"you@example.com","to":["someone@example.net"],
       "subject":"Hello from herald","text":"It arrived."}'
```

`202` with an `em_...` id means accepted and queued. Watch it land:

```bash
curl -s localhost:8080/v1/emails/em_... \
  -H "Authorization: Bearer $HERALD_KEY"   # status: queued -> sending -> sent
curl -s "localhost:8080/v1/events?subject_id=em_..." \
  -H "Authorization: Bearer $HERALD_KEY"   # email.queued, email.sent, ...
```

Retrying the send with the same `Idempotency-Key` returns the original email
instead of sending twice; the same key with a different body is a
`409 idempotency_conflict`.

## 5. Where to go next

- **Dashboard** — open `http://localhost:8080/` and sign in (bootstrap via
  `/v1/auth/bootstrap`, or keep using the API key). Emails, Inbound, Domains,
  Webhooks and Suppressions screens mirror every call above; each screen
  shows the exact curl it made.
- **Webhooks** — `POST /v1/webhook-endpoints` with `events: ["email.sent"]`
  gets a signed Standard Webhooks secret, shown once
  ([docs/api.md](api.md)).
- **A real provider** — set `HERALD_OUTBOUND_PROVIDER` (`ses` or `smtp`) per
  [docs/transports.md](transports.md); the steps above do not change.
- **Receiving** — push raw mail to `POST /v1/inbound`, or run herald as your
  MX ([docs/transports.md](transports.md)); stored before it is acknowledged,
  always retrievable at `GET /v1/inbound/{id}/raw`.

## What this proves, and what it does not

Executed locally for this guide: boot, `init`, domain create, records read,
send accepted, detail and event reads. Not executable locally: live DNS
verification against a real domain (step 3, needs your zone) and delivery to
a real mailbox (needs a real provider and a reachable recipient). The v0.2
exit criterion "a new operator goes from zero to verified domain + sent
email using only the docs and UI" (ROADMAP.md) stays unchecked until an
operator completes those two steps for real.
