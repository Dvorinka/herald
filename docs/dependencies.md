# External dependencies

Everything herald needs outside its own Go source. The default install needs
**only PostgreSQL**; every other row is opt-in and can be switched off or
replaced with a self-hosted option. The runtime binary ships the dashboard,
fonts, and providers, and makes no telemetry calls.

## Required at runtime

| Dependency | Required? | What leaves herald | If it is down | How to turn it off or replace it |
|---|---|---|---|---|
| **PostgreSQL 16+** | **Yes** (the only required service) | All state: projects, messages, raw MIME/blobs (default `bytea` storage), queues, sessions, rate-limit buckets, events, audit log. Stays on your host/network. | Herald cannot serve `/v1` or accept mail; `/readyz` is not ready. | Nothing replaces it in 1.x. Point `HERALD_DATABASE_URL` at your own server; `HERALD_STORAGE=s3` moves large blobs off Postgres but still needs Postgres for metadata. |
| **DNS resolver** | Yes for domain verification, MX delivery, inbound SPF/DKIM/DMARC validation, MTA-STS policy lookup and DNSBL checks | Queries for your domains and recipient domains, plus MTA-STS `https://mta-sts.<domain>/.well-known/mta-sts.txt` fetches over HTTPS (RFC 8461). | Verification and checks report lookup errors; direct delivery falls back to MX with MTA-STS unable to enforce; queue retries. | Use your host resolver; no configurable upstream resolver is built in. Set `HERALD_DNSBL_DOMAIN_ZONES=none` and `HERALD_DNSBL_IP_ZONES=none` (or `HERALD_AIRGAP=true`) to skip blocklist lookups. |
| **Docker** | Only for the Compose quick start / `just db` | Builds/starts the local Postgres; `docker compose` images are listed below. Not needed for a binary install against your own Postgres. | `just db` / Compose paths fail; a binary install continues. | Run herald as a static binary (`cmd/herald`) against any Postgres 16+. |

## Outbound email transports (optional)

Select a provider row per domain in the dashboard/API, set
`HERALD_OUTBOUND_PROVIDER`, or leave it unset and use only direct delivery.
Credentials are sealed at rest with `HERALD_SECRET_KEY`; only the configured
provider receives the message and envelope recipients.

| Provider / transport | Required? | What leaves herald | If it is down | Turn off / replace |
|---|---|---|---|---|
| Direct MX delivery (`direct`) | Optional | SMTP over port 25 to recipients' MX hosts (STARTTLS/DANE-less TLS per provider config), with DKIM signing and MTA-STS enforcement | Messages stay queued/delayed; transient errors retry with backoff | Per-domain provider selection; disable sending on a domain or select another provider. |
| SMTP relay (`smtp`) | Optional | SMTP to your relay host with credentials | Queued/delayed, retries | Any reachable SMTP relay you operate; `HERALD_SMTP_HOST` etc. or a provider row. |
| Amazon SES / SES v2 (`ses`, `sesv2`) | Optional | HTTPS API (or configured SES SMTP interface) to the AWS region's SES endpoint: raw MIME, recipient addresses, AWS credentials | Provider errors recorded on the email; retry/fail according to provider response | Replace with another provider row or direct delivery. |
| Cloudflare Email Service (`cloudflare`) | Optional | HTTPS API to Cloudflare with your token/account ID; free zones only send to verified destinations | Provider error recorded (e.g. HTTP 403 code 10208 on unverified destinations) | Select another provider. |
| SendGrid, Mailgun, Postmark, Resend, Brevo, Mailjet, SparkPost, Scaleway, MailerSend, Azure Communication Services (`acs`), Gmail API, Microsoft Graph | Optional | HTTPS API to the provider with your API/account credentials; raw MIME or provider fields, recipients | Provider error recorded; transient failures retry | Per-domain provider row; swap at any time. |
| **Receiving providers** (the destination mail servers) | Outside herald's control | Your mail and the SMTP conversation with their MX | Their policy decides defer/reject/bounce; herald records the result | Different recipients/domains only. |

## Inbound mail (optional)

| Source | Required? | What leaves herald / comes in | If it is down | Turn off / replace |
|---|---|---|---|---|
| HTTPS push (`POST /v1/inbound`) and a Cloudflare Email Worker reference | Optional | Your worker/source pushes raw MIME to herald over HTTPS with an inbound key | Ingest stops for that source; herald stays healthy | Do not create the source/key |
| Built-in SMTP MX listener (`HERALD_SMTP_MX_ADDR`) | Optional | Your MX points at herald; TLS certificates are yours or ACME Let's Encrypt (`HERALD_SMTP_MX_ACME=true`); optional rspamd URL | Mail queues at senders and retries | Leave `HERALD_SMTP_MX_ADDR` empty |
| Provider inbound webhooks: SES/SNS, SendGrid Inbound Parse, Mailgun, Postmark, Cloudflare Worker | Optional | Provider sends parsed/raw mail and feedback events to herald callback URLs; SNS verification fetches the provider's signing certificate URL | Provider retries; missing feedback can affect suppression/status | Delete the source or point provider webhook elsewhere |
| IMAP (Fastmail, any provider), JMAP (Fastmail, any provider), Gmail API, Microsoft Graph mailbox pullers | Optional | Herald connects outbound to your mailbox provider (IMAP TLS/IDLE, JMAP over HTTPS, Gmail/Graph HTTPS, OAuth token exchange endpoints) using stored/sealed credentials or OAuth refresh tokens | Polling stops for sources; other mail paths continue | Disable/delete the inbound source |

## SMS, voice and push (optional, paid providers)

| Transport | Providers / self-hosted option | What leaves herald | If it is down | Turn off / replace |
|---|---|---|---|---|
| SMS & MMS | Twilio, Telnyx, Plivo, Vonage, AWS SNS, generic HTTP gateway, **self-hosted Android SMS gateway** (`android/sms-agent` device token) | Recipient number, message body/media, sender credentials/token; inbound webhooks return to herald | Message queued/retried; failures recorded per message | Keep only the sender rows you need; Android gateway uses no third party. `HERALD_ALLOWED_DESTINATION_PREFIXES` restricts destinations; `HERALD_SMS_DAILY_CAP` caps spend. |
| Voice calls | Twilio, Telnyx, Plivo, generic HTTP gateway to a **self-hosted SIP/Asterisk/FreeSWITCH bridge** (`deploy/voice-bridge/`, `docker-compose.voice.yml`) | Destination number, TTS/audio URL, call metadata; recording fetch from provider/bridge URL; callbacks return to `/feedback/voice/*` | Call queued/retried; failures recorded | No voice sender/calls required; LAN bridges use `HERALD_WEBHOOK_PRIVATE_ALLOWLIST`. `HERALD_ALLOWED_DESTINATION_PREFIXES` and `HERALD_VOICE_DAILY_CAP` bound abuse. |
| Push notifications | WebPush/VAPID (self-hosted keys), FCM, APNs, ntfy (hosted or self-hosted), Gotify (self-hosted) | Device tokens/endpoint URLs, payloads, push service credentials | Delivery fails/recorded; subscription may be retired on gone | Use WebPush or self-hosted Gotify/ntfy; delete sender rows. |

## Authentication, storage and observability (optional)

| Dependency | Required? | What leaves herald | If it is down | Turn off / replace |
|---|---|---|---|---|
| OIDC identity provider (`HERALD_OIDC_ISSUER`, client ID/secret) | Optional | Authorization-code login redirects and token exchange with your issuer; discovery/JWKS fetches | SSO login unavailable; local password login still works | Leave OIDC unset; local accounts + TOTP 2FA are built in |
| S3-compatible blob storage (`HERALD_STORAGE=s3`) | Optional | Raw inbound MIME, attachments and other large blobs to your bucket (AWS S3, Cloudflare R2, MinIO, etc.) with your keys | Ingest/handoffs that need blobs fail and retry | Default `postgres` storage keeps blobs in Postgres; switch back or point at MinIO. |
| Prometheus scrape (`/metrics`) | Optional (pull) | Nothing leaves unless your scraper pulls; counters are bounded (no unbounded host labels) | You lose metrics; herald is unaffected | Do not scrape `/metrics`; no outbound call is made. |
| OpenTelemetry OTLP/HTTP (`HERALD_OTLP_ENDPOINT`) | Optional | Traces/spans to the collector URL you set | Exporter errors are local/bounded; serving continues | Leave endpoint empty: no tracing middleware or spans are created |
| `internal/netguard`-guarded customer URLs (webhooks, attachment URLs, provider base URLs, alerts) | Optional (feature-driven) | Herald fetches the exact tenant/operator-supplied URL (SSRF guarded, private ranges denied unless `HERALD_WEBHOOK_PRIVATE_ALLOWLIST` allows them) | The feature's delivery/fetch fails and is recorded/retried according to its own rules | Do not configure that endpoint/URL. |

## Agent surfaces (optional, local)

| Item | Required? | What leaves herald | If it is down | Turn off / replace |
|---|---|---|---|---|
| `herald` CLI and MCP clients (`herald-mcp`, `herald mcp serve`, Claude Code, Codex, Cursor, OpenCode, VS Code) | Optional | Requests to the herald API you configure (`HERALD_API_URL` / `HERALD_BASE_URL`) with the API key you give the client; streamable HTTP clients call `POST /mcp` on your herald server. No third-party relay or telemetry is involved. | Your agent cannot call herald; the server and dashboard are unaffected. | Do not configure a client/token; revoke the key to disconnect immediately. MCP clients are external tools you install and can replace with any HTTP client (`curl` or the CLI). |

## Small runtime helpers and outside-control factors

| Item | When it is used | What leaves herald | How to disable / note |
|---|---|---|---|
| `https://api.ipify.org` | `herald doctor direct` when no `--ip`, `HERALD_DIRECT_PUBLIC_IP`, or `HERALD_PUBLIC_IP` is supplied | One HTTPS GET to discover the host's public IP | Pass `--ip`, set `HERALD_DIRECT_PUBLIC_IP`/`HERALD_PUBLIC_IP`, pass `--offline`, or set `HERALD_AIRGAP=true` (doctor behaves offline). |
| DNSBL blocklist queries | Daily domain health check (`domainhealth`), and `herald doctor direct` unless offline | DNS lookups against `dbl.spamhaus.org` / `zen.spamhaus.org` (or overrides) for your domains and resolved IPs; no message content | `HERALD_DNSBL_DOMAIN_ZONES=none`, `HERALD_DNSBL_IP_ZONES=none`, or `HERALD_AIRGAP=true`. |
| Let's Encrypt ACME | Only with `HERALD_SMTP_MX_ACME=true` (built-in MX TLS) | ACME directory/order/validation traffic to your ACME CA | Use your own certificate files or leave the MX listener off. |
| Reverse DNS / SPF / HELO probes | `herald doctor direct`, live MX SPF/DKIM/DMARC validation | DNS lookups; no content beyond headers/peer IPs for validation | Offline/airgap skips optional discovery and DNSBL; live validation can be disabled with `HERALD_SMTP_MX_VERIFY_AUTH` off. |
| **Port 25 network access** | Direct MX delivery and built-in MX listening | Outbound/inbound SMTP | Many VPS/cloud providers block port 25 by default; use a provider API/relay if so. Cannot be turned on by herald. |
| **IP reputation, DNS, receiving providers' policies** | Always | Your IP/domain reputation is judged by receivers | Outside herald's control; warm-up schedules, SPF/DKIM/DMARC, MTA-STS and suppressions are the levers herald provides. |

## Build-time and container dependencies

These are contacted only when building or releasing, never by the running
binary (except pulling images if you use Compose/Docker):

- **Go 1.27+** and the Go module proxy (permissive modules only: MIT, Apache-2.0, BSD, ISC; no AGPL/MPL).
- **Node 24 + pnpm** for the dashboard build and Playwright e2e (`web/`), plus Chromium/system Chrome for e2e and `pnpm screens`.
- Container images: `node:24-alpine`, `golang:1.27-alpine`, `gcr.io/distroless/static-debian12:nonroot` (Dockerfile), `postgres:16-alpine` (Compose), plus `deploy/voice-bridge/` base image and optional MinIO/S3-compatible service for blob tests.
- CI: GitHub Actions runners and self-hosted KERN runners; no runtime dependency on either.

## Air-gap mode

`HERALD_AIRGAP=true` forces optional external helpers off: DNSBL domain/IP
zones are emptied even if zone env vars are set, `herald doctor direct`
behaves as offline (no `api.ipify.org` discovery, no DNSBL queries; pass
`--ip`/`HERALD_DIRECT_PUBLIC_IP` for reverse DNS/SPF), and
`GET /v1/instance/posture` reports `airgap: true`. Herald ships no
telemetry. Outbound providers, webhooks, inbound sources, OIDC, S3 and OTLP
remain opt-in and only contact hosts you configured. Tests cover the
air-gap config (`cmd/herald/config_airgap_test.go`), offline doctor
(`cmd/herald/doctor_offline_test.go`), disabled DNSBL queries
(`internal/domainhealth/blocklist_test.go`) and the posture flag
(`internal/api/posture_egress_test.go`).
