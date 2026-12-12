# Local MTA profile (Postfix)

Run herald with no email provider account: herald signs every message with
DKIM (for non-SES domains it generates the RSA key, stores it encrypted,
and publishes the `herald._domainkey` TXT record from the domain records
endpoint), hands the signed message to a bundled Postfix over the Compose
network, and Postfix delivers it directly to each recipient domain's MX
over port 25. This is the `smtp` outbound provider ([transports](transports.md));
the MX, suppression, event and webhook behaviour is identical to any other
provider.

## Requirements — read before choosing this

Direct delivery puts your IP's reputation on the line. The recipient side
checks exactly the things a provider account would have handled:

- **Outbound port 25 open.** Most cloud providers block it by default;
  request it explicitly, or this profile will queue forever.
- **Reverse DNS (PTR)** for the host IP resolving to the same FQDN as its
  forward-confirmed A record, and that FQDN as the HELO name
  (`HERALD_MTA_HOSTNAME`, e.g. `mail.example.com`).
- **SPF** on every sending domain including this IP
  (`v=spf1 ip4:<ip> include:_spf.herald… -all` as the domain records
  endpoint shows), **DKIM** TXT as shown there, and a **DMARC** record.
- A clean IP and modest volume. New IPs get throttled or junk-foldered by
  large receivers regardless of correctness; warm up slowly.

If any of that is unavailable, use SES or another relay instead — the
`HERALD_SMTP_*` settings are the only difference.

## Run it

```bash
cp .env.example .env   # set HERALD_SECRET_KEY and HERALD_MTA_HOSTNAME
docker compose -f docker-compose.yml -f docker-compose.mta.yml --profile mta up --build
```

The `mta` profile overrides the API's provider to `smtp` pointing at the
Postfix container (`mta:25`, security `none` — cleartext is acceptable
only because that link never leaves the Compose network). The Postfix
port is **not published on the host**: only containers on the Compose
network can relay (`permit_mynetworks` restricted to private ranges in
`deploy/mta/main.cf.tmpl`), relaying for anyone else is rejected, and it
accepts no inbound hosting role. Do not add a host port mapping for it.

Then create a domain in herald, publish the SPF/DKIM records it shows,
`POST /v1/domains/:id/verify`, and send. Herald adds the `DKIM-Signature`
header before handoff; Postfix does not sign or re-sign.

## Operate

- Logs: `docker compose -f docker-compose.yml -f docker-compose.mta.yml logs mta`
  (Postfix logs to stdout via `maillog_file`).
- Queue: `docker compose exec mta postqueue -p` — mail for unreachable
  recipient MX servers queues and retries on the RFC 5321 schedule.
- Bounce/DSN feedback arrives through herald's inbound paths when
  `HERALD_BOUNCE_DOMAIN` is configured and that domain's mail is routed back
  to herald; without it DSNs remain stored inbound mail only. Postfix delivery
  failures are visible in its log and in the provider reply herald records on
  the email.

## Verify the profile without sending real mail

```bash
just mta-config   # validates every Compose overlay parses (no containers started)
```

CI runs the same check. A full delivery smoke needs a real domain and IP
with the DNS above; `just first-send` remains the credential-free proof
of herald's own send path against the Mailpit sink.
