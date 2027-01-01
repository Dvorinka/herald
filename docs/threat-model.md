# Herald threat model

What herald protects, who it assumes is attacking it, which controls are
actually implemented today, and which risks are knowingly accepted. Every
control below was verified against the code it cites; paths are relative to
the repo root. Where the code enforces less than the roadmap aspires to,
this document says so (§4) rather than repeating the aspiration.

**Review status: no external security review has taken place.** This
document is the published threat model described in ROADMAP §5 (v1.0);
the external review half of that item is still pending — see §5.

## 1. Scope and system overview

Herald is self-hosted email infrastructure: one Go binary plus one
PostgreSQL database (see [architecture.md](architecture.md)). Operators run
it for their own projects or, in multi-project deployments, for several
tenants inside one instance. Mail, keys, and credentials live on the
operator's infrastructure; there is no phone-home telemetry
(ROADMAP §2, principle 8).

### Components

| Component | Where | Trust note |
|---|---|---|
| HTTP API + embedded dashboard | `internal/api/router.go`, `web/`, `web/webui.go` | The only ingress for tenants; dashboard calls the same public `/v1` API as any client |
| Background workers (`cmd/herald/main.go`) | `background.start`: outbox, webhook dispatcher, retention sweeper, broadcast fan-out, alert evaluator, domain health checker, IMAP/JMAP/Gmail/Graph pollers, SMS worker, Push worker | Same binary by default; `herald worker` + `serve --no-worker` splits them. Claims use `FOR UPDATE SKIP LOCKED`; mailbox pullers use renewable Postgres leases |
| PostgreSQL | `internal/store/` | Holds *all* state: messages, queues, sessions, rate buckets, idempotency keys, audit events. Single point of failure in the reference shape (§4) |
| Blob storage | `internal/blobstore/` (S3-compatible) or Postgres `bytea` | Raw inbound MIME and attachment bytes; Postgres keeps pointer + SHA-256 |
| Outbound provider adapters | `internal/provider/` (ses, sesv2, smtp, direct, and HTTP APIs: postmark, mailgun, sendgrid, brevo, scaleway, cloudflare, resend, mailjet, sparkpost, gmail, msgraph, acs, mailersend) | Credentials sealed at rest, write-only via API |
| Inbound sources | HTTPS push (`internal/api/inbound.go`), herald MX on :25 (`internal/smtpd/`), provider webhooks (`internal/api/*_webhook.go`, `internal/api/provider_inbound.go`, `internal/api/ses_inbound.go`, `internal/api/sendgrid_inbound.go`, webhook mapper), pull sources (`internal/imap/`, `internal/jmppoll/`, `internal/gmailpoll/`, `internal/graphpoll/`) | All converge on one persist-then-acknowledge accept path |
| Webhook dispatcher | `internal/webhook/dispatcher.go` | Signed POSTs to tenant endpoints, through the SSRF guard |
| Outbound fetch guard | `internal/netguard/guard.go` | Every herald-initiated HTTP/TCP fetch touching an operator/tenant-supplied target: webhooks, attachment URLs, SNS cert fetch, IMAP/SMTP/SMS egress, OAuth token exchange, alert endpoints |
| MCP server | `cmd/herald-mcp/`, `internal/mcp/`, `internal/api/mcp.go` | 32 advertised task-shaped tools with 71 legacy aliases over stdio and streamable HTTP `POST /mcp` on the API server; carries a tenant API key or dashboard session with the same scopes, project isolation, and audit path as REST (see [mcp.md](mcp.md)) |
| SMS channel | `internal/api/sms*.go`, SMS worker loop, Android gateway (`smsd_...` device tokens), senders: twilio, sns, vonage, plivo, telnyx, http, android | Device tokens are per-sender enrollment secrets, hashed like inbound source tokens; carrier/provider callbacks authenticate by sender path plus provider signature (Twilio/Vonage) where configured |
| Push channel | `internal/api/push*.go`, Push worker loop, `internal/pushprovider/` (WebPush/VAPID, FCM, APNs, ntfy, Gotify) | VAPID private keys are env-only and never stored; FCM/APNs/ntfy/Gotify sender credentials are sealed at rest; subscription endpoints are fetched through the netguard client |

### Trust boundaries

```text
                         ┌──────────── operator host boundary ────────────┐
                         │  env secrets · Postgres · bucket · binary      │
                         │                                                 │
internet senders ──SMTP :25 / push providers──┐                          │
providers ──webhook callbacks (SNS, Mailgun…)─┤                          │
tenants ──hk_ API key──┐                      ├──> herald serve ──> Postgres
users ──session cookie─┴─> HTTPS (operator- ──┘        │            └─> blob store / bytea
                           terminated)                 │
workers: outbox ──> provider adapters ──> SES / SMTP relays / provider APIs / recipient MXs
         webhook dispatcher ──netguard──> tenant webhook endpoints
         IMAP poller ──> mailbox providers (credentials sealed at rest)
         attachment-URL fetch / SNS cert fetch ──netguard──> internet
```

The boundaries that matter, and where each is enforced:

- **B1 — caller → API.** API keys, dashboard sessions, and CSRF checks
  (`internal/api/middleware.go`, `internal/api/auth.go`).
- **B2 — internet → inbound mail.** Unauthenticated-by-design transports
  (MX, provider callbacks) authenticate the *channel* (source token,
  provider signature, or nothing — see §3), never the mail sender.
- **B3 — herald → providers.** Outbound mail and sealed credentials leave
  the instance per domain/project provider selection.
- **B4 — herald → tenant webhooks / fetched URLs.** SSRF-guarded egress
  (`internal/netguard/guard.go`); the tenant endpoint is adversarial from
  herald's perspective.
- **B5 — operator host.** Whoever can read the environment, the database,
  or the bucket can read or impersonate nearly everything (§4). Herald
  assumes the operator host is trusted and says so in
  [SECURITY.md](../SECURITY.md) ("Operator responsibilities").

Out of scope: the operator's deployment security (reverse proxy/TLS
termination, Postgres network isolation, bucket policy), upstream provider
security, and denial of service against an instance the attacker does not
operate a tenant on — these mirror [SECURITY.md](../SECURITY.md).

## 2. Assets and adversaries

### Assets

- **Raw mail and bodies.** Inbound MIME often carries invoices, PII, and
  credentials-in-transit; outbound bodies and attachments likewise.
  [SECURITY.md](../SECURITY.md) names this first.
- **Credentials.** API keys, `ins_` source tokens, session and invite
  tokens, webhook signing secrets, provider credentials, IMAP mailbox
  passwords / OAuth refresh tokens, DKIM private keys, TOTP secrets.
- **Tenant data.** Contacts and audience properties, templates, events,
  suppression lists.
- **The audit/event log.** The record of who changed what; tampering with
  it hides other attacks.
- **Sending reputation and availability.** Domains' SPF/DKIM/DMARC state
  and the instance's ability to keep accepting and delivering mail.

### Adversaries

- **Unauthenticated internet sender.** Anyone who can reach :25, the push
  endpoint, or a provider callback URL. Sends malicious or malformed MIME,
  probes size/recipient limits, and (where the callback is the only
  credential) guesses or reuses leaked path tokens.
- **Malicious or compromised tenant (project).** Holds a valid API key or
  dashboard session for one project and attacks other projects, the
  instance, or herald's egress (SSRF via webhook URLs, attachment URLs,
  provider config).
- **Holder of a stolen API key.** Bounded by that key's scopes and mode;
  the design question is how much damage the scopes permit (§3).
- **Malicious email content.** Crafted MIME/headers aimed at herald's
  parsers, at the dashboard preview, at tenant webhook consumers, and at
  humans who open attachments downstream.
- **SSRF via URLs in content or config.** Attachment URLs on send,
  webhook endpoint URLs, tracking-domain and provider host settings,
  SNS `SigningCertURL`/`SubscribeURL`, IMAP OAuth endpoints.
- **Provider-webhook spoofer.** Forges bounce/complaint/delivery feedback
  or inbound mail at a provider callback, aiming at status manipulation or
  wrongful suppression (§3, §4).
- **Insider / operator-adjacent attacker.** Reads Postgres, the bucket, or
  the process environment (post-compromise); or is a malicious project
  member exceeding their role. Herald's controls assume the operator host
  itself is not hostile (B5), but minimize what a database-only read leaks.

## 3. Threats and mitigations, as implemented

### Authentication and authorization

- **API keys** are 256-bit random values (`hk_live_`/`hk_test_`), stored
  only as SHA-256 hashes with a short display prefix, shown once
  (`internal/apikey/apikey.go`). The same construction covers `ins_`
  inbound-source tokens and dashboard session tokens.
- **Scopes, including per-resource scopes (v1.0, shipped).** Keys carry
  legacy bundles (`send`, `read`, `inbound`, `admin`) and/or fine-grained
  `<resource>:<action>` scopes — there is no wildcard
  (`internal/apikey/apikey.go`, `internal/api/middleware.go` `need()`).
  Legacy bundles keep their historical meaning (`admin` passes every
  scope check; `read` passes every `:read` check; `send` passes the three
  send actions), and a key may mint only scopes it effectively holds
  (`apikey.CanGrant`, enforced in `internal/api/apikeys.go`) — an
  `apikeys:admin`-only key cannot mint a full admin key. Test-mode keys
  cannot manage keys or push inbound mail (`needLiveKey`), so a sandbox
  credential cannot escalate itself into a live one.
- **Dashboard sessions** are 256-bit tokens stored hashed, 30-day TTL,
  `HttpOnly` + `SameSite=Lax`, bound to a stored CSRF secret; mutating
  session calls must echo the CSRF cookie in `X-Herald-CSRF`, compared in
  constant time against the session-bound hash (`internal/api/auth.go`,
  `checkCSRF` in `internal/api/middleware.go`). Bearer-key calls are not
  ambient credentials and skip CSRF.
- **Roles.** Session principals map conservatively: viewer = read-only,
  developer adds send + inbound, admin/owner add every project-scoped
  capability (`roleScopes`, `internal/api/middleware.go`). Scope checks are
  not tenancy checks: project routes additionally confine an API key to its
  own project and a session to member projects; project-management routes
  also require owner/admin in the target project, so a personal workspace
  cannot mint credentials that mutate somebody else's project. Organizations group
  projects and people but **grant no project access** — project
  memberships still gate every project read
  (`internal/api/organizations.go`).
- **SMTP submission (587/465)** accepts only strictly send-only keys
  (`apikey.SendOnly`: exactly `send` or exactly `emails:send`), so a
  leaked app SMTP config cannot read mail
  (`internal/submission/submission.go`); its `Message-ID` acts as the
  submission idempotency key within a project.
- **OIDC SSO** (instance-level, env-configured): authorization-code flow
  with PKCE (S256), state + nonce in short-lived (10 min) `HttpOnly`
  cookies, constant-time state comparison, ID-token verification,
  `(issuer, subject)` identity binding (`user_oidc_identities`), optional
  group-to-role mapping, and **verified-email required before any account is
  linked or created** (`internal/api/oidc.go`, `internal/oidc/`). Partial
  OIDC configuration or a non-HTTPS issuer (loopback exempted for dev)
  refuses startup (`cmd/herald/config.go`). Every callback failure is one
  generic redirect with the reason only in the server log. New OIDC users
  get a random, unknowable password hash, so password sign-in can never
  match them.
- **Passwords** are Argon2id (RFC 9106 first recommendation, parameters in
  the stored PHC string), 12–1024 characters; password change requires
  the current password and revokes other sessions
  (`internal/api/auth.go`, `internal/api/account.go`).
- **TOTP 2FA** is optional per account: the secret is sealed at rest
  (`internal/api/totp.go`), a used time-step code cannot be replayed, and
  recovery codes are stored hashed, shown once.
- **Invites** are hashed tokens with a 7-day TTL, single-pending-per-email,
  accepted only by the invited email's account or by creating that account
  (`internal/api/members.go`).

### Credential sealing

`HERALD_SECRET_KEY` (or the multi-key keyring `HERALD_SECRET_KEYS`, rotated
with `herald secrets rotate`) seals secrets herald must read back: webhook
signing secrets, DKIM private keys, provider credentials, inbound-source
credentials (including IMAP passwords and OAuth refresh tokens), and TOTP
secrets. Sealing is AES-256-GCM with a random nonce prepended
(`internal/secret/secret.go`). Provider and source credentials are
**write-only** through the API - reads return only a `credentials_set`
boolean (`internal/api/providers.go`, `internal/api/inbound_sources.go`).
The blast radius of the instance key is noted in §4.

### Rate limiting

- **API key + project token buckets in Postgres** (defaults 600/min per
  key, 3000/min per project; per-project overrides may replace or disable
  either bucket): a 429 with `Retry-After` when a bucket is empty, nothing
  consumed; store errors fail *closed* with 503 rather than admitting
  unthrottled (`internal/store/ratelimit.go`, `internal/api/middleware.go`).
  Buckets live in Postgres, so the limit is one budget across replicas.
  Session-authenticated calls spend from the user's (and resolved
  project's) bucket when enabled.
- **Unauthenticated callback rate limit:** `callbackRateLimit` caps
  provider feedback webhooks, provider inbound, SMS callbacks, and token
  push per client IP (`HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE`, default
  1200, 0 disables; fails closed with 503).
- **Login throttle:** pre-bind 30 attempts/min per client IP and 10/min per
  account email, counted account-wide in Postgres (not per replica); invite
  acceptance is IP-throttled the same way. Fail-closed on store error
  (`internal/api/auth.go`, `internal/store/loginthrottle.go`).

### Idempotency

`POST /v1/emails` honors `Idempotency-Key` per project for 24 h (unique
constraint + body hash): a retry with the same canonical payload returns
the original email with 200; a changed payload returns
`409 idempotency_conflict`; races are resolved by re-reading the winner
(`internal/store/emails.go`, `internal/api/emails.go`). Attachment URLs
are fetched *before* the email is created, so a failed fetch leaves the
same key safely retryable. Batch sends take per-item keys.

### Webhooks out

Deliveries are signed with the Standard Webhooks scheme: HMAC-SHA256 over
`{webhook-id}.{timestamp}.{body}` with `whsec_` base64 32-byte secrets,
sent as `webhook-id` / `webhook-timestamp` / `webhook-signature`
(`internal/webhook/dispatcher.go`). Secrets are sealed at rest; rotation
keeps the old secret valid as a second signature for 24 h
(`internal/store/webhooks.go`). Delivery is at-least-once with retries and
auto-disable after 5 days of continuous failure; consumers dedupe on
`webhook-id` (ROADMAP §4.6; verification recipe in
[docs/site/recipes/verify-webhook-signature.md](../docs/site/recipes/verify-webhook-signature.md)).

### SSRF-guarded outbound fetches (`internal/netguard`)

`internal/netguard/guard.go` is the single egress policy for
tenant/operator-supplied URLs:

- Only `http`/`https` URLs with a host; the host is resolved and **every**
  resulting address must be public — loopback, private, link-local,
  multicast, unspecified, CGNAT (100.64/10), documentation/reserved
  prefixes, and IPv4 embedded in NAT64/6to4/Teredo are blocked.
- Validation happens at URL creation (webhook endpoints,
  `internal/api/webhooks.go`) **and again at dial time**:
  `dialContext` re-resolves, re-validates, and dials the validated IPs
  directly, so DNS rebinding between check and connect does not reopen the
  hole; redirects re-enter the same dial path. No proxy is used.
- Attachment-URL fetch on send uses the same guard, rejects URLs carrying
  embedded credentials, caps redirects, and caps fetched bytes
  (5 MiB each, 10 MiB total) (`internal/api/emails.go`).
- The SNS helpers fetch certificates/subscription confirmations only from
  AWS SNS host shapes (`internal/feedback/ses.go`), through the guarded
  client; IMAP OAuth token exchanges and alert webhooks ride the same
  guarded client (`cmd/herald/main.go`).
- The only escape hatch is operator-explicit:
  `HERALD_WEBHOOK_PRIVATE_ALLOWLIST` (host/IP/CIDR) allows named private
  targets. Default is deny.

### Provider callback authenticity (B2)

Per-adapter, in `internal/api/*_webhook.go` and the inbound equivalents;
the matrix is also documented in [docs/transports.md](transports.md):

| Surface | Authenticity as implemented |
|---|---|
| SES feedback (`/feedback/ses`) | SNS signature verified against the cert at `SigningCertURL` (AWS hosts only) **and** envelope `TopicArn` must equal the configured `HERALD_SES_SNS_TOPIC_ARN`; endpoint refuses to serve when unconfigured |
| SES inbound (`/v1/inbound/ses/{token}`) | Per-source `ins_` token (hashed, 404 if unknown) **plus** SNS signature; the token binds the notification to this source |
| Mailgun feedback + inbound | HMAC-SHA256 of `timestamp+token` verified when a `signing_key` is stored; otherwise the unguessable path credential (below) |
| SendGrid feedback + inbound parse | ECDSA signature (`X-Twilio-Email-Event-Webhook-Signature`) verified when a public key is stored; inbound otherwise relies on the `ins_` token |
| Resend feedback | Svix signature verified within timestamp tolerance when a signing key is stored |
| Postmark, Brevo, Cloudflare, Scaleway, Mailjet, SparkPost feedback | HTTP Basic Auth, constant-time compared, when a username/password pair is stored |
| Postmark inbound | Basic Auth when a pair is stored; otherwise the `ins_` token |

**The accepted-risk case:** when an operator stores no signing credential
on these adapters, the only credential is the unguessable path value — the
provider row id for feedback webhooks, the `ins_` token for inbound
sources. Ids carry 80 random bits (`internal/id/`), but ids are disclosed
to project members and appear in payloads/logs; they are not designed
secrets. A forged feedback event can flip statuses and, via bounce/
complaint handling, suppress a victim address in that project; a forged
inbound post stores mail in the project. Operators who expose these
callbacks should configure the signing credential / Basic Auth pair. This
is listed again in §4 because it is the sharpest known gap.

### Inbound mail: store-before-acknowledge and dedupe

Every source — push (`POST /v1/inbound`, `inbound` scope or `ins_` token),
MX, provider webhook, IMAP — commits the raw bytes and envelope **before**
acknowledging (202 / SMTP 250 / IMAP flag); failures answer so the sender
retries (`internal/store/inbound.go`, `internal/smtpd/smtpd.go`,
`docs/architecture.md`). Size is capped (40 MiB default,
`HERALD_INBOUND_MAX_BYTES`) and over-size/unauthenticated input stores
nothing. The MX listener checks recipients against receiving domains at
`RCPT`, caps message/recipients/line length, and caps concurrent
connections per IP (32, per process). Dedupe is asymmetric by design:
exact SHA-256 retries collapse; a transport-shifted copy dedupes only when
`Message-ID` **and** the end-to-end content fingerprint match, and is still
stored as a `duplicate` row without a second logical `inbound.received`.
Fingerprint-unprovable rewrites fail open (may double-fire, never suppress
mail). Blob reads re-verify the SHA-256 and error on mismatch
(`internal/store/inbound.go`). Herald does **not** scan content itself:
spam/virus verdicts are surfaced from the source (or an optional rspamd
hook) — tenant consumers must treat stored mail and webhook payloads as
untrusted input (ROADMAP §5, v0.4).

### Suppression and unsubscribe abuse

Suppressions are checked at send acceptance **and again before every
provider handoff**, per recipient, per project; a failed recheck suppresses
instead of calling the provider (`internal/outbox/worker.go`,
`internal/store/suppressions.go`). Hard bounces auto-suppress; soft bounces
suppress past a threshold (default 3 in 7 days, env-configurable). The
abuse case is forged feedback reaching that machinery — see the
path-credential case above; the API-side suppression endpoints themselves
require `suppressions:write`.

One-click unsubscribe (RFC 8058), the preference center, and double opt-in
run on signed, expiring, purpose-gated HMAC tokens
(`internal/optintoken/optintoken.go`, `internal/api/preferences.go`): a
confirmation token cannot open the preference center and vice versa. A
leaked token grants unsubscribe/preference capability for that one
contact/topic until expiry — it grants nothing else. `List-Unsubscribe`
values are shape-validated before they can be sent
(`internal/provider/mime.go`).

### Tenancy isolation

Handlers derive the tenant from the authenticated principal —
`keyOf(c).ProjectID` (API key's project, or the session's resolved
membership project) — and pass it to every store call
(`internal/api/middleware.go`). Tenant-facing store reads filter
`project_id = $1 AND id = $2` (spot-checks: `GetEmail` in
`internal/store/emails.go`, `GetInbound`/`GetInboundRaw` in
`internal/store/inbound.go`), so another project's id returns
`ErrNotFound` → 404, indistinguishable from nonexistent. For sessions,
`Herald-Project` resolves only among the user's memberships
(`resolveSessionProject`); for keys, a mismatched `Herald-Project` is a
403 `project_mismatch`. Worker-side store methods act on claimed row ids
inside herald's trusted boundary (e.g. credential rotation in
`internal/store/inbound_sources.go`); the project boundary is enforced at
the authenticated handlers and claim queries. This is convention-plus-
review, not database row-level security — a future query that forgets the
project filter is a cross-tenant leak, which is why the pattern is
deliberate and uniform.

### TLS stance

Herald does **not** terminate TLS for the HTTP API. It listens on plain
HTTP and the operator terminates TLS in front (`HERALD_ADDR` behind a
proxy; [SECURITY.md](../SECURITY.md), [deploy.md](deploy.md)). Session and
CSRF cookies get the `Secure` attribute only when herald sees TLS itself
**or** the operator sets `HERALD_SECURE_COOKIES=true` — herald deliberately
does not infer this from client-controlled `X-Forwarded-Proto`, so an
operator who forgets the flag behind an HTTPS proxy runs non-`Secure`
cookies. Forwarded-client headers are likewise ignored unless
`HERALD_TRUSTED_PROXIES` names the exact proxy IP/CIDRs; without it, the
login throttle's per-IP bucket sees the proxy's address (a shared bucket),
and session provenance records the peer (proxy) IP (`internal/api/auth.go`,
`cmd/herald/config.go`, `docs/deploy.md`). SMTP-side TLS is herald's own:
submission requires certificate files for STARTTLS/implicit TLS, the MX
listener offers STARTTLS when a cert is configured, and `direct` delivery
uses opportunistic STARTTLS with the certificate verified against the MX
hostname (TLS ≥ 1.2) — falling back to plaintext when the recipient server
does not advertise STARTTLS (`internal/provider/direct.go`).

### Error shape, logging, and information leakage

All API failures go through `fail` (`internal/api/middleware.go`): a stable
`code`, a message that says what happened and what to do, and the
`request_id`. Messages carry no secrets or internals; panics are logged
with stack server-side and answered with a generic `internal_error`. The
access log records method/route-template/status/duration/request_id and
key/project ids — never headers or bodies, which carry keys and mail.
`/openapi.json`, `/healthz`, `/readyz`, and `/metrics` are unauthenticated
by design for probes/scraping (see [api-stability.md](api-stability.md));
metrics labels use route templates, never raw paths or ids
(`internal/api/metrics.go`), and the router comment says to keep `/metrics`
on a private network. The dashboard previews mail HTML in a sandboxed
iframe (`sandbox=""`) behind a `default-src 'none'` CSP, so script in a
message cannot execute in the dashboard origin
(`web/src/routes/email.tsx`, `web/src/routes/inbound-message.tsx`).

### Enumeration and timing

Where the code addresses it: unknown-email logins run a dummy Argon2id
check so timing does not enumerate accounts; wrong password and wrong TOTP
code return the identical `invalid_credentials`; CSRF hashes, Basic Auth
pairs, Mailgun form signatures, and opt-in tokens are compared in constant
time (`internal/api/auth.go`, `internal/api/totp.go`,
`internal/api/middleware.go`); OIDC failures are one generic redirect;
unknown inbound source tokens answer the same 404 as implausible ones.
Residuals: `GET /v1/me` answers `bootstrap_required` on an instance with
no users (by design, for first-run setup); `need()` messages name the
missing scope to the (authenticated) caller; no general timing
hardening beyond the login path is claimed.

### Audit log

Admin actions are events rows carrying actor (API key id or user id) and
actor IP, written in the same transaction as the change
(`internal/store/events.go`), mirrored into durable hash-chained
`audit_records` (`internal/store/audit.go`, surviving project deletion).
`GET /v1/audit-log` and `GET /v1/audit-log/export` (JSONL/CSV, formula-safe)
require `audit:admin` (or legacy admin) and are project-scoped;
`GET /v1/instance/audit-log/export` exports the full chain under an operator
token (`internal/api/audit.go`). OIDC sign-ins have no project yet, so they
are a structured log line (user id + peer IP), not an event row
(`internal/api/oidc.go`). The log still lives in Postgres - external SIEM
shipping relies on exporting from these endpoints.

## 4. Known limitations and accepted risks

Honest list, roughly by blast radius. None of these are secret; several are
also stated in [deploy.md](deploy.md).

1. **One instance secret seals everything.** `HERALD_SECRET_KEY` is the
   AES key for provider credentials, DKIM private keys, webhook secrets,
   inbound-source credentials (IMAP passwords, OAuth refresh tokens), and
   TOTP secrets — and the same bytes are reused directly as the HMAC key
   for opt-in/unsubscribe tokens (`internal/api/preferences.go`) and
   broadcast token minting (`cmd/herald/main.go`). There is no per-tenant
   or per-purpose key separation. Compromise of the env key plus a
   database read unseals every tenant's stored secrets; loss of the key
   makes them unreadable. All replicas must share the key
   ([deploy.md](deploy.md)).
2. **Path-as-credential provider callbacks.** Where no signing key /
   public key / Basic Auth pair is stored, provider feedback and some
   inbound adapters authenticate only by an unguessable path id/token
   (§3). Forged feedback can suppress addresses and flip statuses; forged
   inbound mail lands in the project. Configure the signing credential.
3. **Legacy scope bundles stay broad.** Per-resource scopes shipped in
   v1.0, and API key expiry plus CIDR allowlists shipped in v1.3 (`#354`),
   but `admin` still passes every scope check and `read` passes every
   `:read` check, and dashboard roles are coarse (viewer reads everything
   readable in the project).
4. **Raw mail is plaintext at rest.** Bodies live unencrypted in Postgres
   `bytea` or the S3 bucket; herald adds no application-level encryption.
   Database/bucket encryption, retention defaults (raw inbound 90 days,
   outbound bodies 30 days, metadata/events kept until deleted — ROADMAP
   §4.8), and bucket access policy are the operator's. A database-only
   reader gets mail bodies, though not sealed credentials or key material
   (hashes only).
5. **Postgres is a single point of failure** in the reference shape; HA
   replicas still share one Postgres unless the operator runs HA Postgres
   underneath (`docs/deploy.md`). Sessions, buckets, queues, and the audit
   log all die with it.
6. **At-least-once at the edges.** A crash mid-provider-handoff can
   duplicate one send; webhook retries redeliver (consumers dedupe on
   `webhook-id`); shifted-copy inbound dedupe fails open. Exactly-once is
   claimed for *claiming* (`FOR UPDATE SKIP LOCKED`), not for transport.
7. **Operator-terminated TLS, manual cookie flag.** See §3: forget
   `HERALD_SECURE_COOKIES=true` behind an HTTPS proxy and session cookies
   are not `Secure`; misconfigure `HERALD_TRUSTED_PROXIES` wide and the
   login throttle becomes spoofable again.
8. **IMAP/pull credentials are long-lived and shared-key sealed.** Mailbox
   passwords (or OAuth refresh token + client secret) sit sealed under the
   instance keyring (§4.1). Single-owner renewable Postgres leases and fenced
   OAuth refresh (`#336`) now prevent multi-replica double-polling and refresh
   races; credential rotation remains the operator's responsibility.
9. **Unauthenticated operational surface.** `/metrics`, `/openapi.json`,
   `/healthz`, `/readyz` answer without credentials (by design - keep
   `/metrics` private). Unauthenticated callback endpoints are now capped
   per client IP by `HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE`; the MX per-IP
   connection cap remains per-process (effective value multiplies by replica
   count).
10. **Session-authenticated calls share the user/project limiter.** When
    rate limits are enabled, dashboard sessions spend from `user:<id>` /
    `session:<project>:<user>` buckets; setting limits to `0` disables them.
11. **Bootstrap window.** On a fresh instance with no users, whoever
    reaches the setup form first creates the first account. (Once projects
    exist, bootstrap requires a project's legacy `admin` API key.) Do not expose an
    unbootstrapped instance to a hostile network.
12. **No content scanning.** Herald stores and forwards mail as-is;
    antivirus/spam verdicts come from sources, not herald. Tenant systems
    consuming inbound webhooks must scan and sanitize themselves.
13. **Audit log is hash-chained in Postgres, not externally replicated.**
    `audit_records` links rows by SHA-256 hash chain (including auth lifecycle
    events: `auth.bootstrap`, `auth.login.succeeded`, `auth.login.failed`,
    `auth.logout`, `auth.password.changed`, `auth.totp.*`, `auth.session.*`)
    and survives project deletion, with JSONL/CSV export endpoints for SIEM
    ingestion and integrity verification via `GET /v1/audit-log/verify` and
    `herald backup verify`. A database superuser who rewrites the whole chain
    remains out of scope until exported off-host.
14. **Hardening controls added in v1.13 security pass.**
    - Outbound SSRF/egress guard (`internal/netguard`) covers webhooks,
      attachment URLs (preserving HTTPS-downgrade, userinfo, and cross-origin
      header-stripping checks on redirects), push sender probes and URLs,
      tenant-configured SMTP relays, direct MX delivery (including before
      proxying), and rspamd HTTP calls; reserved IPv6/IPv4 ranges are blocked
      and rejections increment `herald_ssrf_blocked_total`.
    - SMTP server enforces strict RFC 5321 `<CR><LF>.<CR><LF>` DATA
      termination (preventing bare-LF SMTP smuggling), rejects control chars in
      `EHLO`/`HELO`, caps global connections (512), caps SMTP client/relay
      reply lines (16 KiB) and continuations (64), caps submission multipart
      nesting depth (32), and throttles repeated submission AUTH failures.
    - DKIM verification rejects deprecated `rsa-sha1`, rejects `l=0`, parses
      `x=`/`l=` strictly with `strconv.ParseInt`, caps verified signatures at
      10 per message, and caps message reads at 50 MiB.
    - HTTP edge applies `X-Content-Type-Options: nosniff`,
      `X-Frame-Options: DENY`, `Referrer-Policy`, `Permissions-Policy`, HSTS
      when TLS/`HERALD_SECURE_COOKIES` is active, `Cache-Control: no-store` on
      authenticated surfaces, strict dashboard CSP, `default-src 'none'; sandbox`
      on untrusted downloads, `Referrer-Policy: no-referrer` on public token
      pages, default 2 MiB JSON body limits, and 64 KiB `MaxHeaderBytes`.
    - Opt-in tokens and OTP HMAC digests derive domain-separated subkeys via
      `secret.DeriveSubkey` with keyring + legacy raw-key verification fallback;
      SMS `callback_secret` values are sealed in `credentials_encrypted`.
    - Opt-in `HERALD_STRICT_CALLBACK_AUTH=true` makes optional-auth provider
      callbacks fail closed (`401 callback_auth_required`).
    - OIDC enforces HTTPS discovery endpoints (loopback HTTP only when issuer
      is loopback HTTP), `azp` claim validation, `kty == "RSA"`, odd `exp >= 3`,
      RSA >= 2048 bits, and constant-time nonce checks.
    - Security telemetry exports bounded Prometheus counters
      `herald_auth_failures_total{reason}`,
      `herald_rate_limit_rejections_total{surface}`, and
      `herald_ssrf_blocked_total`; `GET /v1/instance/posture` exposes
      non-secret `security_warnings` and `security_controls`.
15. **CI fuzzing and release attestation status.** Seven Go `Fuzz*` targets
    run in CI (`FuzzParse`, `FuzzDedupeHash`, `FuzzParts`, `FuzzParseDSN`,
    `FuzzVerifyVERP`, `FuzzSignAndVerify`, `FuzzRender` in
    `.github/workflows/ci.yml`), HEXU scans run on push/PR/schedule
    (`.github/workflows/hexu-scan.yml`), and releases run `govulncheck`,
    attach a source CycloneDX SBOM, and sign/attest container images when a
    registry digest is pushed (`.github/workflows/release.yml`). Note that
    while the GHCR package ACL excludes the workflow token and no Docker Hub
    secret is configured, releases publish binaries + source SBOM without a
    pushed image digest.

### Post-quantum and enterprise hardening (v1.17)

- **Hybrid post-quantum TLS (`internal/pqc/tls.go`).** All outbound
  (`internal/netguard/guard.go`, `internal/provider/{smtp,direct}.go`,
  `internal/imap/client.go`, `cmd/herald/doctor_mx.go`) and inbound TLS
  listeners (`cmd/herald/mx_tls.go`, ACME MX, submission TLS) use Go 1.27
  stdlib hybrid KEM groups (`X25519MLKEM768`, `SecP256r1MLKEM768`,
  `SecP384r1MLKEM1024`) in `hybrid` mode by default, `strict` (TLS 1.3 +
  PQ/hybrid only), or `classic` via `HERALD_TLS_PQ_MODE`. Handshake group
  counts are exported on `herald_tls_handshakes_total` and
  `GET /v1/instance/posture`.
- **HKDF v2 scoped sealing (`internal/secret/secret.go`).** Per-project,
  per-purpose RFC 5869 HKDF-SHA256 subkeys seal values under `v2:` with AAD
  binding `(keyid, projectID, purpose)`, falling back cleanly on read to
  `v1:` and legacy rows. Offline backup archives support hybrid
  `MLKEM768-X25519` HPKE chunked streaming encryption (`herald secrets
  pq-keygen`, `herald backup seal|open`).
- **ML-DSA-65 dual-signed webhooks & audit checkpoints
  (`internal/pqc/mldsa.go`).** When `HERALD_WEBHOOK_PQ_SIGNING_KEY` is set,
  outgoing webhooks and SIEM batches carry `webhook-signature-pq`
  (`mldsa65,<b64>`) and `webhook-signature-pq-key-id` alongside Standard
  Webhooks HMAC-SHA256; public keys are published at
  `GET /.well-known/herald-webhook-keys.json` and
  `GET /v1/webhook-endpoints/public-keys`. When `HERALD_AUDIT_PQ_SIGNING_KEY`
  is set, `GET /v1/audit-log/checkpoint` emits FIPS 204 ML-DSA-65 signed
  head checkpoints verifiable offline via `herald audit verify-checkpoint`.
- **Opt-in body encryption at rest (`internal/store/bodycrypt.go`).**
  Controlled globally (`HERALD_ENCRYPT_BODIES_AT_REST`) or per project
  (`PATCH /v1/settings/security` `encrypt_bodies_at_rest`). New inbound raw
  MIME (both bytea and S3) and outbound `html`, `text`, and `raw_mime` are
  sealed under `hbenc1:` with project/purpose HKDF separation. Plaintext
  SHA-256 digests and deduplication stay intact (decryption runs before the
  integrity check on S3 reads).
- **Project security policy & SIEM forwarder (`internal/api/security_settings.go`,
  `internal/auditforwarder/`).** `require_totp` blocks project-scoped
  dashboard sessions (`403 totp_required`) while leaving `/v1/me*` open for
  TOTP enrollment. Durable `audit_records` can be streamed in signed batches
  to a `netguard`-validated, write-only sealed SIEM webhook URL; cursor
  advancement happens strictly after 2xx responses.

## 5. Security review status and disclosure

- **External security review: pending.** No third-party audit, pen test,
  or review of this codebase is claimed anywhere in this document. The
  ROADMAP v1.0 item ("External security review; published threat model")
  is therefore left unticked: the threat-model half is this file; the
  review half has not happened. Claims above are self-verified against
  code (citations per section) and exercised by the test suite, which is
  not a substitute for independent review.
- **Responsible disclosure** follows [SECURITY.md](../SECURITY.md), which
  is the source of truth for contact routes (GitHub private vulnerability
  reporting preferred; note that file also records that PGP is not set up
  yet). This document deliberately does not duplicate or invent contact
  details — if they change, change them there.
- **Scope of a future review** should prioritize §4.1–4.3 (single-key
  sealing, path-as-credential callbacks, scope granularity), the
  netguard dial path, the inbound parsers, and the project-scoping
  convention in `internal/store/`.
