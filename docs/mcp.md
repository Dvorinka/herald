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
`get_inbound_raw` is the exception: the API returns `message/rfc822`, so
UTF-8 bodies come back as text (`encoding: "utf-8"`) and anything else as
base64 (`encoding: "base64"`, `raw_base64`).

## Tools

Arguments mirror `api/openapi.yaml` exactly; `limit` is 1–200 everywhere
the API paginates. `readOnlyHint` is advisory — the API key's scopes decide
server-side. 71 tools:

| Tool | API call | Arguments |
|---|---|---|
| `list_emails` | `GET /v1/emails` | `status?` (incl. `in_flight`), `q?`, `limit?`, `cursor?` |
| `get_email` | `GET /v1/emails/{id}` | `id` |
| `cancel_email` | `POST /v1/emails/{id}/cancel` | `id` |
| `resend_email` | `POST /v1/emails/{id}/resend` | `id` |
| `send_email` | `POST /v1/emails` | `from`, `to[]`, `subject?`, `html?`, `text?`, `cc?`, `bcc?`, `reply_to?`, `template_id?`, `template_version?`, `variables?`, `scheduled_at?`, `tags?`, `headers?`, `topic_id?`, `idempotency_key?` |
| `list_inbound` | `GET /v1/inbound` | `status?`, `q?`, `limit?`, `cursor?`, `wait?` |
| `get_inbound` | `GET /v1/inbound/{id}` | `id` |
| `get_inbound_raw` | `GET /v1/inbound/{id}/raw` | `id` |
| `reprocess_inbound` | `POST /v1/inbound/{id}/reprocess` | `id` |
| `list_inbound_routes` | `GET /v1/inbound-routes` | — |
| `test_inbound_route` | `POST /v1/inbound-routes/test` | `recipients[]`, `to?[]`, `from?`, `subject?`, `headers?` |
| `list_inbound_addresses` | `GET /v1/inbound-addresses` | — |
| `get_inbound_address` | `GET /v1/inbound-addresses/{id}` | `id` |
| `create_inbound_address` | `POST /v1/inbound-addresses` | `address?` or `domain?`, `expires_in?`, `expires_at?` |
| `delete_inbound_address` | `DELETE /v1/inbound-addresses/{id}` | `id` |
| `list_events` | `GET /v1/events` | `type?`, `subject_id?`, `limit?`, `cursor?` |
| `list_domains` | `GET /v1/domains` | — |
| `create_domain` | `POST /v1/domains` | `name`, `provider?`, `provider_id?`, `provider_chain?[]`, `region?` |
| `get_domain_records` | `GET /v1/domains/{id}/records` | `id` |
| `verify_domain` | `POST /v1/domains/{id}/verify` | `id` |
| `get_domain_health_history` | `GET /v1/domains/{id}/health-history` | `id`, `limit?`, `cursor?` |
| `list_suppressions` | `GET /v1/suppressions` | `type?` (`bounce|complaint|manual|sms`), `q?`, `limit?`, `cursor?` |
| `add_suppression` | `POST /v1/suppressions` | `reason`, `address?` or `domain?`, `type?`, `notes?` |
| `remove_suppression` | `DELETE /v1/suppressions/{id}` | `id` |
| `list_webhooks` | `GET /v1/webhook-endpoints` | — |
| `list_webhook_deliveries` | `GET /v1/webhook-endpoints/{id}/deliveries` | `id`, `limit?`, `cursor?` |
| `replay_webhook_delivery` | `POST /v1/webhook-deliveries/{id}/replay` | `id` |
| `list_templates` | `GET /v1/templates` | — |
| `preview_template` | `POST /v1/templates/{id}/preview` | `id`, `variables?`, `version?` |
| `list_contacts` | `GET /v1/contacts` | `q?`, `limit?`, `cursor?` |
| `list_broadcasts` | `GET /v1/broadcasts` | — |
| `get_stats` | `GET /v1/stats` | `range?` (`24h|7d|30d`), `domain?`, `tag?`, `group_by?` |
| `get_audit_log` | `GET /v1/audit-log` | `type?`, `actor_type?`, `actor_id?`, `from?`, `to?`, `limit?`, `cursor?` |
| `search` | `GET /v1/search` | `q` |
| `list_sms` | `GET /v1/sms/messages` | `status?`, `sender_id?`, `to?`, `limit?`, `cursor?` |
| `get_sms` | `GET /v1/sms/messages/{id}` | `id` |
| `cancel_sms` | `POST /v1/sms/messages/{id}/cancel` | `id` |
| `resend_sms` | `POST /v1/sms/messages/{id}/resend` | `id` |
| `send_sms` | `POST /v1/sms/messages` | `body`, `to?`, `sender_id?`, `in_reply_to?`, `media_urls?[]`, `metadata?`, `idempotency_key?` |
| `list_sms_senders` | `GET /v1/sms/senders` | — |
| `list_sms_inbound` | `GET /v1/sms/inbound` | `sender_id?`, `from_number?`, `action?`, `wait?`, `limit?`, `cursor?` |
| `list_sms_conversations` | `GET /v1/sms/conversations` | `q?`, `sender_id?`, `limit?` |
| `get_sms_conversation` | `GET /v1/sms/conversations/{number}` | `number`, `limit?` |
| `list_push_messages` | `GET /v1/push/messages` | `status?`, `subscription_id?`, `sender_id?`, `limit?`, `cursor?` |
| `send_push` | `POST /v1/push/messages` | `subscription_id`, `title`, `body`, `sender_id?`, `url?`, `metadata?`, `idempotency_key?` |
| `list_verifications` | `GET /v1/verifications` | `status?`, `channel?`, `to?`, `limit?`, `cursor?` |
| `get_verification` | `GET /v1/verifications/{id}` | `id` |
| `create_verification` | `POST /v1/verifications` | `channel`, `to`, `from?`, `sender_id?`, `template_id?`, `code_length?`, `ttl_seconds?`, `max_attempts?`, `subject?`, `brand_name?`, `metadata?`, `idempotency_key?` |
| `check_verification` | `POST /v1/verifications/{id}/check` | `id`, `code` |
| `cancel_verification` | `POST /v1/verifications/{id}/cancel` | `id` |
| `list_voice_senders` | `GET /v1/voice/senders` | — |
| `create_voice_call` | `POST /v1/voice/calls` | `to`, `from?`, `sender_id?`, `tts_text?`, `tts_voice?`, `tts_language?`, `audio_url?`, `record?`, `scheduled_at?`, `metadata?`, `idempotency_key?` |
| `list_voice_calls` | `GET /v1/voice/calls` | `status?`, `sender_id?`, `to?`, `limit?`, `cursor?` |
| `get_voice_call` | `GET /v1/voice/calls/{id}` | `id` |
| `cancel_voice_call` | `POST /v1/voice/calls/{id}/cancel` | `id` |
| `list_voice_inbound` | `GET /v1/voice/inbound` | `sender_id?`, `from_number?`, `limit?`, `cursor?` |

Notes:

- `send_email` generates a fresh `Idempotency-Key` per call unless
  `idempotency_key` is given, so a retried tool call can never collide with
  an earlier, different send. Without `template_id`, `subject` and at least
  one of `html`/`text` are required; with `template_id`, `html`/`text` must
  be omitted (the template provides them) and `variables` is allowed.
  There is no `provider` field on `POST /v1/emails` in the spec — provider
  routing is per-domain/project default, so this tool does not invent one.
- The spec has no `GET /v1/domains/{id}/health`; `get_domain_health_history`
  maps to `GET /v1/domains/{id}/health-history`.
