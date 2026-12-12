# Deploying herald

Herald is one binary plus Postgres. Every path below runs the same
`herald serve` process against `HERALD_DATABASE_URL`; only packaging and
secrets plumbing differ. All of them share these steps:

1. Provision Postgres 16 and create an empty database.
2. Set `HERALD_DATABASE_URL` (secret) and `HERALD_SECRET_KEY` — a base64
   32-byte key: `openssl rand -base64 32`.
3. Run migrations once before serving: `herald migrate up`
   (the Compose stack below does this automatically).
4. Create the first project and API key: `herald init <slug>`.
5. Set outbound delivery via `HERALD_OUTBOUND_PROVIDER=ses|smtp` and the
   provider credentials from `.env.example`.
6. Put TLS in front (`/healthz` and `/readyz` are the probe endpoints). When
   that TLS terminates outside herald, set `HERALD_SECURE_COOKIES=true`; then
   verify a domain and send a test email.

Never commit real values for these variables; see `.env.example` for the
full, always-current list.

## Docker Compose (single VM)

The reference stack in the repo root (`docker-compose.yml`) runs Postgres,
a one-shot `migrate` service, and the API built from the root `Dockerfile`:

```sh
cp .env.example .env   # fill in HERALD_SECRET_KEY and provider credentials
docker compose up -d --build
docker compose exec api herald init acme   # prints the first API key once
curl localhost:8080/healthz localhost:8080/readyz
```

Override the local-only database password and ports via `HERALD_DB_PORT`
and `HERALD_PORT`. Back up the `db` volume; that volume is the whole
instance (see [Backup and restore](backup.md) for `pg_dump`, the env file
and `herald backup verify`). Upgrade with `docker compose pull && docker compose up -d`
(migrations run before the API starts).

## Fly.io

[`fly.toml`](../fly.toml) at the repo root defines the app: the root
`Dockerfile`, region `fra`, and `/healthz` checks. Fly needs an external
Postgres — use Fly Postgres or Neon and set the connection string as a
secret:

```sh
fly apps create herald
fly postgres create --name herald-db
fly postgres attach herald-db --app herald   # exports DATABASE_URL on the app
fly secrets set HERALD_DATABASE_URL='<the DATABASE_URL value printed by attach>' HERALD_SECRET_KEY="$(openssl rand -base64 32)"
fly deploy
fly ssh console -C "herald init acme"
```

`fly postgres attach` exports `DATABASE_URL`; rename it to
`HERALD_DATABASE_URL` with `fly secrets set` (herald reads only the
`HERALD_*` name). Point your domain's A/AAAA records at the Fly app and
terminate TLS with `fly certs create <domain>`. The shipped `fly.toml` already
sets `HERALD_SECURE_COOKIES=true` because Fly terminates TLS before herald.

## Railway

Railway builds the root `Dockerfile` automatically. Add a Postgres
service to the project, then reference its connection string as a
variable on the herald service (Railway's `${{ Postgres.DATABASE_URL }}`
reference syntax):

```sh
# Railway dashboard: new service from this repo, Postgres service alongside
# herald service variables:
HERALD_DATABASE_URL=${{ Postgres.DATABASE_URL }}
HERALD_SECRET_KEY=<openssl rand -base64 32 output>
HERALD_SECURE_COOKIES=true  # Railway terminates TLS before herald
HERALD_OUTBOUND_PROVIDER=smtp  # plus HERALD_SMTP_* / AWS_* as needed
```

Set the herald service's start command to `herald migrate up && herald serve`
(or run migrations from the Railway CLI once after the first deploy) and
generate a public domain for port 8080. `herald init <slug>` runs via the
service's shell in the dashboard.

## Bare VM with systemd

Build on the VM (Go 1.22+) or copy a released binary to `/usr/local/bin/herald`,
create a locked-down user and env file, install the unit shipped in this
repo, and let Postgres be local or managed:

```sh
sudo useradd --system --no-create-home herald
sudo install -m 750 /dev/null /etc/herald.env   # then fill it in
sudoedit /etc/herald.env   # HERALD_DATABASE_URL, HERALD_SECRET_KEY, provider vars
sudo install -m 644 deploy/systemd/herald.service /etc/systemd/system/herald.service
sudo systemctl daemon-reload && sudo systemctl enable --now herald
sudo -u herald herald init acme
```

Configure with `systemctl edit herald` overrides rather than editing the
shipped unit, so upgrades stay clean. TLS termination follows the same
rule as everywhere else: herald listens on plain HTTP on `HERALD_ADDR`
(default `:8080`, bound to loopback in the shipped unit) behind your
reverse proxy of choice (Caddy, nginx, …). When the proxy's public URL is
HTTPS, set `HERALD_SECURE_COOKIES=true` so dashboard session and CSRF cookies
are marked `Secure`; herald deliberately does not infer this from the
client-controlled `X-Forwarded-Proto` header. Herald ignores forwarded-client
headers by default so callers cannot spoof the IP used by login throttling;
when the reverse proxy is the only way traffic reaches herald, set
`HERALD_TRUSTED_PROXIES` to its exact IP or CIDR (for example `127.0.0.1`
on the same VM) so the real client IP is used instead.

## Traces (OpenTelemetry, opt-in)

Herald can export OpenTelemetry traces over OTLP/HTTP, but tracing is
off unless an endpoint is configured — with none set, no tracing
middleware is registered and no spans are created.

| Variable | Meaning |
|---|---|
| `HERALD_OTLP_ENDPOINT` | Collector target: `host[:port]` (plain HTTP, `/v1/traces` appended) or an `http(s)://` URL used as-is (a URL with no path gets `/v1/traces` appended). |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, then `OTEL_EXPORTER_OTLP_ENDPOINT` | Standard fallbacks, in that order, when `HERALD_OTLP_ENDPOINT` is unset. |
| `HERALD_OTLP_SAMPLE_RATIO` | Root-span sampling fraction in `[0, 1]` (default `1`): parent-based, so sampled upstream traces are always continued. `0` exports nothing new. |
| `OTEL_SERVICE_NAME` | `service.name` resource attribute (default `herald`). |

What is traced: one server span per `/v1` request (named `METHOD route`
from the route template, with `http.request.method`, `http.route`,
`http.response.status_code` and `herald.request_id`; upstream
`traceparent` headers are honoured), one `herald.outbox.send` span per
claimed email, and one `herald.webhook.deliver` span per claimed webhook
delivery. Health probes, `/metrics` and the dashboard are not traced,
and no mail bodies, headers, keys or webhook payloads ever become span
attributes — only ids, the provider name, attempt counts and status
codes. Spans are batch-exported and flushed on shutdown (SIGTERM /
`serve` exit). The exporter additionally honours the standard
`OTEL_EXPORTER_OTLP_HEADERS` / `OTEL_EXPORTER_OTLP_TIMEOUT` variables
when set.

## Upgrades and rollback

Migrations are append-only and backwards-compatible with the previous
release, so: take a Postgres backup (see [Backup and restore](backup.md)),
deploy the new binary (Compose
`pull`, `fly deploy`, Railway redeploy, or replace the binary and
`systemctl restart herald`), and confirm `/readyz` — run
`herald backup verify` after a restore. Rolling back the
binary is safe; rolling back migrations is not supported — restore from
backup instead.
