# Nightmail

An MIT-licensed email platform on SES. It covers transactional email,
campaigns, receiving with rules and threads, IMAP and SMTP access, and inboxes
for AI agents. It is the closest rival in ambition and the boldest brand.
Facts are from 2026-12-09.

## At a glance

| | |
|---|---|
| What | Transactional email, newsletters, campaigns, and inbound conversations (*Receiving*) |
| Maker | Anomaly (`anomalyco` on GitHub). The README carries a "Built with OpenCode" badge |
| Licence | MIT |
| Repo | `anomalyco/nightmail`: created 2026-11-09, about 200 stars, many commits a day, 70 open issues |
| Hosting | Hosted at nightmail.dev, or self-hosted with Docker or on Cloudflare Workers |

## Product

- **Sending:** an API with sends scheduled up to 30 days ahead, batches,
  campaigns and newsletters, and a CAN-SPAM postal address per workspace.
- **Receiving:** addresses, then rules, then endpoints. Threads can be read
  and answered.
- **IMAP and SMTP:** a mail app can open an inbox with an app password.
  Send-only SMTP logins use an API key that can only send.
- **Agent inboxes:** expiring inboxes with random addresses, created over
  the API, plus sandbox inboxes that take simulated mail.
- **Safety:** a content screen that refuses spam, and a sender score that
  sets the daily sending limit on the hosted service.
- **Domains:** one-click DNS through Domain Connect on the hosted service.
- **Everywhere:** a TypeScript SDK (`@nightmail/sdk`) and an MCP server.
  The dashboard, SDK and MCP all use one public API, and the MCP server
  discovers it from the OpenAPI contract.

## Dashboard and front end

A React app over the same public API, with sending activity, delivery
metrics, recent campaigns, a campaign composer with visual editing and
audience selection, and an email log with status and filters. The repo has a
design-lint script for the app.

## Backend

- **API:** one Hono/TypeScript API that runs on Node in Docker or on
  Cloudflare Workers.
- **Postgres is the source of truth.** Queued mail rows are the dispatch
  queue, and a Postgres outbox drives campaigns and webhooks. Attachments live
  in private R2 or S3. There is no Redis.
- **On Cloudflare,** a Durable Object per account and region runs the
  long-lived dispatcher, and a queue carries verified provider feedback.
- **Sign-in is OIDC only.** There are no passwords.
- **The mail gateway** is in Rust. It serves IMAP on 993 and 143, and SMTP
  on 465 and 587, and streams messages to the API.
- **Operations:** infrastructure in Pulumi, and a CI pipeline that deploys
  each merge to dev, runs live end-to-end tests there, and fast-forwards
  production to the same commit.

## How mail flows

- **Send:** `POST /v1/emails/send` returns `202`, which means queued, not
  delivered. A dispatcher hands the mail to SES. Bounce and delay events
  carry the receiving server's reply. In webhook payloads that reply is
  redacted: addresses and IPs are replaced, and it is cut at 160 characters.
- **Receive:** SES receiving, through SNS, then the address's rules, then
  its endpoints.
- **Agent inboxes:** `GET /v1/inboxes/{id}/messages?wait=30` long-polls for
  the next message, so an agent can wait for a confirmation email.
- **Limits:** 25 MiB of attachments, 100 recipients per envelope, and mail
  held rather than dropped when an inbox is over quota.

## Pricing

| | |
|---|---|
| Free each month | 5,000 sent, 20,000 received, and 1 GB of stored mail |
| After that | $0.20 per 1,000, sent or received |
| Storage | $0.25 per GB-month for mail older than 90 days |
| How you pay | Prepaid credit, from $20, expiring after 12 months. No plans |
| Never charged | Contacts and teammates |
| Self-hosted | No billing at all |

**What the shape tells us:** inbound is priced like outbound, which says
receiving is half the product. The homepage reduces the whole pitch to one
number: $9 for 50,000 emails a month.

## Brand

- **Look:** one dark screen with a photograph of a retro CRT television on a
  wooden shelf, with a remote beside it. The TV shows a price chart for
  "50,000 emails a month": Nightmail $9, SendGrid $20, Resend $20, SMTP2GO
  $30, Mailgun $35, MailerSend $35, Postmark $55.
- **The button** is an airmail envelope with red and blue stripes that reads
  "Get started".
- **Voice:** almost no copy. The price is the argument.
- **Onboarding** starts in a coding agent. The README's first step is a
  prompt to paste, which asks the agent to choose Docker or Cloudflare and
  start with simulated sending.
- **Why it works:** one idea, carried by one memorable object. It is the most
  shareable homepage in the field.

## Gaps

- SES only, for sending and for hosted receiving.
- Very young: one month old at the time of writing.
- Self-hosting at full scope is heavy: Workers or Node, a separate Rust
  gateway, and object storage.
- Receiving depends on the regions SES supports for inbound.

## What herald takes

These are ideas only. Nightmail is MIT, but herald's policy is original code
everywhere, which keeps the codebase consistent and the history clean.

- **Postgres as the only queue.** Herald already does this (ROADMAP §4.9).
- **MCP generated from the OpenAPI contract.** Herald's spec is the source
  of truth, so the same move is cheap. Proposed for v0.2.
- **Send-only SMTP logins with a scoped key.** Herald's submission design
  works the same way ([transports.md](../transports.md#submission-apps-that-only-speak-smtp-v02)).
- **Agent inboxes with long-poll, and simulated inbound** for tests. Proposed
  for v0.4 and v0.2.
- **Redacting server replies in webhook payloads.** This is a privacy detail
  worth matching in v0.2.
- **One shareable number on the landing page.** See the cost-page
  recommendation in [README.md](README.md#recommendations).

## Where herald wins

| Nightmail | herald |
|---|---|
| SES only | Any provider out, including direct delivery; any door in, including its own port 25 and IMAP polling ([transports.md](../transports.md)) |
| Node or Workers, plus a Rust gateway, plus object storage | One Go binary, one Postgres |
| Receiving through SES regions | Receiving through any source you control |
| Colour status | Hatched tinctures |

Herald must still catch up on receiving rules, threads and agent inboxes
(v0.4). Nightmail has those today.

## Sources

- https://github.com/anomalyco/nightmail (README, `api/README.md`, repository layout)
- https://nightmail.dev and https://nightmail.dev/pricing
