# Deploying herald

Herald is one binary plus Postgres. Every path below runs the same
`herald serve` process against `HERALD_DATABASE_URL`; only packaging and
secrets plumbing differ. All of them share these steps:

1. Provision Postgres 16 and create an empty database.
2. Set `HERALD_DATABASE_URL` (secret) and `HERALD_SECRET_KEY` — a base64
   32-byte key: `openssl rand -base64 32`.
3. Run migrations once before serving: `herald migrate up`
   (the Compose stack below does this automatically).
4. Choose the first workspace path. Dashboard-first needs no CLI step: the
   first account's default workspace is provisioned automatically when the
   account signs in. API-first setup instead creates a workspace and API key
   with `herald init` (defaults to slug `default`, or pass `<slug> [name]`);
   if a project exists before the first dashboard account, bootstrap requires
   its legacy `admin` key so a public deployment cannot be claimed by a
   stranger.
5. Set the instance-default outbound delivery via `HERALD_OUTBOUND_PROVIDER=ses|smtp|direct` and the
   provider credentials from `.env.example` - or add provider rows over
   `POST /v1/providers` (encrypted, per-project) after first login.
6. Put TLS in front (`/healthz` and `/readyz` are the probe endpoints). When
   that TLS terminates outside herald, set `HERALD_SECURE_COOKIES=true`; then
   verify a domain and send a test email.

Never commit real values for these variables; see `.env.example` for the
full, always-current list.

## Install the binary (recommended)

```sh
# Linux/macOS — installs herald (dashboard embedded) to ~/.local/bin or $PREFIX/bin
curl -fsSL https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.sh | sh
```
```powershell
# Windows — installs to %LOCALAPPDATA%\Programs\herald and adds it to your user PATH
irm https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.ps1 | iex
```

Both verify the download against the release `checksums.txt` when published
and accept a version pin (`HERALD_VERSION=vX.Y.Z`, or `--version vX.Y.Z`).
Asset naming and the Windows-build note: [packaging.md](packaging.md).
The installer installs only the binary — Postgres is still required
(provision it per step 1 above, or use the Compose stack below) — then run
`herald migrate up` as in the shared steps, then either open the dashboard
for the automatic first workspace or run `herald init <slug>` for API-first
setup.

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

## High availability (multiple replicas)

Herald's app tier is stateless and leader-free: run N processes against
one Postgres, behind a load balancer, and each one is interchangeable.
The shape:

```text
                 ┌─ herald serve ─┐
load balancer ── ┤  herald serve  ├── shared Postgres (queues, sessions)
  (/readyz)      └─ herald serve ─┘        │
                 ┌─ herald worker ─┐       └─ shared S3 bucket (if used)
                 └─ herald worker ─┘
```

Requirements for every replica (a replica missing one is a bug, not a
degraded mode):

- **Same `HERALD_DATABASE_URL`** — Postgres holds the queues, sessions,
  rate buckets, idempotency keys and all other state. Run migrations
  **once** before the replicas serve (`herald migrate up`, or the
  Compose `migrate` service); `/readyz` answers 503 while migrations
  are pending, so the load balancer will hold traffic until the schema
  catches up.
- **Same `HERALD_SECRET_KEY` (or `HERALD_SECRET_KEYS` keyring)** - webhook
  secrets, DKIM keys and stored provider credentials are sealed with it; a
  replica with a different key cannot read them. Rotate keys without downtime
  using `HERALD_SECRET_KEYS` (new key first, old keys after) and
  `herald secrets rotate`.
- **Same body-storage config.** The default (Postgres `bytea`) is
  shared by construction. With `HERALD_STORAGE=s3`, every replica must
  point at the same bucket/prefix with working credentials — there is
  no local-disk mode, so a replica that cannot read the bucket cannot
  read those bodies. Never mix modes across replicas mid-flight;
  move bodies with `herald storage-migrate dry-run` then `herald storage-migrate --yes` first.

What that buys, verified by tests with two concurrent instances on one
database (`internal/outbox/ha_replica_test.go`,
`internal/store/ha_replica_test.go`):

- **No sticky sessions.** Dashboard sessions are Postgres rows
  (hashed token + CSRF secret), API rate-limit buckets and the sign-in
  throttle are Postgres counters, and `Idempotency-Key` is a Postgres
  unique constraint — any replica can serve any request.
- **No duplicate sends.** The outbox claims each due email with
  `FOR UPDATE SKIP LOCKED`, webhook deliveries likewise (with a short
  lease), broadcast fan-out claims its batch in one transaction, and
  alert episodes are claimed by an atomic upsert. Two workers racing
  the same queue hand each email off exactly once. The exception is a
  crash *during* a provider handoff: the claim lease expires (2 minutes
  for email, 30 seconds for webhooks) and the row is retried, so a
  crash mid-send can still produce one duplicate at the provider —
  at-least-once at the transport edge, exactly-once claiming.
- **One nightly sweep and one daily health check.** The retention
  sweeper (with the event-rollup recompute) and the domain health
  checker (DNS drift + blocklists) are claimed with a Postgres advisory
  lock (`store.TryAdvisoryLock`); replicas that lose the race skip that
  pass instead of duplicating work and history snapshots.
- **Event streams work across replicas.** `GET /v1/events/stream`
  polls the events table, so a stream pinned to one replica still sees
  events written by others (≤500 ms lag). The load balancer must
  tolerate long-lived SSE connections; clients reconnect with
  `after=<last id>` and resume.

Known limitations, honestly:

- **Postgres itself is a single point of failure** in this shape. Use
  a managed HA Postgres (or your own primary/replica setup) for real
  HA — herald adds no elect-and-failover logic of its own, and `/readyz`
  fails closed when the database is unreachable.
- **Mailbox pullers (IMAP, JMAP, Gmail, Graph) use renewable Postgres
  leases** and fenced OAuth refresh-token rotation (`#336`), so only one
  replica polls each enabled mailbox at a time and concurrent refresh-token
  exchanges cannot race.
- **Provider failover health is per-process** (an in-memory cooldown
  optimization, mirrored best-effort onto the provider row) and
  **per-process metrics** are summed by the scraper across replicas.
  The inbound SMTP listener's per-IP connection cap is likewise
  per-process, so its effective value is the cap times the replica
  count.
- **SMTP ports (25/587/465)** need a TCP-level load balancer or DNS
  spread in front; an HTTP load balancer does not carry them.

Local two-replica proof with Docker (the base stack publishes a fixed
port for `api`, which is also why `--scale` does not work there):

```sh
docker compose -f docker-compose.yml -f docker-compose.ha.yml up -d --build
curl localhost:8080/readyz localhost:8081/readyz   # both replicas ready
```

## Ployz (our production deployment)

The instance behind `herald-app.tdvorak.dev` runs on Ployz (project
`herald`, environment `production`) on the `waw-ovh-vps` server:

- `herald` service: `docker.io/tdv0rak/herald@sha256:<digest>` (see the
  image note below), 1 GiB memory limit, `preDeployCommand`
  `/herald migrate up`, healthcheck `GET /readyz` (120 s), route
  `herald-app.tdvorak.dev:443 -> 8080`. Env (names only):
  `HERALD_DATABASE_URL` (from the postgres service), `HERALD_SECRET_KEY`
  (sealed), `HERALD_PUBLIC_URL=https://herald-app.tdvorak.dev`,
  `HERALD_SECURE_COOKIES=true`, `HERALD_TRUSTED_PROXIES=10.210.0.0/16`,
  `HERALD_ADDR=:8080` (the binary also defaults to :8080).
- `postgres` service: `postgres-ssl:18` template image, 0.5 GiB limit,
  data on the managed `postgres-data` volume (5 GiB) at
  `/var/lib/postgresql/data`.

The first deploy of a service that mounts a managed volume needs a
one-time human passkey approval in Ployz (the volume-data gate); later
image-only deploys of `herald` do not re-ask.

### Release without advancing the latest image

For environments that automatically deploy `latest`, create an annotated
release tag whose subject includes the exact marker `[version-only]`.
For example, after checking out the reviewed merge commit, use
`git tag -a v1.9.0 -m 'Release v1.9.0 [version-only]'`. Inspect the tag
before pushing it. The release workflow publishes the version and
major.minor image tags, binaries and SBOMs while leaving the container
`latest` alias untouched. Consumers tracking the minor tag or GitHub's
latest release can still update. Ordinary release tags advance the
container alias as before.

**Image visibility gotcha:** release images land on GHCR, and the
`herald` GHCR package is currently **private**, so Ployz cannot pull
`ghcr.io/dvorinka/herald:...` anonymously (deployments fail with
`pull image failed: unauthorized`). Production therefore pulls the
public Docker Hub mirror. To cut a production image after a release:

```bash
docker pull --platform linux/amd64 ghcr.io/dvorinka/herald:<tag>
docker tag  ghcr.io/dvorinka/herald:<tag> docker.io/tdv0rak/herald:<tag>
docker push docker.io/tdv0rak/herald:<tag>
DIGEST=$(docker buildx imagetools inspect docker.io/tdv0rak/herald:<tag> | awk '/^Digest:/{print $2}')
ployz set 'herald.image=docker.io/tdv0rak/herald@'$DIGEST --project herald
ployz --why 'Release deploy' deploy --yes --project herald herald
curl https://herald-app.tdvorak.dev/readyz   # {"status":"ready"}
```

Making the GHCR package public (GitHub → Packages → `herald` →
Package settings → Change visibility) removes the mirror step; until
then this README-local mirror is the production path. The same
settings screen (Manage actions access) is also where this
repository needs access for the release workflow's own GHCR push —
without it the push is denied (`permission_denied: read_package`),
and the release workflow warns and skips image signing instead of
failing the release. Adding `DOCKERHUB_USERNAME`/`DOCKERHUB_TOKEN`
repo secrets enables the automatic Docker Hub dual-push. Note
`herald.tdvorak.dev` is a different thing: the static project site on
Runway, not this API deployment.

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
generate a public domain for port 8080. Attach a volume (for example `/data`)
and set `HERALD_ENV_FILE=/data/herald.env` so Settings Sovereignty writeback
persists across restarts. `herald init <slug>` runs via the service's shell in
the dashboard.

## One-click deployments and reverse proxies

Every platform manifest below keeps only **bootstrap and topology** environment
variables (`HERALD_DATABASE_URL`, `HERALD_SECRET_KEY`, `HERALD_ADDR`,
`HERALD_ENV_FILE`, `HERALD_PUBLIC_URL`, `HERALD_SECURE_COOKIES`,
`HERALD_TLS_PQ_MODE`). Configure outbound providers, S3 storage, OIDC, VAPID,
rate limits, and retention inside **Settings -> Instance**, via
`herald settings set`, or via MCP. Changes persist in PostgreSQL and sync
atomically to `HERALD_ENV_FILE`.

| Target | Manifest | Managed `HERALD_ENV_FILE` path | Notes |
|---|---|---|---|
| Docker Compose (prod + optional Caddy) | `docker-compose.prod.yml` | `/etc/herald/herald.env` (`herald_env` volume) | Enable TLS 1.3 auto-HTTPS with `--profile caddy` and `HERALD_DOMAIN` |
| Installer script | `scripts/install-app.sh` | `/etc/herald/herald.env` | Supports `--image`, `--build`, `--caddy --domain HOST`, `--ha`, `--dry-run` |
| Caddy 2 | `deploy/caddy/Caddyfile` | n/a (proxy) | TLS 1.3, `flush_interval -1` for SSE, 45 MB max body |
| Nginx | `deploy/nginx/herald.conf` | n/a (proxy) | `ssl_ecdh_curve X25519MLKEM768:X25519:prime256v1`, SSE unbuffered |
| Render Blueprint | `render.yaml` | `/etc/herald/herald.env` (1 GB disk) | Includes Postgres 16 and pre-deploy migrate |
| Railway | `deploy/railway/railway.json` | `/data/herald.env` (volume) | Pre-deploy `/herald migrate up` and `/healthz` check |
| Coolify | `deploy/coolify/docker-compose.yml` | `/etc/herald/herald.env` (`herald_env` volume) | Uses Coolify `SERVICE_PASSWORD_*` and `SERVICE_BASE64_32_*` helpers |
| Dokploy | `deploy/dokploy/docker-compose.yml` | `/etc/herald/herald.env` (`herald_env` volume) | Set `POSTGRES_PASSWORD`, `HERALD_SECRET_KEY`, `HERALD_PUBLIC_URL` |
| DigitalOcean App Platform | `deploy/digitalocean/app.yaml` | `/tmp/herald.env` (Postgres authoritative) | Pre-deploy migrate job and managed PG 16 |
| Helm / Kubernetes | `deploy/helm/herald/` | `/etc/herald/herald.env` (`envFile.enabled: true`) | Defaults `HERALD_TLS_PQ_MODE: hybrid`; opt-in `networkPolicy.enabled: true` |
| Bare VM / systemd | `deploy/systemd/herald.service` | `/etc/herald/herald.env` | Mode `0600` atomic writeback with flock and backups |

## Bare VM with systemd

Build on the VM (Go 1.27+, matching `go.mod`), copy a released binary to `/usr/local/bin/herald`,
or run the install script above with `PREFIX=/usr/local` (via `sudo env` if needed),
create a locked-down user and env file, install the unit shipped in this
repo, and let Postgres be local or managed:

```sh
sudo useradd --system --no-create-home herald
sudo install -m 750 /dev/null /etc/herald.env   # then fill it in
sudoedit /etc/herald.env   # Bootstrap only: HERALD_DATABASE_URL, HERALD_SECRET_KEY (or HERALD_SECRET_KEYS), HERALD_ADDR, HERALD_ENV_FILE=/etc/herald.env
sudo install -m 644 deploy/systemd/herald.service /etc/systemd/system/herald.service
sudo systemctl daemon-reload && sudo systemctl enable --now herald
sudo -u herald herald init acme
```

Once Herald is running with `HERALD_ENV_FILE=/etc/herald.env` (or the equivalent
writable path in Compose, Helm, Fly, or Railway), manage every non-bootstrap
setting from **Settings -> Instance**, `herald settings list|get|set|unset|sync|diff|schema`,
or MCP (`settings` tool and `herald://settings/schema`). Changes are stored in
PostgreSQL, sealed when secret, and atomically mirrored to `HERALD_ENV_FILE`
(mode `0600`, flock-protected, preserving comments and unmanaged keys, up to 5
timestamped backups). Only bootstrap keys (`HERALD_DATABASE_URL`,
`HERALD_SECRET_KEY`, `HERALD_SECRET_KEYS`, `HERALD_ADDR`, `HERALD_AIRGAP`,
`HERALD_BOOTSTRAP_TOKEN`, `HERALD_CONFIG_PATH`, `HERALD_ENV_FILE`) remain
ENV-only. See [settings-contract.md](settings-contract.md).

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

For hardened production deployments, also set `HERALD_STRICT_CALLBACK_AUTH=true`
so provider webhooks, inbound webhooks, and SMS callbacks reject unsigned or
unauthenticated requests with `401 callback_auth_required` unless signing keys,
Basic Auth credentials, or a callback secret are configured on the row. Verify
active controls and startup warnings via `herald config check` and
`GET /v1/instance/posture`, verify hash-chained audit integrity via
`GET /v1/audit-log/verify` or `herald backup verify`, and scrape
`herald_auth_failures_total`, `herald_rate_limit_rejections_total`, and
`herald_ssrf_blocked_total` from `/metrics`.

## Air-gap mode

Set `HERALD_AIRGAP=true` for a restricted-egress deployment: DNSBL
domain/IP lookups are forced off (even if zone vars are set),
`herald doctor direct` behaves as offline (no `api.ipify.org` discovery,
no DNSBL queries; pass `--ip` or `HERALD_DIRECT_PUBLIC_IP` for reverse DNS
and SPF), and `GET /v1/instance/posture` reports `airgap: true`. Herald
ships no telemetry; outbound provider, webhook, attachment, OIDC and OTLP
calls remain opt-in and follow their own configuration. See
[docs/transports.md](transports.md) and
`deploy/voice-bridge/` for a self-hosted SIP voice bridge behind
`HERALD_WEBHOOK_PRIVATE_ALLOWLIST`.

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
