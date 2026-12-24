# Migrating from Resend to herald

Herald's `/resend/*` compatibility layer (when running that build) and this
guide cover the same destination: point an existing Resend integration at a
herald instance you run, with only the base URL and API key changed. This
guide is the operator-side cut-over; it does not require code copied from
Resend — it describes herald's own public API shapes.

## 1. Import your domains

With a Resend API key (full-access keys can list domains) in the environment:

```sh
RESEND_API_KEY=re_... herald import resend <project-slug> --dry-run
RESEND_API_KEY=re_... herald import resend <project-slug>
```

This reads `GET https://api.resend.com/domains` and creates each domain in
the named herald project. Domains that already exist are skipped; names
herald cannot accept are reported and skipped. Imported domains start as
`pending` — verify them with `POST /v1/domains/:id/verify` after DNS below,
exactly as for a hand-created domain. For the `smtp` provider herald
generates a fresh DKIM keypair per imported domain; DNS records therefore
differ from your Resend ones and must be published fresh.

Audience/contacts are **not** imported by `herald import resend` (domains only): herald's audience layer shipped in v0.3 (contacts, topics, segments). Export
contacts from Resend and re-import them through `POST /v1/contacts/import`.

## 2. DNS cut-over

1. In herald, fetch `GET /v1/domains/:id/records` for each imported domain.
2. Publish herald's records (SPF include, DKIM, DMARC suggestion) alongside
   or instead of the Resend records. For `ses`, publish SES Easy DKIM CNAMEs
   as shown by `GET /v1/domains/:id/records` instructions and SES console.
3. `POST /v1/domains/:id/verify` until status is `verified`.
4. Only then switch sending: change the app's base URL and API key. Keep the
   Resend records in place during a dual-run if both services send from the
   same domain — both SPF includes can coexist, but remove Resend's once
   herald is the only sender.

## 3. Webhook re-pointing

Create webhook endpoints in herald (`POST /v1/webhook-endpoints`) with the
same event names your app consumes, and point your provider dashboard /
integration at herald. Herald signs with the Standard Webhooks scheme
(`webhook-id`, `webhook-timestamp`, `webhook-signature`); secrets are
returned once at creation. Run both endpoints during cut-over and dedupe on
`webhook-id` in your consumer.

## 4. Code changes

Replace the Resend base URL with `<herald-host>/resend` (compatibility
layer) or migrate calls to herald's `/v1` API per [api.md](api.md), and swap
the `re_…` key for a herald `hk_…` key with the scopes the app needs
(`send`, `read`, and `admin` for key management).

## 5. Compatibility coverage

The `/resend/*` surface covers emails (send, batch, get, reschedule, cancel,
receiving and attachment metadata), domains (CRUD and verify), templates
(CRUD, publish, duplicate), audiences and audience contacts, contacts
(with topic subscriptions and live segment filtering), broadcasts
(CRUD and send), API keys and webhooks. Shapes and the places where herald
maps onto its own model are documented in the "Resend compatibility"
section of [api.md](api.md); an automated conformance suite exercises every
`/resend/*` operation in CI. API keys remain herald `hk_` keys; dashboard
sessions are not accepted on `/resend/*`.
