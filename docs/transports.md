# Transports

How mail gets into herald and out of it. This is the design every transport
follows. The release each one ships in is in the [plan](#release-plan) at the
end and in [ROADMAP.md](../ROADMAP.md).

## The idea

Herald has a **fixed core** and **interchangeable edges**.

The core stays the same whichever transport carries the mail: the API, the
store-before-acknowledge rule, the outbox, suppressions, the event log,
webhooks, raw retrieval and the dashboard. A transport only moves bytes
across the edge. It never adds its own events, tables for messages, or
special cases in the core.

So the operator picks how mail travels, and the app sees the same thing
either way:

- **Port 25 is a choice, not a requirement.** Keep it closed and have a
  provider push mail to you over HTTPS, or open it and let herald be your MX.
- **Delivery is a choice too.** Hand mail to SES, to any SMTP relay, to a
  provider's API, or let herald deliver straight to the recipient's server.
- **Mix them.** A domain can receive through its MX and a push fallback at
  once, and send through one provider with another as failover.

The defaults favour the least operational work, which means push in and a
provider out. They are defaults, not limits.

```
INBOUND
  push      HTTPS POST /v1/inbound ──┐
  smtp      herald as your MX, :25 ──┤
  provider  a provider's webhook ────┼──> store raw, then acknowledge ──> core
  imap      pull from a mailbox ─────┘

OUTBOUND
  POST /v1/emails ──────────┐                           ┌──> ses         Amazon SES
                            ├──> suppressions, outbox ──┼──> smtp        any relay, or a local MTA
  submission  :587 / :465 ──┘                           ├──> http:*      a provider's API
                                                        ├──> cloudflare  Email Service
                                                        └──> direct      to the recipient's MX
```

## What every transport shares

This is the contract. A transport that breaks one of these rules does not
ship.

| Rule | Inbound sources | Outbound providers |
|---|---|---|
| Durability | Acknowledge only after the raw bytes are committed: the `202`, the `250` to `DATA`, the IMAP flag or delete. On any failure, answer so the sender retries. | The message is in the outbox before the first attempt. A crash mid-send retries, it never loses the message. |
| Suppressions | n/a | Checked on every recipient before handoff, whichever provider it is (ROADMAP §4.7). |
| Duplicates | Byte-identical retries dedupe on SHA-256. A shifted copy is stored as a duplicate only when `Message-ID` and the end-to-end content fingerprint (non-transport headers plus exact body) both match; distinct content under the same Message-ID is processed as new mail. | `Idempotency-Key` on the API, `Message-ID` on submission. |
| Events | `inbound.received` and `inbound.failed`, with `data.source` naming the source. | The `email.*` events, with `data.provider` naming the provider. |
| Raw | `GET /v1/inbound/:id/raw` is byte-identical, whatever the source. | The provider's raw response is kept on the event. |
| Errors | Size and auth failures store nothing and are refused at the door. | Every error is classed as transient (retry with backoff) or permanent (`failed`); recipient-specific permanent rejections name the recipient so the core can auto-suppress the hard bounce. |
| Size | One limit for every source: 40 MB by default. | The provider's own limit, checked before handoff. |
| Secrets | Ingest tokens and mailbox credentials are hashed or encrypted, write-only, never logged. | Same for provider credentials and DKIM keys. |

## Inbound sources

### `push`: HTTPS (v0.1)

A pusher sends the raw message to `POST /v1/inbound` with an API key that has
the `inbound` scope. See [docs/api.md](api.md#inbound).

- **Pick it when** port 25 is closed or you'd rather not run it: a laptop, a
  home lab, a platform without inbound TCP, or a provider already holds your
  MX.
- **Pushers:** a Cloudflare Email Routing Worker (free on every Cloudflare
  plan), SES with a Lambda, a cron script, or `curl`. Reference
  implementations live in [`examples/`](../examples/): the
  [Cloudflare Worker](../examples/cloudflare-email-worker/) writes to R2
  first, and the [SES Lambda](../examples/ses-s3-lambda/) reads the raw object
  SES wrote to S3 first. Both reference pushers use the JSON/base64 shape so
  envelope recipients remain structured data. Importing old mail is just
  pushing it: a script that posts each `.eml` file.
- **Acknowledges with** `202` after commit. A pusher retries on anything
  else. Both reference pushers keep an independent object copy before calling
  herald, so herald being down means a delay, not a loss.

#### Packaged pushers (v0.4)

Two ready-made pushers live in [`examples/`](../examples/), copy-pasteable
and tested against a local herald. Both follow the same contract, and both
keep their own durable copy (R2, S3) before pushing, so a herald outage is
a delay, never a loss:

| Template | Trigger | Durable copy first |
|---|---|---|
| [Cloudflare Worker](../examples/cloudflare-email-worker/README.md) | Email Routing invokes the Worker once per envelope recipient | R2 object, then SMTP tempfail on any failure |
| [SES Lambda](../examples/ses-s3-lambda/README.md) | SNS `Received` notification (primary) or S3 `ObjectCreated` | The S3 object SES already wrote; Lambda retry on any failure |

The contract they implement:

| Rule | Detail |
|---|---|
| Auth | Either an `hk_` API key with only the `inbound` scope pushing JSON/base64 (`{"raw": ..., "recipients": [...]}`) to `POST /v1/inbound`, or a managed `push` source's per-source `ins_` token (shown once, stored as a hash, rotating revokes the old one at once) pushing the raw MIME (`Content-Type: message/rfc822`, envelope recipients in `X-Herald-Rcpt-To`) to `POST /v1/inbound-sources/{id}/push`. Credentials live in the platform secret store (`wrangler secret`, Lambda env encryption), never in the template source. |
| Acknowledge | `202` only after herald commits the raw bytes. A packaged pusher returns normally only then; anything else throws, which the platform turns into a temporary SMTP failure (Cloudflare) or a Lambda retry (SES), so the sender tries again. Never permanently reject for a herald-side failure — the sender would give up and the mail would be lost. |
| Duplicates | Byte-identical retries dedupe on SHA-256 and return the original inbound id; a shifted copy is a duplicate row only when `Message-ID` and the content fingerprint match. Replaying a backup object is always safe. |
| Size | The one inbound limit (40 MB by default) applies to pushers too; an over-size message is refused and stores nothing, so the pusher's own copy is the only one left. |

Two selection notes. The Cloudflare Worker is invoked once per envelope
recipient, and the raw shape's `X-Herald-Rcpt-To` header is split on
commas by herald — a quoted-comma localpart therefore needs the JSON
shape (API-key mode). And for SES, if you need no Lambda at all, use the
native `ses` source below: SNS posts straight to herald, which reads the
S3 object itself. The Lambda templates are for operators who already
have mail landing in S3 or a function in the path.

### `smtp`: herald is your MX (v0.2)

Herald listens for SMTP itself, so the sending server talks to herald
directly with nothing in between.

- **Pick it when** you have a host with a public IP and want no third party
  on the inbound path. Inbound port 25 is open on most VPS providers. Clouds
  usually block *outbound* 25, which matters only for `direct` delivery.
- **Setup:** set `HERALD_SMTP_MX_ADDR` (for example `:2525`) and
  `HERALD_SMTP_MX_DOMAIN`, map port 25 to it in Compose so the process never
  needs root, and publish `MX 10 mx.example.com` for each receiving domain.
  For inbound-only domains (such as `in.example.com`), create the domain with
  `sending: false, receiving: true` on `POST /v1/domains` (or select
  **Receiving only** in setup). Herald skips outbound provider/DKIM setup and
  lists only the required `MX 10 <HERALD_SMTP_MX_DOMAIN>` record (on
  send+receive domains it is surfaced as recommended with `required: false`
  so external MX setups never regress). Verify the
  DNS record, port 25 reachability, and STARTTLS certificate with
  `herald doctor mx --domain in.example.com`.
- **MTA-STS host alignment:** when `mta_sts_mode` is `testing` or `enforce`,
  `GET /v1/domains/{id}/mta-sts.txt` emits the exact `mx: <HERALD_SMTP_MX_DOMAIN>`
  host when built-in MX is configured outside `*.<domain>` (otherwise
  `mx: *.<domain>`).
- **Acknowledges with** `250` to `DATA`, sent only after the commit. If the
  database is unavailable herald answers `451 4.3.0`, and the sending server
  retries for days, so nothing bounces. The listener advertises `8BITMIME`,
  records the sending peer IP on the stored inbound message, and ingests
  DSN/ARF feedback reports delivered over MX.
- **Refuses at the door:** an unknown or non-receiving domain gets `550 5.7.1`
  (herald is never an open relay). In v0.2 any localpart on a receiving domain
  is accepted; explicit address routing is v0.4. A message over the limit gets
  `552 5.3.4` (advertised with `SIZE`).
- **TLS:** offers STARTTLS with a certificate from files
  (`HERALD_SMTP_MX_TLS_CERT_FILE` / `HERALD_SMTP_MX_TLS_KEY_FILE`, checked
  for renewal every 10 s and hot-reloaded without restarting herald; a bad
  overwrite keeps the previous valid certificate) or ACME
  (`HERALD_SMTP_MX_ACME=true` with a real `HERALD_SMTP_MX_DOMAIN`;
  TLS-ALPN-01 issuance requires port 443 to reach the ACME listener, and
  certificates are cached under `HERALD_SMTP_MX_ACME_CACHE_DIR` or the user
  cache dir). TLS is opportunistic by default, as for any MX. Hosting an
  MTA-STS policy and ingesting TLS-RPT reports shipped in v0.5.
- **Authentication results:** herald parses the `Authentication-Results`
  header a sending server stamped (SPF/DKIM/DMARC/ARC pass/fail as
  metadata). With `HERALD_SMTP_MX_VERIFY_AUTH=true` it also runs live
  SPF/DKIM/DMARC evaluation and prepends its own `Authentication-Results`
  to the stored copy; with `HERALD_SMTP_MX_RSPAMD_URL` set, a rspamd
  `/checkv2` verdict attaches as `X-Herald-Rspamd` (fail-open). Results
  never cause a rejection by themselves; routing rules (v0.4) can act
  on them.
- **Abuse limits:** connection caps per IP, the RFC 5321 command timeouts,
  and a limit on recipients per message. Herald does not scan for spam or
  viruses itself; set `HERALD_SMTP_MX_RSPAMD_URL` to enable the optional
  fail-open rspamd `/checkv2` hook (shipped in v1.1/v1.3).
- **Many recipients** share one stored raw message with one envelope listing
  them all.

### `provider`: a provider's inbound webhook (v0.4)

An adapter per provider receives that provider's own inbound format, checks
that the request really came from the provider, pulls out the raw message and
envelope, and hands them to `Accept`. Herald still answers `2xx` only after
the commit.

| Provider | How the raw message arrives |
|---|---|
| Amazon SES | A receipt rule writes to S3 and notifies SNS. Herald reads the object from S3, so no Lambda is needed. |
| Mailgun | A route forwards (with MIME) to `POST /v1/inbound/mailgun/{token}` as multipart; the raw message arrives in `message` (or `body-mime`). Without it, herald reconstructs from the posted fields (best-effort, no attachments or original headers). |
| Postmark | The inbound webhook posts JSON to `POST /v1/inbound/postmark/{token}`; `RawEmail` (base64 RFC 822, raw-content option on) is decoded and stored byte-identical. |
| SendGrid | Inbound Parse with the raw option posts the full message as one field. |
| Cloudflare | Email Routing to a Worker, which is the `push` source with a template. |

Each adapter ships only when it has been tested against the provider's real
payload, recorded as a fixture with fictional data. The spec gains one route
per adapter when that adapter lands, and never before.

The SES adapter shipped in v0.4 as its own `ses` source type (not `provider`):
create one with AWS credentials (`access_key_id`, `secret_access_key`,
`region`) sealed at rest and a per-source token shown once. Point the receipt
rule's SNS topic at `POST /v1/inbound/ses/{token}`; herald verifies the SNS
signature, confirms subscriptions, fetches the object the receipt's S3 action
names (`receipt.action.bucketName`/`objectKey`) with those credentials, and
stores it (source `ses`, envelope recipients `receipt.recipients`) before
answering `200`. A failed S3 fetch answers `503` so SNS retries; the SES
setup-test notification is answered and ignored. Unknown or disabled tokens
answer `404`.

For a dedicated SES receipt rule, restrict the AWS principal to reading
the expected object prefix. In Providers > Inbound choose SES, enter the
bucket region, and set both `credentials.topic_arn` and
`credentials.bucket_name` before subscribing the HTTPS callback. These
optional fields pin the signing topic and receipt bucket. A different topic
cannot confirm the subscription. A different bucket is rejected before
the S3 request. After creating the source, use the Test action (or
`POST /v1/inbound-sources/{id}/test`) to probe the receipt bucket with a
signed `HEAD` request using the stored credentials; it reports whether the
bucket is reachable in its region without reading any object. An unreadable
credential bundle returns 503. Leave
unchanged credentials out of a PATCH when rotating a key. Creating or
rotating a token shows it once in the dashboard, CLI or REST response.
MCP redacts secrets. Keep the tokenized callback out of access logs.
After subscribing, deliver a test message and compare its stored raw MIME
with the object. If a notification exceeds the configured size limit (413),
review the size policy before retrying.

For outbound feedback, the SES adapter first checks the
`herald-email-id` tag, then the provider id (SES and SESv2), then an exact
Message-ID and recipient. Ambiguous matches across live projects are ignored.
Publish one SPF policy per host. Place the required positive include before
any `all` mechanism and preserve the existing fallback policy.

The SendGrid adapter shipped in v0.4 as its own `sendgrid` source type
(not `provider`): create one with an optional ECDSA public key
(`credentials.public_key`, base64 DER or PEM, sealed at rest) and a
per-source token shown once. Point the Inbound Parse route at
`POST /v1/inbound/sendgrid/{token}` with the raw option on: herald
stores the `email` field (the full RFC 822 message) byte-identical
through the one accept path (source `sendgrid`, envelope recipients
parsed from the `to` field and `cc` when present) before answering
`200`, so a storage failure answers `503` and SendGrid retries.
Attachment parts posted alongside the raw field are ignored — the raw
MIME already carries them. Without a raw `email` field herald
reassembles a message from the parsed fields (`from`/`to`/`cc`/
`subject`/`text`/`html` plus any attachment parts). When a public key
is configured, the `X-Twilio-Email-Event-Webhook-Signature`/
`-Timestamp` signature over timestamp+body must verify before
anything is stored; without one the unguessable token in the path is
the only credential, the same optional-auth stance as the SendGrid
event webhook. Unknown, disabled or non-sendgrid tokens answer `404`;
a duplicate post answers `200` with one stored row.
The Mailgun adapter shipped in v0.4 as its own `mailgun` source type: create
one with a `signing_key` sealed at rest and a per-source token shown once.
Point a Mailgun route (forward with MIME) at `POST /v1/inbound/mailgun/{token}`;
herald verifies the Mailgun signature (hex HMAC-SHA256 of
`timestamp`+`token` with the signing key, carried as form fields or headers)
before storing anything — a bad signature answers `401` and stores nothing.
The raw message in the `message` field (`body-mime` accepted too) is stored
byte-identical (source `mailgun`, envelope recipient from the posted
`recipient` field) before answering `200`; a storage failure answers `503`
so Mailgun retries. **Limitation:** without a raw field herald reconstructs a
message from `sender`/`recipient`/`subject`/`body-plain`/`body-html` — a
best-effort copy with no original headers, MIME structure or attachments.
Configure the route to send MIME for a byte-identical store. Unknown or
disabled tokens answer `404`.

The Postmark adapter shipped in v0.4 as its own `postmark` source type:
create one with an optional `webhook_username`/`webhook_password` Basic Auth
pair sealed at rest and a per-source token shown once. Point the server's
inbound webhook (raw-content option on) at
`POST /v1/inbound/postmark/{token}`; when a pair is stored the request must
carry matching HTTP Basic Auth or it answers `401` and stores nothing (the
same optional-auth pattern as Postmark's event webhook), and without a pair
the token is the credential. Herald base64-decodes `RawEmail` and stores
those bytes unchanged (source `postmark`, envelope recipients parsed from
`To`+`Cc`) before answering `200`; a storage failure answers `503` so
Postmark retries, and a payload without `RawEmail` answers `400` storing
nothing. Unknown or disabled tokens answer `404`.

### `imap`: pull from a mailbox (v0.4)

Herald logs in to an existing mailbox and takes in what arrives there.

- **Pick it when** you can't touch the domain's MX, such as a corporate
  mailbox or a shared support inbox, or you want a mailbox's history in
  herald.
- **How (shipped):** polling, with IDLE when the server advertises it.
  The worker connects over TLS (port 993 by default), signs in, selects
  `INBOX`, and every 60 seconds searches `UNSEEN` UIDs, taking at most
  50 per source per pass, oldest first. Herald fetches with
  `BODY.PEEK[]` so nothing is marked read early. A per-source IDLE
  watcher additionally holds one connection open (`IDLE`/`DONE`): a
  server change notification wakes it into an immediate ingest on that
  same connection instead of waiting for the next poll. The 60-second
  poll stays the backstop for servers without IDLE, for watchers that
  ended, and as the IDLE wait's own timeout — so a source holds at most
  two connections at once, and IDLE is never load-bearing for
  correctness, only for latency.
- **Acknowledges by** flagging only after the commit: once the raw bytes
  are stored (including a duplicate the store already had), herald runs the
  configured post-commit action (delete when `credentials.delete_after` is
  set, move when `credentials.move_to_folder` is set, else flag `\Seen` via
  `UID STORE`). See Folder policy below. A failed fetch or
  store leaves the message unseen and the next poll retries it. The
  source's cursor holds `UIDVALIDITY:lastUID` as an informational resume
  position; the unseen search stays authoritative, so a restart never
  skips mail.
- **Envelope:** IMAP has none, so recipients come from `Delivered-To` or
  `X-Original-To` when present, else the parsed `To` addresses, else the
  mailbox username when it is an email address. A message with none of
  these is left unseen and logged, never flagged.
- **Sign-in (shipped):** a mailbox or app password (`credentials.password`,
  sealed at rest, write-only, merged on PATCH so a host-only update keeps
  it), or OAuth2 (`XOAUTH2`) for Gmail and Microsoft 365 — Microsoft 365
  no longer allows passwords over IMAP. Store the trio
  `credentials.oauth_client_id`, `credentials.oauth_client_secret` and
  `credentials.oauth_refresh_token` (sealed like every other source
  credential; the password is then not needed) plus an optional
  `credentials.oauth_provider` (`google` or `microsoft`, inferred from
  the host — Gmail/Google or Outlook/Microsoft 365 — when omitted).
  Herald exchanges the refresh token at
  `https://oauth2.googleapis.com/token` (Google) or
  `https://login.microsoftonline.com/common/oauth2/v2.0/token`
  (Microsoft, with the `IMAP.AccessAsUser.All` scope) through the same
  netguard-guarded HTTP client as webhooks, signs in with the access
  token, and persists a rotated refresh token back into the sealed
  blob when the provider returns one (best-effort: a failed write is
  logged and the old token is retried next sign-in). A failed exchange
  skips the source and leaves its mail unseen. Plaintext is never used
  off-loopback; the loopback-plaintext escape hatch exists only for
  tests and local development servers.
- **Folder policy (shipped):** `credentials.folder` selects the
  mailbox to poll (default INBOX). After a message commits, the
  source acknowledgement is, in order: delete it when
  `credentials.delete_after` is set, move it to
  `credentials.move_to_folder` when set (UID MOVE with a
  COPY+flag+expunge fallback), else flag it `\Seen`. Every variant
  keeps store-before-acknowledge: a failed acknowledgement leaves
  the message for the next poll, where dedupe finds the stored row.

### `jmap`: mailbox pull over JMAP (v1.2)

A `jmap` source delta-syncs an existing JMAP mailbox (RFC 8620/8621)
through the same store-before-cursor path as IMAP: the source cursor
is the JMAP state token, and it advances only after every pulled
message is committed, so a crash mid-batch re-fetches the same page.
Bootstrap runs `Email/changes` (account-wide) or `Email/queryChanges`
(mailbox-scoped when `credentials.mailbox_id` is set) from the saved
state, falling back to an `Email/query` bootstrap on
`cannotCalculateChanges`. Message bodies are downloaded as raw blobs
and stored byte-identical through the shared inbound accept path;
envelope recipients are derived from the message headers with the
session username as the fallback hint, exactly as for IMAP.

Configuration: `host` is the JMAP server base URL and must be
`https://` (cleartext is refused). Sign-in is a sealed bearer
`credentials.access_token`, or Basic auth with the `username` row
field plus sealed `credentials.password`. Optional
`credentials.mailbox_id` scopes sync to one mailbox;
`credentials.account_id` overrides the session's primary mail
account. Sources are claimed through the same Postgres lease as IMAP
sources, so two replicas never pull the same mailbox at once; each
pass syncs at most a bounded number of sources concurrently. There
is no JMAP push (EventSource) watcher: like the IMAP poll interval,
new mail lands within one poll interval.

### `webhook`: generic JSON webhook mapper (v1.2)

A `webhook` source turns arbitrary JSON posts into inbound mail:
`POST /v1/inbound/webhook/{token}` (the source's `ins_...` token)
with a JSON object body, mapped by the sealed `mapper_json`
config — dotted field paths for `from`, `to`, `cc`, `subject`,
`text`, `html`, `message_id` and passthrough `headers`, or a
`raw` passthrough field carrying the full RFC822 message
(recipients then derive from its headers, extended by any mapped
to/cc). Mapped messages commit through the shared accept path
before the `202`; mapping problems answer `400` with the field
named, store failures `503` for pusher retries. Header values
have CR/LF stripped. When no `message_id` is mapped, one is
derived deterministically from the mapped content so retries
dedupe.

### `gmail`: mailbox pull over the Gmail API (v1.2)

A `gmail` source syncs a Gmail mailbox through the same
store-before-cursor path: bootstrap captures the profile
`historyId` first, then ingests one `messages.list` pass (raw
downloads), and saves that historyId; later passes run
`history.list` from the saved id and ingest `messagesAdded`.
An expired history id (404) re-bootstraps in the same pass.
Configuration: `username` is the mailbox user (default `me`),
`host` is an optional `https://` base-URL override, and
`credentials.access_token` is a static bearer token (sealed).

### `graph`: mailbox pull over Microsoft Graph (v1.2)

A `graph` source delta-syncs a Microsoft 365 mailbox
(`GET /users/{user}/messages/delta`) through the same
store-before-cursor path as IMAP and JMAP: each pass downloads the
raw MIME (`$value`) for every new/changed message, stores it, and
only then saves the new delta token (the cursor). Mid-pass failures
replay the same delta next pass; content dedupe absorbs repeats.
Configuration: `username` is the mailbox user id or UPN (empty =
`me`), `host` is an optional `https://` base-URL override, and
`credentials.access_token` is a static bearer token with
`Mail.Read` scope (sealed; rotate like any API key). Delta/next
links are followed only same-origin with the configured base.

## Outbound providers

### `ses` (v0.1)

Amazon SES through its SMTP interface, with credentials derived from an IAM
key. SES costs about $0.10 per 1,000 emails, which makes it the cheapest
reliable default. Delivery feedback arrives over SNS (v0.2). The SES v2 HTTP
API follows when per-message configuration sets are needed (ROADMAP §11).

Because herald uses the SMTP interface, it does not call the AWS control plane
and cannot know an Easy DKIM identity's tokens or signing hosted zone.
The domain records endpoint therefore gives SES setup instructions instead of
inventing those values. SES signs accepted mail with Easy DKIM; herald does
not add a second DKIM signature. With the default SES MAIL FROM domain, SPF
authentication is handled by SES. Herald nevertheless treats its
`include:amazonses.com` sender-policy record as the local ownership and
provider baseline it can check. The optional custom
MAIL FROM MX/SPF records remain AWS console/control-plane setup in v0.1.

**Live monitoring (v1.16):** `GET /v1/providers/{id}/monitoring` reads the
account's SESv2 `GetAccount` quota, sending/production flags and enforcement
status, plus the month-to-date CloudWatch `AWS/SES` `Send` sum using the
provider's sealed SigV4 credentials. It requires `ses:GetAccount` and
`cloudwatch:GetMetricStatistics`; the Costs dashboard shows an estimated
month-to-date cost from that live send count and the editable email rate.
SES has no built-in month-to-date spend metric like SNS, so actual AWS
billing remains authoritative.

### `smtp`: any relay (v0.1)

Any server that accepts authenticated SMTP with STARTTLS or implicit TLS.
That covers almost every provider from day one: Postmark, Mailgun, SendGrid,
Brevo, Scaleway TEM, Cloudflare Email Service, Google Workspace's relay, a
mailbox provider's SMTP, or your own Postfix, Stalwart or KumoMTA. The
explicit `none` mode is for a trusted local sink or loopback relay only; it
sends whatever credentials it has in cleartext.

- **A local MTA** is how you deliver directly before `direct` exists. Run
  Postfix or Stalwart next to herald and point an `smtp` provider at it, with
  herald signing DKIM. For these domains herald generates an RSA key, stores
  the private key encrypted, advertises the public TXT record, and signs before
  handoff. v0.2 ships a Compose profile (`docker-compose.mta.yml`, `deploy/mta/`) and a guide for this: [docs/local-mta.md](local-mta.md).
- **Feedback:** bounces come back as DSNs to the recipient-bound VERP return
  path on the configured `HERALD_BOUNCE_DOMAIN`, which reaches herald through
  any inbound source (v0.2). The return path is generated for
  single-recipient handoffs; multi-recipient DSNs are stored but not applied
  until per-recipient handoffs exist. A provider's own event webhook can be
  added when its HTTP adapter lands.

### `http:<provider>`: a provider's API (v0.5)

Ten HTTP adapters ship today: Postmark, Mailgun, SendGrid, Brevo,
Scaleway TEM, Mailjet, SparkPost, Cloudflare Email Service, Resend and
SES v2. Their APIs already work through `smtp` too. An adapter adds
native message ids, tags, and the provider's event webhook, so
delivered, bounced and complained events arrive without DSN parsing.
(SES v2 has no dedicated webhook path; its feedback arrives through the
same SES SNS event destinations as the `ses` SMTP-interface provider.)

#### `postmark` (v0.5, shipped)

Postmark through its REST API (`POST /email`, `X-Postmark-Server-Token`
from the provider's sealed `server_token`). The outbox's MIME is parsed
into `From`/`To`/`Cc`/`Bcc`/`Subject`/`TextBody`/`HtmlBody`/`ReplyTo`,
custom headers, and attachments; `Tag` carries the herald email id for
event correlation, and an optional `message_stream` credential sets
`MessageStream`. Postmark signs with the sender domain's DKIM configured
in Postmark, so herald adds no signature for Postmark domains (the SES
rule) and stores no herald DKIM key for them; an optional `host` value
overrides the API base URL (for example the EU endpoint). HTTP `429` and
`5xx` (and network failures) are transient; other `4xx` responses are
permanent, and a permanent response naming an envelope recipient
auto-suppresses it, as with SMTP. The `test-connection` probe calls
`GET /server` with the stored token and sends no mail.

Delivery events arrive at `POST /v1/providers/postmark/webhook/{id}`
(`{id}` is the provider row id), outside the API-key group. Postmark
webhooks are unsigned by default: when the row stores
`webhook_username`/`webhook_password`, requests must carry matching HTTP
Basic Auth (configure the same credentials in Postmark); without them the
unguessable provider row id in the path is the only credential, so
configuring Basic Auth is recommended. `Delivery`, `Bounce`,
`SpamComplaint`, `Open` and `Click` records apply through the same
feedback path as SES SNS (hard bounces and complaints suppress, soft
bounces count toward the threshold), correlated by `Tag` or by Postmark
`MessageID`, scoped to the provider row's project. A repeated Postmark
`MessageID` does not apply twice.

#### `mailgun` (v0.5, shipped)

Mailgun through its REST API (`POST /v3/{domain}/messages`, HTTP Basic
auth with user `api` and the provider's sealed `api_key`). The outbox's
MIME is parsed into `from`/`to`/`cc`/`bcc`/`subject`/`text`/`html`/
`reply-to`, custom headers as `h:` fields, and attachments (which
switch the request to multipart form data); `o:tag` and the
`v:herald_email_id` user variable both carry the herald email id for
event correlation. The sending domain in the path is the provider's
sealed `domain` when set, else the sender address's domain (the
Mailgun-verified domain herald sends from); an optional `host` value
overrides the API base URL (for example the EU endpoint). Mailgun
signs with the sender domain's DKIM configured in Mailgun, so herald
adds no signature for Mailgun domains (the SES/Postmark rule) and
stores no herald DKIM key for them. HTTP `429` and `5xx` (and network
failures) are transient; other `4xx` responses are permanent, and a
permanent response naming an envelope recipient auto-suppresses it.
The `test-connection` probe calls `GET /v3/domains` (or the configured
domain's record) with the stored key and sends no mail.

Delivery events arrive at `POST /v1/providers/mailgun/webhook/{id}`
(`{id}` is the provider row id), outside the API-key group. When the
row stores a `signing_key`, the Mailgun signature (hex HMAC-SHA256 of
`timestamp`+`token`, constant-time compared) must verify; without one
the unguessable provider row id is the only credential, so configuring
a signing key is recommended. `delivered`, `opened` and `clicked` map
to `email.delivered`/`email.opened`/`email.clicked`; `failed` maps by
severity — temporary failures are `email.delayed` (Mailgun is still
retrying) and permanent failures are `email.bounced` with the bounce
class from the delivery status; `complained` maps to
`email.complained`. All of them apply through the same feedback path
as SES SNS (hard bounces and complaints suppress, soft bounces count
toward the threshold), correlated by the `herald_email_id` user
variable, an `em_` tag, or the Mailgun message id, scoped to the
provider row's project. A repeated Mailgun event id does not apply
twice. `unsubscribed` is accepted and ignored: it carries no topic,
so it cannot suppress without over-blocking transactional mail, and
herald's own unsubscribe state owns consent.

#### `brevo` (v0.5, shipped)

Brevo through its transactional REST API (`POST /v3/smtp/email`, the
provider's sealed `api_key` sent as the `api-key` header). The outbox's
MIME is parsed into `sender`/`to`/`cc`/`bcc`/`replyTo` contacts
(`replyTo` takes the first parsed reply address), `subject`,
`textContent`/`htmlContent`, custom headers, and base64 attachments;
`tags` carries the herald email id for event correlation (tags, not
`params`: Brevo params are template parameters for template sends and
are not echoed reliably on transactional events). An optional `host`
value overrides the API base URL (for example a test fake). Brevo
signs with the sender domain's DKIM configured in Brevo, so herald
adds no signature for Brevo domains (the SES/Postmark rule) and stores
no herald DKIM key for them. HTTP `429` and `5xx` (and network
failures) are transient; other `4xx` responses are permanent, and a
permanent response naming an envelope recipient auto-suppresses it.
The `test-connection` probe calls `GET /v3/account` with the stored
key and sends no mail.

Delivery events arrive at `POST /v1/providers/brevo/webhook/{id}`
(`{id}` is the provider row id), outside the API-key group. When the
row stores `webhook_username`/`webhook_password`, requests must carry
matching HTTP Basic Auth (configure the same credentials in Brevo
where the plan supports it); without them the unguessable provider row
id is the only credential, so configuring Basic Auth is recommended.
`delivered`, `hard_bounce`, `soft_bounce`, `blocked`, `invalid_email`,
`spam`, `opened` and `clicked` apply through the same feedback path as
SES SNS (hard bounces and complaints suppress, soft bounces count
toward the threshold), correlated by the herald email id in
`tag`/`tags` or by Brevo `message-id`, scoped to the provider row's
project. A repeated Brevo event — same `uuid` when the payload carries
one, else the same message id for the same event kind — does not apply
twice. Unknown event types are accepted and ignored.

#### `mailjet` (v0.5, shipped)

Mailjet through the v3.1 REST API (`POST /send`, sealed `api_key` —
the Mailjet public key — and sealed `signing_key` — the Mailjet
secret key — sent as HTTP Basic Auth). The outbox's MIME is parsed
into `From`/`To`/`Cc`/`Bcc` contacts (`Reply-To` folds into
`Headers`), `Subject`, `TextPart`/`HTMLPart`, custom headers, and
base64 attachments with their MIME type. `CustomID` carries the
herald email id (the send response's `MessageID` is the stored
provider message id; Mailjet events echo both). An optional `host`
value overrides the API base URL (for example a test fake). Mailjet
signs with the sender domain's DKIM configured in Mailjet, so herald
adds no signature for Mailjet domains (the SES/Postmark rule) and
stores no herald DKIM key for them. HTTP `429` and `5xx` (and network
failures) are transient; other `4xx` responses are permanent, and a
permanent response naming an envelope recipient auto-suppresses it.
The `test-connection` probe calls `GET /senderslist` with the stored
keys and sends no mail.

Delivery events arrive at `POST /v1/providers/mailjet/webhook/{id}`
(`{id}` is the provider row id), outside the API-key group, as a JSON
array of event objects. When the row stores
`webhook_username`/`webhook_password`, requests must carry matching
HTTP Basic Auth; without them the unguessable provider row id is the
only credential, so configuring Basic Auth is recommended.
`delivered`, `bounced`, `blocked`, `spamcompl`, `open` and `click`
apply through the same feedback path as SES SNS (hard bounces and
complaints suppress, soft bounces count toward the threshold),
correlated by the herald email id in `CustomID` or by Mailjet
`MessageID`, scoped to the provider row's project. A repeated event
does not apply twice. Unknown event types are accepted and ignored.

#### `sparkpost` (v0.5, shipped)

SparkPost through the transmissions REST API (`POST /transmissions`,
sealed `api_key` sent as a Bearer token). The outbox's MIME is parsed
into a `content.from` contact, `reply_to` when present, `subject`,
`text`/`html`, custom headers, and base64 attachments with their MIME
type. To/Cc recipients join `recipients`, Bcc recipients join with
`header_to` set to the visible To address so they stay hidden. The
herald email id rides in transmission `metadata.herald_email_id`
(SparkPost echoes metadata on events; the send response's
transmission id is the stored provider message id). An optional
`host` value overrides the API base URL (for example a test fake).
SparkPost signs with the sending domain's DKIM configured in
SparkPost, so herald adds no signature for SparkPost domains (the
SES/Postmark rule) and stores no herald DKIM key for them. HTTP `429`
and `5xx` (and network failures) are transient; other `4xx`
responses are permanent, and a permanent response naming an envelope
recipient auto-suppresses it. The `test-connection` probe calls
`GET /account` with the stored key and sends no mail.

Delivery events arrive at `POST /v1/providers/sparkpost/webhook/{id}`
(`{id}` is the provider row id), outside the API-key group, as a
single event object or a batch array. When the row stores
`webhook_username`/`webhook_password`, requests must carry matching
HTTP Basic Auth; without them the unguessable provider row id is the
only credential, so configuring Basic Auth is recommended.
`delivery`, `bounce`, `policy_rejection`, `spam_complaint`, `open`
and `click` apply through the same feedback path as SES SNS (hard
bounces and complaints suppress, soft bounces count toward the
threshold), correlated by the herald email id in
`metadata.herald_email_id` or by SparkPost transmission id (the id
the send returned), scoped to the provider row's project. A repeated
event does not apply twice. Unknown event types are accepted and
ignored.

#### `gmail` (v1.2, shipped)

Gmail through the Gmail API (`POST /gmail/v1/users/{user}/messages/send`,
sealed `access_token` sent as a Bearer token; `user_id` names the
mailbox and defaults to `me`). The outbox's envelope-rewritten MIME is
uploaded base64url as the `raw` field; the Gmail message id is the
stored provider message id. An optional `host` overrides the API base
URL. The token is static (no refresh flow is stored): operators mint
a Google OAuth2 access token with the `gmail.send` scope and rotate
it like any API key. Google signs outbound Gmail API mail with its
own DKIM, so herald adds no signature and stores no herald DKIM key
for Gmail domains; the sending address must be one the authorized
user may send as. The `test-connection` probe reads the user's Gmail
profile and sends no mail. There is no delivery-event webhook for
this adapter (send-only); status beyond acceptance is not ingested.

#### `msgraph` (v1.2, shipped)

Microsoft 365 through Microsoft Graph (`POST /v1.0/users/{user}/sendMail`,
sealed `access_token` as a Bearer token; `user_id` is the mailbox id
or UPN and defaults to `me`). The envelope-rewritten MIME is uploaded
base64 with `Content-Type: text/plain`; Graph answers `202` with no
message id, so the stored provider message id is the response `id`
when present, else the herald correlation id. An optional `host`
overrides the API base URL. Like Gmail, the token is static operator
material (minted with the `Mail.Send` application/delegated scope in
the tenant). Microsoft 365 signs Graph mail with its own DKIM, so
herald adds no signature and stores no herald DKIM key for msgraph
domains. The `test-connection` probe reads the user profile and
sends no mail. Send-only: no Graph change-notification feedback is
ingested yet (inbound delta pull is the v1.2 roadmap item).

#### `acs` (v1.2, shipped)

Azure Communication Services email through its data-plane REST API
(`POST {host}/emails:send?api-version=2023-03-31`). The row `host` is
required and names the communication resource endpoint
(`https://<resource>.communication.azure.com`); the sealed
`access_key` signs each request with HMAC-SHA256. The parsed MIME
becomes sender/recipients/content, with an optional sealed
`sender_address` override for the verified ACS sender (else derived
from the From header). ACS signs with the verified domain's DKIM, so
herald adds no signature and stores no herald DKIM key for ACS
domains. ACS has no free probe endpoint that authenticates with the
data-plane key, so `test-connection` answers `ok: false` with that
explanation instead of faking a check; the key is proven at first
send. Send-only: no ACS event feedback is ingested.

#### `mailersend` (v1.2, shipped)

MailerSend through its HTTP API (`POST /v1/email`, sealed `api_key`
sent as a Bearer token). The parsed MIME becomes from/to/cc/bcc
contacts, subject, text/html and custom headers; the response
`X-Message-Id` header (else a body id) is the stored provider
message id. An optional `host` overrides the API base URL. MailerSend
signs with the sending domain's MailerSend DKIM, so herald adds no
signature and stores no herald DKIM key for MailerSend domains. The
`test-connection` probe calls `GET /v1/email` (401/405 classify like
a send) and sends no mail. Send-only: the adapter ships a webhook
signature verifier, but no MailerSend event webhook route is wired
yet, so delivery events are not ingested.

#### `scaleway` (v0.5, shipped)

Scaleway Transactional Email (TEM) through its REST API
(`POST /transactional-email/v1alpha1/regions/{region}/emails`, the
provider's sealed `api_key` — the IAM secret key — sent as the
`X-Auth-Token` header, and the sealed `project_id` naming the
Scaleway project the send bills to; `region` defaults to `fr-par`,
the only TEM region). The outbox's MIME is parsed into
`from`/`to`/`cc`/`bcc` contacts (`Reply-To` folds into
`additional_headers`), `subject`, `text`/`html`, custom additional
headers, and base64 attachments with their MIME type. An
`X-Herald-Email-Id` additional header carries the herald email id:
TEM creates one email row per recipient and its webhook payloads
echo `email_headers`, so feedback correlates through that header
(the row's `message_id` is the stored provider message id). An
optional `host` value overrides the API base URL (for example a
test fake). Scaleway signs with the sender domain's DKIM configured
in Scaleway, so herald adds no signature for Scaleway domains (the
SES/Postmark rule) and stores no herald DKIM key for them. HTTP
`429` and `5xx` (and network failures) are transient; other `4xx`
responses are permanent, and a permanent response naming an envelope
recipient auto-suppresses it. The `test-connection` probe lists TEM
domains with the stored key and sends no mail.

Delivery events arrive at `POST /v1/providers/scaleway/webhook/{id}`
(`{id}` is the provider row id), outside the API-key group. TEM
webhooks deliver through Scaleway Topics; when the row stores
`webhook_username`/`webhook_password`, a forwarding hop must present
matching HTTP Basic Auth; without them the unguessable provider row
id is the only credential, so configuring Basic Auth is recommended.
`email_delivered`, `email_dropped`, `email_deferred`,
`email_mailbox_not_found`, `email_blocklisted` and `email_spam`
apply through the same feedback path as SES SNS (hard bounces and
complaints suppress, soft bounces count toward the threshold),
correlated by the `X-Herald-Email-Id` header or the Scaleway
`email_id`, scoped to the provider row's project. A repeated event
(same webhook event `id` for the same event kind) does not apply
twice. Other event types (`email_queued`, `blocklist_created`) are
accepted and ignored.

### `cloudflare`: Email Service (v0.5)

Cloudflare's sending service (public beta since April 2026) through its REST
API. It suits an operator who already runs on Cloudflare. Sending to
unverified destinations needs the Workers Paid plan (the Free plan only
sends to verified destination addresses and returns HTTP 403 code 10208
otherwise); it has a 25 MiB message limit.

#### `cloudflare` outbound

Cloudflare Email Sending through its REST API
(`POST /accounts/{account_id}/email/sending/send` on
`https://api.cloudflare.com/client/v4`, the provider's sealed
`api_token` sent as a Bearer token and its sealed `account_id` in the
path). The outbox's MIME is parsed into `from`/`to`/`cc`/`bcc`
`{address, name}` objects, `reply_to`, `subject`, `html`/`text`,
custom `headers`, and base64 `attachments`
(`{content, filename, type, disposition}`). The herald email id rides
in the `X-Herald-Email-Id` custom header; Cloudflare's `message_id`
(returned in `result.message_id`) is the primary correlation key for
events. An optional `host` value overrides the API base URL (for
example a test fake). Cloudflare signs with the sending domain's DKIM
managed in Cloudflare (the `cf-bounce._domainkey` record it creates
when the domain is onboarded), so herald adds no signature for
Cloudflare domains and stores no herald DKIM key for them. When a domain
uses this provider, herald's DNS check expects the SPF TXT on
`cf-bounce.<domain>` (`v=spf1 include:_spf.mx.cloudflare.net ~all`) and
DMARC on `_dmarc.<domain>` (`v=DMARC1; p=reject;`), matching the return-path
records Cloudflare creates for the sending domain; publish the MX, SPF and
DKIM records Cloudflare shows and verify from the dashboard or API. HTTP `429`,
`409` (`sending_not_ready`: setup still in progress, nothing was sent)
and `5xx` (and network failures) are transient; other `4xx` responses
are permanent, and a permanent response naming an envelope recipient
auto-suppresses it, as does a `2xx` whose result reports only
permanent bounces or suppressed recipients. The `test-connection`
probe verifies the stored token at `GET /accounts/{account_id}/tokens/verify`,
falling back to `GET /user/tokens/verify` for user-owned tokens (it validates
the token, not the account's Email Sending entitlement) and sends no mail.

Delivery events arrive at `POST /v1/providers/cloudflare/webhook/{id}`
(`{id}` is the provider row id), outside the API-key group. Cloudflare
publishes `cf.email.sending.message.*` lifecycle events to Queues via
event subscriptions rather than signing an HTTP webhook, so a Worker
forwarder configured with the subscription posts each event here; when
the row stores `webhook_username`/`webhook_password`, requests must
carry matching HTTP Basic Auth, and without them the unguessable
provider row id is the only credential, so configuring Basic Auth is
recommended. `delivered`, `deferred`, `bounced`, `failed`, `rejected`
and `complained` (plus tolerant `opened`/`clicked` aliases) apply
through the same feedback path as SES SNS (hard bounces and complaints
suppress, soft bounces count toward the threshold), correlated by
Cloudflare `messageId` or by the herald email id in the
`X-Herald-Email-Id` header when a forwarder surfaces it, scoped to the
provider row's project. A repeated Cloudflare event — same `eventId`
when the payload carries one, else the same message id for the same
event kind — does not apply twice. Unknown event types are accepted
and ignored.

#### `sendgrid` (v0.5, shipped)

SendGrid through the Mail Send API (`POST /v3/mail/send`, the provider's
sealed `api_key` sent as a Bearer token). The outbox MIME is parsed into
personalizations (`to`/`cc`/`bcc`, custom headers, base64 attachments);
the personalization `custom_args.herald_email_id` carries the herald
email id for event correlation, and SendGrid's message id is the stored
provider message id. An optional `host` value overrides the API base
URL. SendGrid signs with sender-domain authentication configured in
SendGrid, so herald adds no signature for SendGrid domains. HTTP 429 and
5xx (and network failures) are transient; other 4xx responses are
permanent, and a permanent response naming an envelope recipient
auto-suppresses it. The `test-connection` probe authenticates with the
stored key and sends no mail.

Delivery events arrive at `POST /v1/providers/sendgrid/webhook/{id}` as a
JSON array. When the row stores `public_key`, the ECDSA signature over
timestamp plus body must verify; without one the unguessable provider
row id is the only credential, so configuring a key is recommended.
`delivered`, `bounce`, `blocked`, `dropped`, `spamreport`, `open`,
`click` and `deferred` apply through the same feedback path as SES SNS,
correlated by `herald_email_id` or `sg_message_id`. A repeated
`sg_event_id` does not apply twice.

#### `resend` (v0.5, shipped)

Resend through its REST API (`POST /emails`, the provider's sealed
`api_key` sent as a Bearer token). The outbox MIME is parsed into
`from`/`to`/`cc`/`bcc`/`reply_to`/`subject`/`html`/`text`, custom
headers and attachments; a `herald_email_id` tag carries the herald
email id (Resend echoes tags on webhook payloads), and Resend's email
id is the stored provider message id. An optional `host` value overrides
the API base URL. Resend signs with the sender domain's DKIM configured
in Resend, so herald adds no signature for Resend domains. HTTP 429 and
5xx (and network failures) are transient; other 4xx responses are
permanent, and a permanent response naming an envelope recipient
auto-suppresses it. The `test-connection` probe authenticates with the
stored key and sends no mail.

Delivery events arrive at `POST /v1/providers/resend/webhook/{id}`. When
the row stores `signing_key`, the Svix signature must verify (timestamp
within five minutes); without one the unguessable provider row id is
the only credential, so configuring a signing key is recommended.
`email.delivered`, `email.bounced`, `email.complained`,
`email.delivery_delayed`, `email.opened` and `email.clicked` apply
through the same feedback path as SES SNS, correlated by the
`herald_email_id` tag or Resend's `data.email_id`. A repeated `svix-id`
does not apply twice.

#### `sesv2` (v0.5, shipped)

Amazon SES v2 through its SendEmail API (SigV4-signed with the sealed
`access_key_id`/`secret_access_key` and `region`; no SMTP credential
derivation). Unlike the other HTTP adapters, herald sends the raw MIME
as-is (`Content.Raw.Data`, base64), so per-message configuration sets
and tags ride the SES v2 `EmailTags` (`herald-email-id`). An optional
`host` value overrides the regional endpoint. SES signs accepted mail
(Easy DKIM), so herald adds no second signature and stores no herald
DKIM key for sesv2 domains. Throttling, timeouts and 5xx are transient;
other 4xx responses are permanent. The `test-connection` probe sends no
mail. Feedback arrives through SES event destinations over SNS, the
same `/feedback/ses` path as the `ses` provider - there is no sesv2
webhook path.

### `direct`: herald delivers itself (v0.5, shipped)

Herald looks up the recipient's MX and delivers over port 25, with no
provider in between.

- **Pick it when** you have a clean IP, outbound port 25 open, reverse DNS
  that matches your HELO name, and modest volume. It suits a home lab, an
  internal tool, or a team that wants no third party at all.
- **Requirements** (all checked by `herald doctor direct`):
  - Outbound TCP port 25 egress (many clouds and ISPs block it).
  - A stable public IP whose PTR record forward-confirms to a hostname,
    and that hostname is the HELO name herald presents
    (`HERALD_DIRECT_HELO`, or the provider row's `helo`).
  - SPF at the sending (and bounce) domain authorizing that IP, and a
    DKIM TXT record for the sending domain: herald signs direct mail
    with the domain's herald DKIM key, the same signing path as the
    `smtp` relay. For bulk-sender rules (Gmail/Yahoo) the signed DKIM
    and the authorized SPF must also DMARC-align with the `From`
    domain, as with any provider.
  - The IP not listed on common blocklists.
- **What herald does (MVP):** for each recipient domain it resolves MX
  records and tries the hosts in preference order on port 25, falling
  back to the domain's A/AAAA addresses when it publishes no MX
  (implicit MX, RFC 5321 §5.1); a null MX means the domain accepts no
  mail and fails permanently. It uses STARTTLS when the server
  advertises it, verifying the certificate against the MX hostname;
  a failed TLS handshake tries the next MX rather than silently
  downgrading that host to plaintext. EHLO falling back to HELO covers
  pre-ESMTP servers. `MAIL FROM` is the same recipient-bound VERP
  return path other single-recipient sends use, and the DATA is the
  shared MIME builder output, DKIM-signed by the sending domain.
  Outbound MTA-STS enforcement shipped in v1.2 (alongside MTA-STS policy
  hosting for receiving domains from v0.5).
- **Queues:** there is no separate per-destination queue table — the
  Postgres outbox is the queue, exactly as for every other provider.
  The worker claims one email at a time; the adapter groups that
  email's recipients by domain and shares one SMTP session per
  domain. Claim ordering and limits are per destination domain, in
  the claim query (`store.ClaimEmail`,
  `DirectPerDestinationConcurrency`): at most **3** direct emails may
  be in flight (`sending`, not yet past the two-minute stale reclaim)
  to the same destination domain at once, across all workers claiming
  from the outbox — a conservative cap, since many receiving MTAs
  throttle senders that open many parallel sessions to one domain,
  and one worker alone never has more than one in flight. A candidate
  at the cap is skipped, not blocked on: other destination domains
  (and every other provider) claim next, so one busy destination
  cannot starve the rest. Direct candidates also order by their
  destination domain's in-flight count before FIFO, which interleaves
  domains round-robin-ish when several workers claim at once. The cap
  is a named constant, not an env or API setting. It is checked when
  a claim is selected, so workers claiming in the same instant can
  overshoot briefly; the next claim sees the cap. The retry schedule
  is unchanged — a capped email simply stays queued until its
  destination frees a slot. One caveat to know: in a multi-domain
  email, groups already delivered stay delivered if a later group
  fails and the outbox retries the email.
- **Retries and failures** follow RFC 5321 through the existing outbox
  backoff: `4xx` replies and connection/DNS failures are transient; a
  `5xx` recipient or mailbox rejection is permanent at once and names
  the recipient (auto-suppression, as with `smtp`); a `5xx` greeting
  tries the next MX host and is transient only if every host refuses;
  no MX and no address is permanent with the cause on the event.
- **`herald doctor direct`** checks before the first send, in order:
  outbound port 25 to a probe MX (default `gmail.com`; `--probe-domain`
  or `HERALD_DIRECT_PROBE_DOMAIN` to change, `--probe-addr host:port`
  to probe a specific server), HELO acceptance and forward resolution,
  reverse DNS with forward confirmation, SPF, DKIM TXT, and the
  the daily domain-health checker's blocklist zones (`zen.spamhaus.org`
  for the IP, `bl.spamhaus.org`/`dnsbl.sorbs.net` for the domain).
  Sending domain comes from `--domain` or
  `HERALD_BOUNCE_DOMAIN`; the public IP from `--ip`,
  `HERALD_DIRECT_PUBLIC_IP`, or a best-effort discovery lookup. Each
  check prints `PASS`/`WARN`/`FAIL` with operator guidance; any
  `FAIL` exits nonzero. `--json` prints a machine-readable report.
  `--offline` (or `HERALD_AIRGAP=true`) skips the `api.ipify.org`
  public-IP discovery and DNSBL queries; supply `--ip` or
  `HERALD_DIRECT_PUBLIC_IP`/`HERALD_PUBLIC_IP` to still check reverse
  DNS and SPF offline. The command is read-only and needs no database.
- **Air-gap mode (`HERALD_AIRGAP=true`):** forces DNSBL domain/IP zones
  empty even when zone vars are set, makes `herald doctor direct` behave
  as `--offline`, and surfaces `airgap: true` in
  `GET /v1/instance/posture` (with `network_helpers` explaining the
  restricted lookups). Herald itself never phones home; operator-configured
  providers, webhooks, attachments, OIDC and OTLP remain opt-in and follow
  their own settings. Egress observed through netguard is summarized per
  project (plus shared instance helpers) as bounded
  `observed_external_hosts` in `/v1/instance/posture` and aggregate-only
  Prometheus egress counters/gauges (hostnames, counts and last-seen only;
  never URLs, queries, credentials or IP literals).
- **Proxy/source binding:** instance env `HERALD_DIRECT_PROXY_URL` (a `socks5://` or `http(s)://` proxy for MX connections, stdlib tunnel) and `HERALD_DIRECT_LOCAL_ADDR` (source address to bind dials to) apply to both the instance provider and DB-configured `direct` rows. `HERALD_DIRECT_LOCAL_ADDRS` instead takes a comma-separated source-IP pool that connections round-robin across (overrides the single bind).
- **Automated warm-up schedules:** opt-in per-source-IP or per-recipient-domain daily caps live at `/v1/direct-warmup-schedules` (and under Deliverability → Providers). Each schedule ramps from `initial_cap` by `daily_increment` per UTC day from `start_date` up to `max_cap`. Every direct handoff atomically reserves one slot against matching domain schedules and picks a source IP with an available IP schedule slot (passing that address to the direct adapter); messages over a cap stay `queued` until the next UTC midnight without failing or consuming an attempt.
- **Selecting it:** create a `direct` provider row (no credentials —
  optional `helo` only) or set `HERALD_OUTBOUND_PROVIDER=direct` with
  `HERALD_DIRECT_HELO` as the instance default, then select it on the
  domain or as the project default, like any other provider. The
  provider test-connection probe speaks EHLO to the probe domain's MX
  and sends no mail.
- **Warm-up schedules:** create per-IP or per-domain ramps at
  `/v1/direct-warmup-schedules` (or the Providers screen); capped mail waits
  in the outbox for the next UTC day instead of failing. See
  [api.md](api.md#providers-v02) and
  [v1.4](../ROADMAP.md#v14---remaining-v1x-completion--resend-parity-current).

### `sms`: text messages out (v1.0)

SMS is a separate channel with its own outbox (`sms_messages`) and sender
rows (`sms_senders`), managed at `/v1/sms/senders` and `/v1/sms/messages`
(scopes `sms:read` / `sms:send` / `sms:admin` — the legacy mail bundles
never imply them; only legacy `admin` passes). A sender is one of:

- **`twilio`** — form POST to Twilio's Messages API with Basic Auth from
  the sealed `account_sid`/`auth_token`; `from_number` is the sender.
  Twilio's invalid-number code (21211) is a permanent recipient rejection
  and auto-suppresses the number (a `type='sms'` suppression row).
- **`sns`** — AWS SNS through its Query API (`POST
  https://sns.{region}.amazonaws.com/`, `Action=Publish`, SigV4-signed
  with the sealed `access_key_id`/`secret_access_key` plus an optional
  `session_token` for temporary credentials; `config.region` names the
  region). Every publish carries `AWS.SNS.SMS.SMSType` from
  `config.sms_type` (`transactional`, the default, or `promotional`)
  and an optional `AWS.SNS.SMS.MaxPrice` passthrough from
  `config.max_price`. An alphanumeric `from_number` is sent as
  `AWS.SNS.SMS.SenderID`; an E.164 `from_number` is sent as
  `AWS.MM.SMS.OriginationNumber` (a dedicated origination number
  purchased in Pinpoint in that region/account). The response
  `MessageId` is the provider message id. Throttling, timeouts and
  5xx are transient; `InvalidParameterValue`/`InvalidParameter` are
  permanent recipient rejections (auto-suppressed), while
  `KMSOptedOut`, `InvalidSecurity` and authorization failures are
  permanent without suppressing. The test-connection probe is a
  `ListTopics` call and sends nothing. SNS has no delivery-receipt
  callback on this path, so `sent` is terminal, like `http`. See
  [AWS SNS SMS pricing](https://aws.amazon.com/sns/sms-pricing/) for
  per-country rates (linked, not copied — they change).
  **Spend and delivery monitoring (v1.15):** `GET
  /v1/sms/senders/{id}/monitoring` reads `sns:GetSMSAttributes` for the
  account `MonthlySpendLimit` and `DefaultSMSType`, the CloudWatch
  `AWS/SNS` `SMSMonthToDateSpentUSD` latest datapoint, and the
  `AWS/SMSVoice` `NumberOfTextMessagePartsSent`/`Delivered` month-to-date
  sums using the same sealed SigV4 credentials. Requires
  `sns:GetSMSAttributes`, `cloudwatch:GetMetricStatistics` and
  `sms-voice:DescribeSpendLimits`; non-SNS
  senders answer 400 and rejected AWS credentials answer `502
  sms_monitoring_rejected`. The Costs dashboard renders a live card per SNS
  sender (spend vs limit, remaining budget, parts sent/delivered, delivery
  rate) and warns when `MonthlySpendLimit` is unset or spend crosses 80% or
  100% of it. These are aggregate account/region metrics, not per-message
  delivery receipts; SNS SMS delivery receipts still rely on DLR logs.
- **`vonage`** — Vonage (Nexmo) through its SMS API (`POST
  https://rest.nexmo.com/sms/json`, Basic Auth with the sealed
  `api_key`/`api_secret`, JSON body `{from, to, text, type: "text"}`).
  `from_number` is the sender: an E.164 number or an alphanumeric
  Sender ID. Vonage answers 200 with a per-message `status` string
  even for rejections, so the body's code classifies the outcome:
  `0` is sent (the `message-id` is the provider message id); `1`
  (throttled), `5` (internal error), `9` (quota/insufficient credit —
  top up and retry) and `10` (too many binds) are transient; `6`
  (invalid message, e.g. an unrecognized number prefix), `7` (number
  barred) and `33` (number de-activated) are permanent recipient
  rejections and auto-suppress the number; everything else (`2`/`3`
  request shape, `4`/`14` credentials, `15` invalid sender address,
  `8` account barred, …) is permanent without suppressing — the
  sender/config is at fault, not the number. HTTP 429/5xx (no
  per-message status in the body) are transient. The test-connection
  probe is `GET /account/get-balance` with the stored credentials and
  sends nothing (assumption: Vonage has no free ping; the balance
  lookup authenticates the same api_key/api_secret pair and reads a
  harmless account fact).
- **`plivo`** — Plivo through its SMS API (`POST
  /v1/Account/{auth_id}/Message/`, Basic Auth with the Auth ID in
  sealed `account_sid` and the sealed `auth_token`; `from_number` is
  the source number and must be E.164 — a provisioned Plivo number,
  never an alphanumeric Sender ID). The JSON body is
  `{src, dst, text}` (`type: "mms"` plus `media_urls` when attachments
  ride along). A `201` with a `message_uuid` is sent (the uuid is the
  provider message id); HTTP 429/5xx and network failures are
  transient, other 4xx permanent, and a permanent response naming the
  destination auto-suppresses it. There is no delivery-receipt
  callback wired for Plivo, so `sent` is terminal. (Plivo has no free
  ping endpoint, so the sender test-connection probe authenticates
  against the account endpoint and sends nothing; see the adapter.)
- **`telnyx`** — Telnyx through its Messaging API (`POST
  /v2/messages`, Bearer `api_key` from the sealed credentials;
  `from_number` is the sender and must be E.164 — a provisioned
  Telnyx number, never an alphanumeric Sender ID). The JSON body is
  `{from, to, text}` (`media_urls` rides along for MMS). A response
  carrying `data.id` is sent; HTTP 429/5xx and network failures are
  transient, other 4xx permanent (401/403 are credentials and
  suppress nothing), and a permanent response naming the destination
  auto-suppresses it. There is no delivery-receipt callback wired
  for Telnyx, so `sent` is terminal. The test-connection probe
  authenticates against the account endpoint and sends nothing.
- **`http`** — a generic JSON webhook: `POST config.endpoint` with
  `{to, from, body, id}`, Bearer `api_key` by default or Basic Auth when
  `config.auth_style` is `basic`. The endpoint is operator-configured
  config (like a provider host), so the adapter uses a plain HTTP client
  like its email siblings rather than the webhook SSRF guard. A 2xx with
  no `id` falls back to the herald message id; 429/5xx are transient,
  other 4xx permanent (401/403 suppress nothing — that is credentials).
  Generic HTTP senders have **no delivery-receipt callback** (there is
  no standard one to receive), so `sent` is their terminal state.
- **`android`** — an enrolled Android device. Creating the sender mints
  a device token (`smsd_…`, shown once, stored as a hash like inbound
  source tokens). The device long-polls `POST /v1/sms-gateway/poll`
  (Bearer device token, never an API key; unknown/disabled tokens answer
  404), which atomically claims the next queued message for that sender
  respecting `config.min_interval_seconds` (default 6) since the last
  completed send, and reports the radio outcome to
  `POST /v1/sms-gateway/result`; `POST /v1/sms-gateway/heartbeat`
  carries battery/signal/app version.

Sender-ID rules are enforced at sender create/patch time (per kind), not
left for the provider to reject at send time:

| Kind | E.164 `from_number` | Alphanumeric Sender ID |
|---|---|---|
| `twilio` | yes | 1-11 chars, letters/digits/spaces, at least one letter (e.g. `ACME`) |
| `sns` | yes - a dedicated origination number purchased in Pinpoint in the sender's region | 1-11 chars, starts with a letter, letters/digits/spaces only (e.g. `ACME`) |
| `vonage` | yes | 1-11 chars, letters/digits/spaces, at least one letter (e.g. `ACME`) |
| `plivo` | yes — the only option (a provisioned Plivo number) | rejected with 400: Plivo sends from provisioned numbers, not alphanumeric Sender IDs |
| `telnyx` | yes — the only option (a provisioned Telnyx number) | rejected with 400: Telnyx sends from provisioned numbers, not alphanumeric Sender IDs |
| `http` | yes | generic short string, up to 32 chars; the far-end gateway decides what it accepts |
| `android` | yes — the only option (the device SIM number) | rejected with 400: alphanumeric is meaningless on a device |

Rules apply on create and on a `from_number` patch. Senders stored
before a rule change are not migrated — their stored `from_number`
keeps sending as-is; the new rules bite the next time it is written.

**Alphanumeric Sender IDs are one-way.** There is no number to reply
to, so recipients cannot answer, and inbound keyword opt-outs
(`STOP` etc.) do not apply to messages sent from one — use a real
number when two-way messaging or keyword opt-outs matter. Whether an
alphanumeric Sender ID works at all, and whether it must be
registered/pre-registered first, varies by destination country (some
markets do not support alphanumeric senders, others rewrite them);
the same applies to dedicated-number availability and pricing —
see [Twilio CZ pricing](https://www.twilio.com/en-us/sms/pricing/cz)
and [SNS SMS pricing](https://aws.amazon.com/sns/sms-pricing/)
(linked, not copied). For SNS, a dedicated E.164 origination identity
is bought in Pinpoint (same region as `config.region`); for Twilio it
is a provisioned Twilio number (or a verified Sender ID where Twilio
supports one). Herald validates the shape; the provider's country
rules decide the rest.

Example walkthrough (SNS, alphanumeric Sender ID):

```bash
# Create the sender once: the brand name recipients see is ACME.
curl -X POST https://herald.example/v1/sms/senders \
  -H "Authorization: Bearer $HERALD_KEY" -H 'Content-Type: application/json' \
  -d '{"name":"ACME SNS","kind":"sns","from_number":"ACME",
       "credentials":{"access_key_id":"AKIA…","secret_access_key":"…"},
       "config":{"region":"eu-west-1","sms_type":"transactional"}}'

# Send: the recipient sees ACME as the sender.
curl -X POST https://herald.example/v1/sms/messages \
  -H "Authorization: Bearer $HERALD_KEY" -H 'Content-Type: application/json' \
  -d '{"to":"+420777123456","body":"Your invoice is ready."}'
```

Replies, conversations, webhooks, and MMS (v1.6):

- A send may carry `in_reply_to` naming an inbound SMS message; `to` and
  `sender_id` then default to (or must equal) that message's sender number and
  receiving sender, and `metadata.reply_to` records the link. Alphanumeric
  Sender ID inbound cannot be replied to (409 `sms_reply_not_possible`).
- Every inbound SMS emits `sms.received` in the same transaction before 2xx
  (alongside `sms.opted_out` / `sms.opted_in` on keyword hits).
- `GET /v1/sms/inbound?wait=30` performs bounded long-polling (0-30 s).
- `GET /v1/sms/conversations` and `GET /v1/sms/conversations/{number}` merge
  outbound and inbound messages chronologically with suppression state.
- Provider webhook routes under `/v1/sms-gateway/`:
  - `POST /v1/sms-gateway/twilio/{sender_id}` and `/status` (HMAC-SHA1)
  - `POST /v1/sms-gateway/vonage/{sender_id}` and `/status` (optional `callback_secret`)
  - `POST /v1/sms-gateway/plivo/{sender_id}` and `/status` (V2/V3 HMAC, MMS)
  - `POST /v1/sms-gateway/telnyx/{sender_id}` and `/status` (Ed25519 `webhook_public_key` + optional `callback_secret`, MMS)
  - `POST /v1/sms-gateway/http/{sender_id}` and `/status` (optional `callback_secret`, MMS)
- MMS attachment URLs ride `media_urls` (at most 10 http(s) URLs) and are
  supported by `twilio`, `plivo`, `telnyx`, and `http` senders; `sns`, `vonage`,
  and `android` refuse them at send acceptance (400 `unsupported_media`).
  Inbound Twilio, Plivo, Telnyx, and HTTP MMS media URLs are
stored on the inbound row.

Rules shared with mail: suppression is checked before queueing and again
before every provider handoff (a suppressed send still returns 201 with
status `suppressed`); `Idempotency-Key` (header wins over the body field)
dedupes sends; claims carry a 2-minute lease — an expired claim requeues
with attempts unchanged, so a device that died after the radio sent can
double-send (documented, preferred over loss); provider/device failures
retry with backoff (30s doubling to 15m) up to 3 attempts, then `failed`.
A finished message (`sent`, `delivered`, `failed`) can be resent at
`POST /v1/sms/messages/{id}/resend` (`sms:send`): a new message copying
to/body/sender/metadata with `metadata.resend_of` naming the source,
through the same suppression pre-check and assignment as a fresh send
(queued/sending/suppressed/canceled answer 409 `sms_not_resendable`).
Events are `sms.queued`, `sms.scheduled`, `sms.sent`, `sms.delivered`,
`sms.read` (RCS/WhatsApp only), `sms.failed`, `sms.suppressed`,
`sms.canceled`.

Delivery receipts are Twilio- and Vonage-only. For Vonage, point the
application's delivery receipt webhook (POST) at
`POST /v1/sms-gateway/vonage/{sender_id}/status`. Vonage receipt
webhooks are unsigned by default, so auth follows the house
path-credential pattern (as for Postmark/Brevo webhooks without Basic
Auth): the unguessable sender id in the path is the credential
(unknown/non-vonage/disabled sender 404). A sender may additionally
set `config.callback_secret`; when set, the callback must carry
`?secret=<value>` (constant-time compared, 401 otherwise) — append it
to the webhook URL configured in Vonage (`config.callback_secret` is
never returned by the API). Params `messageId` (form or query) and
`status` are required, `err-code` optional; the message resolves by
`(sender_id, provider_message_id = messageId)`, unknown ids answer
200 and are ignored, and the transition is stored before the 200
(storage failure 503 so Vonage retries). Mapping: `delivered` →
`delivered` + `sms.delivered`; `failed`/`rejected`/`expired` →
`failed` + `sms.failed` (detail from `err-code`; permanent-recipient
err-codes 3 absent-subscriber-permanent, 4 call-barred and 9
illegal-number also suppress the number); `accepted` stamps
`sent_at`; `buffered`/unknown are no-ops. Terminal states are sticky
and duplicates idempotent, exactly like Twilio below. Point the
Twilio message StatusCallback at
`POST /v1/sms-gateway/twilio/{sender_id}/status`, authenticated exactly
like the inbound webhook (path sender, `X-Twilio-Signature` HMAC-SHA1;
unknown/disabled sender 404, bad signature 401). The message resolves
by `(sender_id, provider_message_id = MessageSid)`; an unknown sid is
answered 200 and ignored (signature-verified callback races are
normal, and a non-2xx would only make Twilio retry). Mapping:
`delivered` → status `delivered` + `delivered_at` + `sms.delivered`;
`read` (RCS/WhatsApp, recipient-enabled) → status `delivered` + one
`sms.read` event; `failed`/`undelivered` → status `failed` + `sms.failed` (detail from
`ErrorCode`/`ErrorMessage`; permanent recipient codes 30006, 30007,
21610, 21614 also suppress the number); `sent` stamps `sent_at` only;
`queued`/`sending`/unknown are no-ops. Terminal states
(`delivered`, `failed`, `suppressed`, `canceled`) are sticky and
duplicates are idempotent. Android devices cannot report carrier
delivery either, so for android (and http) senders `sent` is terminal.

Inbound SMS lands in `sms_inbound_messages`, read at `GET /v1/sms/inbound`
(`sms:read`; filters `sender_id`, `from_number`, `action`). Two ways in:

- **Android**: the agent reports arriving texts to
  `POST /v1/sms-gateway/inbound` with its device token while polling.
- **Twilio**: point the number's message webhook at
  `POST /v1/sms-gateway/twilio/{sender_id}`. The `X-Twilio-Signature`
  (HMAC-SHA1 over the full URL plus sorted form params, keyed with the
  sender's sealed auth token) is required; unknown sender 404, bad
  signature 401, storage failure 503 (Twilio retries). The URL is
  reconstructed from the request Host/scheme, so a proxy must preserve
  the public host (and `X-Forwarded-Proto: https` when TLS terminates
  upstream) for signatures to verify.

Keyword processing is server-side in one place
(`store.RecordSMSInbound`, same transaction as the insert, before any
2xx): trim, casefold, take the **first** whitespace token, strip its
surrounding punctuation, exact-match. Opt-outs (`STOP`, `STOPALL`,
`UNSUBSCRIBE`, `CANCEL`, `END`, `QUIT`) create/reactivate a `type='sms'`
suppression for the sender number (reason `sms opt-out keyword <KW>`,
notes name keyword + sender) and emit `sms.opted_out` (system actor, no
separate suppression audit event — the inbound row is the record).
Opt-ins (`START`, `UNSTOP`, `YES`, `SUBSCRIBE`) delete that suppression
and emit `sms.opted_in`. Anything else is stored with action `ignored`
(so "please STOP calling" does not opt out). The stored `from_number`
is E.164-normalized when possible; non-E.164 originators are kept raw
(an opt-out suppression for a raw national-format address cannot match
an E.164 send). Deleting a sender nulls `sender_id` on inbound rows
(history survives).

### push: browser and mobile push (v1.0)

Push is a second non-mail channel behind the same event model, with its
own outbox (`push_messages`) and sender rows (`push_senders`) at
`/v1/push/senders`, subscriptions at `/v1/push/subscriptions` and
messages at `/v1/push/messages` (scopes `push:read` / `push:send` /
`push:write`; legacy mail bundles never imply them - only legacy
`admin` passes). A sender is one of:

- **`webpush`** - Web Push (RFC 8292) to browser subscription endpoints,
  signed with the instance VAPID keypair (`HERALD_VAPID_PUBLIC_KEY` /
  `HERALD_VAPID_PRIVATE_KEY` / `HERALD_VAPID_SUBJECT` in `.env.example`).
  Subscriptions are tenant-supplied endpoint URLs, so sends ride the
  netguard-guarded HTTP client. A 410-class response marks the
  subscription gone (`push.subscription_gone`) and fails the message.
- **`fcm`** - Firebase Cloud Messaging for mobile targets, using the
  sender's sealed service-account/FCM credentials (`config` names the
  project; test-connection exchanges credentials and sends nothing).
- **`apns`** - Apple Push Notification service for iOS targets, using
  the sender's sealed APNs key material and topic; a gone-device
  response retires the subscription the same way.
- **`ntfy`** - a self-hosted (or `https://ntfy.sh`) ntfy server
  (`config.server_url`, optional `config.topic`; sealed bearer
  `credentials.token` or a Basic username/password pair, or no auth).
  The subscription endpoint is the ntfy topic (a message topic wins
  when set), so one subscription per topic delivers through the
  sender bound to it.
- **`gotify`** - a self-hosted Gotify server (`config.server_url`,
  sealed `credentials.token` application token). The subscription
  endpoint is unused; messages post to the sender's Gotify
  application.

Rules shared with mail and SMS: suppression is checked before handoff,
`Idempotency-Key` dedupes sends, a queued message can be canceled, and
events are `push.queued`, `push.sent`, `push.failed`, `push.canceled`
and `push.subscription_gone`, plus `push_sender.*` and
`push_subscription.*` lifecycle events. Sender and subscription
credentials/endpoints are write-only at rest, sealed like provider
credentials.

## Voice: programmable calls (v1.7)

Outbound programmable voice calls share the same project, suppression and
event model as email and SMS. `POST /v1/voice/calls` accepts `tts_text`
(with optional `tts_voice` / `tts_language`) or a `netguard`-validated
`audio_url`; `POST /v1/voice/senders` configures one of:

| Sender kind | Uses | Webhook URL | Verification |
|---|---|---|---|
| `twilio` | Twilio Programmable Voice | `/feedback/voice/twilio/{sender_id}` | `X-Twilio-Signature` HMAC-SHA1 with Auth token |
| `telnyx` | Telnyx Call Control API | `/feedback/voice/telnyx/{sender_id}` | Ed25519 public key or callback secret |
| `plivo` | Plivo Voice API | `/feedback/voice/plivo/{sender_id}` | Plivo V3 HMAC with Auth token + nonce |
| `http` | Self-hosted SIP/Asterisk/FreeSWITCH bridge | `/feedback/voice/http/{sender_id}` | `X-Herald-Signature` HMAC-SHA256 with `callback_secret` |

All callback routes fail closed when their verification material is absent.
HTTP bridges require `callback_secret` when created. Voice DNC entries
(`type: "voice"`, E.164 address) are checked at accept and immediately
before every dial; the worker claims live calls only. Test-mode keys record
`mode: "test"` / `status: "test"` calls, emit `voice.test`, and never dial
them, even when no sender is configured. Recordings are proxied through
`netguard` and served with allowlisted audio content types only.

A working reference bridge lives in [`deploy/voice-bridge/`](../deploy/voice-bridge/)
with [`docker-compose.voice.yml`](../docker-compose.voice.yml). When the
bridge stays on a private LAN, allowlist it with
`HERALD_WEBHOOK_PRIVATE_ALLOWLIST=10.0.0.10/32` so both the worker dial and
the API sender validation accept it.

## Air-gap and restricted egress (v1.8)

Set `HERALD_AIRGAP=true` to disable optional external helpers: DNSBL/domain
health queries, automatic public-IP discovery in `herald doctor direct`
(use `--ip`, `HERALD_DIRECT_PUBLIC_IP` or `HERALD_PUBLIC_IP`, or pass
`--offline`), and any optional helper that would otherwise call out. It does
not disable transports you configured: webhooks, providers, inbound sources
and OTLP still send only to the hosts you pointed them at. Every outbound
fetch to an operator- or tenant-supplied URL passes through
`internal/netguard`. `GET /v1/instance/posture` reports `airgap` plus a
bounded, project-scoped `observed_external_hosts` list of hostnames herald
actually contacted; Prometheus `/metrics` exposes bounded egress counters
without unbounded host labels. See [dependencies.md](dependencies.md) for
every outside service and its off switch.

### Outbound destination limits

Paid channels carry operator-configurable abuse limits:

- `HERALD_ALLOWED_DESTINATION_PREFIXES` (for example `+1,+44`) restricts live
  SMS, voice and SMS/voice verification recipients to those E.164 prefixes;
  empty allows every valid number. Test-mode calls/challenges skip the live
  check. Blocked numbers answer `422 destination_not_allowed`.
- `HERALD_SMS_DAILY_CAP` (default 5000, `0` disables) caps live SMS rows
  created per project per UTC day; `HERALD_VOICE_DAILY_CAP` (default 500)
  caps live voice calls. Over-cap API requests answer `429 daily_cap_reached`.
  The SMS and voice workers enforce the same budgets before provider handoff:
  over-cap SMS messages are deferred and over-cap calls are requeued for the
  next UTC day.

## Submission: apps that only speak SMTP (v0.2)

Many tools can only send over SMTP, for example WordPress, Ghost, Gitea,
Grafana and Keycloak. Herald accepts SMTP AUTH on 587 (STARTTLS) and 465
(implicit TLS).

- **Login:** any username, with an `hk_` key that has the `send` scope as the
  password. A key that can do more than send is refused, so a leaked app
  config can't read mail.
- **Same path as the API:** the message becomes an email record exactly like
  `POST /v1/emails`. It gets the suppression check, the outbox, events and
  webhooks. `MAIL FROM` must be on a verified domain of the key's project.
- **Setup:** set `HERALD_SUBMISSION_ADDR` (for example `:587`) for STARTTLS
  and/or `HERALD_SUBMISSION_TLS_ADDR` (for example `:465`) for implicit TLS,
  plus `HERALD_SUBMISSION_TLS_CERT_FILE` and `HERALD_SUBMISSION_TLS_KEY_FILE`
  for the certificate both listeners use. `HERALD_SUBMISSION_DOMAIN` sets the
  greeting name. With neither address set, no submission listener starts.
  AUTH is PLAIN or LOGIN (username ignored; the `hk_` key is the
  password in both), and go-smtp refuses it before TLS, so credentials
  never cross the wire in cleartext.
- **Acknowledges with** `250` after commit, and the reply carries the email
  id (`250 2.0.0 queued as em_…`). Within 24 hours the same `Message-ID` from
  the same project returns the same email, like an idempotency key; the same
  `Message-ID` with different content is refused.
- **Bodies:** plain-text and HTML parts (including `multipart/alternative`)
  become the email's text/HTML, `Reply-To` and other non-controlled headers
  carry over, and envelope recipients are classified to/cc by the `Cc`
  header. Attachment parts (`Content-Disposition: attachment`) are carried
  onto the email under the same caps as `POST /v1/emails` (at most 10, 5 MiB
  each decoded, 10 MiB together; other dispositions such as inline images
  are still refused with `552`).

## Feedback: how delivery status comes back

| Provider | Channel | Arrives in |
|---|---|---|
| `ses` | SNS notifications, signature-verified | v0.2 |
| `smtp` | DSNs to the VERP return path, through any inbound source | v0.2 |
| `http:*` (postmark, mailgun, sendgrid, brevo, scaleway, cloudflare, resend, mailjet, sparkpost shipped) | The provider's event webhook | v0.5 |
| `gmail`, `msgraph`, `acs`, `mailersend` | None (send-only adapters) | — |
| `sesv2` | SES event destinations over SNS (same path as `ses`) | v0.5 |
| `direct` | The SMTP reply at once, then DSNs for anything later | v0.5 |
| any | Complaint reports (ARF, RFC 5965) through any inbound source: abuse/fraud/virus reports create a complaint suppression for the original recipient, opt-out a manual one (no email-status flip: ARF carries no VERP proof) | v1.2 |

Every channel maps onto the same events: `email.delivered`, `email.delayed`,
`email.bounced` and `email.complained`.

## Choosing

| Your situation | Inbound | Outbound |
|---|---|---|
| Laptop or home lab, no public IP | `push` from a Cloudflare Worker, or `imap` | `ses` or `smtp` |
| A VPS, and no third party on the inbound path | `smtp` (MX) | `ses` or `smtp` |
| Already on Mailgun, Postmark or SendGrid | `provider`, or `push` | `smtp`, or the shipped `mailgun`/`postmark` adapters |
| Can't change the MX | `imap` | `smtp` through that mailbox's server |
| A tool that only speaks SMTP | n/a | `submission` into herald, then any provider |
| Clean IP, low volume, no providers at all | `smtp` (MX) | `direct` |
| Everything already runs on Cloudflare | `push` from a Worker | `cloudflare` |

## Selecting per domain

- A **receiving domain** lists its sources. Several at once is normal, for
  example MX plus a push fallback, and the dedupe rule absorbs the overlap.
- A **sending domain** has a provider and, from v0.5, a failover chain. The
  resolution order is ROADMAP §4.3. `direct` is one more provider type in
  that chain.
- **Configuration** comes from env in v0.1 (one instance default). In v0.2
  it moves to the API and the dashboard: providers in the `providers` table,
  sources in an `inbound_sources` table, both with encrypted, write-only
  credentials. Inbound sources are managed at `/v1/inbound-sources`: a
  `push` source pushes through its own per-source token, a `ses` source
  (v0.4) receives SES receipt-rule SNS notifications at
  `/v1/inbound/ses/{token}` and reads the raw object from S3, a `mailgun`
  source (v0.4) receives signature-checked Mailgun Routes posts at
  `/v1/inbound/mailgun/{token}`, a `postmark` source (v0.4) receives
  raw-content inbound webhooks at `/v1/inbound/postmark/{token}`, and
  `smtp`, `provider` and `imap` rows hold the configuration their transports
  consume. The Providers screen ([ui.md §3.10](design/ui.md)) gains an
  *Inbound* tab with a setup snippet for each source.
- **Providers shipped (v0.2; HTTP adapters and `direct` in v0.5):** `POST/GET/PATCH/DELETE /v1/providers` manage
  project-scoped `ses`/`sesv2`/`smtp`/`postmark`/`mailgun`/`sendgrid`/`brevo`/`scaleway`/`cloudflare`/`resend`/`mailjet`/`sparkpost`/`gmail`/`msgraph`/`acs`/`mailersend`/`direct` rows with AES-GCM-encrypted, write-only
  credentials; a domain selects one with `provider_id` (create or
  `PATCH /v1/domains/:id`) and sends through it. A project may also name a
  default provider (`default_provider_id` on `PATCH /v1/projects/:slug`,
  ROADMAP §4.3 step 3) for domains that select none; only domains with no
  selection and no project default fall back to the env instance provider.
  Inbound sources beyond push arrived with the v0.4 adapters; the SES S3+SNS
  adapter is the first, followed by the Mailgun Routes and Postmark
  raw-content adapters, and the `imap` source (worker loop, `\Seen`
  acknowledgement, password or OAuth2 XOAUTH2 sign-in, IDLE watchers with
  the poll interval as backstop) followed it.

## Building a transport

For contributors and agents. A new transport is a small, self-contained PR.

1. **Contract first.** If the transport adds an API route or config fields,
   change [`api/openapi.yaml`](../api/openapi.yaml) first. Env-only settings
   go in `cmd/herald/config.go`.
2. **Use the seam, never the tables.** An inbound source calls the one
   inbound accept function and never writes inbound tables itself. An
   outbound provider implements the one provider interface: send a message
   and return the provider's id, with errors classed as transient or
   permanent. When a permanent failure is tied to one envelope recipient,
   the provider error names that recipient.
3. **Pass the shared tests.**
   - A crash between receiving and acknowledging loses nothing, and the
     sender's retry creates no duplicate.
   - Raw bytes come back identical.
   - Over-size and unauthenticated input stores nothing.
   - The event names the source or provider.
4. **Test on the real wire.** SMTP against an in-process server, IMAP
   against an in-process server, and provider webhooks against recorded
   fixtures with fictional data. Don't mock herald's own code.
5. **Document it.** Add the transport to the tables above, add a setup guide,
   and add its dashboard snippet.

**Libraries.** These are permissive and maintained:

- `github.com/emersion/go-smtp` for SMTP client and server.
- `github.com/emersion/go-imap/v2` for IMAP.
- `github.com/emersion/go-msgauth` for DKIM and DMARC.
- `github.com/emersion/go-message` for MIME.
- `golang.org/x/crypto/acme/autocert` for MX listener ACME issuance (`HERALD_SMTP_MX_ACME=true`).

These are MIT or BSD. Name any new dependency in the PR, per
[CONTRIBUTING.md](../CONTRIBUTING.md).

## Security

- **No open relay, ever.** The MX accepts only for receiving domains.
  Submission needs a send-only key and a verified `MAIL FROM` domain.
- **Credentials** for mailboxes and providers are encrypted with the env key
  (ROADMAP §7.1), write-only through the API, and never logged.
- **Personal data:** bodies are never logged. Envelope addresses appear in
  logs only at debug level.
- **Limits** on connections, rates and sizes on every listener, plus the RFC
  timeouts against slow clients.

## Release plan

| Transport | Direction | Release |
|---|---|---|
| `push` (HTTPS) | in | v0.1 |
| `ses`, `smtp` relay | out | v0.1 |
| `smtp` MX on port 25 | in | v0.2 |
| `submission` on 587 and 465 | in, for sending | v0.2 |
| Local MTA profile and guide | out | v0.2 — shipped, see [local-mta.md](local-mta.md) |
| DSN feedback through VERP, SES feedback over SNS | feedback | v0.2 |
| `provider` adapters (SES S3, Mailgun, Postmark, SendGrid) | in | v0.4 |
| `imap` source | in | v0.4 |
| rspamd hook, live MX auth, ACME | in | v1.1-v1.3 (shipped) |
| IMAP folder/move/delete, JMAP, Gmail, Graph, webhook mapper | in | v1.2-v1.3 (shipped) |
| `http:*` adapters and their event feeds, `cloudflare`, `gmail`, `msgraph`, `acs`, `mailersend` | out | v0.5-v1.2 (shipped) |
| `direct` delivery, proxy/source-IP pool, outbound MTA-STS, `herald doctor direct` | out | v0.5-v1.3 (shipped) |
| Automated warm-up schedules for `direct` | out | v1.4 (shipped) |
| SMS senders (Twilio, SNS, Vonage, Plivo, Telnyx, HTTP, Android), inbound SMS, replies/MMS | out/in | v1.0-v1.3 (shipped) |
| Push senders (WebPush, FCM, APNs, ntfy, Gotify) | out | v1.0-v1.2 (shipped) |
| ARF complaint parsing | feedback | v1.2 (shipped) |
| Voice calls (Twilio, Telnyx, Plivo, self-hosted HTTP SIP bridge) | out | v1.7 (shipped) |
| Air-gap mode and observed egress telemetry | ops | v1.8 (shipped) |

Something you need that is not on this list? Open a
[Discussion](https://github.com/Dvorinka/herald/discussions) with the
provider or setup you use. Transports are the easiest place to contribute,
because each one is a self-contained PR.
