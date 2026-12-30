# Herald documentation

Herald is self-hosted messaging: send transactional and bulk email through SES,
any SMTP relay, or a provider API; receive inbound mail as raw RFC822 -
pushed over HTTPS with port 25 closed, or straight to herald on port 25;
run two-way SMS and MMS conversations across seven sender kinds; deliver
push notifications; track every transition; and notify your app with signed
webhooks. One Go binary and PostgreSQL, nothing else.

This site is built from the markdown guides in `docs/` plus an API
reference generated from the machine-readable contract in
[`api/openapi.yaml`](../../api/openapi.yaml). The prose API guide is
[API guide](../api.md); the generated reference is the
[API reference](../../api/openapi.yaml).

## Start here

- [First send](../first-send.md) — from an empty machine to a verified domain
  and a sent email, using only the docs and the API.
- [Deploy](../deploy.md) — Docker Compose, a bare VM, Fly, Railway, and the
  multi-replica setup.
- [Transports](../transports.md) — every way mail gets in and out, and the
  contract they all share.
- [Recipes](recipes/send-via-api.md) — short task pages: sending via the
  API, routing inbound mail, verifying webhook signatures, migrating off
  Resend, and [production app integration](recipes/app-mail-integration.md).

## Operating herald

- [Backup and restore](../backup.md) — Postgres, the env file, and the object
  bucket, plus `herald backup verify`.
- [API stability](../api-stability.md) — what the v1 line promises: `/v1`
  frozen, additive changes only, a 6-month deprecation window.
- [Architecture](../architecture.md) — the fixed core and its interchangeable
  transports, and the clean-room policy.
- [Design](../design/system.md) — the dashboard's design system and UI notes;
  the source of truth stays in `docs/design/`.
- [MCP server](../mcp.md) - task-shaped tools over stdio and streamable HTTP, resources, prompts, and 71 legacy aliases.
- [CLI](../cli.md) - profiles, `<noun> <verb>` commands, JSON output and `mcp install`.
- [API coverage map](../api-coverage.md) - every operation mapped to CLI, MCP or an explicit exclusion.
- [External dependencies](../dependencies.md) - every service outside the binary, what leaves, what happens when it is down, and how to turn it off or replace it.
- [Changelog](../../CHANGELOG.md) - release history and upgrade guidance.
- [Threat model](../threat-model.md) — assets, adversaries, and the controls
  actually implemented today, with accepted risks stated plainly.
- [Load testing](../load-testing.md) — the section 7.4 targets, how they are
  measured, and the latest calm-window results.

## Building this site

The site is a separate static artifact — it is **not** embedded in the
herald binary (the dashboard is; see [`web/webui.go`](../../web/webui.go)).
Build it with:

```sh
just docs-build   # renders docs-site/dist/
```

Then serve `docs-site/dist/` with any static file host, for example:

```sh
python3 -m http.server -d docs-site/dist 8765
```

See [`docs/site/README.md`](README.md) in the repository for how pages are
added and how the build is verified.
