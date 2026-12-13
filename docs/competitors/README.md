# Competitors

These files cover the field around herald: what each competitor is, how it is
built, how it prices, what makes its brand work, and what herald should learn
from it and do better. The facts are from 2026-12-09. Prices and features
change, so check the sources before quoting a number in public.

| File | Who | In one line |
|---|---|---|
| [resend.md](resend.md) | Resend | The hosted email API developers measure everything against |
| [plunk.md](plunk.md) | Plunk | Open-source transactional, campaigns and workflows on SES, priced per email |
| [usesend.md](usesend.md) | useSend | Open-source, SES-backed sender with a calm dashboard and a $10 cloud |
| [nightmail.md](nightmail.md) | Nightmail | MIT-licensed SES platform with receiving, IMAP, agent inboxes, and the boldest brand |
| [reloop.md](reloop.md) | Reloop | Its own MTA and twenty services, under a licence that forbids competing use |
| [cloudflare.md](cloudflare.md) | Cloudflare Email Routing and Email Service | Infrastructure herald plugs into, and a rival only for Workers-only teams |

## How to use these files

- **Ideas, never code.** The [clean-room policy](../architecture.md#clean-room-policy)
  applies to every file here. The research came from READMEs, docs, pricing
  pages, manifests and public homepages, never from implementation code. Do
  the same if you extend it.
- **Each file has the same sections:** at a glance, product, dashboard,
  backend, how mail flows, pricing, brand, gaps, what herald takes, and where
  herald wins.
- **"Where herald wins" is a to-do list, not a boast.** Most items point at a
  roadmap release that still has to ship.

## The field at a glance

| | herald | Resend | Plunk | useSend | Nightmail | Reloop | Cloudflare |
|---|---|---|---|---|---|---|---|
| Licence | MIT | Proprietary | AGPL-3.0 | AGPL-3.0 | MIT | Apache-2.0 plus use restrictions | Proprietary |
| Self-host | Yes, the only way | No | Yes | Yes | Yes | Yes, but no hosting for others | No |
| Backend | One Go binary, Postgres | Not public | Express, BullMQ and Redis, Prisma | Next.js and tRPC, Hono, Redis, Prisma | Hono on Node or Workers, Postgres only, Rust IMAP/SMTP gateway | About 20 Bun services, NATS, KumoMTA, Rspamd | Workers |
| Sends through | SES, any SMTP relay; later provider APIs, Cloudflare, direct | Its own infrastructure | SES | SES | SES | Its own MTA, or your SMTP servers | Cloudflare |
| Inbound | Raw, stored before acknowledging: HTTPS push; later port 25, provider webhooks, IMAP | Metadata webhook, then fetch the content | Through SES, body sanitized, raw and attachments dropped | None | Addresses, rules, threads, IMAP, agent inboxes | Own MX, IMAP, agent inboxes | Routing to a Worker, raw stream |
| SMTP for apps | v0.2 | Yes | Yes | Yes | Yes, send-only logins | Yes | Yes |
| Marketing | v0.3 | Broadcasts, audiences, automations | Campaigns, workflows, segments | Campaigns, visual editor | Campaigns, newsletters | Campaigns, workflows, editor | No |
| For agents | MCP in v0.5, setup prompt | MCP, setup prompt | MCP | Agent configs in the repo | MCP, setup prompt, agent inboxes | MCP, CLI, agent inboxes, a skill | `llms.txt` docs |
| Free | Everything, self-hosted | 3,000 a month, 100 a day | 1,000 a month, branded footer on marketing | Self-host only | 5,000 sent and 20,000 received a month | 6,000 a month, 200 a day | Routing free; 3,000 sends a month on Workers Paid |
| Paid entry | Your provider: SES is about $0.10 per 1,000 | $20 for 50,000 | €1 per 1,000 | $10 a month for 25,000 | $0.20 per 1,000, prepaid | $10 for 50,000 | $0.35 per 1,000 |
| GitHub stars | New | 20k (React Email) | 5.7k | 4.9k | 0.2k | 0.2k | n/a |

## What the whole field agrees on

These are table stakes. Herald needs each one, or a clear reason not to.

1. **Pay per email, not per contact.** Every open-source rival leads with
   this against Resend's contact-priced marketing. Herald goes further: it
   charges nothing, and the only bill is the provider's.
2. **SMTP for apps that can't call an API.** All six have it. Herald's
   submission listener is in v0.2 ([transports.md](../transports.md#submission-apps-that-only-speak-smtp-v02)).
3. **The same dashboard core:** an email log with per-email events, domains
   with DNS records to publish, API keys and webhooks. Herald's
   [dashboard](../design/ui.md) has all of it, plus raw inbound.
4. **Agents are a first-class user.** That means an MCP server, a setup
   prompt to paste into a coding agent, and, from Nightmail and Reloop,
   inboxes that agents create and read.
5. **SES is the engine underneath.** Plunk, useSend and Nightmail use only
   SES, and Resend started on it.
6. **A one-command self-host.** Docker images, Railway, Coolify or CapRover
   templates, or an install script.

## Where the field is weak, and herald can win

1. **Inbound you can trust.** Only Nightmail and Cloudflare keep the raw
   message. Plunk stores a sanitized body and drops raw and attachments,
   useSend has no inbound at all, and Resend's webhook carries metadata only.
   Herald stores the raw bytes before acknowledging, returns them byte for
   byte, and can reprocess them.
2. **Transport lock-in.** Plunk, useSend and Nightmail send only through SES.
   Reloop has its own MTA, but behind a heavy stack and a restrictive
   licence. Herald takes mail in through any door and sends it out through
   any provider, or delivers it itself ([transports.md](../transports.md)).
3. **Operational weight.** Plunk and useSend need Redis. Reloop runs about
   twenty services plus NATS, KumoMTA and Rspamd. Herald is one binary and one
   Postgres.
4. **Licence.** Under AGPL (Plunk, useSend), many companies can't embed or
   modify the code without legal review. Reloop's clause forbids hosting it
   for others or building anything that competes. Herald, like Nightmail, is
   MIT.
5. **Status that doesn't depend on colour.** The rivals use coloured pills.
   Herald's tinctures carry hatches, so they read in grayscale and to
   colour-blind people.
6. **The event log as the record.** Herald makes webhook replay, of one
   delivery or of a time range, a first-class action, and every number in the
   dashboard comes from the events.

## Where herald is behind, honestly

- **Self-hosted only, and newer.** Herald ships at v1.0 (see ROADMAP) but has no hosted cloud and a fraction of the rivals' user base.
- **There is no hosted option.** Each rival has a cloud with a free tier.
  Herald's free tier means running it yourself.
- **Not built:** a visual editor and workflow builder (not planned - see ROADMAP). Marketing/audiences shipped in v0.3, MCP in v0.5, SDKs in v0.2.
- **Nobody knows the name.** The rivals have 5k-star repos (Plunk, useSend)
  or large companies behind them (Resend, Cloudflare).

## Recommendations

These are proposals for the maintainers to take into [ROADMAP.md](../../ROADMAP.md),
ranked by value for effort. The transports plan is already in.

1. **Transports.** This is the clearest difference from every rival. It is
   now in ROADMAP §5 and [transports.md](../transports.md).
2. **Move the MCP server up to v0.2.** Every rival has one, and it is a thin
   layer over the OpenAPI spec herald already has.
3. **Test addresses for every outcome.** For example, `delivered@`,
   `bounced@` and `complained@` on a reserved test domain, each producing its
   event without a provider. Resend has test addresses and Nightmail has a
   simulate endpoint. This fits the v0.2 test-mode keys.
4. **A cost page on the landing site.** Show herald plus SES at 50,000 a month
   (about $5) next to the hosted prices in these files. Nightmail's price
   chart shows that a cost comparison is the frame people share.
5. **One-click deploy templates** for Railway, Coolify and CapRover, alongside
   the v0.2 deploy guides. useSend and Reloop both have them.
6. **Agent inboxes in v0.4.** An expiring inbound address plus
   `GET /v1/inbound?wait=` long-poll lets an agent sign up and read the
   confirmation mail. Nightmail and Reloop both bet on this.
7. **A consent rule for v0.3.** An inbound sender never becomes a subscribed
   contact on its own. Plunk subscribes inbound senders by default, which is
   a consent problem herald should not copy.

## Pricing shapes and what they teach

| Shape | Who | The lesson |
|---|---|---|
| Free tier with a daily cap, then plans | Resend, Reloop | A daily cap makes the free tier feel generous while blocking real use. |
| Price per contact for marketing | Resend | Rivals compete by attacking it. Herald never has a meter. |
| Pay as you go per email, no plan | Plunk, Nightmail | The simplest to explain. Nightmail charges inbound at the same rate as outbound. |
| Cheap flat plan, self-host free | useSend | $10 a month anchors "cheaper than Resend" in one number. |
| Usage on top of a platform plan | Cloudflare | Sending needs Workers Paid, so the floor is the platform plan. |

Herald has no pricing, so its job is to make the provider bill visible and
small. The dashboard can show the provider cost per month from the event log
in v0.5, and the landing site can show the comparison.

## The brands, side by side

| Who | Look | Voice | Signature |
|---|---|---|---|
| Resend | Black ground, a high-contrast serif display with a metallic gradient | "Email for developers" | Restraint, plus a code sample with tabs for 13 languages |
| Plunk | White ground, a heavy grotesk display set tight, black pill buttons | "The open-source email platform" | Floating cards in the hero show the data model: campaign, contact, workflow, segment |
| useSend | Light grey ground, monospace in the nav, buttons and body, dark green | "The open source email platform for everyone" | Feature cards built from real product UI |
| Nightmail | Dark, photographic, a retro CRT TV on a shelf | Says almost nothing; the price says it | A price chart on the TV screen and an airmail-envelope button |
| Reloop | White, Inter, ruled grid sections, black pill button | "Email for developers who ship with AI" | Comparison tables with ticks and crosses |
| Cloudflare | Cloudflare orange, documentation pages | Product docs | The platform is the brand |
| herald | Monochrome, heraldic: tinctures with hatches, the trumpet, a dithered call | "Email you run yourself. Every step announced." | The console that runs an email to delivered, bounced or suppressed, and the hatched status marks |

Only herald and Nightmail own a metaphor: the town crier, and late-night TV
with airmail. Keep the heraldry. No one else can claim it, and the hatches
make it useful, not only decorative.
