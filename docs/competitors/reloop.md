# Reloop

An email platform that runs its own MTA, with about twenty backend services.
Its source is public, under a licence that forbids hosting it for others or
competing with its maker. Facts are from 2026-12-09.

## At a glance

| | |
|---|---|
| What | Transactional email (API and SMTP), campaigns, workflows, inbound, IMAP, agent inboxes, deliverability tooling |
| Maker | Reloop Labs |
| Licence | "Apache License 2.0 with additional Reloop Labs use restrictions": personal and internal use only. No selling, no hosted service, nothing that competes with Reloop Labs. GitHub reports it as `NOASSERTION`; it is not open source by the OSI definition |
| Repo | `reloop-labs/reloop`: TypeScript on Bun, about 200 stars, in the Vercel OSS programme |
| Hosting | Hosted at reloop.sh, or self-hosted with an install script, CapRover or Coolify |

## Product

- **Sending:** a REST API and an SMTP relay, and up to three of your own
  SMTP servers, depending on plan.
- **Marketing:** campaigns (broadcasts and sequences) with segmentation,
  workflows triggered by user actions, and a drag-and-drop template editor.
- **Inbound** at your domain, an IMAP service, and agent inboxes.
- **Deliverability:** SPF, DKIM and DMARC, IP reputation and warm-up,
  blocklist tracking, and email validation.
- **Data:** contacts, lists, tags, suppressions, analytics stored in
  Postgres, and webhooks.
- **Agents:** an MCP server, a CLI, and an agent skill folder in the repo.

## Dashboard and front end

Five Next.js apps: the website, the dashboard, an admin console, the docs,
and a link service.

## Backend

- **About twenty services** under `apps/backend`: admin, api-key, auth,
  campaigns, contacts, credits, domain, email, imap, inbound, inbox, logs,
  mail, mcp, smtp, spam, template, tools, upload, webhook and workflow.
- **Shared packages:** a message bus (NATS), a cache, the database and its
  migrations, DNS, email validation data, webhook delivery and events, and
  pricing.
- **Mail engine:** KumoMTA delivers on port 25, and Rspamd scores spam.
- **Install:** `curl -fsSL https://reloop.sh/install.sh | sudo bash` on
  Ubuntu or Debian. It checks the host, installs Docker, generates secrets,
  deploys every service, and prints the DNS records to add.

## How mail flows

- **Send:** from the API or the SMTP relay into the platform, then out
  through its own MTA, or through one of your SMTP servers.
- **Receive:** Reloop is the MX for your domain, and messages are parsed
  into inboxes and events.

## Pricing

| Plan | Price | Includes |
|---|---|---|
| Free | $0 | 6,000 emails a month, 200 a day; unlimited contacts and team; 3 agent inboxes, 3 webhooks, 3 domains, 1 SMTP server of your own; 1 MB attachments; 45 days of data |
| Pro | $10 a month | 50,000 emails, no daily limit, 5 domains, 2 SMTP servers, 5 MB attachments |
| Growth | $20 a month | 100,000 emails, 10 domains, 3 SMTP servers, 1 dedicated IP |
| Overage | | $0.50 per 1,000 |
| Community | Free, self-hosted | Unlimited, under the licence restrictions |

**What the shape tells us:** "It bills by emails sent. Not a contact-list
ESP." Every open rival positions against Resend's contact pricing.

## Brand

- **Look:** white, Inter, a black pill button, and sections ruled into a grid
  like a spec sheet. A three-way theme switch, and logos of the big mailbox
  providers in the deliverability section.
- **Voice:** a line above the headline reads "An alternative to Resend"; the
  headline itself is "Email for developers who ship with AI." The README
  compares itself to SendGrid, Mailchimp and Resend in a table of ticks and
  crosses.
- **Why it works:** it is clear and current. Naming Resend in the first line
  borrows its audience, and the AI framing matches the moment. It reads as
  generic SaaS, though: nothing on the page belongs only to Reloop.

## Gaps

- **The licence.** Companies can't offer it to clients, resell it, or build
  on it freely.
- **Operational weight.** Twenty services, NATS, KumoMTA and Rspamd is a lot
  for one team to run and upgrade.
- **The install pipes a script into `sudo bash`.**
- **A small community** so far.

## What herald takes

These are ideas from its public docs and README only. **Never open Reloop's
implementation code.** Its licence bans exactly the use herald would be, so
nothing derived from it can enter herald.

- **Bring your own provider per domain.** This is already in herald's vision
  and ROADMAP §4.3.
- **`GET /:id/raw` as the inbound read primitive.** Herald already has it.
- **Deliverability tooling:** blocklist checks and domain health are herald
  v0.5. Warm-up stays beyond 1.0.
- **CapRover and Coolify templates.** Propose them alongside the v0.2 deploy
  guides.

## Where herald wins

| Reloop | herald |
|---|---|
| Restricted licence | MIT, with no use restrictions |
| About 20 services, NATS, KumoMTA, Rspamd | One Go binary, one Postgres |
| An own MTA is the whole design | Direct delivery is one option among providers (v0.5), next to SES, relays and APIs |
| A `curl \| sudo bash` install | `docker compose up` from a checked-out repo, or one binary |

## Sources

- https://github.com/reloop-labs/reloop (README, `LICENSE`, repository layout)
- https://reloop.sh and https://reloop.sh/pricing
