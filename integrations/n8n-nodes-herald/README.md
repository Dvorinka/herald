# n8n-nodes-herald

n8n community node for herald: send email, SMS and push through the public
`/v1` API and start workflows from signed herald webhooks.

## Nodes

- **Herald** - Send Email (`POST /v1/emails`), Send SMS (`POST /v1/sms/messages`)
  and Send Push (`POST /v1/push/messages`) per input item. Supports `From`,
  `To`/`CC`/`BCC`, subject, HTML/text, reply-to, template id + variables, SMS
  sender/metadata, push subscription/title/body/URL, per-request idempotency
  keys, `continueOnFail()` error items and paired items.
- **Herald Trigger** - Receives herald webhook deliveries. On workflow
  activation it creates a `/v1/webhook-endpoints` subscription for the node
  webhook URL and selected events, stores the returned endpoint id and signing
  secret in workflow static data, checks it on activate, and deletes it on
  deactivate. Incoming requests are verified as Standard Webhooks
  (`webhook-id`, `webhook-timestamp` within a 5-minute window,
  `webhook-signature` HMAC-SHA256 over `id.timestamp.rawBody`, accepting
  rotation grace with multiple `v1,` signatures) before emitting the parsed
  JSON event. Invalid signatures answer `401` and never run the workflow.

## Credential

`Herald API` (`heraldApi`):

| Field | Purpose |
|---|---|
| Base URL | herald origin (for example `https://herald.example.com`) |
| API Key | `hk_...` key with scopes for the calls you make (`emails:send`, `sms:send`, `push:send`, `webhooks:write` for the trigger) |
| Project | Optional slug sent as `Herald-Project`; omit when the key infers its workspace |
| Webhook Secret | Optional `whsec_...` secret when verifying deliveries for an endpoint that was not auto-registered |

## Development

```sh
cd integrations/n8n-nodes-herald
npm install
npm run typecheck
npm test
```

`npm test` builds first, then runs the `node:test` unit suite against the
compiled output. Covered: request builders, HTTP transport against a local
mock herald server, email/SMS/push execution and error mapping, trigger
endpoint registration/check/delete against a mock API, Standard Webhooks
signature verification, and credential metadata.

## License hygiene

MIT package with zero runtime dependencies and self-contained structural n8n
interfaces (no `n8n-workflow` or other non-permissive n8n package). Dev
dependencies are only `typescript` (Apache-2.0) and `@types/node` (MIT), used
for build/typecheck and not shipped.
