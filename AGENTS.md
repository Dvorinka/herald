# Agent notes - herald

Read `PROMPT.md` first, then `ROADMAP.md` and `docs/`.

## Non-negotiables

- Clean-room: no code from Resend/Plunk/useSend/Reloop/Nightmail. Permissive
  deps only (MIT/Apache-2.0/BSD/ISC). No AGPL, no MPL (for example `axe-core`).
  See `docs/architecture.md`.
- No fake endpoints - a route works end-to-end or doesn't exist.
- Workspace-first (Resend-style) UX: never add mandatory project-creation gates
  or onboarding steps. A fresh dashboard account lands directly in its
  auto-provisioned workspace (`EnsurePersonalProject`), root-level URLs
  (`/overview`, `/emails`, `/domains`, ...) resolve automatically, and API
  keys infer their workspace without requiring `Herald-Project`. Optional
  multi-project tenancy stays under `/v1/projects` and `/organizations`.
- Inbound raw MIME is persisted before 2xx. Always.
- Suppression check before every provider handoff. Always.
- `Idempotency-Key` honored on `POST /v1/emails`.
- `internal/netguard` on every outbound fetch to tenant/operator-supplied URLs.
- `/v1` is frozen and additive-only within 1.x (see `docs/api-stability.md`).
- Secrets via env only; never committed, never logged.
- goose migrations append-only once merged.
- Zero emojis in code, UI, docs, commits, and PRs. Use standard hyphens (`-`).

## Stack

Go + Gin + pgx/v5 + goose + slog + Docker Compose + just + direnv.
API-first. The dashboard in `web/` (React 19, Vite, strict TypeScript,
Tailwind v4, shadcn/ui on Base UI, Motion) only calls the public API; its
client is generated from `api/openapi.yaml`, so a screen never needs an
endpoint the spec lacks.
Design: `docs/design/system.md` and `docs/design/ui.md`.

## Map

| Where | What |
|---|---|
| `api/openapi.yaml` | The contract. Backend, dashboard, SDKs, and docs-site all follow it; change it first. |
| `docs/transports.md` | Every way mail gets in and out. A new source or provider follows its checklist. |
| `docs/competitors/` | What Resend, Plunk, useSend, Nightmail, Reloop and Cloudflare do, and what herald learns from them (ideas only). |
| `cmd/herald/` | The binary: `serve [--no-worker]`, `worker`, `migrate up\|down\|status`, `init [slug] [name]`, `config check`, `backup verify`, `secrets rotate`, `doctor direct`, `import resend`, CLI resource commands. Env config in `cmd/herald/config.go`. |
| `cmd/herald-mcp/` | Stdio JSON-RPC 2.0 MCP server (39 scoped tools over the public REST API). |
| `internal/api/` | Gin. `internal/api/router.go` registers routes; `internal/api/middleware.go` has the error shape (`fail`), request ids, access log, recovery, API-key/session auth (`authenticate`, `need(scope)`, `keyOf(c).ProjectID`). One file per feature. |
| `internal/store/` | pgx queries, handwritten, one file per entity. `ErrNotFound`, `ErrExists`. |
| `internal/apikey/`, `internal/id/` | Key generation, expiry/CIDR checks, hashing, 45 scopes; prefixed, time-sorted ids (`id.New("em")`). |
| `internal/netguard/` | Single SSRF/egress guard shared across webhooks, attachments, SNS, IMAP/OAuth, alerts, and HTTP fetches. |
| `migrations/` | goose SQL, embedded, timestamped. Append-only once merged. |
| `internal/testdb/` | `testdb.New(t)`: a scratch Postgres database per test, migrated, dropped after. |
| `sdk/` | Zero-dependency Go, TypeScript (`@herald/sdk`), and Python (`herald-sdk`) clients + webhook signature verifiers. |
| `deploy/` | Helm chart (`deploy/helm/herald`), Prometheus/Grafana (`deploy/monitoring/`), local MTA (`deploy/mta/`), systemd unit (`deploy/systemd/`). |
| `scripts/docs-build/` | Static docs site generator (`just docs-build` -> `docs-site/dist/`). |
| `android/sms-agent/` | Kotlin Android SMS gateway app (device-token enrollment). |
| `web/` | The dashboard. `web/mock/` answers `/v1` in dev until the server does. `web/webui.go` embeds `web/dist/`; the API catch-all serves it at `/` (SPA fallback), leaving `/v1`, `/resend`, `/feedback`, `/healthz`, `/readyz`, `/metrics`, `/openapi.json` untouched. |

## Adding an operation

Backend and dashboard work can run in parallel once step 1 is merged.

1. **Contract.** Add or change the operation in `api/openapi.yaml` (include
   `operationId`, `summary`, and `x-herald-since`), then run
   `just web-generate && just sdk-generate`.
2. **Backend.** Tables in a new migration (`just migration <name>`), add every
   new table to `coreTables` in `cmd/herald/backup.go`, queries in
   `internal/store/<entity>.go`, handlers in `internal/api/<feature>.go`,
   routes in `internal/api/router.go` behind `need(<scope>)`, scoped by
   `keyOf(c).ProjectID`. Errors go through `fail` with a stable `code`.
   Add a test against `testdb.New(t)` that fails without the handler.
   `TestRoutesAreInTheSpec` and `TestEveryOperationHasXHeraldSince` enforce the
   contract.
3. **Dashboard.** Mirror the behaviour in `web/mock/plugin.ts`, then build
   the screen and add every UI string to both `en` and `cs` in
   `web/src/lib/messages.ts`. Point it at the real server with
   `HERALD_API_URL=http://localhost:8080 just web-dev`.
4. **Docs.** Update relevant guides and run `just docs-build`.

## Hard-won gotchas

1. **Backup table parity.** Every new table added by a migration MUST be added
   to `coreTables` in `cmd/herald/backup.go` (`TestBackupCoreTablesMatchMigrations`).
2. **Generated clients.** After editing `api/openapi.yaml`, run BOTH
   `just web-generate` and `just sdk-generate`. Every operation needs
   `operationId`, `summary`, and `x-herald-since` (`vMAJOR.MINOR` or
   historical `proposed`).
3. **EN + CS i18n parity.** Every string passed to `t(...)` in `web/` MUST
   exist in both `en` and `cs` in `web/src/lib/messages.ts` (`i18n.test.ts`).
4. **`.gitkeep` preservation.** `pnpm build` and `just docs-build` wipe
   `web/dist/.gitkeep` and `docs-site/dist/.gitkeep`. Always restore them
   (`git checkout -- web/dist/.gitkeep docs-site/dist/.gitkeep`) before
   committing.
5. **Go test flags.** Set `GOTMPDIR=$PWD/.cache/go-tmp` to avoid `/tmp`
   quotas. Full `-race` runs of `internal/api` and `internal/store` can exceed
   10 minutes; pass `-timeout 25m` when running `go test ./... -race`.
6. **Stacked PR merges.** Never squash-merge a PR targeting another unmerged
   branch - always retarget to `main` first so commits are not silently lost.
7. **Clean-room & licenses.** MIT/Apache-2.0/BSD/ISC only. Never copy code from
   competitors or add AGPL/MPL dependencies.

## Parallel tracks

Tracks each own their tables, migration file, `internal/store` and
`internal/api` files. Shared and owned by nobody: the base tables, the
middleware, and the error shape. Change those in their own small PR, not
inside a feature.

Migrations are named by timestamp so branches never claim the same version.
If `main` gained a newer migration while your PR was open, re-stamp yours
(rename it with a fresh `just migration` timestamp) before merging; it is
not merged yet, so that is not an edit.

## Merge

Squash-merge is the repo convention (linear history, PR title = commit
subject). Do not use merge commits or rebase-merge.

## Verify before push

Backend: `just db` once, then `GOTMPDIR=$PWD/.cache/go-tmp just check` (gofmt,
vet, build, tests against real Postgres, migrations up, down to zero, up
again). Add `-timeout 25m` for full race runs if needed.

Dashboard changes: `just web-check` (generated client in sync, oxlint,
types, vitest, build, Playwright at 1440 and 390 px in both themes).

Docs / OpenAPI changes: `just docs-build` (OpenAPI validation + broken-link
check) and `git diff --check`.

After any build, restore tracked placeholders:
`git checkout -- web/dist/.gitkeep docs-site/dist/.gitkeep`.
