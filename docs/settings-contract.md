# Configuration and settings contract

Status: implemented in v1.17 (`internal/settings/`, `instance_settings`
migration, `/v1/settings/schema`, `/v1/settings/instance*`, Settings
**Instance** & **Security** tabs, `herald settings`, MCP `settings` actions
and `herald://settings/schema`). See [ROADMAP.md](../ROADMAP.md).

## Goal

Operators must be able to configure and operate Herald from the web Settings
page, the CLI, or MCP without editing ENV files or deployment manifests. ENV
remains supported as bootstrap and fallback input, but a setting saved from the
app, CLI, or MCP is authoritative: it wins over ENV and updates the matching
entry in the managed ENV file.

## Precedence and source of truth

Effective value order, highest first:

1. Persisted explicit override written through the app, CLI, or MCP.
2. Process ENV or the managed ENV file value, when no explicit override exists.
3. Typed schema default.

Rules:

- A `set` stores an explicit override, validates it, audits it, applies it
  immediately when hot-reloadable (otherwise marks `restart_required`), and
  writes the same value to the managed ENV file entry.
- An `unset` removes the explicit override and removes the managed ENV entry so
  ENV or the schema default can supply the value again.
- `sync` reconciles the managed ENV file from persisted overrides
  idempotently. Startup also applies persisted overrides after reading ENV and
  repairs managed ENV entries from stored settings.
- If someone edits a managed ENV entry that has an explicit override, the
  persisted override still wins. The UI, CLI, and API surface the drift and
  `sync` repairs it.
- Values marked `bootstrap_only` in the registry stay ENV-only because they are
  needed before the database or key store exists. They are shown read-only in
  settings surfaces and never written by the settings sync.
- Secret settings are sealed at rest in the database or secret store, never
  returned by read APIs, logs, CLI output, or MCP. The managed ENV file is mode
  `0600`; secret writes accept values from stdin/prompt, never positional CLI
  arguments.

## Managed ENV file

- Path: `HERALD_ENV_FILE` (default: `/etc/herald/herald.env` for systemd, Docker
  Compose prod, Coolify, Dokploy, Render, and Helm when `envFile.enabled=true`;
  `/tmp/herald.env` on ephemeral PaaS defaults such as DigitalOcean App
  Platform unless a persistent volume is mounted). Configurable per deployment
  layout.
- Platform manifests:
  - systemd: `deploy/systemd/herald.service` (`/etc/herald/herald.env`)
  - Docker Compose prod + Caddy: `docker-compose.prod.yml` (`herald_env:/etc/herald/herald.env`)
  - Helm: `deploy/helm/herald/values.yaml` (`envFile.enabled: true`, `envFile.mountPath: /etc/herald/herald.env`)
  - Render: `render.yaml` (persistent disk mounted at `/etc/herald`)
  - Coolify / Dokploy: `deploy/coolify/docker-compose.yml`, `deploy/dokploy/docker-compose.yml` (`herald_env:/etc/herald`)
  - Railway / Fly: set `HERALD_ENV_FILE=/data/herald.env` on an attached volume
  - DigitalOcean App Platform: `deploy/digitalocean/app.yaml` (`/tmp/herald.env`; Postgres remains authoritative across restarts)
- Writeback is atomic: hold a per-file lock, write a temporary file mode `0600`,
  fsync, rename over the target, and keep a bounded timestamped backup. Refuse
  symlinks and preserve comments, ordering, and unmanaged keys.
- The managed file contains only keys owned by the settings registry plus
  untouched lines. Writeback failure is reported as `env_sync: pending` or
  `error` with the path and reason; a failed write must not be reported as
  success. The stored override remains effective while sync is retried or the
  path is fixed.
- Bootstrap-only and release-lifecycle values are never rewritten by settings.

## One schema, all surfaces

One typed registry is the only list of settings. Each entry declares key, type,
scope, default, ENV variable, secret flag, validation, whether it is
hot-reloadable or restart-required, and whether it is bootstrap-only. The
registry feeds the UI form, API validation, generated CLI/MCP help, docs, and
tests. Adding a setting must be a one-place change plus tests.

### Web Settings

The Settings page renders registry groups and fields from the schema. Each field
shows the effective value, source badge (`App override`, `Environment`,
`Default`), ENV variable name, restart state, and validation errors. Secret
fields are write-only and show only `set` or `not set`. Actions: save, reset to
ENV/default, preview changes, and sync managed ENV file. The page reports
`env_sync` state and never requires a manual ENV file edit for normal setup.

### API

- `GET .../settings/schema`: registry metadata without secret values.
- `GET .../settings/runtime` (or app equivalent): effective values, source,
  scope, restart and `env_sync` state; secrets redacted.
- `PATCH` or `PUT .../settings/runtime`: validated batch or single-key update;
  optional dry-run preview; audit each key.
- `DELETE .../settings/runtime/:key`: unset explicit override and managed ENV
  entry.
- `POST .../settings/runtime/sync`: idempotent ENV writeback reconciliation.
- Authorization uses the app's owner/admin RBAC and write scope; mutations keep
  CSRF/origin checks and audit records. Every UI action calls these routes.

### CLI

``herald` settings list|get|set|unset|sync|diff|schema` (names may add existing
noun aliases) with `--json`, `--dry-run`, `--yes` where applicable. Secrets use
stdin or an interactive prompt. Output distinguishes effective source, restart
state, and ENV sync status. Exit codes match the app's API/CLI conventions.

### MCP

Read and write tools use the same schema, scopes, RBAC, redaction, and audit as
the API. Reads return effective values and sources without secrets. Writes
support preview first with explicit confirmation, and destructive reset/sync
follow the same confirmation rules as CLI. A read-only token cannot write. A
`schema` resource exposes the registry for agents; no human-approval-only
action is added to MCP.

## Acceptance gates

1. Precedence matrix: ENV only, default only, explicit override, ENV edit under
   override, reset, reset with invalid ENV, secret values, restart-required vs
   hot-reloadable.
2. Every setup flow that previously required a hand-edited ENV file works from
   UI, CLI, and MCP on a fresh database, with managed ENV updated.
3. Round-trip: change via UI, CLI, and MCP; restart the process; value remains
   effective and ENV matches; unset falls back; sync repairs drift.
4. Atomic writeback tests for comments, unknown keys, mode `0600`, symlink
   refusal, concurrent writers, read-only path, failed write reporting and
   backup retention.
5. Secret redaction in API, CLI, MCP, logs, audit, HTML, and error paths.
6. Audit, RBAC, CSRF, scope, and MCP confirmation parity; docs generated and
   route parity checks green.

## Bootstrap boundary for Herald

The following remain bootstrap-only in this workstream: `HERALD_DATABASE_URL`, `HERALD_SECRET_KEY`/`HERALD_SECRET_KEYS`, `HERALD_ADDR`, `HERALD_AIRGAP` mode, `HERALD_BOOTSTRAP_TOKEN` (initial admin key), and `HERALD_CONFIG_PATH`.

Everything else that currently comes from ENV is registered as a runtime
setting and can be managed from Settings, CLI, and MCP.

## Current gap and target surfaces

`cmd/herald/config.go` reads `HERALD_*` environment variables directly.
Project-level settings routes and `web/src/routes/settings.tsx` cover retention,
tracking, rate limits, alert thresholds, and sovereignty, but instance
provider, SMTP/S3, OIDC, VAPID, direct-MTA, DNSBL, limits, and agent-facing
settings are env-only. `internal/mcp/tools.go` exposes project `settings` and
instance posture; `cmd/herald` exposes CLI nouns. Add a typed instance settings
registry and DB overrides (next timestamped migration after
`migrations/20261226000000_api_key_last_mcp.sql`), change effective resolution to settings
over ENV, add `/v1/settings/instance` read/update/reset/sync routes, Settings UI
sections, CLI settings commands, and MCP read/write tools. Keep project settings
working with the same precedence.
