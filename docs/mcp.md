# MCP server (`herald-mcp`)

`herald-mcp` lets MCP clients (AI agents, editors) use herald under an API
key's scopes. It adds **no HTTP API** — it is a stdio JSON-RPC 2.0 MCP
server that calls the existing public REST API (`api/openapi.yaml`) over
HTTP with the key as `Authorization: Bearer`. Scopes are therefore enforced
by the herald server on every call: reads need a key with the `read` scope,
`send_email` needs `send`. It never imports herald internals.

## Run

```sh
go build -o herald-mcp ./cmd/herald-mcp   # or take it from a release tarball
HERALD_API_KEY=hk_live_... ./herald-mcp
```

Most MCP hosts are configured with the command plus env, e.g.:

```json
{
  "mcpServers": {
    "herald": {
      "command": "/usr/local/bin/herald-mcp",
      "env": {
        "HERALD_API_KEY": "hk_live_...",
        "HERALD_BASE_URL": "https://mail.example.com"
      }
    }
  }
}
```

| Env | Meaning | Default |
|---|---|---|
| `HERALD_BASE_URL` | Base URL of the herald API. `HERALD_API_URL` is accepted as a fallback (same as `herald send`). | `http://127.0.0.1:8080` |
| `HERALD_API_KEY` | API key sent as Bearer. **Required** — a missing key is fatal at startup, before any stdin is read. | — |
| `HERALD_PROJECT` | Optional project slug sent as `Herald-Project`. Without it the key's own project is used server-side. | key's project |

stdout carries only protocol messages; diagnostics go to stderr. The key is
never logged.

## Protocol

Newline-delimited JSON-RPC 2.0 over stdio, one message per line. Hand-rolled
(no third-party MCP dependency): `initialize` (negotiates `2025-06-18`,
`2025-03-26`, `2024-11-05`; an unsupported client version gets our latest
back and the client decides), `notifications/*` (accepted, unanswered),
`ping`, `tools/list`, `tools/call`. Batches are rejected.

Failures split by where they happen:

- **Protocol/argument problems** (malformed JSON, unknown method or tool,
  malformed arguments) are JSON-RPC errors (`-32700`/`-32601`/`-32602`).
- **Failures inside a well-formed call** are tool results with
  `isError: true`: herald non-2xx responses surface with the API's own
  `code`, `message` and `request_id`, and an unreachable herald is a clean
  tool error naming the base URL (never the key). The server stays up.

Successful results return the API JSON body as `structuredContent` plus a
short text summary (list count and `next_cursor`, or `id status`).

## Tools

Arguments mirror `api/openapi.yaml` exactly; `limit` is 1–200 everywhere
the API paginates.

| Tool | API call | Arguments |
|---|---|---|
| `list_emails` | `GET /v1/emails` | `status?` (incl. `in_flight`), `q?`, `limit?`, `cursor?` |
| `get_email` | `GET /v1/emails/{id}` | `id` |
| `list_inbound` | `GET /v1/inbound` | `status?`, `q?`, `limit?`, `cursor?` |
| `get_inbound` | `GET /v1/inbound/{id}` | `id` |
| `list_events` | `GET /v1/events` | `type?`, `subject_id?`, `limit?`, `cursor?` |
| `list_domains` | `GET /v1/domains` | — |
| `list_suppressions` | `GET /v1/suppressions` | `type?`, `q?`, `limit?`, `cursor?` |
| `send_email` | `POST /v1/emails` | `from`, `to[]`, `subject`, `html?`, `text?` (at least one body required) |

`send_email` generates a fresh `Idempotency-Key` per call, so a retried
tool call can never collide with an earlier, different send.
