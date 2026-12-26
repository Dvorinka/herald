# herald tasks. `just --list` shows everything.

set dotenv-load

# --- backend --------------------------------------------------------------

# Postgres in Docker, for `just dev` and the tests.
db:
    docker compose up -d --wait db

# The API on the host, against the database in .env.
dev:
    go run ./cmd/herald serve

# Prove the Compose first-send path against the local Mailpit sink.
first-send:
    go run ./scripts/first-send

# 50k-contact broadcast load proof (minutes, scratch DB; not in `just check`).
# See docs/broadcast-load-proof.md.
broadcast-load:
    go run ./scripts/broadcast-load -outbox-workers 4

# ROADMAP §7.4 load targets (minutes, scratch DB incl. a 1M-row emails seed;
# not in `just check`). See docs/load-testing.md for design and results.
load-test:
    go run ./scripts/loadtest -send-requests 3000 -send-concurrency 16 -inbound-requests 200 -inbound-concurrency 8 -webhook-events 200 -list-seed 1000000 -list-reps 20 -outbox-workers 4

# ROADMAP 7.4 verdict method: harness + dedicated Postgres on 2 logical
# CPUs / 4 GiB combined (minutes per rep; not in `just check`). Extra
# args pass through to the harness, e.g. `just load-test-constrained -only send`.
load-test-constrained *args:
    ./scripts/loadtest-constrained.sh {{args}}

# Validate every Compose overlay (base, dev, mta) parses; starts nothing.
mta-config:
    docker compose -f docker-compose.yml config -q
    docker compose -f docker-compose.yml -f docker-compose.dev.yml --profile dev config -q
    docker compose -f docker-compose.yml -f docker-compose.mta.yml --profile mta config -q

# Apply pending migrations.
migrate:
    go run ./cmd/herald migrate up

# Roll back the newest migration.
migrate-down:
    go run ./cmd/herald migrate down

# New timestamped migration in migrations/: just migration add_emails
migration name:
    go run github.com/pressly/goose/v3/cmd/goose@v3.30.2 -dir migrations create {{name}} sql

# Create a workspace/project and print its admin API key once: just init (or just init acme "Acme Inc")
init slug="default" name="":
    go run ./cmd/herald init {{quote(slug)}} {{quote(name)}}

# Unit and integration tests (needs `just db`).
test:
    go test ./... -race -count=1

# Conflict markers, gofmt and go vet.
lint:
    @! git grep -nE '^(<<<<<<<|>>>>>>>) ' || (echo "resolve the merge-conflict markers above"; exit 1)
    @test -z "$(gofmt -l cmd internal migrations scripts web)" || (gofmt -l cmd internal migrations scripts web; echo "run gofmt -w on the files above"; exit 1)
    go vet ./...

# Regenerate the TypeScript SDK types from api/openapi.yaml (same generator as the dashboard).
sdk-generate:
    cd web && pnpm exec openapi-typescript ../api/openapi.yaml -o ../sdk/ts/src/schema.d.ts

# The backend gate, same as CI: format, vet, build, tests (migrations up/down included).
check: lint
    go build ./...
    go test ./... -race -count=1

# --- dashboard ------------------------------------------------------------

# Build the dashboard into web/dist; the next `go build` embeds it at `/`.
web-build:
    cd web && pnpm build

# Dashboard dev server; /v1 answered by the in-memory mock unless HERALD_API_URL is set.
web-dev:
    cd web && pnpm dev

# Regenerate the typed API client from api/openapi.yaml.
web-generate:
    cd web && pnpm generate

# The dashboard's full gate, same as CI: generated client, lint, types, tests, build, e2e.
web-check:
    cd web && pnpm check:generated && pnpm lint && pnpm typecheck && pnpm test && pnpm build && pnpm e2e

# --- docs site ----------------------------------------------------------------

# Regenerate docs/api-coverage.md, docs/cli.md, docs/mcp.md and llms.txt from
# the OpenAPI contract, coverage decisions and MCP registry (`--check` in CI).
coverage:
    go run ./scripts/surface_docs

# Build the static docs site into docs-site/dist (separate artifact, not embedded
# in the binary). Needs only Go: no network, no node_modules. Serve the output
# directory with any static host; see docs/site/README.md.
docs-build:
    go run ./scripts/docs-build
