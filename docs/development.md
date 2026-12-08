# Development setup

> **Status note:** herald is pre-alpha — implementation of v0.1 is in progress
> (see [PROMPT.md](../PROMPT.md) and [ROADMAP.md](../ROADMAP.md)). This guide
> documents the locked stack and the intended workflow; exact commands become
> real as the first implementation PRs land.

## Prerequisites

| Tool | Version | Why |
|---|---|---|
| Go | 1.2x (see `go.mod` once present) | Backend language — single static binary, CGO-free |
| PostgreSQL | 16+ | Only datastore; goose manages schema |
| Docker + Compose | recent | Dev Postgres without polluting your system |
| just | recent | Task runner — `just --list` shows everything |
| direnv | optional | `.envrc` auto-loads dev config |

## First run (once v0.1 lands)

```bash
git clone https://github.com/Dvorinka/herald.git && cd herald
cp .env.example .env        # adjust if needed — sane defaults target docker-compose
docker compose up -d        # postgres
just migrate                # goose up
just dev                    # api on :8080 with live-ish reload loop
```

## Repository layout (target)

```
cmd/herald/         main — config load, wire, serve
internal/api/       HTTP handlers + middleware (Gin)
internal/store/     pgx queries, one file per domain entity
internal/provider/  outbound adapters (ses, smtp) behind one interface
internal/inbound/   ingest parsing + persistence
internal/webhook/   outbound webhook dispatcher + signing
internal/outbox/    delivery worker draining the outbox
migrations/         goose SQL, append-only
docs/               this file, architecture, api spec
```

Small packages, dependencies point inward, no circular imports. If you feel
the urge to add `internal/util` — resist it; put the function next to its
only caller.

## Daily workflow

```bash
just test          # go test ./... (unit + integration against test postgres)
just lint          # go vet + gofmt check
just migrate       # goose up against dev database
just smoke         # send a real .eml through /v1/inbound, verify round-trip
```

Before pushing, the full gate: build + vet + tests + `goose up`/`down` on a
scratch database. CI runs the same — see `.github/workflows/ci.yml`.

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
