# Agent notes — herald

Read `PROMPT.md` first, then `ROADMAP.md` and `docs/`.

## Non-negotiables

- Clean-room: no code from Resend/Plunk/useSend/Reloop/Nightmail. Permissive
  deps only (MIT/Apache/BSD). See `docs/architecture.md`.
- No fake endpoints — a route works end-to-end or doesn't exist.
- Inbound raw MIME is persisted before 2xx. Always.
- Suppression check before every provider handoff. Always.
- Idempotency-Key honored on `POST /v1/emails`.
- Secrets via env only; never committed, never logged.
- goose migrations append-only once merged.

## Stack

Go + Gin + pgx/v5 + goose + slog + Docker Compose + just + direnv.
API-first. The dashboard in `web/` (React, Vite, Tailwind, shadcn/ui on
Base UI, Motion) only calls the public API; its client is generated from
`api/openapi.yaml`, so a screen never needs an endpoint the spec lacks.
Design: `docs/design/system.md` and `docs/design/ui.md`.

## Map

| Where | What |
|---|---|
| `api/openapi.yaml` | The contract. Backend and dashboard both follow it; change it first. |
| `docs/transports.md` | Every way mail gets in and out. A new source or provider follows its checklist. |
| `docs/competitors/` | What Resend, Plunk, useSend, Nightmail, Reloop and Cloudflare do, and what herald learns from them (ideas only). |
| `cmd/herald/` | The binary: `serve [--no-worker]`, `worker` (background loops only), `migrate up\|down\|status`, `init <slug>`. Env config in `cmd/herald/config.go`. |
| `internal/api/` | Gin. `internal/api/router.go` registers routes; `internal/api/middleware.go` has the error shape (`fail`), request ids, access log, recovery, API-key auth (`authenticate`, `need(scope)`, `keyOf(c).ProjectID`). One file per feature. |
| `internal/store/` | pgx queries, handwritten, one file per entity. `ErrNotFound`, `ErrExists`. |
| `internal/apikey/`, `internal/id/` | Key generation and hashing; prefixed, time-sorted ids (`id.New("em")`). |
| `migrations/` | goose SQL, embedded, timestamped. The base migration holds the shared tables: `projects`, `api_keys`, `events`. |
| `internal/testdb/` | `testdb.New(t)`: a scratch Postgres database per test, migrated, dropped after. |
| `web/` | The dashboard. `web/mock/` answers `/v1` in dev until the server does. `web/webui.go` embeds the built `web/dist/`; the API catch-all serves it at `/` (SPA fallback), leaving `/v1`, `/healthz`, `/readyz` untouched. |

## Adding an operation

Backend and dashboard work can run in parallel once step 1 is merged.

1. **Contract.** Add or change the operation in `api/openapi.yaml`, then
   `just web-generate`. Keep its `x-herald-since`.
2. **Backend.** Tables in a new migration (`just migration <name>`), queries
   in `internal/store/<entity>.go`, handlers in `internal/api/<feature>.go`,
   routes in `internal/api/router.go` behind `need(<scope>)`, scoped by
   `keyOf(c).ProjectID`. Errors go through `fail` with a stable `code`.
   Add a test against `testdb.New(t)` that fails without the handler.
   `TestRoutesAreInTheSpec` fails for any `/v1` route the spec lacks.
3. **Dashboard.** Mirror the behaviour in `web/mock/plugin.ts`, then build
   the screen. Point it at the real server with
   `HERALD_API_URL=http://localhost:8080 just web-dev`.

## Parallel tracks

The current release's tracks in `PROMPT.md` and `ROADMAP.md`
each own their tables, their migration file, their
`internal/store` and `internal/api` files. Shared and owned by nobody:
the base tables, the middleware, and the error shape. Change those in their
own small PR, not inside a feature.

Migrations are named by timestamp so branches never claim the same version.
If `main` gained a newer migration while your PR was open, re-stamp yours
(rename it with a fresh `just migration` timestamp) before merging; it is
not merged yet, so that is not an edit.

## Merge

Squash-merge is the repo convention (linear history, PR title = commit
subject). Do not use merge commits or rebase-merge.

## Verify before push

Backend: `just db` once, then `just check` (gofmt, vet, build, tests against
real Postgres, migrations up, down to zero, up again). Then smoke the two
paths once they exist (send via smtp adapter to a local sink, inbound .eml
round-trip byte-identical).

Dashboard changes: `just web-check` (generated client in sync, oxlint,
types, vitest, build, Playwright at 1440 and 390 px in both themes).
