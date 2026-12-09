# Plunk

An open-source platform for transactional email, campaigns and workflows on
one contact list. It sends through SES and is priced per email. Facts are
from 2026-12-09.

## At a glance

| | |
|---|---|
| What | Transactional API, SMTP relay, campaigns, workflows, segments, contacts, inbound |
| Licence | AGPL-3.0 |
| Repo | `useplunk/plunk`: TypeScript, about 5.7k stars, active, funded by GitHub Sponsors |
| Hosting | Hosted at useplunk.com in an EU cloud, or self-hosted from a Docker image on GHCR |

## Product

- **Transactional:** `/v1/send` with templates and variables, plus an SMTP
  relay for tools that only speak SMTP.
- **Campaigns** to large lists.
- **Workflows:** triggers, delays, conditions, and webhook steps.
- **Contacts and segments:** custom fields, activity history, and dynamic
  segments.
- **Inbound:** receiving at a verified domain, which emits an event that
  workflows listen to.
- **Other:** domains with DKIM and SPF, analytics for opens, clicks, bounces
  and complaints, and an MCP server.

## Dashboard and front end

The monorepo has separate apps for the API, the dashboard (`web`), the
marketing site (`landing`), the SMTP relay, the MCP server, and the docs
(`wiki`). The UI is a white, rounded, friendly app that centres on contacts
and activity.

## Backend

- **Stack:** Express 5 for the API, BullMQ queues on Redis (ioredis), Prisma
  for Postgres.
- **Sending:** the AWS SES SDK only.
- **Events:** two SES configuration sets, one with tracking and one without.
  SES publishes events to an SNS topic, which calls back into Plunk.

## How mail flows

- **Send:** API or SMTP, then a queue, then SES. Delivery, bounce,
  complaint, open and click events come back through SNS.
- **Receive:**
  1. An SES receipt rule publishes to SNS, and Plunk parses the message.
  2. It stores the **sanitized** HTML or text body as an email record.
  3. It creates the sender as a contact, **subscribed by default**.
  4. It emits `email.received` with the parsed fields and the SES
     spam, virus, SPF, DKIM and DMARC verdicts. It never blocks on them.
- **What inbound does not store:** the raw message, attachments, threading
  headers (`In-Reply-To`, `References`), or any header not exposed on the
  event.
- **Setup:** inbound works only on a domain verified for sending. The docs
  warn that pointing your apex MX at Plunk breaks existing mail, and suggest
  a subdomain.

## Pricing

| | |
|---|---|
| Free | 1,000 emails a month. Marketing emails carry a Plunk-branded footer |
| Pay as you go | €0.001 per email (€1 per 1,000). No monthly fee, no commitment |
| Counting | Every recipient of a transactional, campaign or workflow send counts, and so does every inbound email. An email with attachments counts as two |
| Card check | A €2 verification charge, credited back as balance |
| Every plan | Includes every feature, with caps per category in settings |

**What the shape tells us:** one unit (an email) for everything, and every
feature on every plan, makes pricing a single sentence. The branded footer
on the free tier is the growth loop.

## Brand

- **Look:** white, with a heavy grotesk display (Funnel Display) set tight,
  black pill buttons, and soft grey panels.
- **Hero:** a row of floating cards that *are* the product's data model:
  "Campaign: Sent to 12,480 contacts", a contact with a *Subscribed* pill,
  "Workflow: Onboarding, step 2 of 4", "Segment: Pro customers".
- **Voice:** "Sending in five minutes", "Pay per email, never per contact",
  "No lock-in", "Everything you need. Nothing you don't." The nav has a
  *By humans* page.
- **Why it works:** it is warm, concrete and short. The hero teaches the
  model before you read a word.

## Gaps

- SES only, for both sending and receiving.
- Inbound loses the raw message, attachments and threading, so it can't
  support invoice intake, reply threading or audits.
- Redis and a queue worker to run beside the API.
- AGPL-3.0.
- Subscribing an inbound sender by default treats writing in as consent to
  marketing.
- Attachments cost double.

## What herald takes

These are ideas only. Plunk is AGPL, so none of its code can be used.

- **The shape of the audience layer** in v0.3: contacts, segments, campaigns
  and event-triggered sends.
- **"Every feature on every plan."** For herald that means every feature in
  the one binary, with no editions.
- **The subdomain advice for inbound MX.** Herald's setup should say the
  same: receive on `in.example.com` if the apex already has a mailbox.
- **Showing the data model in the hero.** Herald's ledger of events already
  does this.

## Where herald wins

| Plunk | herald |
|---|---|
| Sanitized body only; no raw, attachments or threading | Raw MIME stored before acknowledging; attachments and threading in v0.4 |
| SES only | Any provider out, any door in ([transports.md](../transports.md)) |
| Express, Redis, BullMQ | One Go binary, one Postgres |
| AGPL-3.0 | MIT |
| Inbound senders subscribed by default | Inbound never creates consent (proposed rule for v0.3) |

## Sources

- https://github.com/useplunk/plunk (README, monorepo layout, `apps/api/package.json`)
- Receiving, SES setup and billing: https://docs.useplunk.com
- https://www.useplunk.com
