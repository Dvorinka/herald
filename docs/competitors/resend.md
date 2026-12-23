# Resend

The hosted email API that set what developers expect. Herald's API follows
its conventions so that leaving it is a change of base URL. Facts are from
2026-12-09.

## At a glance

| | |
|---|---|
| What | A hosted email API for transactional and marketing mail, with inbound |
| Company | Founded in 2022 by Zeno Rocha and Bu Kinoshita, Y Combinator W23. A $3M seed (2023) and an $18M Series A (December 2024) per its blog |
| Licence | Proprietary SaaS. Its open-source project, React Email, is MIT with about 20k stars |
| Hosting | Cloud only. The only self-hostable piece is an MCP server |
| Engine | Started on Amazon SES. Some sources say domains can now opt into IP blocks Resend operates |

## Product

- **Sending:** single and batch API, SMTP, scheduled sends, templates, tags,
  idempotency.
- **SDKs:** Node.js, Ruby, Python, PHP, Go, Rust, Java, Elixir and .NET, plus
  a CLI, REST and SMTP. The homepage shows a tab for each, with framework
  tabs under Node (Next.js, Remix, Nuxt, Express, Hono, Redwood, Bun,
  Astro).
- **React Email:** write templates as React components. It is the top of the
  funnel: a developer meets React Email first and Resend second.
- **Marketing:** broadcasts, audiences and contacts, and automations metered
  per run.
- **Inbound ("Receiving"):** addresses at a Resend-provided domain or your
  own, and inboxes.
- **Operations:** domains with DNS records, webhooks, API keys, dedicated
  IPs, SSO on the Scale plan.
- **Agents:** an MCP server, and a *Setup prompt* button beside *Get started*
  on the homepage that copies an onboarding prompt for a coding agent.

## Dashboard

A dark, minimal app. It has an email log with status and a per-email event
timeline, a log of API requests, metrics, domains with copyable DNS records,
API keys, webhooks, broadcasts and audiences. The polish is in the
typography and the speed, not in illustration.

## How mail flows

- **Send:** `POST /emails` returns an id. Status arrives by webhook
  (`email.sent`, `email.delivered`, `email.delivery_delayed`,
  `email.bounced`, `email.complained`, `email.opened`, `email.clicked`).
  Webhooks are signed with Svix-style headers, the scheme Standard Webhooks
  grew out of.
- **Receive:** mail to a receiving address raises an `email.received`
  webhook that carries **metadata only**: no body, headers or attachments.
  The app then calls the Received emails API and the Attachments API to get
  the content. Resend stores the message even when the webhook endpoint is
  down. The CLI can poll with `emails receiving listen`. Received mail
  counts against the sending quota.

## Pricing

| Plan | Price | Includes |
|---|---|---|
| Free | $0 | 3,000 emails a month, at most 100 a day; 3 domains, 3 inboxes, 1 webhook endpoint, 30 days of data |
| Pro | $20 a month | 50,000 emails ($35 for 100,000) |
| Scale | $90 a month | 100,000 emails, rising to $1,150 for 2.5M |
| Overage | | $0.90 per 1,000, falling to $0.46 at the largest tier |
| Marketing | Priced by contacts | Free up to 1,000 contacts; Pro from $40 a month for 5,000 |
| Add-ons | | Dedicated IP $30 a month (Scale, over 3,000 a day); SSO $150 a month; automations beyond 10,000 runs at $0.0015 each; inboxes beyond 3 at $1 a month each |

**What the shape tells us:** the free tier hooks developers, and the daily
cap stops anyone from running a real product on it. Marketing priced by
contact count is the part rivals attack.

## Brand

- **Look:** a black ground, a high-contrast serif display ("Email for
  developers") with a soft metallic gradient, Inter for the interface and a
  monospace for code. Very little colour.
- **Voice:** short and confident: "The best way to reach humans instead of
  spam folders."
- **Why it works:** it signals taste. The design says "we care about craft",
  which developers read as "the API will be good too". React Email and the
  founder's long open-source history back that up. The second screen is
  the code, not a feature grid.

## Gaps

- You don't own the data. Events, raw mail and retention follow Resend's
  plan limits (30 days on Free).
- The inbound webhook carries metadata only, so every inbound message needs
  a second call to read it.
- Contact-priced marketing gets expensive as a list grows.
- Free-plan limits: 100 a day and one webhook endpoint.
- It can't be self-hosted, so it can't meet "the data never leaves our
  network".

## What herald takes

These are ideas only. The API is not copyrightable; Resend's code, copy,
fonts and visuals are off limits.

- **The API conventions**, so that existing integrations move by changing
  the base URL. The `/resend/*` compatibility layer and the importer are in
  v0.2 (ROADMAP §5).
- **Workspace-first dashboard UX.** Resend opens straight into Overview,
  Emails, Domains, and API keys without forcing manual project creation.
  Herald adopts the same model: first sign-in auto-provisions a default
  workspace, root URLs (`/overview`, `/emails`, `/domains`, ...) resolve
  automatically, and multi-project tenancy stays optional underneath.
- **Time to first email.** Resend proves that three lines of code are the
  pitch. Herald's README and landing lead with one `curl`.
- **The setup prompt.** Herald's README already has a paste-to-agent prompt.
- **Test addresses** that produce each outcome without real delivery. Herald
  should add these with test-mode keys in v0.2 (see the
  [recommendations](README.md#recommendations)).

## Where herald wins

| Resend | herald |
|---|---|
| Your events live in its cloud | Your events, raw mail and keys live in your Postgres |
| The inbound webhook is metadata, then a fetch | Raw MIME stored before acknowledging, byte-identical retrieval, reprocess |
| $0.90 per 1,000 over the plan | The provider's price, for example SES at about $0.10 per 1,000 |
| One delivery path | Any provider out, any door in ([transports.md](../transports.md)) |
| 100 a day on Free | No caps |

**To make this real:**

- Ship the compatibility layer with a test that runs Resend's public SDKs
  against herald.
- Write the migration guide (v0.2).
- Show the cost difference on the landing site.

## Sources

- https://resend.com and https://resend.com/pricing
- Receiving and webhooks: https://resend.com/docs
- https://www.ycombinator.com/companies/resend
- React Email: https://github.com/resend/react-email
