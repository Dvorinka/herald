# Herald API - current surface (v1.3)

Base URL: `https://<herald-host>/v1` · Auth: `Authorization: Bearer hk_live_...`
(or `hk_test_...` for test-mode keys, see below)

Conventions: JSON in/out · idempotency via `Idempotency-Key` header on POST ·
errors as `{ "error": { "code": "...", "message": "..." } }` · all timestamps
RFC 3339.

The machine-readable contract is [`api/openapi.yaml`](../api/openapi.yaml)
(OpenAPI 3.1). A running herald serves the same contract unauthenticated at
`/openapi.json`. It also carries the endpoints the dashboard needs; each operation says
when it shipped with `x-herald-since: v0.1` … `v1.0` (or the historical
`proposed` label on the first Resend-compat operations, all of which are
implemented — see §Resend compatibility below). Dashboard, auth/SSO,
organizations, audiences (v0.3), inbound routing/IMAP (v0.4), deliverability
(v0.5), SMS and server-side resend (`POST /v1/emails/{id}/resend`) are all
in the spec and the router. The
dashboard's TypeScript client is generated from it, never written by hand.
Like `/healthz` and `/readyz`, the dashboard itself is not an operation in
the spec (see below). What may and may not change in `/v1` within a major
version — additive-only changes, the 6-month deprecation rule, error-code
stability, and what is outside the guarantee — is
[api-stability.md](api-stability.md).

## Dashboard

The same binary serves the dashboard at `/` from the assets embedded at
build time (`web/dist`, via `web/webui.go`); the Docker image builds them
in. Extensionless `GET` paths (`/`, `/p/<project>/emails`, ...) answer
`index.html` so the SPA router owns deep links, hashed files under
`/assets/` are cached as immutable, and everything else is untouched:
`/v1/*`, `/resend/*`, `/healthz` and `/readyz` keep their JSON behaviour,
unknown API paths and missing asset files answer `404 not_found` in the
error shape above, and only `GET`/`HEAD` are served.

A binary built from a tree where the dashboard was never built
(`just web-build`, or the Docker build) serves a short notice page at `/`
instead of the app; the API under `/v1` works either way.

## Rate limits

Every authenticated `/v1` request spends one token from the API key's bucket
and one from the project's bucket (Postgres token buckets, refilled
continuously). Bucket sizes are requests per minute — both the sustained
rate and the burst — controlled by `HERALD_RATE_LIMIT_KEY_PER_MINUTE`
(default 600) and `HERALD_RATE_LIMIT_PROJECT_PER_MINUTE` (default 3000);
set either to `0` to disable that bucket. `/healthz` and `/readyz` are not
limited.

An empty bucket returns `429` with code `rate_limited` and a `Retry-After`
header (whole seconds until a token is available). A rejected request
consumes nothing from either bucket.

A project may override either size without an instance restart. Both calls
require `projects:admin` or legacy `admin`; API keys are confined to their
own project and sessions to target projects they administer, with an unknown
or inaccessible slug indistinguishable as `404 not_found`:

- `GET /v1/projects/{slug}/rate-limits` — the project's stored overrides.
  Each field is `null` when no override is stored (the instance default
  applies), `0` when that bucket is disabled for the project, or the
  positive per-minute size that replaces the instance default.
- `PUT /v1/projects/{slug}/rate-limits` — full replace of both overrides.
  Send `key_per_minute` and/or `project_per_minute` as a non-negative
  integer, or `null` (or omit the field) to clear that override back to the
  instance default. A negative value is `400 invalid_request`.

Overrides take effect on the next request; tokens already spent stay spent,
and a bucket that was empty under the old size simply refills at the new
rate. Session-authenticated calls spend from the user's (and resolved
project's) rate-limit bucket when enabled, and unauthenticated machine
callbacks (provider feedback webhooks, provider inbound, SMS callbacks, and
token push) share a per-client-IP rate limit configured by
`HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE` (default 1200, 0 disables).

## Dashboard sessions (v0.2)

The session contract in `api/openapi.yaml` has three operations:
`POST /v1/auth/bootstrap`, `POST /v1/auth/login` and `POST /v1/auth/logout`,
plus the TOTP enrollment, password and session operations described below.
Bootstrap is the only user-creating call that can run without a session, and
only while the instance has no users. A fresh instance with no projects needs no
credential; herald provisions the first account's personal project automatically.
When a v0.1 deployment already has a project, the call must carry
that project's legacy `admin` API key as `Authorization: Bearer hk_...`; the first user
then becomes its owner. That keeps a public upgrade deployment from handing the
existing project to whoever reaches the setup form first. On an instance with
no users, `GET /v1/me` answers `401 bootstrap_required` rather than the
ordinary `401 unauthorized`, so the first-run UI knows to offer account
creation instead of login.

A signed-in account is never tenantless. When `GET /v1/me` finds no project
memberships, herald provisions a personal project owned by that account before
answering: the dashboard always has a workspace, and the project is an ordinary
one that can be renamed and managed under Projects. The implicit project starts
without an API key; creating a key remains an explicit copy-once action. `GET
/v1/me` carries the stored `created_at` on the user and on each project, plus
each membership's stored `joined_at` (`project_memberships.created_at`).

Successful bootstrap and login responses return the `GET /v1/me` shape and set
two cookies: `herald_session` (`HttpOnly`, `SameSite=Lax`) and `herald_csrf`
(`SameSite=Strict`, deliberately not `HttpOnly` so the same-origin dashboard can
read it). Both are `Secure` when herald is served over HTTPS; because herald's
own listener is plain HTTP behind a TLS-terminating proxy, operators declare
that deployment with `HERALD_SECURE_COOKIES=true` rather than herald trusting
forwarded-proto headers implicitly. A
mutating session-authenticated call sends the CSRF cookie's value back in the
`X-Herald-CSRF` header, and herald accepts it only when it matches the CSRF
token bound to that session. Passwords are stored only as Argon2id hashes.

### SSO via OIDC (v1.0)

An operator may additionally configure instance-level SSO with
`HERALD_OIDC_ISSUER`, `HERALD_OIDC_CLIENT_ID` and
`HERALD_OIDC_CLIENT_SECRET` — all three together, or SSO stays disabled;
the secret is environment-only and never returned by any route. The issuer
must be HTTPS (plain HTTP only for a loopback issuer in dev). Register the
redirect URI `{HERALD_PUBLIC_URL}/v1/auth/oidc/callback` at the issuer
(with no public URL it is derived per request).

- `GET /v1/auth/oidc/config` — public, answers only `{enabled}` so the
  login page can show its "Sign in with SSO" button just when configured.
- `GET /v1/auth/oidc/login` — starts the authorization-code flow with
  PKCE (S256): redirects to the issuer with fresh `state`/`nonce` kept in
  short-lived HttpOnly cookies. `404 not_found` when SSO is disabled.
- `GET /v1/auth/oidc/callback` — exchanges the code, verifies the ID
  token against the issuer's JWKS (RS256 signature, issuer, audience,
  expiry, nonce), then starts the ordinary dashboard session and
  redirects to the validated `next` (or `/`). Linking matches on the
  token's **verified** email only (`email_verified` must be true): an
  existing user with that email signs in as themselves, otherwise a new
  user is created from the profile claims (name when present, no usable
  local password). Every failure — bad state, signature, issuer,
  audience, or unverified email — fails closed to
  `/login?error=oidc_failed` with no session, and the reason stays in the
  server log. SSO sign-in is not gated by local TOTP: the issuer is the
  factor. Sign-ins are logged as one structured `oidc sign-in` line
  (user id and peer IP): the audit catalog is project-scoped and a
  sign-in has no project yet, so there is no audit event row.

### Members and invites (v0.2)

Project membership is managed from a signed-in dashboard session only —
an API key is rejected with `403 forbidden` even when it carries the
admin scope. The project comes from the `Herald-Project` header (or the
user's only membership), like every other session call, and mutating
calls need the CSRF pair. Listing members is open to any member role;
everything else needs admin or owner, and granting or changing the
`owner` role is reserved to owners.

- `GET /v1/members` — members with id, name, email, role, `created_at`.
- `PATCH /v1/members/{userId}` `{role}` — change a role. You cannot
  change your own role (`400 cannot_change_own_role`); the last owner
  cannot be demoted (`409 last_owner`).
- `DELETE /v1/members/{userId}` — remove the membership (the account and
  its other projects are untouched). You cannot remove yourself
  (`400 cannot_remove_self`); the last owner cannot be removed.
- `POST /v1/invites` `{email, role}` — create a pending invite that
  expires after 7 days. The response carries the invite `token` once:
  only its SHA-256 hash is stored, so deliver it to the invitee outside
  this API. An email that is already a member answers
  `409 already_member`; a still-valid pending invite for the same email
  answers `409 invite_exists` (revoke it, or wait for it to expire —
  creating over an expired invite replaces it).
- `GET /v1/invites` — pending invites only; tokens are never returned.
- `DELETE /v1/invites/{id}` — revoke a pending invite (`204`), so its
  token stops working.
- `POST /v1/invites/accept` `{token, name?, password?}` — settle an
  invite. Unknown, accepted, revoked and expired tokens all answer the
  same `400 invalid_invite`. When the invite email has no account yet,
  `name` and `password` (the bootstrap rules) create one and the caller
  is signed in (`201`). When the account already exists, accept it
  signed in as that same user with CSRF (`200`); without that session
  the answer is `409 email_taken`, and a session for a different email
  is `403 invite_email_mismatch`.

Every change records an audit event in the project event log, in the
same transaction as the change: `member.invited`, `member.joined`,
`member.invite_revoked`, `member.role_changed`, `member.removed` —
email and role only, never a token.

The dashboard Settings screen has a Members tab over these calls:
the member list with per-row role selects and remove, the invite form
(which shows the token once), and the pending invites with revoke.
Non-admin members see the list and a note that invites are admin-only.

`GET /v1/me/preferences` and `PUT /v1/me/preferences` (v0.2) store the
signed-in user's personal dashboard preferences - a closed key set:
`theme` (`system` | `light` | `dark`), `density` (`comfortable` |
`compact`) and `timezone` (an IANA name such as `Europe/Prague`, or empty
for the browser's zone). They are session-cookie operations only (API keys
get `401`), `PUT` also needs the CSRF header, and `PUT` merges the fields
it is given - omitted fields keep their values - then returns the full
object. A user who has never set preferences reads the defaults (`system`,
`comfortable`, empty). The dashboard applies the server theme and time zone
on load and saves theme changes back here; `localStorage` remains only the
pre-paint cache.

`GET /v1/me/preferences` and `PUT /v1/me/preferences` (v0.2) store the
signed-in user's personal dashboard preferences - a closed key set:
`theme` (`system` | `light` | `dark`), `density` (`comfortable` |
`compact`) and `timezone` (an IANA name such as `Europe/Prague`, or empty
for the browser's zone). They are session-cookie operations only (API keys
get `401`), `PUT` also needs the CSRF header, and `PUT` merges the fields
it is given - omitted fields keep their values - then returns the full
object. A user who has never set preferences reads the defaults (`system`,
`comfortable`, empty). The dashboard applies the server theme, density and
time zone on load and saves theme and density changes back here; `density`
swaps the list row token (`compact` rows are 44 px against the 56 px default,
phones always comfortable) via a `data-density` attribute on the document.
`localStorage` remains only the pre-paint cache.

Optional authenticator-app TOTP is per user, managed from the signed-in
session (mutating calls need the CSRF header like logout):

- `POST /v1/me/totp` — starts enrollment: returns a base32 `secret` and its
  `otpauth_url` once and stores the secret sealed (pending) with
  `HERALD_SECRET_KEY`. `409 totp_enabled` when already on.
- `POST /v1/me/totp/confirm` — `{ "code" }` from the authenticator app.
  A wrong code is `400 invalid_totp_code` and enrollment stays pending;
  success enables TOTP, revokes every other live session (the current one
  stays signed in), appends an `auth.totp.enabled` audit record, and returns
  eight `recovery_codes` shown once (herald stores only their SHA-256 hashes).
- `POST /v1/me/totp/recovery-codes` — `{ "code" }` replaces the recovery
  codes, revokes every other live session (current one kept), records
  `auth.totp.recovery_codes_regenerated`, and returns new codes; old codes
  stop working.
- `DELETE /v1/me/totp` — `{ "code" }` turns TOTP off, revokes every other
  live session (current one kept), records `auth.totp.disabled`, and clears
  the secret and every recovery code. `204` on success.

Codes are RFC 6238 (SHA-1, 30-second steps, six digits, one step of skew);
a matched time-step code is consumed, so it cannot be replayed inside its
window. `GET /v1/me` reports `user.totp_enabled`. When TOTP is on, login
requires `totp_code` — a current authenticator code or one unused recovery
code — and a missing or wrong code returns the same
`401 invalid_credentials` as a wrong password.

The signed-in user's own password and sessions are managed the same way
(session + CSRF; API keys are never accepted):

- `GET /v1/me/sessions` — the user's live sessions, newest first, with the
  requesting session marked `current`. Each row also carries `ip_address`
  and `user_agent` recorded when that session signed in: the IP is the TCP
  peer herald accepted the sign-in from (a proxy's address when herald sits
  behind one; forwarded headers are never trusted for it), and the agent is
  the `User-Agent` header truncated to 512 characters. Both are `null` for
  sessions created before provenance was recorded. Tokens are never returned.
- `DELETE /v1/me/sessions/{sessionId}` — revokes one of the user's sessions
  (`404 not_found` for an unknown or other user's id). Revoking the current
  session also clears both cookies, like logout. `204` on success.
- `POST /v1/me/sessions/revoke-others` — revokes every live session except
  the current one and answers `{ "revoked": n }`.
- `PUT /v1/me/password` — `{ "current_password", "new_password" }`; a wrong
  current password is `401 invalid_current_password`, a new password outside
  12–1024 characters is `400 invalid_request`. On success every other
  session is revoked, so other devices must sign in again. `204`.

## Outbound

### `POST /v1/emails`

```json
{
  "from": "Invoices <billing@example.org>",
  "to": ["customer@example.com"],
  "subject": "Invoice INV-2026-014",
  "html": "<p>...</p>",
  "text": "...",
  "reply_to": "faktury@example.org",
  "message_id": "<inv-2026-0042-ab12cd@example.org>",
  "headers": { "In-Reply-To": "<...>" },
  "tags": { "invoice": "INV-2026-014" },
  "scheduled_at": null,
  "attachments": [
    { "filename": "invoice.pdf", "content_type": "application/pdf", "content": "<base64>" }
  ]
}
```

Attachments: at most 10 per email, each resolving to at most 5 MiB and
10 MiB in total. Each attachment sends exactly one of `content` (base64) or
`url`; sending both or neither is `400 invalid_attachment`. `content_type`
defaults to `application/octet-stream` for base64 attachments. `filename`
must be a bare printable UTF-8 name (no path separators or control characters);
non-ASCII names are encoded in MIME with RFC 2231. Bytes are stored
with the email row (in Postgres or the object store, see Body storage below)
and sent as MIME parts through the configured provider.
`GET /v1/emails/:id` returns attachment metadata (`filename`,
`content_type`, `size_bytes`) only, never the content or the source URL.

A `url` attachment is fetched once, at acceptance:

```json
{ "filename": "invoice.pdf", "url": "https://files.example.com/invoice.pdf" }
```

- http/https only, no credentials in the URL, at most 8192 characters,
  10 second timeout, at most 5 redirects. The same SSRF guard as webhook
  URLs applies (`internal/netguard`): hosts resolving to private, loopback,
  link-local or metadata addresses are blocked unless the operator
  allowlists them with `HERALD_WEBHOOK_PRIVATE_ALLOWLIST`, and every dial -
  redirects included - is revalidated. A blocked or invalid URL is
  `400 invalid_attachment_url`.
- An origin error (non-2xx, timeout, unreachable) is
  `502 attachment_fetch_failed` and creates no email, so the caller may
  retry the same `Idempotency-Key` once the origin recovers.
- The fetched bytes and size limits are the same as base64 attachments.
  When `content_type` is omitted it is taken from the origin response
  `Content-Type` header when that is a valid media type, otherwise
  `application/octet-stream`; an explicit `content_type` wins.
- Fetching happens at acceptance even for scheduled sends: the bytes are
  stored with the email and never refetched. An idempotent replay returns
  the original email without fetching, even if the origin URL is gone.

`202 Accepted` → `{ "id": "em_...", "status": "queued", "mode": "live", "message_id": "<em_...@example.com>" }`

`message_id` is optional in the request and must be a canonical RFC 5322
Message-ID in angle brackets (at most 512 characters). If omitted, herald
derives one from the email id and sender domain. Raw MIME includes this
header at handoff. Providers such as SES can rewrite it before delivery.
The send response and email detail expose the resolved `message_id`. Search
with `q` using the exact value, with or without angle brackets. Reusing the
same idempotency key with a different `message_id` returns
`409 idempotency_conflict`. A separate send reusing the same Message-ID
in the project returns `409 message_id_exists`. Outbound email lifecycle
events (acceptance, scheduling, handoff, delivery, failure and suppression)
include the email's `message_id` in their event data (webhook `data.fields`),
and delivery events keep the original email's `tags` for correlation. Keep
sensitive data out of tags.

When every recipient is already suppressed the email is still durably recorded,
but its initial status is `suppressed` and it never enters the outbox.

An idempotent retry returns `200 OK` with the original email id and its current
status.

At least one of `html` or `text` must be non-empty. Empty `html`, `text` or
`reply_to` values are treated as omitted. Custom headers may supplement but never
replace herald-controlled fields (`From`, `To`, `Cc`, `Bcc`, `Subject`, `Date`,
`Message-ID`, `Reply-To`, `MIME-Version`, `Content-Type`,
`Content-Transfer-Encoding`, `DKIM-Signature`).

With a live key, the `From` domain and every `Reply-To` domain must be a
verified, sending-enabled domain owned by the caller's project: an
unregistered or foreign domain is `422 domain_not_owned`, a pending or
failing domain is `422 domain_not_verified`, and a domain with `sending:
false` is `422 domain_sending_disabled`; refused sends create no email.
Test-mode keys stay sandbox-only and are exempt from the domain gate.

Per-message `List-Unsubscribe` passes through verbatim to the provider handoff:
send it as a header, e.g. `"List-Unsubscribe": "<https://app.example/unsubscribe?u=42>"`
(RFC 2369 — a comma-separated list of `<absolute-uri>` values). The RFC 8058
one-click companion `"List-Unsubscribe-Post": "List-Unsubscribe=One-Click"`
(RFC 8058; the legacy `List-Unsubscribe=One` is also accepted) passes
through the same way. Malformed values for either header are rejected with
`400 invalid_header`; herald never generates or rewrites them. Unsubscribes
arriving at those URLs are the caller's to handle until the v0.3 audience
layer owns them.

`Idempotency-Key` is unique per project for 24 hours and shares one namespace
across `POST /v1/emails`, `POST /resend/emails`, per-item `idempotency_key`
values on `POST /v1/emails/batch`, and the first item of
`POST /resend/emails/batch`. Comparison uses the canonical effective payload
rather than raw JSON bytes: recipient order, recipient-address case and
duplicate recipient entries do not matter; omitted and empty `cc`, `bcc`,
`headers` or `tags` are equivalent; empty `html`, `text` or `reply_to` is the
same as omitted. Repeating that payload returns the original email id and its
current status; no duplicate is created. A changed effective payload returns
`409 idempotency_conflict`.

### `POST /v1/emails/batch`

Up to 100 emails share one transaction. Each item accepts the single-send
fields including `message_id`. A duplicate Message-ID is a per-item
`message_id_exists` error. If new live rows exceed the remaining monthly
organization allowance the whole batch rolls back with
`429 org_quota_exceeded`. Replays and rejected items consume no slots.
The limit is a soft guardrail. Concurrent requests can see the same remaining
allowance. Broadcasts pause at the limit and can resume after the UTC month
changes or an administrator raises the limit.

```json
{
  "emails": [
    { "from": "…", "to": ["…"], "subject": "…", "text": "…", "idempotency_key": "…" },
    { "from": "…", "to": ["…"], "subject": "…", "html": "…" }
  ]
}
```

`202 Accepted` → `{ "data": [ … ] }` with one result per requested email, in
request order. A created (or idempotent-duplicate) item is
`{ "id": "em_…", "status": "queued", "message_id": "<em_…@example.org>" }`. A fully suppressed item reports
status `suppressed`, exactly as in single sends. A rejected item is
`{ "error": { "code": "…", "message": "…" } }` carrying the single-send
error code (`invalid_subject`, `idempotency_conflict`,
`domain_not_owned`, `domain_not_verified`, `domain_sending_disabled`, …)
and never blocks
its neighbours: valid items commit, invalid ones create nothing. Per-item
idempotency uses the item's `idempotency_key` field with the same
canonical-payload comparison as the header. An empty batch or one with more
than 100 items is rejected wholesale with `400 invalid_request`.

### `GET /v1/emails/:id`

The summary fields plus `reply_to`, `scheduled_at`, `sent_at`, `provider`,
`provider_message_id`, `headers` (name/value pairs, in order), `html`, `text`,
`template_id`/`template_version`/`variables` when the send used a template,
`updated_at` (when the email row last changed), `next_attempt_at` (the stored outbox due time for the next provider handoff, refreshed on each retryable failure), `last_error` (the stored provider handoff error from the most recent failed attempt; null until the worker first claims the email and cleared on a successful handoff),
`attachments` metadata (filename, content type, size — never the content),
`bounce` (`{ type, smtp_code, diagnostic, suppressed }` or null; derived at read time from the latest `email.bounced` event, `suppressed` when a bounce suppression names that recipient),
`body_retention_days` (the project's outbound retention window at read time)
and `body_present` (`false` once the retention sweeper has nulled html and
text; metadata, recipients and events are kept), and
`recipients`: the envelope recipients herald holds for this email, each
`{ kind: "to" | "cc" | "bcc", address, status }` with a per-recipient status
(`queued` until the provider accepts the message, then `sent`, following
provider feedback to `delivered`, `bounced` or `complained`; `suppressed`
when the address was dropped before handoff). Addresses dropped as suppressed
at acceptance are not listed — the `email.suppressed` events returned by
`GET /v1/events?subject_id=` say which ones and why. `attempts` counts the
provider handoff attempts claimed so far, `idempotency_key` is the key the
send carried (null when none, or once it has expired), and `size_bytes` is
the stored body size (html + text + attachment sizes). `api_key_id` and
`api_key_name` name the API key that sent the email (the name resolves at
read time and survives revocation); both are null for dashboard-session
sends and for rows stored before the fields existed.

Status enum (the contract's `EmailStatus`): `scheduled`, `queued`, `sending`,
`sent`, `delayed`, `delivered`, `bounced`, `complained`, `failed`,
`suppressed`, `canceled`, `test` (`test` is test-mode sends only; terminal,
never delivered). Every email also carries `mode`: `live` or `test`.

### `GET /v1/emails?limit=&cursor=&status=&tag=&to=&from=&domain=&after=&before=&q=&provider=&api_key_id=&subject=&id=`

Cursor-paginated list, newest first. Filters combine with AND:

- `status` — exact lifecycle status, or `in_flight` for the group
  `scheduled` + `queued` + `sending` (accepted but not yet handed off;
  `delayed` is its own status)
- `tag` — exact tag pair as `key=value` (the first `=` separates key and value)
- `to` — exact recipient mailbox in the To list, case-insensitive
- `from` — exact sender mailbox, case-insensitive; a display name on the
  stored From is ignored
- `domain` — exact sender domain (the part after `@` in the sender mailbox),
  case-insensitive
- `after` / `before` — `created_at` bounds; `after` is inclusive, `before`
  exclusive. Each accepts an RFC 3339 timestamp or `YYYY-MM-DD`, which means
  UTC midnight.
- `q` — simple substring match over recipient, sender, subject, tag value, herald id or provider message id
- `provider` — exact provider recorded at handoff (`ses`, `smtp`), case-insensitive;
  queued and scheduled emails have no provider yet and do not match
- `api_key_id` — exact API key id (`ak_...`) that accepted the email; session
  sends and rows created before key attribution do not match
- `subject` — case-insensitive substring match on the subject
- `id` — exact email id
- `mode` — `live` or `test`. Omitted means live mail only; `mode=test` is the
  sandbox inbox (email accepted with a test-mode key). Any other value is
  `400 invalid_filter`, like the other filters.

Malformed filters return `400` with code `invalid_filter`; an unknown cursor
returns `invalid_cursor`. In the dashboard these filters are one query string
(`status:bounced domain:mail.acme.test`, quotes for values with spaces): each
token is the param of the same name and the remaining words are `q`.

The response also carries `status_counts`: per-status counts for the status
facets, respecting every filter except `status` and `cursor`. Counts are exact
up to 10,000; `10001` means "10,000 or more".

### Test-mode keys

Mint one with `POST /v1/api-keys` and `"mode": "test"`; the key starts
`hk_test_...` and its record carries `"mode": "test"` (live keys carry
`"mode": "live"`). A send with a test-mode key is validated,
suppression-checked, persisted and idempotency-recorded exactly like a live
send, and the `202` response is `{ "id", "status": "test", "mode": "test" }`.
The email records one `email.test` event (plus `email.suppressed` for dropped
recipients) and is **never handed to a provider** — the worker never claims
it, and a future `scheduled_at` does not queue it either. If every recipient
is suppressed the status is `suppressed` instead, with `mode` still `test`.
Sandbox mail is read with `GET /v1/emails?mode=test`; the default list and
`mode=live` exclude it, while `GET /v1/emails/:id` returns it with its mode.
The dashboard's Live/Test topbar switch selects between the two lists
(`?mode=test` in the page URL, a hatched band under the topbar while active),
and its Sandbox screen is the `mode=test` inbox: the list on the left, the
rendered message and headers on the right, with *Open as email* for the full
timeline.

`POST /v1/emails/clear-sandbox` empties the sandbox: it hard-deletes this
project's test-mode emails (including fully suppressed test sends) with their
recipients, idempotency records and attachment rows, and in object-storage
mode their stored attachment objects too, and answers `{ "deleted": <count> }`
(`0` when the sandbox is already empty). Live email is untouched, and the
event log rows (`email.test` and friends) are deliberately kept — events are
the immutable audit log, and webhook deliveries already fanned out from them
stay as delivered. Because an idempotency record goes with its email,
reusing the same `Idempotency-Key` after a clear creates a fresh sandbox
email. The Sandbox screen's *Clear sandbox* action is this call, behind a
confirmation. It requires the `admin` scope of a live key.

Test-mode keys keep their scopes for sending and reading, but they cannot
manage API keys, push inbound mail, clear the sandbox, or dispatch live
SMS/push traffic (SMS send, resend, batch, sender probe, carrier lookup and
broadcast create/send; push send and sender probe): all answer `403 test_mode_forbidden`, so a
sandbox credential cannot mint a live key, inject mail into the live inbound
log, or trigger real SMS/push handoffs. Test-mode OTP challenges over email,
SMS and voice still work and return `test_code` without sending.

### Sandbox simulation (`POST /v1/sandbox/simulate`, v1.5)

Records a test-mode email and simulated provider-style events without calling
a provider, writing a suppression or consuming an organization quota. The
body is `{ "outcome": "delivered" | "delayed" | "bounced" | "complained" |
"failed" | "suppressed", "from"?, "to"?, "subject"?, "html"?, "text"? }`:
`from` defaults to `Sandbox <sandbox@herald.test>`, `to` to
`[<outcome>@herald.test]` (at most 50 recipients), `subject` to
`Sandbox simulation: <outcome>`, and a missing body becomes a short simulated
text body. Requires the `emails:send` scope (a test-mode key with that scope
may call it too).

The email is stored with `mode: "test"` and the outcome as its terminal
status, and its recipient rows carry that status. The event log records
`email.test` first, then the events a real lifecycle would produce: `sent` +
`delivered` for `delivered`, `sent` + `delayed` for `delayed`, `sent` +
`bounced` for `bounced`, `sent` + `delivered` + `complained` for `complained`,
`failed` for `failed`, and `suppressed` for `suppressed`. Every simulated
event, including `email.test`, carries `data.simulated: true` and
`data.outcome: "<outcome>"`; webhook endpoints and trigger rules matching those
event types fan out normally, so integrations can be tested end-to-end in the
sandbox. Bounced/complained simulations never add suppression rows, and the
outbox worker never claims a simulated email. The response is `201` with
`{ "id", "status", "mode", "outcome", "events": [{ "type", "detail",
"created_at" }] }` (all events for the new email, oldest first). The Sandbox
screen puts this behind its *Simulate an outcome* form, and
`POST /v1/emails/clear-sandbox` removes the resulting emails while keeping the
event log.

## Inbound

### `POST /v1/inbound`

Authenticated push of a raw message. Two accepted shapes:

- `Content-Type: message/rfc822` — raw MIME body, recipients in
  `X-Herald-Rcpt-To` header (comma-separated envelope recipients)
- `application/json` — `{ "raw": "<base64 RFC822>", "recipients": ["a@b.c"] }`

Auth: `Authorization: Bearer hk_...` with the `inbound` scope (per-project,
shown once). Reference pushers live in [`examples/`](../examples/).

`202 Accepted` → `{ "id": "in_...", "duplicate": false }`. Raw MIME is persisted
**before** this response — durability rule from architecture.md. Byte-identical
retries are deduplicated by SHA-256 and return the existing id. A transport-shifted
copy is stored as a duplicate row only when its Message-ID and end-to-end content
fingerprint (non-transport headers plus exact body bytes) both match; the response
then carries the copy's `id`, `duplicate: true`, and `duplicate_of` for the canonical
message. Distinct content under the same Message-ID is accepted and processed as new mail.

Messages are limited to 40 MiB by default. Operators can tune the byte limit
with `HERALD_INBOUND_MAX_BYTES`. A push accepts at most 100 envelope recipients.

When every recipient domain is registered in the project with receiving
disabled (see Domains), the push is refused
`403 domain_receiving_disabled` before anything is stored; the pusher
retains the message and can retry it after the operator re-enables
receiving. A message with at least one recipient outside a disabled domain
is stored normally.

### `GET /v1/inbound/:id`

Inbound list (`GET /v1/inbound`) and detail (`GET /v1/inbound/:id`) carry the stored `source` transport (`push` for `POST /v1/inbound`).

Detail: the summary fields plus `message_id`, `in_reply_to`, parsed `reference_ids`, `replied_email_id` (the outbound email linked by threading, else `null`), `processed_at`
(when the parser finished structuring the message; null until processed,
and duplicates are never processed), `duplicate_of`
(the canonical message for a stored shifted copy, else `null`), `sha256`,
`source` (the transport that accepted the message, `push` for HTTPS push),
`pusher_api_key_id` and its read-time resolved `pusher_api_key_name` (the
key that pushed the message; `null` for a dashboard-session push, a
transport without a key identity, or a row stored before the field
existed), and `pusher_ip` (the TCP peer herald accepted the push from —
behind a proxy, the proxy's address; forwarded headers are never trusted
for it, and it is `null` for non-HTTP transports and older rows). A
byte-identical retry returns the existing row, so the first pusher stands.
Detail also carries
auth results, all parsed `headers`, and `parts` — the MIME tree derived
from the stored raw bytes on every read. Each part carries `path`
(`""` for the root, `1.1` for the second child of the first), `content_type`,
`charset` (the Content-Type charset parameter, else `null`), `filename`,
`size_bytes`, `depth` and `error` (why that part failed to parse — for
example invalid base64 — else `null`). A part error marks the tree; it does
not change the message's own status. The same read derives the first
`text/plain` and first `text/html` leaf bodies (transfer-decoded) into
`text` and `html`; each is empty when the message has no such part, the part
exceeds 2 MiB, or the raw body was swept. The same read derives `auth`
(spf/dkim/dmarc) from the stored message's `Authentication-Results`
header(s) — first verdict per method, `none` when absent or outside the
`pass|fail|softfail` vocabulary — and reports `none` across the board once
the raw body was swept. When the message failed to parse, `error`
(`{ code: "parse_failed", message, part }`) names the first part in the
tree that failed to decode in `part`, derived at read time from the same
walk; `part` is null when no part carries an error or the raw body was
swept.

### `GET /v1/emails/:id/attachments/:index`

Returns one stored outbound attachment's bytes at its zero-based `index`
from the detail read's `attachments` list (each entry carries its own
`index`), with the stored content type and a `Content-Disposition` naming
the file — the outbound mirror of the inbound attachment download below.
An unknown or foreign email, or an out-of-range or malformed index, is a
`404`. If attachment expiration is enabled, expired files return
`410 attachment_purged`. The original filename and size stay in the detail
response. Printable UTF-8 filenames use RFC 2231 encoding in MIME.

### `GET /v1/inbound/:id/raw`

Returns the stored RFC822 verbatim (`message/rfc822`).

### `GET /v1/inbound/:id/attachments/:part`

Returns one attachment part of the stored message, transfer-decoded, with
the part's content type and a `Content-Disposition` naming the file. The
part is addressed by its MIME-tree path from the detail read's `parts`
list (e.g. `2`, `1.2`), and only a part carrying a filename is
downloadable: any other path is a `404`. Leaf `size_bytes` in the tree
counts transfer-decoded bytes, so an attachment's listed size is the size
of what this endpoint returns. A raw body the retention sweeper has
removed answers `410 raw_expired`, as on the raw read.

### Body storage (operator setting, no API change)

Raw inbound bodies and outbound attachment bytes live either in Postgres
`bytea` (the default) or in an S3-compatible object store — AWS S3, Cloudflare
R2 or MinIO — selected with `HERALD_STORAGE=s3`, `HERALD_S3_BUCKET` and
credentials (`HERALD_S3_ACCESS_KEY_ID` / `HERALD_S3_SECRET_ACCESS_KEY`, falling
back to `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY`). Set
`HERALD_S3_ENDPOINT` for R2/MinIO/custom endpoints (path-style addressing),
`HERALD_S3_REGION` and `HERALD_S3_PREFIX` as needed; see `.env.example`.

With object storage on, new bodies are written to the store before their row
commits (the durability rule above is unchanged) and Postgres keeps only the
object key and hash. Reads verify the hash / size before returning bytes, and
`GET /v1/inbound/:id/raw` is byte-identical either way. Existing `bytea` rows
move over with `herald storage-migrate dry-run` then `herald storage-migrate --yes`; each
row is verified, copied, then pointed at its object, so the tool is safe to
rerun and both storage modes can read a half-migrated database. A process
without object storage configured answers `503` for object-backed bodies.
Best-effort object deletes (create rollback, sandbox clear, retention
sweep) can fail silently and leave an object no row references;
`herald storage-gc dry-run` lists candidates, then `herald storage-gc --yes` lists the bucket, reads the referenced keys from
Postgres, and deletes unreferenced objects older than `--grace` (default
`24h`, covering a create that stored its object before committing its row).
Add `dry-run` to only count candidates; the tool is safe to rerun.

To go back, `herald storage-migrate reverse dry-run` then `herald storage-migrate reverse --yes`
fetches each object, verifies it the same way, writes the bytes back to the
`bytea` column, clears the pointer, and only then deletes the object; a
missing or corrupt object is skipped and left object-backed (reported in the
skipped count), and a crash can at worst orphan an object at its
deterministic key, never lose a body. The object-storage migration refuses
to roll back while any object-backed row remains, so run the reverse tool
until it reports none left, then `herald migrate down` works as before.
Both directions are rerun-safe and leave a half-migrated database readable
by either storage mode.

### `GET /v1/inbound?limit=&cursor=&status=&q=&from=&domain=&to=&wait=`

List with parsed metadata (`from`, structured `to` and `cc` address lists,
`subject`, `date`, `message-id` on detail, envelope `recipients`, size) — not bodies.
Filters combine with AND: `status` — exact lifecycle status; `from` — exact
sender mailbox from the parsed From header, case-insensitive (a display name
is ignored); `domain` — exact sender domain (the part after `@` in the
sender mailbox), case-insensitive; `to` — exact recipient mailbox, case-insensitive, matching the
parsed To header or an envelope recipient. Malformed filters return `400`
with code `invalid_filter`. `q` is a simple substring match over sender, any
To or Cc address, envelope recipient, subject, herald id or the RFC 5322
Message-ID.

`wait` (v1.5) is an optional long-poll hold in whole seconds from 0 to 30
(default 0). When the filters match no message at request time, the request
stays open until a matching message is stored or the hold expires, then
answers `200` with the ordinary list response (an empty `data` list on
timeout, with the same `next_cursor` and `status_counts` fields). Invalid
`wait` values answer `400 invalid_filter`. Existing matches return at once.

### `POST /v1/inbound/:id/reprocess` and `POST /v1/inbound/reprocess`

Reparse a stored message from its raw bytes. The single-message form returns
the updated summary with `202`. The bulk form takes `{ "status"? }` (default
`failed`, one of `received|parsed|duplicate|routed|failed`) and reparses the
oldest matching messages in the project, at most 100 per call, returning
`202` with `{ "matched", "reprocessed", "results" }`: `matched` is the total
matching the filter when the call started, `results` the reparsed summaries
oldest first. Repeat the call to continue once a parser fix changes outcomes.
Both forms require the `admin` scope; a message whose bytes still fail to
parse stays `failed`. The bulk response also counts `skipped_raw_expired`
(raw swept by retention) and `failed` (per-message reparse failures do not
abort the sweep), and carries `next_after`: pass it back as `after` to
resume strictly past the last row (`next_after` is null at the end; an
unknown or foreign `after` answers 400 `invalid_cursor`).

## Inbound sources

A source is one configured way mail enters a project. Sources are managed
per project; the type is one of `push`, `smtp`, `provider`, `imap`, `ses`,
`mailgun`, `postmark` or `sendgrid` (see [transports.md](transports.md) for
what each adapter accepts and how it authenticates). A
source may bind to one domain (`domain_id`) or serve the whole project.

- `POST /v1/inbound-sources` — `{ "name", "type", "domain_id"?, "enabled"?,
  "host"?, "port"?, "username"?, "credentials"? }`; requires `admin`. An
  `imap` source needs `host`. `credentials` (`password`, `api_key`,
  `signing_secret`) are sealed with the instance secret key, write-only,
  and never returned; list/get show only `credentials_set`. Duplicate
  names are `409 inbound_source_exists`.
- `GET /v1/inbound-sources`, `GET /v1/inbound-sources/:id` — requires
  `read`; unknown and foreign-project ids are `404`.
- `PATCH /v1/inbound-sources/:id` — requires `admin`. Partial update; the
  `type` cannot change. Sending `credentials` replaces the stored secrets;
  sending `domain_id` as `""` unbinds the domain.
- `DELETE /v1/inbound-sources/:id` — requires `admin`, `204`. Deleting a
  push source revokes its token at once; stored messages are kept.
- `POST /v1/inbound-sources/:id/rotate-token` — requires `admin`. Push
  sources only; the old token stops working immediately.
- `POST /v1/inbound-sources/:id/test` — requires `admin` and a live key.
  Probes an `ses` source's S3 bucket with the stored read-only AWS
  credentials (signed `HEAD` bucket; no object is read or written) and
  reports `{ id, type, ok, latency_ms, detail }`. Missing credentials or a
  bucket allowlist return `ok: false` with actionable detail; other source
  types answer `400 invalid_request` because their transports are proven by
  delivering a message. The dashboard shows a Test action on SES sources.

A `push` source is live today: creation and rotation return its token
(`ins_...`) once — herald stores only its SHA-256 and a display prefix.
The `ses`, `mailgun`, `postmark` and `sendgrid` sources each mint a
per-source token on create/rotate (shown once) naming their provider
endpoint; their credential shapes are in transports.md. Push raw mail to `POST /v1/inbound-sources/:id/push` with
`Authorization: Bearer ins_...`; the token must belong to the source in
the path, and a disabled source refuses every push exactly like an
unknown token. The body shapes, size limit and store-before-acknowledge
rule are those of `POST /v1/inbound`, and the stored message's events
name the source id. The classic inbound-scope API-key push keeps working
and names the generic `push` source. `smtp`, `provider` and `imap` rows
hold the encrypted configuration their transports consume; a source's
`cursor` is its transport's resume position.

Dashboard: Deliverability → Providers → Inbound tab is a plain client of
these endpoints — it creates and edits source rows (blank credential fields
on edit keep the stored ones), shows a push source's token once in a dialog
on create and on rotate, and deletes through the same admin endpoints.


## Events

### `GET /v1/events?subject_id=&type=&limit=&cursor=`

Project-scoped event log, cursor-paginated. With `subject_id` events return
oldest first for that subject; without it they return newest first. `type`
keeps one event type, or every type under a `prefix.*` filter (for example
`email.*`), matching the webhook endpoint event filters; an exact type under
a reserved system prefix (`email.`, `inbound.`, `domain.`, `webhook.`,
`contact.`, `broadcast.`, `member.`) that is not in the catalog is a 400
`invalid_filter`. Each row carries its stored `subject_type` (`email`,
`inbound`, `domain`, `webhook_endpoint`, `contact`, `broadcast`,
`project_invite` or `user`) alongside `subject_id`. The public
row carries `detail` and the verbatim `response` when one exists; webhook
payloads carry the full event fields, actor included (shape under Webhooks).
Each row also carries `actor_api_key_id`
and `actor_api_key_name`, or `actor_user_id` and `actor_user_name`, naming who
performed the action the event records: the identity is snapshotted onto the
event when it is written (email acceptance, suppression drops at acceptance
and scheduled-email cancellation), the names resolve at read time and survive
key revocation, and system events — worker claims and outcomes, provider
feedback — carry nulls rather than an identity derived from the subject.
Rows written by a request also carry `actor_ip`: the peer IP that request
arrived from (the TCP peer, never a forwarded header), snapshotted at
insert time.

### `GET /v1/events/{id}`

One event by id (`read` scope, v0.2), same row shape as the list - for deep
links to an event older than the loaded list page (the dashboard command
palette jumps an `ev_` id straight to the Event log inspector). Unknown or
foreign-project ids are a 404 `not_found`.
Webhook payloads carry the same four actor fields in `data`; there the names
resolve when the delivery is queued, inside the event transaction, so a
later key or user rename does not rewrite a queued body.

### `GET /v1/events/stream?type=&subject_id=&after=`

Server-Sent Events tail of the same log (`read` scope): each frame is an
`id:` line, the event type as the SSE event name, and one `data:` line
holding the same JSON row as `GET /v1/events`; `: heartbeat` comments keep
idle streams open. Without `after` only events created after connecting
stream. Reconnect with `after` set to the last frame's id to replay what
was missed, oldest first; an id unknown to the project answers
`400 invalid_cursor` before the stream starts. `type` (including
`prefix.*`) and `subject_id` filter exactly like the paged list. The
dashboard Emails (`type=email.*`) and Inbound (`type=inbound.*`) lists
subscribe to the stream and hold new rows behind a live-arrivals bar
until clicked, with a Live indicator in the filter bar; while the
stream reconnects the lists fall back to their usual polling. The
email and inbound detail pages subscribe with `subject_id` set to the
message id and refetch the detail and its timeline per frame, with a
Live indicator beside the status pill, so a delivery landing or a
reprocess appears while the page is open.


### `GET /v1/audit-log?type=&actor_type=&actor_id=&from=&to=&limit=&cursor=`

The audit log (`admin` scope, v1.0): the admin-action slice of the same
event log, newest first, cursor-paginated. Every admin-scoped mutation
records exactly one row in the same transaction as the change: `apikey.created`
/ `apikey.revoked`, `member.invited` / `member.invite_revoked` /
`member.joined` / `member.role_changed` / `member.removed`,
`project.created` / `project.updated`, `domain.created` / `domain.updated` /
`domain.deleted` / `domain.provider_changed` (the last also covers
provider-chain edits), `inbound_source.created` / `.updated` / `.deleted` /
`.token_rotated`, `webhook_endpoint.created` / `.updated` / `.deleted` /
`.secret_rotated`, `provider.created` / `.updated` / `.deleted`, and
`settings.retention_changed` / `.tracking_changed` / `.rate_limits_changed` /
`.alert_thresholds_changed`. Each row carries the actor (dashboard user or
API key, ids and read-time names), `actor_ip` (the request's peer IP), the
target (`subject_type`/`subject_id`), and `data` with the recorded change
(names, new values). Secrets, tokens and credentials never enter `data`.
Filters: `type` (exact or `prefix.*`, closed to the audit catalog — anything
else is `400 invalid_filter`), `actor_type` (`user` or `api_key`),
`actor_id`, and `from`/`to` RFC 3339 bounds (both inclusive). Rows stored
before actor capture keep null actor fields. Retention: audit rows are
events, and the retention sweeper nulls message bodies only — it never
deletes events — so the audit log is kept until the project is deleted
(deleting a project deletes its log with it; the single exception is that
no `project.deleted` row can outlive its project, so a deletion's only
record is the request access log). The Settings screen's Audit tab pages
this endpoint with action and actor filters.

### `GET /v1/events/:id/deliveries`

The webhook deliveries one event caused, across every endpoint it fanned out
to, newest first and cursor-paginated like the per-endpoint delivery log.
An event id unknown to the project returns `404`.

The dashboard Settings screen is built on these reads plus project info from
`GET /v1/me` and the retention windows above: the Project tab is read-only,
the Retention tab reads and patches `GET`/`PATCH /v1/settings/retention`
(`admin` scope), the Rate limits tab reads and replaces the per-project
overrides with `GET`/`PUT /v1/projects/{slug}/rate-limits` (`projects:admin` or legacy `admin`;
an empty field is the instance default, `0` disables that bucket, and
non-admin roles see a note instead of the form), and the Audit tab pages
`GET /v1/audit-log` (`admin` scope) newest first with action-type and actor
filters; other roles see an admin-only note.

## Instance

### `GET /v1/instance/health`

Requires the `read` scope — the same gate as the dashboard callers. `version`
is the serving binary's build version (`dev` for a plain `go build`;
release builds stamp it via `-ldflags "-X main.version=..."`). `workers`
counts the background loops the serving process started — 9 loops in
total (outbox drain, webhook dispatcher, retention sweeper, broadcast
fan-out, alert evaluator, domain health checker, IMAP poller, SMS worker
and Push worker) — as `running` of `total`; a process started without
workers (`herald serve --no-worker`, shipped) reports `0` of `9`. `status` follows the workers: `healthy` when all are
running, `degraded` when some are, `down` when none are.

`queue_depth` and `oldest_job_seconds` are scoped to the caller's project
and count only due work, mirroring the worker claim queries: queued emails
whose next attempt is due, scheduled emails whose time has arrived, and
pending or retrying webhook deliveries that are due. Future-scheduled
sends, backoff waits and in-flight rows are not queued jobs yet.
`oldest_job_seconds` is the age of the oldest due job since its creation,
or 0 when nothing is due. The sidebar footer shows it as "N of M workers
running. K jobs queued, oldest S s."

## Stats

### `GET /v1/stats?range=24h|7d|30d&domain=&tag=&group_by=domain|tag|provider|template|topic`

The Costs view uses the optional `sms` and `voice` sections, which require
`sms:read` and `voice:read` respectively. Email filters do not narrow
these project-wide counts. SMS volume estimates GSM-7 or UCS-2 segments
for messages handed off, while daily cap usage counts requests, including
suppressed attempts. Voice usage counts live calls started. Both daily
counters reset at UTC midnight. The admin-only `limits` section reports
allowed destination prefixes and organization monthly live email usage
when a limit is configured. The dashboard's editable rates estimate email
costs locally. Use provider billing for actual spend.

Project-scoped sending outcomes aggregated from the immutable event log for the
dashboard overview. `24h` returns 24 UTC hourly buckets ending with the current
hour; `7d` and `30d` return UTC daily buckets ending with the current day. Each
count is distinct email subjects with that event in the bucket: `sent` counts
`email.sent`, while `delivered`, `bounced`, `complained`, `failed` and
`suppressed` count their matching outcome events. Repeated recipient-level
suppression events on one email therefore count once. `received` counts logical
`inbound.received` events in the whole range; exact and shifted duplicates do
not fire a second one. The response also carries the dashboard alert thresholds (the project's
configured `bounce_rate`/`complaint_rate`; defaults 0.02/0.001).

Two optional filters narrow the aggregation and combine with AND:

- `domain` — exact sender domain (the part after `@` in the sender mailbox),
  case-insensitive, so `mail.acme.test` does not match `acme.test`. For
  `received` it follows the inbound envelope sender instead. A value that is
  not a plain domain name is `400 invalid_filter`.
- `tag` — one exact tag pair `key=value` on the email subjects. Only email
  counts carry tags, so `received` is zero while a tag filter is set. A value
  without an `=` separating a non-empty key and value is `400 invalid_filter`.

`group_by` breaks the range totals down into per-key `groups` (sorted by
`key`; `buckets` always stay ungrouped). Each group carries its own `totals`
and `received`. `group_by=domain` keys email counts by sender domain and
`received` by inbound envelope sender domain, like the `domain` filter.
`group_by=tag` keys by exact tag pair `key=value`; an email with several
tags counts in each of its groups — also when a `tag` filter narrows the
subjects first — and `received` is zero in tag groups.
`group_by=provider` keys by the provider kind the send was handed to
(`emails.provider`, e.g. `ses` or `smtp`); an email never handed to a
provider (suppressed, test-mode, or still queued) counts in no group, and
`received` is zero in provider groups. `group_by=template` keys by the
sending template's name (or its id when the template was deleted) and
`group_by=topic` by the topic name (or id when deleted); `received` is zero
in those groups too. An email whose sender
has no domain, or an inbound message with an empty envelope sender, counts
in the totals but in no group. Any other `group_by` value is
`400 invalid_filter`.

## Suppressions

- `GET /v1/suppressions?type=bounce|complaint|manual&q=<substring>` — `q` matches the
  suppressed address, domain or reason, case-insensitively, and combines with
  `type`; over 200 characters is `400 invalid_filter`. Newest first, paginated
  like the other lists (`limit`/`cursor`, `next_cursor` in the response,
  unknown or foreign cursor is a 400 `invalid_cursor`); the JSON response also
  carries `type_counts` — per-type totals for the project matching `q`,
  ignoring the `type` filter and pagination, so facet chips stay complete
  while paging. `&format=csv` returns
  the full filtered list (`type` and `q` still apply; `limit`/`cursor` are
  ignored) as a `text/csv` download (`suppressions.csv`) with columns
  `address,domain,type,reason,notes,created_at`; fields containing commas,
  quotes or newlines are quoted, and a missing notes value is an empty
  field. Any other `format` value is `400 invalid_request`. The CSV needs
  the same `read` scope as the JSON list — it is the same data.
- `POST /v1/suppressions` — `{ "type"?, "address" | "domain", "reason", "notes"? }`;
  `type` defaults to `manual`
- `POST /v1/suppressions/import` — `{ "entries": [ { "type"?, "address" | "domain", "reason", "notes"? }, … ] }`,
  up to 1000 entries; returns `{ "created", "existing", "invalid": [{ "index", "code", "message" }] }`.
  Entries already suppressed are counted as `existing` and left unchanged, invalid entries are
  reported by index, and valid new entries are committed regardless, so an import can be retried safely
- `GET /v1/suppressions/:id` — one suppression by id (`read` scope, v0.2), same
  row shape as the list, for deep links to a suppression older than the loaded
  list page; unknown or foreign-project ids are a 404 `not_found`
- `DELETE /v1/suppressions/:id`

Entries are project-scoped. Addresses are normalized to their lowercase mailbox.
A domain entry matches that recipient domain exactly; subdomains are separate
domains. Suppression is checked when a send is accepted and again immediately
before provider handoff. Suppressed recipients are dropped and recorded with
`email.suppressed` rather than reaching the provider; other recipients still
send. When the SMTP provider permanently rejects one envelope recipient during
handoff, herald records a `bounce` suppression for that address before marking
the email failed, so later sends never hand that address to the provider again.
Automatic complaint and soft-bounce suppression from provider feedback starts
when feedback ingestion ships in v0.2; v0.1 operators create other entries
manually, using the `bounce` and `complaint` types for imported or historical
feedback.

## Inbound addresses (v0.4, expiring agent inboxes v1.5)

Registered receiving addresses for a project. Three explicit forms are
stored lowercase:

- a full address (`invoices@example.com`) — matches only itself
- a plus-addressing base (`invoices@example.com`) — also matches tagged
  plus forms (`invoices+acme@example.com`)
- a wildcard (`*@example.com`) — matches any address on the domain

- `POST /v1/inbound-addresses` — send `{ "address" }` for an explicit form,
  or `{ "domain" }` to generate a random expiring agent inbox address
  (`agent-<20 hex>@domain`, default one-hour expiry). `address` and `domain`
  are mutually exclusive. Any address can be given `expires_in` (whole
  seconds, 1 to 2592000) or `expires_at` (RFC3339 in the future), but not
  both; after that instant the address no longer matches (its row stays in
  the list with `expired: true` until deleted or removed by the retention
  sweep). Expired addresses can be registered again. The domain must be a
  receiving domain in the project, or creation answers `400 invalid_request`.
  Display-name forms, bare domains and values over 320 characters are
  likewise rejected. A live duplicate in the project answers
  `409 inbound_address_exists`.
- `GET /v1/inbound-addresses` — every registered address, newest first
- `GET /v1/inbound-addresses/:id` — includes nullable `expires_at` and
  `expired`
- `DELETE /v1/inbound-addresses/:id` — `204` on success

Recipient matching resolves exact address first, then plus-addressing base,
then wildcard; expired rows never match. Reads need the `read` scope;
creates and deletes need `admin`. A `GET /v1/inbound?to=<address>&wait=30`
long-poll paired with an agent inbox address lets an agent create an inbox
and wait for the next matching message in the same flow.

## Inbound routing rules (v0.4)

Ordered rules evaluated at ingest, after the raw message is stored and
parsed; the first enabled match wins. All present conditions must match
(AND): `recipient` (exact mailbox, case-insensitive, against the envelope
recipients and the To header), `sender` (exact mailbox), `sender_domain`,
`subject_contains` (case-insensitive substring) and `header`
(`{ "name", "value_contains"? }`, name case-insensitive, value a
case-insensitive substring). An empty `conditions` object matches every
message. Unknown condition or config keys are rejected with
`400 invalid_request`.

Actions: `webhook` delivers the standard `inbound.received` payload to
`action_config.endpoint_id` only (the endpoint must belong to this
project; the message is still stored, `inbound.received` is still emitted,
and the detail read carries `route_rule_id`); `store` stores the message,
emits `inbound.received` and queues no webhook delivery; `drop` stores
the raw message with status `dropped` and emits no `inbound.received`
event or webhook (the raw bytes stay until the retention sweep);
`forward` stores the message like `store` (no inbound webhook fan-out)
and re-sends the stored raw message as a normal outbound email to the
single mailbox in `action_config.forward_to`. The forwarded copy keeps
the original headers and body byte for byte (so the original DKIM
signature still verifies) plus an `X-Herald-Forwarded-From` header naming
the inbound message; its envelope recipient is `forward_to` and its
envelope sender is rewritten to herald's recipient-bound return path on
the configured bounce domain when one is set, falling back to the
original sender otherwise. It goes through the ordinary outbox
(suppression check, provider handoff, events), is visible in the
outbound log, and never re-enters inbound routing from herald itself —
though a target that relays back to herald's MX can still loop through
the outside world. A successful queue records `inbound.routed` on the
inbound message naming the outbound email id; a queue failure records
`inbound.route_failed` and logs, without failing ingest (the raw
message is already stored). Duplicate copies never forward twice, and
reprocessing does not re-forward. With no matching rule the default
fan-out applies.

- `GET /v1/inbound-routes` — every rule in evaluation order (`position`,
  then `created_at`, then `id`); needs `admin`
- `POST /v1/inbound-routes` — `{ "name", "position"?, "enabled"?, "conditions"?, "action", "action_config"? }`;
  `position` defaults to one past the project maximum, `enabled` to
  `true`; `webhook` requires `action_config.endpoint_id` in this project,
  `forward` requires a valid single-mailbox `action_config.forward_to`;
  config fields belonging to another action are rejected
- `GET /v1/inbound-routes/:id`
- `PATCH /v1/inbound-routes/:id` — partial update; the merged rule is
  re-validated
- `DELETE /v1/inbound-routes/:id` — `204` on success; messages already
  routed keep their recorded `route_rule_id` value cleared to null
- `POST /v1/inbound-routes/test` — `{ "recipients", "to"?, "from"?, "subject"?, "headers"? }`;
  evaluates the enabled rules against the sample with the same matcher
  ingest uses and answers `{ "matched_rule_id", "action", "evaluated" }`
  (matched rule and action null when none matches; `evaluated` lists every
  enabled rule's verdict in evaluation order). Nothing is persisted

## Contacts (v0.3)

- `GET /v1/contacts?cursor=<id>&limit=<n>&q=<substring>` — newest first, cursor-paged;
  `q` matches the email address case-insensitively. `?format=csv` instead returns every
  matching contact oldest-first as `text/csv` (`id,email_address,properties,created_at,updated_at`,
  with `properties` as its compact JSON form) for export
- `POST /v1/contacts` — `{ "email_address", "properties"? }`; `properties` must be a JSON
  object (default `{}`). A duplicate address in the project answers `409 contact_exists`
- `GET /v1/contacts/:id`
- `PATCH /v1/contacts/:id` — `{ "email_address"?, "properties"? }`; properties merge
  shallowly and a key set to `null` is removed
- `DELETE /v1/contacts/:id`
- `POST /v1/contacts/import` — either `{ "entries": [ { "email_address", "properties"? }, … ] }`
  (up to 1000, JSON) or a `text/csv` body whose header row contains an `email_address`
  column (every other non-empty column becomes a string property). Returns
  `{ "created", "existing", "invalid": [{ "index", "code", "message" }] }`; existing
  contacts are left unchanged and valid new entries commit regardless, so an import can
  be retried safely. For CSV uploads the index is the zero-based data-row number

Contacts are project-scoped and the address is normalized to its lowercase mailbox.
Reads need the `read` scope; writes and imports need `admin`. Every create/update/delete
writes a `contact.created` / `contact.updated` / `contact.deleted` event (with the
webhook fan-out that implies) in the same transaction as the change.

- `GET /v1/topics`, `POST /v1/topics`, `GET/PATCH/DELETE /v1/topics/:id` — subscription
  topics, names unique per project (`409 topic_exists`). Deleting a topic removes its
  subscription rows; contacts are kept
- `GET /v1/contacts/:id/subscriptions` — the contact's explicit per-topic states
  (`subscribed` / `unsubscribed`); a topic with no row is unset, which is neither
- `PUT /v1/contacts/:id/subscriptions/:topic_id` — `{ "status": "subscribed" | "unsubscribed" }`;
  idempotent, and an actual change writes `contact.subscribed` / `contact.unsubscribed`
- `GET /v1/segments`, `POST /v1/segments`, `GET/PATCH/DELETE /v1/segments/:id` — saved
  contact filters, names unique per project (`409 segment_exists`); reads carry the live
  `contact_count` the definition currently matches
- `POST /v1/segments/preview` — `{ "definition", "limit"? }` → `{ "count", "contacts" }`:
  evaluates an unsaved definition (the live count a filter builder shows)
- `GET /v1/segments/:id/contacts` — cursor-paged contacts matching the segment now

A segment definition is `{ "email_contains"?, "properties"?, "topic"?, "event"? }` and every
present condition must hold: `email_contains` is a case-insensitive address substring;
`properties` maps a key to exactly one of `{ "equals": <value> }` or
`{ "exists": true|false }`; `topic` is `{ "topic_id", "status" }` and matches only
contacts with an explicit subscription row in that state (an unsubscribe condition
never matches contacts that simply have no row); `event` is
`{ "type", "within_days"? }` and matches contacts with at least one such event —
directly on the contact (app events) or on an email sent to their address — where
bot-flagged opens/clicks never count. Unknown keys or operators answer
`400 invalid_request`. Segment/topic writes need `admin`; reads and previews need `read`.

- `GET /v1/broadcasts`, `POST /v1/broadcasts`, `GET /v1/broadcasts/:id` — a broadcast is
  `{ "name", "template_id", "from", "segment_id"?, "topic_id"?, "scheduled_at"? }`
  (at least one audience required). The `from` domain must be a verified, sending-enabled
  domain in the project, or creation answers `422 domain_not_verified`. When the segment
  currently matches more than twice the largest previous broadcast audience for that
  segment, the created broadcast carries a `warning` saying so. Reads carry live
  stats: recipients reached, suppressed, failed-to-render, queued/sent/delivered/
  bounced/complained counts from the ledger and email statuses, recipients now holding
  an unsubscribed row, and human (non-bot) opened/clicked event counts
- `POST /v1/broadcasts/:id/start|pause|resume|cancel` — `409 broadcast_state_conflict`
  when the action does not fit the current status. Pausing or canceling stops fan-out
  between batches; emails already queued still send
- `PATCH /v1/broadcasts/:id` - edits a draft or scheduled broadcast; `null` clears an
  optional field, a started broadcast answers `409 broadcast_state_conflict`
- `GET /v1/broadcasts/:id/preflight` - who it would reach, who is left out and why
  (suppressed, unsubscribed, frequency capped), one rendered sample, and a `pass`,
  `warn` or `fail` verdict per legal, sender, content and audience check. Sends nothing
- `POST /v1/broadcasts/:id/test` - `{ "to": [...] }`, one to five addresses. Uses the
  ordinary send path and inert consent links, and never starts the broadcast
- `GET /v1/broadcasts/:id/insights` - engagement timeline, top links, mailbox
  providers and skipped contacts. Automated opens and clicks appear only in `bot_events`

A broadcast also takes `utm` (`source`, `medium`, `campaign`, added to web links that
have no `utm_` parameter yet) and `throttle_per_hour` (spreads fan-out evenly).

**Campaign settings.** `GET`/`PATCH /v1/settings/campaigns` (`settings:admin`) hold the
rules every broadcast of the project follows:

| Field | Effect |
|---|---|
| `legal_name`, `postal_address`, `privacy_url`, `locale` | The sender identity in the footer (`en` or `cs`). Also template variables `sender_name`, `postal_address`, `privacy_url` |
| `auto_footer` | Adds the identity and unsubscribe links when a template lacks them |
| `frequency_cap`, `frequency_days` | Most broadcasts one contact gets per window; `0` is off |
| `reputation_guard` | Pauses a running broadcast whose complaint or bounce rate passes the alert thresholds, after 100 sends and 3 events. `pause_reason` says why; resuming overrides the guard for that broadcast |
| `require_checks` | A failed check refuses the start (`422 campaign_checks_failed`); a schedule that comes due pauses with `checks_failed` |

New projects start with the footer and guard on. Projects from before v1.10 keep both off
until someone turns them on. herald checks what it can see; it does not give legal advice
and cannot prove that a contact consented.

**Opting out.** A contact with `unsubscribed: true` gets no broadcast, whatever its topics
say. API sends and transactional mail are unaffected.

Broadcasts fan out in batches through the same send path as `POST /v1/emails`: suppressed
contacts are recorded without an email, each send renders the template's current version
with the contact's properties (plus `email`) as variables, and a contact missing a
variable is recorded as a failed send instead of blocking the batch. Broadcast emails
carry the tag `broadcast` set to the broadcast id and the `X-Herald-Broadcast-ID` header.
Fan-out runs in small batches on a one-second loop, so transactional sends are never
queued behind a whole broadcast. `broadcast.started` fires when fan-out begins (manual
start or the scheduled time) and `broadcast.completed` when the audience is exhausted.

- `POST /v1/contacts/:id/subscriptions/:topic_id/optin-request` — `{ "template_id", "from" }`;
  starts double opt-in: the subscription goes `pending` and a confirmation email renders the
  template with `email`, `topic`, and `confirm_url` variables. Re-requesting while pending
  re-sends; when already subscribed it answers `409 already_subscribed`

Public contact pages (no API key or session; the signed token in the path is the
credential, minted over the instance secret and expiring — confirmation 7 days,
preference links in mail 90 days). All need `HERALD_PUBLIC_URL` set on the instance:

- `GET /optin/confirm/:token` — confirms a double opt-in once while the
  subscription is `pending`: sets it to `subscribed` and writes
  `contact.subscribed`. The token is single-use and bound to that pending
  transition, so replaying it after confirmation or after an unsubscribe is
  rejected with the invalid-link page and changes nothing
- `GET /preferences/:token` / `POST /preferences/:token` — the hosted preference center:
  one checkbox per topic for that contact; saving writes subscribed/unsubscribed rows
  per topic (with events on change only)
- `POST /unsubscribe/:token` — the RFC 8058 one-click endpoint: with a broadcast's
  topic-scoped token it unsubscribes that topic; a topic-less token opts the contact out of all marketing
  mail, also in projects without topics
- `GET /unsubscribe/:token` — redirects to the preference center for humans following
  the `List-Unsubscribe` link

Broadcast sends include `List-Unsubscribe` (one-click URL) and
`List-Unsubscribe-Post: List-Unsubscribe=One-Click` headers when `HERALD_PUBLIC_URL`
is set, plus an `unsubscribe_url` template variable; without it, no headers are added.

- `POST /v1/events` — `{ "name", "contact_id" | "email_address", "properties"? }` (send
  scope). Records an app event such as `user.signed_up` on the contact's timeline
  (identifying by email creates the contact on first sight and merges properties),
  then evaluates enabled triggers and answers `202 { "id", "contact_id", "triggered" }`.
  Names are dotted lowercase identifiers; herald's reserved system prefixes
  (`email.`, `inbound.`, `contact.`, `broadcast.`, `webhook.`, `domain.`) are rejected
- `GET /v1/triggers`, `POST /v1/triggers`, `GET/PATCH/DELETE /v1/triggers/:id` — rules of
  `{ "name", "event_name", "filter"?, "template_id", "from", "topic_id"?, "delay_seconds"?,
  "enabled"? }`; names unique per project. A rule fires when the event name matches and
  every `filter` entry equals the event property; with `topic_id` set the contact must be
  explicitly subscribed to that topic. Rendering uses contact properties overlaid by event
  properties (plus `email`); a render failure skips that send without failing the ingest.
  `delay_seconds` schedules the send instead of queueing it immediately
- `GET /v1/triggers/:id/firings` — cursor-paged emails the trigger has sent, newest first

## Tracking (v0.3, off by default)

- `GET /v1/settings/tracking` — `{ tracking_enabled, tracking_open, tracking_click,
  tracking_plaintext, tracking_metadata, tracking_domain, tracking_domain_status,
  tracking_domain_checked_at, tracking_target_host }` for the project (admin).
  Every collection point is off by default and opted into separately:
  `tracking_open` (1 px pixel, `email.opened`), `tracking_click` (rewrites every
  HTML link and button anchor through `/t/c/:token`, `email.clicked`),
  `tracking_plaintext` (also rewrites plain-text URLs when click tracking is on),
  and `tracking_metadata` (records `bot` / `machine_kind` from the User-Agent;
  no raw User-Agent or IP is stored). `tracking_enabled` is the master switch,
  true when open or click is on. `PATCH /v1/settings/tracking` is a partial
  update of the flags and `tracking_domain` (null clears the domain);
  `tracking_enabled: false` turns every flag off. Nothing is tracked until a
  kind is on and links have a host to use: a verified custom domain, else
  `HERALD_PUBLIC_URL`. Turning a kind off also stops new hits for already-sent
  messages from being stored
- Per-message narrowing: the send body accepts `tracking: { open?, click?,
  plaintext? }` and the internal `X-Herald-Track: open=off,click=off` header
  works on SMTP sends; `X-Herald-No-Track` opts out entirely. Overrides can
  only narrow the project's opt-in, never widen it, and both headers are
  stripped before provider handoff. In HTML, `data-herald-no-track` opts a
  single link out and `data-herald-label` names a link on its click event
  (`data.label`)
- Custom tracking domain (v0.4): set `tracking_domain` on the project, point a CNAME at
  `tracking_target_host` (the host of `HERALD_PUBLIC_URL`), terminate TLS for the custom
  host at your proxy and forward it to herald — the same `/t/o/` and `/t/c/` endpoints
  answer there, because tokens carry the project, not the Host header. There is no
  per-host routing and herald manages no certificates. `POST /v1/settings/tracking/verify`
  re-checks the CNAME live (persisted `verified`/`failed`, like domain verification; a
  resolver outage changes nothing). When the domain is verified, outgoing pixel/click
  links use `https://<tracking_domain>/...`; pending, failed or absent silently falls
  back to the instance host
- When enabled, the outbound worker rewrites `http(s)` links in HTML mail through
  `/t/c/:token` (302 to the original URL) and, when open tracking is on, appends a
  1px open pixel (`/t/o/:token.gif`) at handoff time; the stored email keeps the
  sender's original HTML. Plain-text URLs are rewritten only when both click and
  plaintext tracking are on. A message opts out per-send with the
  `X-Herald-No-Track: 1` header (stripped before provider handoff)
- Hits write `email.opened` / `email.clicked` events; with `tracking_metadata`
  on, `data.bot` and `data.machine_kind` (`apple`, `gmail`, `generic`) are set
  from a user-agent heuristic (empty UA, or bot/crawler/scanner/preview/monitor
  markers). Bot hits are flagged on the event, never silently dropped, and
  sophisticated prefetch that looks like a real client is counted as human.
  With metadata off, no user-agent-derived field is stored. Tokens are signed
  and expire after 180 days
- `GET /v1/stats` counts distinct emails with a human (non-bot-flagged)
  `email.opened` / `email.clicked` event as `opened` / `clicked`, in totals,
  buckets and group rows
- SMS status callbacks: `read` (RCS/WhatsApp only, recipient enabled) moves an
  unread message to `delivered` and writes one `sms.read` event; `sms.scheduled`
  is catalogued alongside the other `sms.*` events
- Consent-gated tracking (v1.14): `tracking_require_consent` (off by default)
  makes the outbox inject opens only when every recipient contact has a
  recorded `granted` consent for `tracking.open` and clicks only with
  `tracking.click`. The ledger is append-only: `GET /v1/contacts/:id/consents`
  returns the latest decision per purpose, `PUT /v1/contacts/:id/consents`
  appends decisions (`source`, `evidence`) and emits `contact.consent_recorded`.
  Single-recipient tokens carry the contact id, so `refused`/`withdrawn` stops
  new hits for already-sent mail too
- Server-side link table and stats (v1.14): each rewritten link is stored in
  `tracking_links` (subject, channel, target URL hash, label); click tokens
  carry the link id and the redirect resolves the target server-side (old
  URL-embedded tokens still work). `GET /v1/tracking/links?message_id=&channel=`
  returns calls/human/unique click counts, first/last click and label. Email
  clicks stay `email.clicked`; SMS and push clicks record `sms.clicked` /
  `push.clicked` against their own subject type
- SMS and push link tracking (v1.14): when project click tracking is on, the
  SMS worker rewrites `http(s)` URLs in the outgoing body (stored body keeps
  the original) and the push worker wraps the notification URL through the
  same `/t/c/:token` redirect and `tracking_links` table
- Per-domain tracking overrides (v1.14): `GET/PATCH /v1/domains/{id}/tracking`
  stores nullable overrides (`null` inherits the project) for open/click/
  plaintext/metadata/require-consent plus an optional per-domain
  `tracking_domain`; `POST /v1/domains/{id}/tracking/verify` checks its CNAME
  and returns the host's CAA records. The outbox resolves message > domain >
  project. Project tracking-domain verification also returns
  `tracking_domain_caa`
- SMS delivery reconciliation (v1.14): messages still `sent` after 12 h get one
  `sms.delivery_unknown` event (`reason: provider_cannot_confirm`), emitted by
  the SMS worker and idempotent across passes; status stays `sent`
- Deliverability snapshots (v1.14): `POST /v1/deliverability/reports` imports
  one domain-level Postmaster or seed-placement snapshot (`kind=postmaster|seed`,
  period, summary, payload) for a registered domain; `GET` lists them newest
  period first. Existing `/v1/dmarc/reports`, `/v1/tlsrpt/reports` and daily
  domain DNS/DNSBL health stay separate and aggregate-only

- `GET /v1/contacts/:id/timeline?cursor=<cursor>&limit=<n>` — the contact's unified
  timeline, newest first: contact-scoped events (app events, subscription changes,
  lifecycle) merged with emails sent to the contact's address (`kind` is `event` or
  `email`; email items carry sender/subject/current status). Cursor-paged with
  `next_cursor`; open an email item for its own event-by-event timeline

## Webhooks (outbound)

- `POST /v1/webhook-endpoints` — `{ "url", "events": ["email.*"], "description", "inbound_include": ["raw"] }`
  → returns `secret` once, for verifying `webhook-signature`
- `GET /v1/webhook-endpoints`, `GET /v1/webhook-endpoints/:id`,
  `DELETE /v1/webhook-endpoints/:id`
- `PATCH /v1/webhook-endpoints/:id` — partial update of `url`, `events`,
  `description` (maximum 1024 characters) and `inbound_include`; a changed URL
  passes the same SSRF validation as creation
- `POST /v1/webhook-endpoints/:id/rotate-secret` — returns the replacement
  `secret` once and keeps every replaced secret as an additional signature for
  24 h
- `POST /v1/webhook-endpoints/:id/test` — fires a `webhook.test` event
- `GET /v1/webhook-endpoints/:id/deliveries` — delivery log, newest first
- `GET /v1/webhook-deliveries/:id` — one delivery by id (attempts, request
  body, last response); an unknown or foreign-project id is `404 not_found`
  (v0.2)
- `POST /v1/webhook-deliveries/:id/replay` — deliver the same event again
- `POST /v1/webhook-endpoints/:id/replay` — replay deliveries matching
  `{after, before, status}` (`after` inclusive, `before` exclusive, on the
  delivery's `created_at`) oldest first, at most 100 per call; the response
  carries `matched`, `replayed` and `truncated`, and `dry_run: true`
  previews the count without replaying (v0.2)

Endpoint updates do not rewrite history. Event-filter changes affect only
events fanned out after the update. A queued delivery keeps the event body fixed
when it was created, but uses the endpoint URL and signing state visible when
the delivery is claimed. `inbound_include` follows the claim-time rule: it is
applied from the endpoint's current selection when an `inbound.*` delivery is
claimed, and the enriched body is then saved back onto the delivery, so the
delivery log's `request_body` shows the bytes actually posted and retries
resend them unchanged.

Payload: `{ "type", "occurred_at", "data": { "event_id", "subject_type",
"subject_id", "actor_api_key_id", "actor_api_key_name", "actor_user_id",
"actor_user_name", "fields" } }`. `fields` is the event's stored data object.
For outbound email lifecycle events, `fields.message_id` carries the email's
RFC 5322 Message-ID (the caller-supplied value or herald's derived one);
delivery events also carry `fields.recipient`, so consumers can correlate a
receipt back to the message they submitted without parsing provider payloads.

An endpoint may request extra inbound sections with `inbound_include`
(`raw`, `parsed`, `attachments`; empty — the default — delivers the legacy
payload unchanged; meaningful only for `inbound.*` subscriptions, stored
permissively otherwise, and unknown values are `400 invalid_request`).
Requested sections are added under `data` on `inbound.*` deliveries:
`data.raw` is the stored raw MIME as a string (capped at 2 MiB inline; larger
messages omit `data.raw` and set `data.raw_truncated: true` alongside
`data.raw_size_bytes`; non-UTF-8 raw messages set `data.raw_lossy: true` and
include lossless `data.raw_base64`). For production integrations, leave
`inbound_include` empty and fetch `GET /v1/inbound/{id}/raw` with an
`inbound:read` key for byte-identical raw MIME regardless of charset or size.
`data.parsed` is
`{subject, from, to, cc, text, html}` (headers from the ingest-time parse,
bodies re-derived from the raw bytes, each body capped as on the inbound
detail read), and `data.attachments` lists filename parts as
`{path, content_type, filename, size_bytes, data_base64}` with the
transfer-decoded bytes base64-encoded. A decoded attachment over 2 MiB is
listed with `truncated: true` and no `data_base64`. Sections are omitted —
never delivery-failing — when their source is unavailable: a raw body swept
by retention omits `data.raw` and `data.attachments` and leaves parsed
text/html empty, and any other read error logs and delivers the standard
payload without the affected keys.
The actor fields name who performed the action the event records - the API
key or dashboard user behind the request that wrote it - with the name
resolved when the delivery was queued; all four are null for system events
(worker claims and outcomes, provider feedback, `webhook.test` and
`webhook.endpoint_disabled`).

Webhook URLs must be public HTTP(S) destinations at creation or update time and
again on every delivery attempt. Private, loopback, link-local, metadata-service
and other non-public addresses are refused, including DNS answers that change
after the endpoint is created. Operators who deliberately send hooks inside
their own network can allow exact hostnames, IPs or CIDRs with
`HERALD_WEBHOOK_PRIVATE_ALLOWLIST`.

Signature: Standard Webhooks scheme — `webhook-id`, `webhook-timestamp`,
`webhook-signature` headers, HMAC-SHA256 over `{id}.{timestamp}.{body}`.
During a rotation grace, `webhook-signature` carries the current signature
first, followed by every unexpired replaced secret's signature as one
space-delimited list. That is normally two signatures; back-to-back rotations
can produce more so no already advertised grace is shortened. Consumers accept
the request when any signature verifies. The endpoint's
`old_secret_expires_at` is the latest active rotation expiry and null when no
rotation is active. Secrets are encrypted at rest and never returned after the
create or rotate response.

Retries are immediate, then 5 s, 5 m, 30 m, 2 h, 5 h, 10 h and 10 h. An
endpoint that fails continuously for five days is disabled and herald records
`webhook.endpoint_disabled` once.

v0.1 events: `email.queued|attempted|suppression_checked|sent|failed|suppressed`,
`inbound.stored|duplicate|received|failed`, `domain.verified|failed`,
`webhook.test`, and `webhook.endpoint_disabled`. Provider feedback events
(`email.delivered`, `email.delayed`, `email.bounced`, `email.complained`) arrive
with the v0.2 feedback ingestion paths. `email.test` (test-mode sends) also
arrives in v0.2; webhook endpoints may subscribe to it like any `email.*`
event.

Current accepted event filter families (exact event or `<family>.*`, plus `*`):
`email` (`scheduled`, `queued`, `attempted`, `suppression_checked`, `sent`,
`delayed`, `delivered`, `bounced`, `complained`, `failed`, `suppressed`,
`canceled`, `test`, `opened`, `clicked`, `replied`), `inbound` (`received`,
`stored`, `duplicate`, `failed`, `routed`, `route_failed`, `dropped`),
`domain` (`created`, `updated`, `deleted`, `provider_changed`, `verified`,
`failed`, `degraded`), `webhook` (`test`, `endpoint_disabled`), `contact`
(`created`, `updated`, `deleted`, `erased`, `subscribed`, `unsubscribed`,
`topics_updated`), `sms`, `push`, `voice`, `broadcast`, and `verification`.

## Domains

- `GET /v1/domains` — verified state per domain
- `POST /v1/domains` — `{ "name": "example.org" }`; names are normalized (trimmed, lowercase, trailing dot removed, IDNA labels converted to punycode) and globally unique across projects: a name another project owns is `409 domain_exists` with no row or DKIM key created. Optional `provider` must match the instance's single v0.1 outbound provider; `region` names the SES region for setup instructions; optional `sending` and `receiving` booleans (both default `true`; sending both `false` returns `400 invalid_domain_switches`). Pass `sending: false, receiving: true` for a receiving-only domain (skips outbound provider and DKIM/SPF/DMARC requirements and, when built-in MX is enabled via `HERALD_SMTP_MX_DOMAIN`, lists and verifies the required `MX 10 <HERALD_SMTP_MX_DOMAIN>` record; on send+receive domains the MX record is surfaced as recommended with `required: false`).
- `POST /v1/domains` with `provider_id` (v0.2) — select a provider row in this project instead of the instance provider; its type becomes the domain's provider. An unknown id is `400 invalid_provider_id`; a `provider` string disagreeing with the row's type is `422 provider_mismatch`
- `PATCH /v1/domains/:id` (v0.2, admin) — partial update; at least one field must be present and omitted fields keep their values. `{ "provider_id": "pv_..." }` selects a provider row, `{ "provider_id": null }` clears back to the instance provider (omitted keeps the selection). Selecting an `smtp` provider for a domain with no herald DKIM key generates one; any selection change resets the domain to `pending` until DNS is re-checked. `{ "sending": false }` stops the domain sending live mail: a live-key send whose `from` domain is registered with sending disabled is refused `422 domain_sending_disabled` with no email created, and mail already queued or scheduled fails permanently at provider handoff with a `domain_sending_disabled` failure detail; test-mode sends are exempt (sandbox only, never delivered). Live sends require the `From` and `Reply-To` domains to be owned, verified and sending-enabled by this project. `{ "receiving": false }` stops pushed inbound for the domain: a push whose envelope recipients are all on receiving-disabled domains is refused `403 domain_receiving_disabled` before anything is stored, so the pusher keeps the message and can retry after re-enabling; any recipient outside a disabled domain stores normally. The domain `name` cannot be changed
- `GET /v1/domains/:id/records` — the DNS values herald can know locally, plus setup instructions for provider-managed records
- `POST /v1/domains/:id/verify` — re-check the DNS records herald can know locally
- `PATCH /v1/domains/:id` — set `sending` and/or `receiving` (admin scope); omitted fields keep their stored values, the name/provider/region/DKIM material are not editable. A body setting neither field is `400 invalid_request`; a result with both off is `400 invalid_domain_switches`.
- `DELETE /v1/domains/:id` — remove the domain and its herald DKIM key material (admin scope); `204` on success. Past emails and events keep their history and the name can be registered again with a fresh key. While mail from the domain is still `scheduled`, `queued` or `sending`, the delete is refused with `409 domain_in_use` so in-flight mail does not lose its DKIM signature

Which provider delivers a domain's mail, in order: the domain's selected
provider row, else the project's default provider row, else this
instance's `HERALD_OUTBOUND_PROVIDER`. The events for a handoff carry
`data.provider` (the type) and, for a provider row, `data.provider_id`.
A domain with no selection, no project default and no instance provider
fails its sends permanently with a "no usable outbound provider" failure
event — configure a selection, a project default, or the env default.

For `smtp`, herald generates an RSA DKIM key, stores the private key encrypted, and signs before handoff. For `ses`, SES owns domain identity verification and Easy DKIM: create the domain identity with Easy DKIM and publish the three CNAME records shown by the SES console or control-plane API. herald uses only the SES SMTP interface in v0.1, cannot know those tokens, stores no DKIM key for the domain, and does not add its own DKIM signature before the SES handoff. A `verified` herald status means the locally knowable required records resolve; it does not prove the SES identity or Easy DKIM setup is complete. The domain read (`GET /v1/domains`, `POST /v1/domains`, `GET /v1/domains/:id/records`) carries the stored `dkim_selector` and `dkim_public_key` for herald-signed (`smtp`) domains — `herald` and the base64 public key herald publishes at `<selector>._domainkey.<domain>` — and `null` for both on SES/provider-managed domains. The private key is never exposed.

## Providers (v0.2)

Outbound transports configured per project. Credentials are encrypted at
rest with `HERALD_SECRET_KEY` (AES-GCM) and write-only: responses carry
routing fields plus `credentials_set`, never the secrets.

- `POST /v1/providers` (admin) — `{ "name", "type": ..., ... }` → `201`.
  The 13 provider types are `ses`, `sesv2`, `smtp`, `postmark`, `mailgun`,
  `sendgrid`, `brevo`, `scaleway`, `cloudflare`, `resend`, `mailjet`,
  `sparkpost` and `direct`; per-type credentials and webhook paths are in
  [transports.md](transports.md#outbound-providers).
  For `ses` and `sesv2`, `region`, `access_key_id` and `secret_access_key` are required.
  For `smtp`, `host` is required; `port` (default 587), `username`,
  `password`, `security` (`starttls` | `tls` | `none`, default `starttls`)
  and `helo` are optional. Duplicate names in a project are
  `409 provider_exists`
- `GET /v1/providers`, `GET /v1/providers/:id` (read) — without credentials
- `PATCH /v1/providers/:id` (admin) — partial update of name, routing fields
  and credentials; omitted fields keep their values, an empty `password` or
  `username` clears it. The `type` cannot be changed
- `DELETE /v1/providers/:id` (admin) — `204`; a provider a domain still
  selects, or that is its project's default, is `409 provider_in_use`
- `POST /v1/providers/:id/test-connection` (admin) — connects with the
  stored credentials (dial, greeting, EHLO, TLS per `security`, AUTH when
  credentials are set; SES uses its SMTP interface) and quits without
  sending mail. Answers `200 { "ok", "latency_ms", "detail"? }`: a failed
  dial, TLS handshake or credential check is `ok: false` with the failure
  in `detail` (never credential material), like domain verification.
  Unknown ids are `404`
- `GET /v1/providers/:id/monitoring` (read, live key; v1.16) — Amazon SES
  providers only (`ses` or `sesv2`; others `400`). Uses the stored SigV4
  credentials to call SESv2 `GetAccount` for `SendQuota`, `SendingEnabled`,
  `ProductionAccessEnabled` and `EnforcementStatus`, and sums CloudWatch
  `AWS/SES` `Send` for the current UTC month. Requires `ses:GetAccount` and
  `cloudwatch:GetMetricStatistics`; denied credentials answer
  `502 provider_monitoring_rejected`. Responses never contain credentials.
- `GET /v1/direct-warmup-schedules` (read), `GET /v1/direct-warmup-schedules/:id`
  (read), `POST /v1/direct-warmup-schedules` (admin),
  `PATCH /v1/direct-warmup-schedules/:id` (admin), and
  `DELETE /v1/direct-warmup-schedules/:id` (admin, `204`) — opt-in daily
  send-cap warm-up schedules for `direct` delivery. `scope` is `ip` (a source
  IP from `HERALD_DIRECT_LOCAL_ADDRS` / `HERALD_DIRECT_LOCAL_ADDR`) or
  `domain` (a recipient domain); a schedule is `{ "scope", "target",
  "start_date", "initial_cap", "daily_increment", "max_cap", "enabled" }`
  plus read-only `today_used` / `today_cap`. The daily cap for a UTC day is
  `min(max_cap, initial_cap + days_since_start_date * daily_increment)`
  (0 before `start_date`). A duplicate `(scope, target)` is
  `409 warmup_schedule_exists`; invalid targets/caps are `400 invalid_request`.
  Every direct handoff atomically reserves one slot against every matching
  domain schedule and one matching source-IP schedule (the worker passes that
  IP to the direct adapter). When a cap is reached the email stays `queued`
  with `next_attempt_at` at the next UTC midnight — no consumed attempt and no
  failure event — and the next UTC day's counter starts fresh; counters live
  in `direct_warmup_usage`.

Dashboard: Deliverability → Providers is a plain client of these endpoints —
it creates and edits provider rows (blank credential fields on edit keep the
stored ones), shows which domains select each row, tests connections from
each row, and refuses deletes the API refuses. The same screen's outbound tab
manages direct-delivery warm-up schedules (create, edit, pause/enable, delete
with today's usage). A domain's selection itself is changed on its Domains screen,
which PATCHes `provider_id` (or `null` for the instance provider).

An `smtp` provider may point at an internal relay (for example a local MTA
on loopback): provider configuration is admin-only operator configuration,
like the env SMTP settings it replaces per domain, so no SSRF destination
guard applies to it.

## API keys

Keys are per-project bearer tokens. The plaintext is shown once — in the
create response or the `herald init` output — and herald stores only its
SHA-256 hash. Scopes are the 4 legacy bundles (`send`, `read`, `inbound`,
`admin`) plus 41 granular `<resource>:<action>` scopes (45 total; the spec's
scope enum is the list, and legacy `admin` passes every scope check). The mail
legacy bundles never imply `sms:*` or `push:*` - only `admin` or the exact
granular scope passes those. Key management requires `admin`.

- `POST /v1/api-keys` — `{ "name", "scopes": ["send", "read"], "mode"? }` → `201`
  with `key: "hk_..."` once. `name` must be non-blank and at most 120 characters;
  `scopes` must be non-empty and contain only documented values (legacy
  bundles or granular scopes, no wildcards);
  `mode` is `live` (the default when omitted) or `test` for a test-mode key
  (`hk_test_...`, see Test-mode keys above). Requires `admin` on a live key.
- `GET /v1/api-keys` — active and revoked keys in the key's own project,
  with metadata and display prefixes only, never secrets or hashes. Requires
  `admin`.
- `DELETE /v1/api-keys/:id` — revokes the key without deleting its audit row
  and returns `204`. Unknown, foreign-project and already-revoked ids are
  `404`. The key making the request cannot revoke itself
  (`400 cannot_revoke_current_key`). Requires `admin`.

## Resend compatibility (v0.2)

`/resend/*` is a translation surface, not herald's native API. It accepts
Resend's public request and response shapes so an existing Resend
integration migrates by changing only the base URL and the key — herald
`hk_` keys go in `Authorization: Bearer` exactly like `re_` keys do on
Resend. Dashboard sessions are not accepted here.

Covered: `POST /resend/emails`, `GET /resend/emails`,
`GET`/`PATCH /resend/emails/:email_id`, `POST /resend/emails/:email_id/cancel`,
`POST /resend/emails/batch` (≤100),
`GET /resend/emails/receiving`, `GET /resend/emails/receiving/:email_id`,
`GET /resend/emails/receiving/:email_id/attachments`,
`GET /resend/emails/receiving/:email_id/attachments/:attachment_id`,
`GET`/`POST /resend/domains`, `GET`/`PATCH`/`DELETE /resend/domains/:domain_id`,
`POST /resend/domains/:domain_id/verify`,
`GET`/`POST /resend/templates`, `GET`/`PATCH`/`DELETE /resend/templates/:template_id`,
`POST /resend/templates/:template_id/publish`,
`POST /resend/templates/:template_id/duplicate`,
`GET`/`POST /resend/audiences`, `GET`/`PATCH`/`DELETE /resend/audiences/:audience_id`,
`GET`/`POST /resend/audiences/:audience_id/contacts`,
`GET`/`PATCH`/`DELETE /resend/audiences/:audience_id/contacts/:contact_id`,
`GET`/`POST /resend/contacts`, `GET`/`PATCH`/`DELETE /resend/contacts/:contact_id`,
`GET`/`POST /resend/broadcasts`, `GET`/`PATCH`/`DELETE /resend/broadcasts/:broadcast_id`,
`POST /resend/broadcasts/:broadcast_id/send`, and `GET`/`POST`/`DELETE`
`/resend/api-keys(/:api_key_id)`. Everything else Resend exposes —
segments, automations, metrics, OAuth — is out of scope and returns `404`.
`internal/api/resend_conformance_test.go` exercises every `/resend/*`
operation with Resend's documented shapes and the auth/error envelope in CI.

Differences an integrator should know:

- Errors use Resend's shape `{ "statusCode", "name", "message" }`; `name`
  is herald's stable error code (`not_found`, `unsupported_option`, …),
  not Resend's error names.
- `POST /resend/emails` answers `200 { "id" }` like Resend, not herald's
  `202`. `Idempotency-Key` keeps herald's canonical-payload semantics; on
  `/emails/batch` the key is derived per message position, so a retried
  batch dedupes message-by-message. A batch validates every item before
  queueing any — one bad message rejects the whole request.
- List pagination matches Resend exactly: `after` takes the `id` of the
  last item (herald's cursor is the same value), `has_more` mirrors
  `next_cursor`, and `before` returns `400 unsupported_option` — herald
  pages forward only.
- Custom `Message-ID` is supported on `POST /resend/emails` and
  `POST /resend/emails/batch`: put it in `headers` (matched
  case-insensitively). Herald validates it as a canonical RFC 5322
  Message-ID in angle brackets, removes it from the custom headers, and
  stores it as the email's `message_id` (returned on email reads and
  written to the sent MIME header, so reply matching and delivery webhooks
  use the caller value). A malformed value returns `400 invalid_message_id`;
  a duplicate within the project returns `409 message_id_exists`. When
  absent, herald derives the Message-ID as usual. `/v1/emails` still takes
  only the top-level `message_id` field and rejects a `Message-ID` header
  as controlled (`400 invalid_header`).
- `reply_to` takes one address or a list; herald stores the joined
  RFC 5322 header value (`a@x.com, b@x.com`) and returns the bare
  addresses on Resend reads.
- Domain `open_tracking`/`click_tracking` set the project's own open and click
  tracking switches (the same ones `PATCH /v1/settings/tracking` toggles);
  either may be sent independently and domain reads report both stored values.
- Fields herald cannot honor are rejected `422 unsupported_option` rather
  than silently ignored: a `template` given by alias only, mismatched
  `tls: enforced`, non-empty
  `custom_return_path` or `tracking_subdomain`, and
  `domain_id` on key creation, and `before` on
  the paginated email list.
- `attachments` map onto herald's send attachments: Resend's `content`
  (base64) is herald's `content`, and Resend's `path` (an http/https URL)
  is herald's fetched `url` — fetched once at acceptance, SSRF-guarded and
  capped exactly like a `/v1` url attachment, then stored with the email.
  Exactly one of `content`/`path` per item, otherwise `400
  invalid_attachment`; herald's limits apply (10 per email, 5 MiB each,
  10 MiB total, printable UTF-8 filenames without path separators).
  `GET /resend/emails/:id` returns attachment metadata
  (`filename`, `content_type`, `size_bytes`) only, never bytes or the
  source URL.
- `tags` travel as Resend's `[{name, value}]` array and map onto herald's
  `key=value` tag map. `last_event` maps herald statuses onto Resend's
  event names (`delayed` → `delivery_delayed`, `sending` → `queued`;
  `clicked`/`opened` never occur without tracking).
- Domain `records` follow Resend's record shape with one herald
  extension: `record: "DMARC"`, since Resend has no DMARC record type.
  `capabilities.sending`/`capabilities.receiving` are honored onto herald's
  stored domain switches at creation (omitted fields default to `enabled`;
  both `disabled` is `400 invalid_request`) and domain reads report the
  stored switches.
- Timestamps are RFC 3339 (herald's convention), not Resend's
  `YYYY-MM-DD HH:MM:SS.ffffff+00` rendering; both are opaque strings to
  SDKs.
- `POST /resend/emails/:email_id/cancel` cancels a still-`scheduled` email
  (`200 { "object": "email", "id", "status": "canceled" }`), mirroring
  `POST /v1/emails/:id/cancel`; any other status returns
  `409 email_not_cancellable`, an unknown id `404 not_found`.
- `PATCH /resend/emails/:email_id` reschedules a still-`scheduled` email to
  a future RFC 3339 `scheduled_at` (`200 { "object": "email", "id" }`),
  recording another `email.scheduled` event. Any other status returns
  `409 email_not_scheduled`; an unknown or cross-project id returns
  `404 not_found`. Resend's natural-language times are rejected
  `400 invalid_request`.
- `PATCH /resend/domains/:domain_id` partially updates domain capabilities
  (`capabilities.sending` / `receiving`, omitted fields keep their stored
  value, at least one must stay enabled) and the project's open/click tracking
  switches (`open_tracking` / `click_tracking`, independent),
  returning `200 { "object": "domain", "id" }`.
- Templates map onto herald's template store and are always live
  (`status: "published"`, `published_at` is the current version's
  timestamp, `has_unpublished_versions: false`); `POST .../publish` checks
  the template exists and returns `{ "object": "template", "id" }`, and
  `POST .../duplicate` copies the current version under a unique
  ` (copy)` name. `subject` is optional (null when unset; senders must
  override it), `html` is required on create, and `text` is stored only
  when supplied. Variables are inferred from `{{name}}` placeholders and
  returned as string variables with no fallbacks. Resend-only fields —
  non-empty `alias`, `from`, `reply_to`, `variables` definitions and
  `react` — are rejected `422 unsupported_option`. A name already used in
  the project returns `409 template_exists`.
- Audiences map onto herald subscription topics (`/v1/topics`), and an
  audience's contacts are the contacts holding an explicit subscription row
  for that topic. `POST /resend/audiences/:id/contacts` finds or creates the
  project contact by email, then writes a `subscribed` (or `unsubscribed`
  when `unsubscribed: true`) subscription; listing returns those contacts
  with that topic status in `unsubscribed`; removing deletes the subscription
  row and keeps the contact. Deleting an audience deletes the topic and its
  subscription rows, like `DELETE /v1/topics/:id`.
- Contacts map onto herald contacts (`/v1/contacts`); `first_name`,
  `last_name` and `unsubscribed` are stored as the reserved keys
  `first_name`, `last_name` and `unsubscribed` inside the contact's JSON
  properties (hidden from the Resend `properties` object and exposed as
  top-level fields). `unsubscribed` is a contact-level marker and does not
  suppress sends — use topics/subscriptions or suppressions for real
  consent and delivery blocks. Custom property values are strings, numbers,
  booleans or null on input and read back wrapped as `{ "value", "type" }`.
  `topics: [{id, subscription: "opt_in"|"opt_out"}]` writes herald topic
  subscriptions. Resend `segments` assignment cannot be stored because
  herald segments are dynamic filters; any non-empty `segments` returns
  `422 unsupported_option`, while `GET /resend/contacts?segment_id=` filters
  through a saved segment's live definition. Contacts delete by id or email.
- Broadcasts map onto herald broadcasts and the start/fan-out path. Inline
  `subject`/`html`/`text` are materialized into a herald template named
  `Broadcast: <name>` (unique per project; later edits append template
  versions), and `from` must be on a verified, sending-enabled domain.
  `segment_id` (or legacy `audience_id`) resolves to a herald segment
  (`sg_...`) or subscription topic (`top_...`); `topic_id` names an explicit
  topic. A topic-only broadcast reports its topic id in `segment_id`,
  `audience_id` and `topic_id`. `send: true` starts immediately (or schedules
  with a future RFC 3339 `scheduled_at`, which requires `send: true`);
  `POST .../send` starts now or schedules when `scheduled_at` is supplied.
  Status maps `draft`→`draft`, `scheduled`→`scheduled`,
  `sending`/`paused`→`queued`, `completed`→`sent`, `canceled`→`canceled`.
  Only draft/scheduled broadcasts can be edited (beyond name) or deleted
  (`409 broadcast_not_editable` / `409 broadcast_not_deletable`);
  `reply_to`, `preview_text` and `react` are rejected
  `422 unsupported_option`, and natural-language times are
  `400 invalid_request`. Template placeholders use herald's `{{name}}`
  syntax with contact properties as variables; Resend contact placeholders
  such as `{{{contact.first_name}}}` are not parsed.
- Received emails map onto herald inbound messages. `GET
  /resend/emails/receiving` lists newest first with `limit`, `after`/`before`
  ids, `to` (comma-separated recipient list, max 20; herald matches
  case-insensitively), and `start_date`/`end_date` (date or RFC 3339;
  dates cover the whole UTC day). Detail parses the stored raw MIME on read:
  `text`/`html` are the first text/plain and text/html parts, `headers` are
  lower-cased, `attachments` are named MIME parts whose `id` is the MIME part
  path (e.g. `2` or `1.2`), and `authentication` maps herald's SPF/DKIM/DMARC
  verdicts (`none`/`softfail` → `gray`). `html_format=data_uri` (the default)
  inlines `cid:` images whose part has a Content-ID; `html_format=cid` keeps
  the references. `raw` is null because herald keeps raw bytes behind its
  authenticated `GET /v1/inbound/:id/raw` endpoint. Attachment `download_url`
  points at herald's real authenticated
  `GET /v1/inbound/:email_id/attachments/:part` endpoint (send the same API
  key), so `expires_at` is null — herald does not issue expiring CDN URLs.
- `POST /resend/api-keys` returns the plaintext `hk_` key once as `token`.
  `permission: sending_access` maps to the `send` scope only;
  `full_access` maps to all four scopes.

## Provider feedback

Delivery status comes back two ways, both landing on the same
`email.delivered`, `email.delayed`, `email.bounced` and `email.complained`
events:

- **SES over SNS** — `POST /feedback/ses` is the HTTPS subscription target
  for the SES event topic (`HERALD_SES_SNS_TOPIC_ARN` names the accepted
  topic). It takes no API key: SNS `SignatureVersion` 1 and 2 signatures
  are verified against the certificate at `SigningCertURL`, only PEM URLs
  on the regional SNS hosts (`sns.<region>.amazonaws.com`, or
  `.amazonaws.com.cn` in China) are fetched, and `SubscriptionConfirmation`
  messages are confirmed automatically. SES
  `Delivery`, `Bounce` and `Complaint` notifications map onto the events
  above; the email is matched by the RFC `Message-ID` in
  `mail.commonHeaders` (which herald sets to the email id), falling back to
  the provider message id.
- **DSNs through inbound** — a `multipart/report; report-type=delivery-status`
  message accepted by any inbound source is parsed for `Final-Recipient`,
  `Action`, `Status` and `Diagnostic-Code`, and the original `Message-ID`
  from the returned headers part finds the email. Because that Message-ID is
  visible to recipients, it is only a correlation hint: herald applies the
  report only when the inbound envelope recipient is the recipient-bound
  VERP address herald generated for that send and the DSN recipient is one
  of the original recipient rows. The MAC is keyed by `HERALD_SECRET_KEY`
  over the project, email id, recipient and configured `HERALD_BOUNCE_DOMAIN`.
  herald generates that return path for single-recipient handoffs when
  `HERALD_BOUNCE_DOMAIN` is set. Multi-recipient handoffs keep the ordinary
  sender and their DSNs stay unapplied until per-recipient handoffs exist.
  Reports without this proof remain stored inbound mail, never feedback events
  or suppressions. Non-DSN inbound is untouched.

Status only moves forward: a `delivered` email can still go `bounced` (a
late DSN), but `bounced`, `complained`, `failed`, `canceled` and
`suppressed` are terminal — later events are stored, never applied.
Recipient rows follow the same vocabulary. Delivery events include the
email's `message_id` alongside `recipient`, `provider_message_id`, `detail`
and `bounce_class` in their event data (webhook `data.fields`).

Suppression follows ROADMAP §4.7: complaints and hard bounces suppress the
address immediately; a `block`-class bounce (policy rejections, provider
suppression lists) suppresses too; soft bounces suppress after
`HERALD_SOFT_BOUNCE_THRESHOLD` (default 3) inside 7 days.


## Templates (v0.2)

Stored subject/html/text with `{{variable}}` placeholders, versioned. A send
renders one version into the email row itself, so edits never rewrite sent
mail.

- `POST /v1/templates` — `{ "name", "subject", "html"?, "text"?, "format"? }`
  → `201` at version 1. Requires `admin`, like other project configuration.
  `name` is unique per project (`409 template_exists`); at least one of
  `html`/`text` must be non-empty; each body part is at most 1 MiB.
  Placeholder syntax is validated at save time (`400 invalid_template`).
  `format` is `html` (default, raw HTML unchanged) or opt-in `mjml`: `html`
  then holds clean-room MJML source and is compiled to inline HTML at
  preview/send time (`400 invalid_mjml` on malformed or unsupported markup;
  blocks are rejected with `format: mjml`). Templates, versions and
  previews report `format`; existing HTML/text templates are unchanged.
- `GET /v1/templates` — summaries (id, name, current version, subject,
  format, variable names), newest first. Requires `read`.
- `GET /v1/templates/:id` — the current version with content.
- `PATCH /v1/templates/:id` — `{ "subject"?, "html"?, "text"?, "format"? }`;
  omitted fields inherit the current version, an empty `html`/`text` clears
  that part. Every update appends a new version; earlier versions are never
  rewritten. Requires `admin`.
- `GET /v1/templates/:id/versions` — versions newest first, with content,
  cursor-paginated (`limit`/`cursor`, cursor = last version number seen,
  `next_cursor` in the response; unknown cursor → `400 invalid_cursor`).
- `DELETE /v1/templates/:id` — deletes the template and its versions.
  Already-sent emails keep their rendered content and `template_id` /
  `template_version` snapshot. Requires `admin`.
- `POST /v1/templates/:id/preview` — `{ "variables"?, "version"? }` → the
  rendered subject/html/text. Creates no email. Requires `read`.
- `POST /v1/templates/:id/test-send` — `{ "from", "to", "cc"?, "bcc"?,
  "reply_to"?, "headers"?, "tags"?, "variables"?, "version"? }` → `202`.
  Renders and queues a real email through the normal send path, suppression
  checks included. Requires `send`.

MJML: `format: "mjml"` is a clean-room subset compiler (no external
binary or network bridge): `mjml`, `mj-body`, `mj-head`/`mj-title`,
`mj-section`, `mj-column`, `mj-text`, `mj-button`, `mj-image`,
`mj-divider`, `mj-spacer`, `mj-newline` and `mj-raw` compile to inline
styles with no `<mj-*>` tags left; unsupported elements and malformed XML
are `400 invalid_mjml`. Placeholders such as `{{name}}` stay in the MJML
source, are listed in `variables`, and are substituted after compilation in
previews, template sends, broadcasts, triggers and opt-in mail.

Rendering: `{{name}}` and `{{ name }}` substitute a flat string variable;
in HTML bodies the double-brace form HTML-escapes the value and the
triple-brace form `{{{name}}}` inserts it raw, while the subject and text
body always insert the raw value. There are no loops, conditionals or
nested lookups. A literal `{{` in a body is rejected as malformed at save
time — there is no escaping syntax in v0.2. Every placeholder in the rendered parts must have a value —
extra variables are ignored, missing ones fail with `400
missing_variables` naming them. Variable names match
`[A-Za-z_][A-Za-z0-9_]*`, at most 100 entries.

Sending with a template — `POST /v1/emails` gains three optional fields:

- `template_id` — a template in this project. The template provides
  `html`/`text` (sending your own alongside is a `400`), and its subject
  unless you pass `subject`, which is itself rendered with `variables` and
  overrides the template subject.
- `template_version` — pin a version instead of the current one.
- `variables` — the values. Without `template_id` this is a `400`.

The email stores the rendered subject/body plus `template_id`, the resolved
`template_version` and the `variables`, visible on `GET /v1/emails/:id`.

Sending to topic subscribers — `POST /v1/emails` gains an optional
`topic_id` (a subscription topic in this project): recipients whose contact
holds an explicit `unsubscribed` row for the topic are dropped at
acceptance, like suppressions; non-contacts and contacts with no row or a
`subscribed` row still receive. Dropping is acceptance-time only. If every
recipient is dropped the email lands in the terminal `suppressed` status.
An unknown topic is a `400 invalid_request`. Batch items may carry
`template_id`/`topic_id` with the same per-item rules; the Resend layer's `topic_id`
maps onto the same field. The email stores `topic_id`, visible on
`GET /v1/emails/:id`.
Unknown template or version is a `404`; a variable value that puts a newline
in the rendered subject is a `400 invalid_subject`. Idempotency hashes the
client fields (`template_id`, `template_version`, `variables`) before
rendering, so an idempotent replay returns the original email even if the
template has since changed or been deleted.

Dashboard: Mail → Templates is a plain client of these endpoints — it lists
templates, edits subject/HTML/text (each save appends a version), previews a
pinned version with sample variables, test-sends it, compares any two versions
line by line (subject, variables, HTML and plain text), and deletes it.
The HTML block editor writes versioned blocks (persisted per template
version, with generated HTML importable back) through the same template
version endpoints; the spec's template schemas name the block fields.

### `POST /v1/emails/:id/cancel`

Cancels a still-`scheduled` email: `200` with `{ "id", "status": "canceled" }`
and an `email.canceled` event. Any other status returns
`409 email_not_cancellable`; an unknown or cross-project id returns
`404 not_found`. Requires the `send` scope.

## Projects

Project credentials stay project-scoped even on the instance-shaped project
routes. An API key can read, change or delete only its own project; a
dashboard session can manage only projects where the account is an owner or
admin. That tenancy rule is what keeps ownership of a personal workspace
from becoming control over somebody else's project. A signed-in account
normally never needs project creation for its first workspace because
`GET /v1/me` provisions the personal project automatically; explicit
creation is for additional projects. A session with several memberships
sends `Herald-Project` on these routes for the workspace it is acting from;
omitting it there is `400 project_required`, while a single membership is
selected automatically. API keys need no such header because the key already
names its project. The two project-missing
404s are deliberate: `project_not_found` means the
`Herald-Project` selection itself is not openable, while `not_found` on
`/v1/projects/:slug` means that target slug is missing or not administerable.
The dashboard's Projects screen (sidebar, Instance) is this API as a page:
create (first key shown once), rename, open, and delete with the protections
below.

- `GET /v1/projects` — the caller's own project for an API key; projects
  the caller administers for a dashboard session (`id`, `slug`, `name`,
  `created_at`). Requires `projects:admin` or legacy `admin`; a session must
  act from an owner/admin membership.
- `POST /v1/projects` — `{ "slug", "name", "scopes"? }` → `201` with
  `{ "project": {...}, "api_key": { ..., "key": "hk_..." } }`. The first key
  is returned once (only its hash is stored); `scopes` defaults to
  `["admin"]`. Slug must match `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`;
  a duplicate slug is `409 already_exists`. Requires `projects:admin` or
  legacy `admin`; a session must act from an owner/admin membership.
- `GET /v1/projects/:slug` — one project. Requires `projects:admin` or
  legacy `admin`; a session must act from an owner/admin membership and have
  that role in the target project.
- `PATCH /v1/projects/:slug` — `{ "name"?, "default_provider_id"? }`.
  `default_provider_id` names a provider row in this project to use as the
  project default (resolution step 3: a sending domain's own `provider_id`
  wins, then the project default, then the instance env provider);
  explicit `null` clears it. An id naming no provider in this project is
  `400 invalid_provider_id`. At least one field must be present. Requires
  `projects:admin` or legacy `admin`; a session must act from an owner/admin
  membership and have that role in the target project. Project responses
  carry `default_provider_id` (`null` when unset), and a provider that is a
  project default cannot be deleted
  (`409 provider_in_use`) until the default is cleared or changed.
- `DELETE /v1/projects/:slug` — deletes the project and everything in it
  (cascade) → `204`. A dashboard session cannot delete its currently
  selected project (`400 cannot_delete_current_project`); an API key may
  delete only its own project, revoking itself in the same cascade. The
  instance's last project cannot be deleted (`400 cannot_delete_last_project`).
  Requires `projects:admin` or legacy `admin`; a session must act from an
  owner/admin membership and have that role in the target project.


## SMS (v1.0-v1.7)

SMS is a separate channel behind the same suppression and event model:
senders at `/v1/sms/senders` (`twilio`, `sns`, `vonage`, `plivo`, `telnyx`,
`http`, `android`), messages at `/v1/sms/messages` (send, cancel, resend),
inbound at `GET /v1/sms/inbound` (with optional `?wait=0..30` long-poll),
two-way merged conversations at `GET /v1/sms/conversations` and
`GET /v1/sms/conversations/{number}`, inbound and delivery-receipt webhooks
under `/v1/sms-gateway/{twilio,vonage,plivo,telnyx,http}/{sender_id}` (and
`/status`), `sms.received` event emission on every inbound message, and
replies/MMS via `in_reply_to` / `media_urls` (MMS supported on `twilio`,
`plivo`, `telnyx`, and `http`). Scopes are `sms:read` / `sms:send` /
`sms:admin`.

v1.7 SMS phase 2 adds:

- **Versioned SMS templates** at `/v1/sms/templates`: create/list/get,
  PATCH (a changed `body` creates a new version), DELETE, `/versions`, and
  `/preview`. Bodies are 1-1600 characters with `{{variable}}` placeholders;
  sending a message, batch item or broadcast with `template_id` +
  `variables` (and optional `template_version`) renders the body and records
  the template version on the message.
- **Scheduled SMS**: `scheduled_at` (future RFC 3339) on single sends and
  batch items creates status `scheduled`; the worker promotes due rows to
  `queued` (`sms.scheduled` then `sms.queued`), and
  `POST /v1/sms/messages/{id}/cancel` cancels queued or scheduled messages.
- **Batch SMS**: `POST /v1/sms/batch` queues 1-100 independent messages in
  request order; per-item validation, suppression, template rendering,
  scheduling and `idempotency_key` apply, and rejected items carry an error
  object without blocking neighbours.
- **SMS broadcasts/campaigns**: `/v1/sms/broadcasts` create/list/get/delete,
  `/send` and `/cancel`. A broadcast stores a rendered body (from body or
  template), a sender, 1-1000 E.164 recipients and an optional schedule;
  sending queues one message per recipient and gates every recipient against
  `type='sms'` suppressions before handoff (suppressed recipients become
  recorded-only messages and events).
- **Number lookup**: `POST /v1/sms/lookup` validates and normalizes E.164
  (`valid`, `e164`, optional `country_code`); with a `twilio` or `telnyx`
  `sender_id` it also returns live `carrier` and `line_type` metadata.
- **Search and paging**: `GET /v1/sms/messages` and `GET /v1/sms/inbound`
  accept `q` (case-insensitive substring over the number, body and sender
  name) alongside exact `to`/`from_number` filters. The dashboard search
  uses `q` and loads further pages through `next_cursor`.
- **Quiet hours and pacing**: sender `config` accepts
  `quiet_hours_start` / `quiet_hours_end` (`HH:MM`) with
  `quiet_hours_timezone` (IANA, default UTC) and `min_interval_seconds`
  (per-sender pacing; android defaults to 6 s, provider senders default 0).
  Quiet-hour deliveries are deferred to the end of the window without
  counting an attempt; paced senders claim at most one in-flight message
  while waiting out the interval.
- **AWS SNS live monitoring (v1.15)**: `GET /v1/sms/senders/{id}/monitoring`
  (`sms:read`, live key, SNS senders only) uses the sender's stored SigV4
  credentials to read the account `MonthlySpendLimit` and `DefaultSMSType`
  (SNS `GetSMSAttributes`), the latest CloudWatch `AWS/SNS`
  `SMSMonthToDateSpentUSD` datapoint, and the current UTC month's
  `AWS/SMSVoice` text-message parts sent/delivered. The response carries
  `monthly_spend_limit_usd`, `month_to_date_spend_usd`,
  `remaining_budget_usd`, `month_to_date_sent_parts`,
  `month_to_date_delivered_parts`, `delivery_rate`, `spend_metric_at` and
  `checked_at`. Requires `sns:GetSMSAttributes`,
  `cloudwatch:GetMetricStatistics` and `sms-voice:DescribeSpendLimits`; AccessDenied answers
  `502 sms_monitoring_rejected`. The Costs dashboard shows a live card per
  SNS sender with spend-vs-limit and CloudWatch counts.

Full detail: [transports.md](transports.md#sms-text-messages-out-v10) and
the spec operations under `api/openapi.yaml`.

## Push (v1.0-v1.3)

Browser and mobile push behind the same event model: subscriptions at
`/v1/push/subscriptions`, senders at `/v1/push/senders` (`webpush` with
instance VAPID keys, `fcm`, `apns`, `ntfy`, `gotify`), messages at
`/v1/push/messages` (queue, read, cancel), and `GET /v1/push/vapid-public-key`.
Scopes are `push:read` / `push:send` / `push:write`. Detail:
[transports.md](transports.md#push-browser-and-mobile-push-v10).

## Organizations (v1.0-v1.3)

Organizations group projects for agencies: `/v1/organizations` CRUD,
`PATCH /v1/organizations/{orgId}` (monthly message quota enforced at send
acceptance), members (`/v1/organizations/{orgId}/members`), and project
assignment (`/v1/organizations/{orgId}/projects`). The spec operations in
`api/openapi.yaml` are the contract; shape notes live with the Projects
section above.

## v1.1-v1.3 additions (summary)

All routes below are defined in `api/openapi.yaml` and enforced by
`TestRoutesAreInTheSpec`:

- **API key expiry and CIDR allowlists** - `expires_at` and `allowed_cidrs`
  on `/v1/api-keys` (expired keys return `401`; disallowed client IPs return
  `403 ip_not_allowed`).
- **Durable audit log export** - `GET /v1/audit-log/export` (`audit:admin`)
  and operator-token `GET /v1/instance/audit-log/export` stream hash-chained
  `audit_records` as JSONL or CSV (formula-injection escaped).
- **Contact GDPR flows** - `GET /v1/contacts/{id}/export` and GDPR erasure
  endpoint (`DELETE /v1/contacts/{id}` / erasure options) documented in
  `api/openapi.yaml`.
- **Resend webhooks CRUD** - `POST/GET/PATCH/DELETE /resend/webhooks`
  mapped onto herald webhook endpoints with Resend event-name translation.
- **Additional inbound sources** - `jmap`, `gmail` (history pull), `graph`
  (Microsoft Graph delta pull), and `webhook` (generic JSON mapper at
  `POST /v1/inbound/webhook/{token}`). See [transports.md](transports.md).

## Broadcasts and triggers (v0.3)

Broadcasts (`/v1/broadcasts`, start/pause/resume/cancel) fan a template
out to a segment under per-provider throttling, and triggers
(`/v1/triggers`, with `/firings`) map an incoming event to one template
send. Both are specified in `api/openapi.yaml`; the audience concepts
are in the Contacts section above and [ROADMAP.md](../ROADMAP.md).

## DMARC and TLS-RPT reports (v0.5)

Aggregate DMARC reports are read at `/v1/dmarc/reports` and
`/v1/dmarc/summary`, TLS-RPT reports at `/v1/tlsrpt/reports`, both
`read`-scoped and specified in `api/openapi.yaml`.

## Search

`GET /v1/search` is the command palette's backend: one query across
emails, inbound messages, events, contacts, domains and providers by
id, address or subject (scope `search:read`, or legacy `read`). The
spec operation carries the result shapes.

## Email resend

`POST /v1/emails/{id}/resend` (`send` scope) creates a new email copying
a finished (sent/delivered/bounced/failed) message - stored rendered
bodies for a plain send, template re-render for a template send - with
`resend_of` naming the source; non-terminal or unknown ids answer
`409`/`404`. SMS has the mirror at `POST /v1/sms/messages/{id}/resend`.

## Retention settings

Outbound attachment expiration is **off by default**. In Settings > Retention
or with `PATCH /v1/settings/retention` set `{"expire_attachments":true}`
to apply `outbound_days` to file bytes as well. This includes existing files.
The next sweep permanently removes eligible bytes and keeps the metadata.
Back up the database and bucket before enabling it. Setting the flag to
false stops future file expiration. It cannot restore deleted bytes.

`GET`/`PATCH /v1/settings/retention` (`settings:admin` scope) read and change a project's body-retention windows: raw inbound MIME (default 90 days) and outbound html/text bodies (default 30 days), each 0-36500 days (`0` expires on the next sweep). A nightly sweeper in `herald serve` nulls expired bodies and keeps metadata, hashes, recipients and events; emails still `scheduled`/`queued`/`sending` are never nulled. With object storage on, expired inbound raw additionally deletes the stored object and clears its pointer, so retention bounds storage as well as bytes in Postgres. A nulled raw message answers `410 raw_expired` from `GET /v1/inbound/:id/raw` and reprocess. The detail reads report the windows and what is still stored: `GET /v1/emails/:id` carries `body_retention_days`/`body_present` and `GET /v1/inbound/:id` carries `raw_retention_days`/`raw_present`, so clients can tell a swept body from one that was never there. New projects inherit `HERALD_RETENTION_INBOUND_DAYS`/`HERALD_RETENTION_OUTBOUND_DAYS` from `herald init`.

`GET`/`PATCH /v1/settings/alert-thresholds` (`settings:admin` scope) read and change a project's dashboard alert levels as fractions (0.02 = 2%): `bounce_rate` (default 0.02) and `complaint_rate` (default 0.001), each greater than 0 and at most 1, at least one field per PATCH. `GET /v1/stats` reports the configured levels as `thresholds` and the overview gauges compare against them. The same object carries the v0.5 alert delivery targets — `alert_emails` (at most 20 plain addresses; stored lowercased, deduplicated; `[]` clears) and `alert_webhook_url` (an http(s) URL that must resolve only to public addresses, like a webhook endpoint URL; `""` clears). A background evaluator (every 5 minutes, in `serve` and `worker`) compares the trailing-24h `bounced / sent` and `complained / sent` rates — the same definitions as the overview gauges — against the levels; on a breach it mails every `alert_emails` address (from `alerts@` on the project's first sending domain, or the instance bounce domain) and POSTs a JSON notice (`kind`, `project_id`, `rate`, `threshold`, `fired_at`, plus a Slack-compatible `text`) to `alert_webhook_url`. One notice fires per breach episode (`alert_states` dedup): it does not repeat while the rate stays over its level, delivery failures are logged and not retried, and clearing sends no recovery notice.

`GET`/`PATCH /v1/settings/usage-limits` (`settings:admin` scope) hold the
project's spending and usage guardrails: `monthly_message_limit` (live emails
per UTC month, 0 = no project cap; 100000000 maximum), `sms_daily_limit` and
`voice_daily_limit` (per-project daily caps, 0 = instance default; the lower
non-zero value of project and instance applies), and `usage_alert_percent`
(1-100; 0 disables). The project monthly cap is enforced alongside the
organization monthly quota on single sends, batches and broadcast fan-out:
over-limit sends answer `429 project_quota_exceeded` and a broadcast pauses
with `pause_reason: project_quota_exceeded`. Project daily caps return the
existing `429 daily_cap_reached` and also cover SMS batches, broadcasts,
OTP sends and voice calls. When usage reaches `usage_alert_percent` of the
project or organization monthly limit, the alert evaluator fires one
`usage_limit` episode through the project's alert email/webhook targets,
with a `[RESOLVED]` notice when the rate falls back under the threshold.
`GET /v1/stats` reports effective `sms.daily_cap`/`voice.daily_cap` and, for
admins, `limits.project_monthly_limit` and `limits.project_monthly_used`.
The dashboard edits these under Settings → Limits and shows the project cap
on Costs.

## Cross-channel verifications (OTP, v1.7)

`POST /v1/verifications`, `GET /v1/verifications`, `GET /v1/verifications/{id}`, `POST /v1/verifications/{id}/check`, and `POST /v1/verifications/{id}/cancel` manage numeric OTP verification challenges over Email, SMS, or Voice (`verifications:read` / `verifications:write` scopes, excluded from legacy `send`/`read` bundles).

- Plaintext codes are never stored: only a 16-byte random salt and `HMAC-SHA256(secretKey, salt || ":" || code)` are persisted.
- Test-mode API keys (`hk_test_*`) include `test_code` in the `201 Created` response and never send real Email, SMS, or voice calls. Live responses never expose the code. Live email, SMS, and voice challenges queue the corresponding message/call and link its id as `message_id`; test-mode email challenges record an `email.test` sandbox message.
- Enforces a burst limit of 5 challenges per destination per 10 minutes across all statuses (`429 verification_rate_limited`), so canceling does not reset the bucket; channel suppressions (`422 recipient_suppressed`), row-locked constant-time checks, expiry via the Postgres clock, and lockout after `max_attempts` (default 5, range 1-10).
- The challenge row is persisted before the message is dispatched; if dispatch fails the challenge is canceled/failed rather than leaving an untracked live code.
- Emits `verification.created`, `verification.verified`, `verification.failed`, `verification.expired`, and `verification.canceled` events.

## Programmable voice (v1.7)

`POST/GET /v1/voice/senders`, `GET/PATCH/DELETE /v1/voice/senders/{id}` manage project-scoped voice transports: `twilio`, `telnyx`, `plivo`, and a generic self-hosted `http` SIP bridge. Credentials are encrypted at rest and write-only (`credentials_set` reports whether they exist); `from_number` is normalized to E.164. Managing senders needs `voice:admin`; reading needs `voice:read`.

- **Calls:** `POST /v1/voice/calls` queues a programmable call with `tts_text` (optional `tts_voice`, `tts_language`) or a `netguard`-validated `audio_url`, optional `sender_id` (first enabled sender when omitted), `record`, `scheduled_at`, `metadata` object, and `Idempotency-Key` (header or body `idempotency_key`) over the full effective payload. `GET /v1/voice/calls` filters by `status`, `sender_id` or `to`; `GET /v1/voice/calls/{id}` reads one; `POST /v1/voice/calls/{id}/cancel` cancels only `queued`/`scheduled` calls (`409 voice_call_not_cancelable` once dialing starts).
- **DNC:** voice suppressions (`type: "voice"`, E.164 `address`) are checked at accept (`status: "suppressed"`) and again by the worker immediately before every dial. Call state transitions are evented (`voice.queued`, `voice.scheduled`, `voice.dialing`, `voice.ringing`, `voice.in_progress`, `voice.completed`, `voice.busy`, `voice.no_answer`, `voice.failed`, `voice.suppressed`, `voice.canceled`, `voice.inbound`, `voice.test`).
- **Test mode:** a test-mode key (`hk_test_*`) records calls with `mode: "test"` and `status: "test"`, emits `voice.test`, and never hands them to a provider or dials them, even when the project has no voice sender. Live and test calls are listed by the key's mode, and the worker only claims live calls.
- **Status webhooks:** point the provider at `POST /feedback/voice/{twilio|telnyx|plivo|http}/{sender_id}` (Twilio `X-Twilio-Signature` HMAC-SHA1, Telnyx Ed25519 or callback secret, Plivo V3 HMAC, HTTP bridge `X-Herald-Signature` HMAC-SHA256). All four fail closed when the verification material is missing; HTTP bridges require `callback_secret` at sender creation. Unknown outbound statuses are ignored; terminal states never regress. Inbound webhook calls are stored as `voice_inbound_calls` with digits, duration and recording URL.
- **Recordings and inbound logs:** `GET /v1/voice/calls/{id}/recording` proxies the recording through `netguard` with a 25 MiB cap, allowlisted audio content types, `X-Content-Type-Options: nosniff` and a safe `Content-Disposition` (never reflected as HTML). `GET /v1/voice/inbound` and `GET /v1/voice/inbound/{id}` list/read inbound calls (`voice:read`).
- **Posture:** `GET /v1/instance/posture` includes the `voice` subsystem plus additive `airgap` and `observed_external_hosts` (bounded, project-scoped hostnames herald contacted). See [transports.md](transports.md#voice-programmable-calls-v17).
