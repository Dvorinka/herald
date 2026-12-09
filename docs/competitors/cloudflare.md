# Cloudflare Email Routing and Email Service

These are infrastructure, not an open-source rival. Herald plugs into both:
Email Routing as an inbound source, and Email Service as an outbound
provider. Cloudflare competes with herald only for teams that run entirely on
Workers and need sending and nothing around it. Facts are from 2026-12-09.

## At a glance

| | Email Routing (inbound) | Email Service (outbound) |
|---|---|---|
| Status | Generally available | Public beta since 2026-04-16 |
| Plans | Every plan, including Free | Workers Paid |
| What it does | Point your MX at Cloudflare; rules forward an address to a verified mailbox, drop it, or hand it to a Worker | Send through a Workers binding (`send_email`), a REST API, or authenticated SMTP, all into the same pipeline |
| Price | Free | 3,000 emails a month included, then $0.35 per 1,000. Sends to your own verified addresses are free |
| Size | 25 MiB inbound | 5 MiB per message (25 MiB to verified addresses); 16 KB of custom headers |

## How mail flows

- **Inbound:** mail arrives at Cloudflare's MX. A rule hands it to a
  Worker's `email()` handler, which receives a message with:
  - `raw`, a stream of the raw MIME that can be **read once**, so buffer it
    first;
  - `rawSize`;
  - `setReject(reason)`, `forward(address)` and `reply(message)`.
    `reply()` throws when the message carries more than 100 `References`
    entries, which guards against loops.
- **Outbound:** the binding, the API and SMTP share one pipeline.
  - Accepted mail counts against the quota, including hard bounces.
  - Requests rejected at the API don't count, including sends the
    suppression list blocks.
  - The binding can restrict which senders and recipients a Worker may use.
- **Pricing note:** third-party guides say Workers Paid has a $5 monthly
  minimum per account. It is in beta, so check before relying on it.

## Brand

Cloudflare orange and documentation pages. Every product page has a
markdown twin and an `llms.txt`, so agents can read the docs directly. The
platform is the brand. The pitch is that you already run here, so mail
belongs here too.

## How herald uses it

1. **The reference pusher (v0.1).** The `examples/` Worker for Email Routing:
   - Read `raw` once into a buffer.
   - **Write it to R2 first.**
   - `POST` it to herald's `/v1/inbound`. If herald does not answer `2xx`,
     keep the R2 copy and retry from a queue or a cron.
   - Never `setReject` because herald is down. That would bounce the sender,
     and the R2 copy already makes the mail safe. Reject only what can never
     be accepted, such as an unknown address.

   This is the store-before-acknowledge pattern from Invico that herald's
   inbound path is built on.
2. **An outbound provider.** Herald can use Email Service through the `smtp`
   provider today, and through its own `cloudflare` adapter from v0.5
   ([transports.md](../transports.md)).
3. **The free path.** Free Email Routing plus herald's push source gives a
   home lab or a laptop inbound mail with no open port and no paid provider.

## Where herald wins

Herald is the layer around these products:

- every message and event in your own database;
- raw retrieval and reprocessing;
- suppressions you manage;
- signed webhooks into your app;
- a dashboard, and a choice of any other provider when Cloudflare is not
  the right one.

Check what event delivery Email Service offers before comparing details. It
is changing during the beta.

## Sources

- https://developers.cloudflare.com/email-routing/
- https://developers.cloudflare.com/email-service/api/route-emails/email-handler/
- https://developers.cloudflare.com/email-service/platform/pricing/
- https://developers.cloudflare.com/email-service/platform/limits/
