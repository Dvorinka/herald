# Agent notes — herald

Read `PROMPT.md` first (mission + current milestone), then `docs/`.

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

## Merge

Squash-merge is the repo convention (linear history, PR title = commit
subject). Do not use merge commits or rebase-merge.

## Verify before push

`go build ./... && go vet ./... && go test ./...` + `goose up/down` on a
scratch DB + smoke the two paths (send via smtp adapter to local sink,
inbound .eml round-trip byte-identical).

Dashboard changes: `just web-check` (generated client in sync, oxlint,
types, vitest, build, Playwright at 1440 and 390 px in both themes).
