# Recipe: migrate off Resend

Point an existing Resend integration at a herald instance you run, with
only the base URL and API key changed. The full operator guide is
[Migrating from Resend](../../migrating-from-resend.md); the steps are:

**1. Import your domains** (dry-run first):

```sh
RESEND_API_KEY=re_... herald import resend <project-slug> --dry-run
RESEND_API_KEY=re_... herald import resend <project-slug>
```

Imported domains start `pending`. Audience/contacts are not imported.

**2. Cut DNS over.** Fetch `GET /v1/domains/:id/records` for each domain
and publish herald's records (for the `smtp` provider herald generates a
fresh DKIM keypair, so DNS records differ from your Resend ones and must
be published fresh), then `POST /v1/domains/:id/verify` until `verified`.
Only then switch the app's base URL and key; both SPF includes can
coexist during a dual-run.

**3. Re-point webhooks.** Create webhook endpoints in herald
(`POST /v1/webhook-endpoints`) with the event names your app consumes —
herald signs with the Standard Webhooks scheme
([verify a signature](verify-webhook-signature.md)) — run both during
cut-over, and dedupe on `webhook-id`.

**4. Swap the code's base URL and key**: `<herald-host>/resend` for the
compatibility layer, or herald's native `/v1` API per the
[API guide](../../api.md), with an `hk_…` key carrying the scopes the app
needs (`send`, `read`, `admin` for key management).
