# herald tasks. `just --list` shows everything.

# Dashboard dev server; /v1 answered by the in-memory mock unless HERALD_API_URL is set.
web-dev:
    cd web && pnpm dev

# Regenerate the typed API client from api/openapi.yaml.
web-generate:
    cd web && pnpm generate

# The dashboard's full gate, same as CI: generated client, lint, types, tests, build, e2e.
web-check:
    cd web && pnpm check:generated && pnpm lint && pnpm typecheck && pnpm test && pnpm build && pnpm e2e
