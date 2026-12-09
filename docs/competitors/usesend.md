# useSend

An open-source sender on SES with a clean dashboard, marketing email, and a
$10 cloud. Facts are from 2026-12-09.

## At a glance

| | |
|---|---|
| What | Transactional and marketing email, contacts, suppressions, SMTP relay, webhooks |
| Licence | AGPL-3.0 |
| Repo | `usesend/useSend`: TypeScript, about 4.9k stars, in beta, sponsored by CodeRabbit and others |
| Hosting | Cloud at usesend.com, or self-hosted from Docker Hub or GHCR, with a one-click Railway template |

## Product

- **Sending:** domains, a REST API with a schedule API, and an SMTP relay.
- **Dashboard:** delivered, opened, clicked and bounced.
- **Marketing:** a visual, Notion-like editor with templates and variables,
  contacts with a subscription status per list, and a suppression list
  filled from bounces and complaints, with import and export.
- **Webhooks**, and SDKs for TypeScript and Python.
- **Not done yet:** inbound email and bring-your-own AWS credentials are both
  unchecked in the README. More channels (SMS, push, WhatsApp) are stated
  plans.

## Dashboard and front end

- **The analytics page** leads with totals: total, delivered, bounced,
  complained, clicked and opened, each with a percentage, above stacked daily
  bars.
- **The email log** can be searched, and filtered by domain, status and API
  key.
- **Status** is a coloured pill per row (blue clicked, purple opened, red
  bounced, amber complained). The colour carries the meaning on its own.

## Backend

- **Stack:** Next.js with NextAuth and tRPC for the dashboard, Hono for the
  public API, Prisma, Redis for the queue, and Tailwind with shadcn/ui.
- **SMTP server:** a separate app built on Node's `smtp-server`,
  `mailparser` and `nodemailer`.
- **Editor:** a package built on tiptap and jsx-email, inspired by maily.to.
- **Agents:** the repo carries config folders for Claude, Codex, Cursor and
  OpenCode. Contributors who use agents are expected and welcome.

## How mail flows

API or SMTP, then a Redis queue, then SES. Events come back from SES. There
is no inbound path.

## Pricing

| | |
|---|---|
| Self-host | Free forever. You pay AWS directly for SES, about $0.10 per 1,000 |
| Cloud | $10 a month, including 25,000 transactional or 10,000 marketing emails |
| Overage | $0.40 per 1,000 transactional, $1 per 1,000 marketing |
| Never charged | Contacts, domains, contact books, team members |

**What the shape tells us:** one low flat price, "$10 a month on cloud",
under the hero button anchors "cheaper than Resend" without a table. The
hero says the rest: "Pay only for what you send and not for storing
contacts."

## Brand

- **Look:** a light grey ground. JetBrains Mono carries the nav, the buttons
  and much of the body copy, with Inter for headlines. Deep green buttons,
  and a squircle logo with a pixel-dot mark.
- **Above the fold:** the hero ("The open source email platform for
  everyone"), a GitHub star count on the second button, and sponsor logos.
- **Features:** each feature card is built from real product UI: the
  searchable log and the editor toolbar.
- **Why it works:** it is calm and plain, and reads as made by engineers.
  The monospace and the sponsors signal that this is open source and people
  pay for it.

## Gaps

- No inbound.
- SES only, and bringing your own AWS account isn't finished.
- Redis to run beside the app.
- AGPL-3.0.
- Status by colour alone.

## What herald takes

These are ideas only. useSend is AGPL, so none of its code can be used.

- **Scope discipline.** A lean sender that finishes what it starts. This is
  already in herald's vision.
- **An API-key filter on the email log.** It answers "which integration sent
  this?" Propose it for the Emails screen.
- **Import and export of suppressions as CSV**, for operators moving from
  another provider. Propose it for v0.2.
- **A deploy button** for Railway, Coolify or CapRover.
- **Agent configs in the repo** for contributors' agents. Herald has
  `AGENTS.md` and `PROMPT.md`, which serve the same purpose.

## Where herald wins

| useSend | herald |
|---|---|
| No inbound | Raw inbound stored before acknowledging, from v0.1 |
| SES only | Any provider out, any door in ([transports.md](../transports.md)) |
| Next.js, Redis, Prisma | One Go binary, one Postgres |
| AGPL-3.0 | MIT |
| Colour-only status | Hatched tinctures that read in grayscale |

## Sources

- https://github.com/usesend/useSend (README, monorepo layout, `apps/smtp-server/package.json`)
- https://usesend.com (pricing section on the homepage)
- https://docs.usesend.com
