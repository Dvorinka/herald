# Development setup

> **Status note:** herald is pre-alpha. The server skeleton, dashboard and
> landing page are in place; the current release's features land on top in
> the order of [PROMPT.md](../PROMPT.md) and [ROADMAP.md](../ROADMAP.md).

## Prerequisites

| Tool | Version | Why |
|---|---|---|
| Go | 1.27+ (`go.mod`) | Backend language — single static binary, CGO-free |
| PostgreSQL | 16+ | Only datastore; goose manages schema |
| Docker + Compose | recent | Dev Postgres without polluting your system |
| just | recent | Task runner — `just --list` shows everything |
| Node.js | 24+ (`web/package.json`) | Dashboard, landing page, reference Worker end-to-end test |
| pnpm | pinned in `web/package.json` | Dashboard package manager |
| direnv | optional | `.envrc` auto-loads dev config |

## First run

Fastest credential-free proof of the v0.1 send path:

```bash
git clone https://github.com/Dvorinka/herald.git && cd herald
just first-send
```

`just first-send` runs `docker compose` with `docker-compose.dev.yml`, starts
Postgres, migrations, the API and a pinned [Mailpit](https://mailpit.axllent.com)
SMTP sink on ephemeral localhost ports, creates a throwaway project, sends one
email through `POST /v1/emails`, waits for `sent`, and checks Mailpit captured
it. It prints the API and Mailpit URLs plus elapsed time. This proves herald's
outbound path to a real SMTP acceptor; it is not mailbox delivery and does not
satisfy the Invico production exit criteria. Set `HERALD_SECRET_KEY` to keep the
same encryption key across runs; otherwise a throwaway key is generated.

For the host path or a real provider:

```bash
cp .env.example .env        # then fill HERALD_SECRET_KEY and one outbound transport
just db                     # Postgres in Docker
just migrate                # goose up
just init acme "Acme Inc"   # first project; prints its admin API key once
just dev                    # API on :8080 (HERALD_ADDR)
curl localhost:8080/readyz  # {"status":"ready"}
```

Or everything in containers with a real provider: `docker compose up --build`
(Postgres, a one-shot `migrate`, then the API). The API refuses to boot until
`HERALD_SECRET_KEY` and one outbound transport (`ses` or `smtp`) are set; there
is deliberately no fake default provider. Ports move with `HERALD_DB_PORT` and
`HERALD_PORT` if 5432 or 8080 are taken.

For the same containerized proof without the script, run the dev profile and
bootstrap by hand:

```bash
# HERALD_SECRET_KEY must be set first (openssl rand -base64 32), as for any serve boot.
docker compose -f docker-compose.yml -f docker-compose.dev.yml --profile dev up -d --build --wait
docker compose -f docker-compose.yml -f docker-compose.dev.yml --profile dev exec -T api /herald init acme "Acme Inc"
# API on HERALD_PORT (default 8080), Mailpit UI on HERALD_MAILPIT_UI_PORT (default 8025)
```

For the operator path from empty machine to verified domain and first sent email, see [First send](first-send.md).

## Repository layout

```
api/openapi.yaml    the contract; the dashboard client and the route check read it
cmd/herald/         the binary: serve, migrate, init; env config
internal/api/       Gin: router, middleware (errors, request ids, auth), one file per feature
internal/store/     pgx queries, one file per entity
internal/apikey/    hk_ keys: generate, hash, scopes
internal/id/        prefixed, time-sorted ids
internal/testdb/    scratch Postgres database per test
migrations/         goose SQL, embedded, timestamped, append-only
examples/           reference inbound pushers (Cloudflare Worker, SES Lambda)
scripts/first-send/ credential-free Compose first-send smoke (`just first-send`)
scripts/broadcast-load/ 50k broadcast load proof (`just broadcast-load`; see [broadcast-load-proof.md](broadcast-load-proof.md))
web/                the dashboard; web/site/ is the landing page
web/webui.go        embeds web/dist in the binary, served at / by internal/api
web/mock/           dev /v1 mock (inside web/)
assets/             logo, hero and other brand images
docs/               this file, architecture, api, design
docs/web/screens/   README and landing page screenshots
```

The v0.1 pipeline adds provider adapters (`ses` and `smtp` behind one
interface), the delivery worker, inbound parsing, webhook dispatch and
signing.

Small packages, dependencies point inward, no circular imports. If you feel
the urge to add a generic `util` package — resist it; put the function next to its
only caller.

## Daily workflow

```bash
just test                 # go test ./... -race, against the database in .env
just lint                 # gofmt + go vet
just migration add_emails # new timestamped file in migrations/
just migrate              # goose up; just migrate-down rolls back one
just check                # the full gate, same as CI
```

Tests that touch Postgres call `testdb.New(t)`, which creates a scratch
database through `HERALD_DATABASE_URL`, migrates it and drops it afterwards,
so tests run in parallel and never see your dev data. Without the variable
they fail with a hint instead of skipping. The migrations test applies
every migration, rolls all of them back, and applies them again.

**Errors** use one shape everywhere, `{"error": {"code", "message",
"request_id"}}`, written by `fail` in `internal/api/middleware.go`. Every
response carries `X-Request-Id`, and the access log line for the request has
the same id; logs never include headers or bodies.

**Auth.** `/v1` routes accept `Authorization: Bearer hk_...` or the
`herald_session` cookie from the dashboard. Forwarded-client headers are
ignored unless the direct peer is in `HERALD_TRUSTED_PROXIES` (comma-separated
reverse-proxy IPs or CIDRs); that keeps login-attempt IP throttling from being
spoofed on directly exposed instances. Keys are stored as SHA-256 only
and shown once; scopes are `send`, `read`, `inbound` and `admin` (admin
passes every check). `herald init` makes the first project and an admin key.
Dashboard users sign in with `POST /v1/auth/bootstrap` (first account only)
and `POST /v1/auth/login`; passwords are Argon2id hashes, sessions and their
CSRF tokens are stored as SHA-256 hashes only, login is throttled per IP and
per email, and project membership roles (`owner`, `admin`, `developer`,
`viewer`) map onto those same scopes with `Herald-Project` choosing the
project. Mutating session-authenticated calls must send the `herald_csrf`
cookie's value in `X-Herald-CSRF`. When TLS terminates at a reverse proxy,
set `HERALD_SECURE_COOKIES=true` so those cookies are marked `Secure` even
though herald's own listener is plain HTTP. On an upgraded instance that already has
projects, bootstrap requires one of their admin API keys and makes the first
user that project's owner; `GET /v1/me` answers `401 bootstrap_required`
while the instance has no users.

**Operator CLI.** `herald config check` validates the env config (database
URL, secret key, provider settings) and lists every problem without needing
a database connection — run it before `herald serve` after editing `.env`.
Against a running server, with `HERALD_API_URL` (default
`http://localhost:8080`) and `HERALD_API_KEY` set:

```bash
herald send --from a@b.co --to c@d.co --subject Hi --text "hello" [--html <p>hello</p>] [--cc x@y.z] [--reply-to r@x.z] [--idempotency-key k]
herald events tail [--subject <email-or-inbound-id>] [--once] [--interval 2s]
```

`send` prints `<id> <status>`; `events tail` follows `GET /v1/events`
oldest-first, de-duplicated across polls, until Ctrl-C (or one page with
`--once`).

**Operator CLI.** `herald config check` validates the env config (database
URL, secret key, provider settings) and lists every problem without needing
a database connection — run it before `herald serve` after editing `.env`.
Against a running server, with `HERALD_API_URL` (default
`http://localhost:8080`) and `HERALD_API_KEY` set:

```bash
herald send --from a@b.co --to c@d.co --subject Hi --text "hello" [--html <p>hello</p>] [--cc x@y.z] [--reply-to r@x.z] [--idempotency-key k]
herald events tail [--subject <email-or-inbound-id>] [--once] [--interval 2s]
herald keys list
herald keys create --name ci --scopes send,read   # prints the key once; store it now
herald keys revoke <id>
herald replay <webhook-delivery-id>
```

`send` prints `<id> <status>`; `events tail` follows `GET /v1/events`
oldest-first, de-duplicated across polls, until Ctrl-C (or one page with
`--once`).

**Operator CLI.** `herald config check` validates the env config (database
URL, secret key, provider settings) and lists every problem without needing
a database connection — run it before `herald serve` after editing `.env`.
Against a running server, with `HERALD_API_URL` (default
`http://localhost:8080`) and `HERALD_API_KEY` set:

```bash
herald send --from a@b.co --to c@d.co --subject Hi --text "hello" [--html <p>hello</p>] [--cc x@y.z] [--reply-to r@x.z] [--idempotency-key k]
herald events tail [--subject <email-or-inbound-id>] [--type <email.*>] [--once] [--interval 2s]
herald keys list
herald keys create --name ci --scopes send,read   # prints the key once; store it now
herald keys revoke <id>
herald replay <webhook-delivery-id>
herald webhooks replay <endpoint-id> --status failed [--after <RFC3339>] [--before <RFC3339>] [--dry-run]
```

`send` prints `<id> <status>`; `events tail` prints the newest
`GET /v1/events` page (100 events, oldest first; honoring `--subject` and
`--type`, an exact type or a `prefix.*` filter) and then follows
`GET /v1/events/stream` from the newest id on that page until Ctrl-C.
A dropped stream reconnects with `after` set to the last frame id;
`--interval` is that reconnect delay (it doubles up to 30 s on repeated
drops). `--once` prints the page and exits without opening the stream.
Tailing (not `--once`) needs a server with the v0.2 event stream.
`webhooks replay` prints `matched=N replayed=N truncated=B` for the oldest
100 deliveries matching `--status` and the `created_at` window (`after`
inclusive, `before` exclusive); `--dry-run` only previews the counts.
`replay` re-queues one delivery and prints `<new-id> <status>`.

## Dashboard (`web/`)

React 19, Vite, strict TypeScript, Tailwind v4, shadcn/ui on Base UI, and
[Motion](https://motion.dev) for the few orchestrated moments. It follows
[docs/design/system.md](design/system.md) and [docs/design/ui.md](design/ui.md).
Every screen action is a public API call; the client in `web/src/api/` is
generated from [`api/openapi.yaml`](../api/openapi.yaml).

Needs Node 24+ and pnpm (the version is pinned in `web/package.json`).

```bash
cd web && pnpm install
just web-dev                                   # http://localhost:5173, /v1 answered by the mock
HERALD_API_URL=http://localhost:8080 just web-dev   # proxy /v1 to a running herald (once it serves what a screen needs)
just web-generate                              # after editing api/openapi.yaml
just web-check                                 # lint, types, unit, build, e2e - same as CI
just web-build                                 # dashboard into web/dist, embedded by the next go build
```

**Served by the binary.** `web/webui.go` embeds `web/dist` (`all:dist`), and
the API's catch-all serves it at `/` with SPA fallback (see
[api.md](api.md#dashboard)); `/v1`, `/healthz` and `/readyz` are unaffected.
A fresh checkout carries only `web/dist/.gitkeep`, so `go build ./...` and
`just check` compile without Node; such a binary answers `/` with a notice
page. The Dockerfile builds the dashboard in its Node stage, so images
always serve the real app. `just dev` therefore shows that notice — use
`just web-dev` for dashboard work.

**The mock.** `web/mock/` is a Vite plugin that answers `/v1` from seeded,
obviously fictional data (`example.com`, `acme.test`) so the dashboard runs
without the Go server. It behaves like the API: projects scoped by the
`Herald-Project` header, cursor pagination, `Idempotency-Key` on sends, DNS
records that appear over a few seconds, a webhook endpoint that keeps failing.
It mirrors provider rows too: create, edit and delete in memory, credentials
never returned, and a delete refused while a domain still selects the row.
Inbound source rows follow the same rule, with a mock push token shown once
on create and rotation.
It exists only in `vite dev` and in `vite preview` with `HERALD_MOCK=1`; the
production bundle never contains it. Web-only switches live in the same
`.env`: `HERALD_API_URL`, `HERALD_MOCK` and `SITE_BASE` (see `.env.example`).
It mirrors credential lifecycle too: API keys can be created, shown once,
listed and revoked in memory. It exists only in `vite dev` and in `vite preview`
with `HERALD_MOCK=1`; the production bundle never contains it. Web-only
switches live in the same `.env`: `HERALD_API_URL`, `HERALD_MOCK` and
`SITE_BASE` (see `.env.example`).

**Tests.** `pnpm test` runs vitest on the pure logic (formatting, MIME part
numbering, zone files, journeys, the dither field). `pnpm e2e` builds, serves
the build with the mock, and drives the system Chrome through every screen at
1440 and 390 px in both themes (no console errors, no sideways scroll), plus
the main flows: send a test email, open an id from the palette, byte-identical
raw MIME, reprocess, replay a webhook, and setup from domain to first delivery.

**Landing page.** `web/site/` is the project site: a second Vite entry that
reuses the dashboard's tokens, devices and screenshots. `pnpm dev:site`
serves it at http://localhost:5173/, `pnpm build:site` writes
`web/dist-site/` (set `SITE_BASE` to host it under a subpath). The e2e suite
covers it too. It runs at https://herald.tdvorak.dev on Runway as a static
project; `pnpm deploy:site` builds it and uploads `dist-site/` (needs the
`runway` CLI logged in and `web/` linked to the `herald` project). Its brief
and concept are in `web/site/DESIGN.md`.

**Screenshots.** `pnpm screens` builds the dashboard, serves it with the mock
and writes every screen to `docs/web/screens/` as WebP, 1440 px wide at 2x,
in both themes, plus a strip of three phone screens. The README and the
landing page both use them, so take them again after a visible change.

**Lint.** oxlint with five rules vendored from
[anti-slop](https://github.com/dmmulroy/anti-slop) (MIT, `web/tools/oxlint/`):
type assertions carry a `// SAFETY:` line, no widening of known values, no
`unknown` dictionaries.

## Testing philosophy

- **Unit tests** for pure logic: MIME parsing, webhook signing, idempotency,
  suppression matching. Table-driven, no mocks of our own interfaces.
- **Integration tests** for the seams: HTTP API against a real postgres
  (spun per-package), outbound path against a stub SMTP listener — not a mock
  of our own adapter.
- **No fake green**: a skipped test counts as a failure. If a test needs a
  running SES, it lives behind an explicit env-gated integration tag and CI
  documents why it's absent.

## Conventions that will be enforced in review

- goose migrations append-only after merge
- every endpoint has a test that fails without the handler
- raw inbound MIME persisted before 2xx — do not reorder this, ever
- suppression check before provider handoff — not after, not concurrent
- `Idempotency-Key` honored on every mutation endpoint that accepts one
- secrets from env, hashed at rest, never logged, never in error messages
