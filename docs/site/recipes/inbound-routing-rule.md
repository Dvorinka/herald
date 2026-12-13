# Recipe: route inbound mail with a routing rule

Inbound routing rules are evaluated at ingest — after the raw message is
stored and parsed — and the first enabled match wins. All of a rule's
conditions must match. Managing rules needs the `admin` scope, and so does
creating the webhook endpoint a `webhook` rule delivers to.

**1. Create the webhook endpoint first** (the rule needs its id, and the
secret is shown once):

```bash
curl -s -X POST https://<herald-host>/v1/webhook-endpoints \
  -H "Authorization: Bearer hk_admin_..." \
  -H 'Content-Type: application/json' \
  -d '{"url":"https://app.example/hooks/inbound","events":["inbound.received"]}'
```

**2. Create the rule.** Send subject lines mentioning "invoice" for
`billing@in.example.com` to that endpoint only:

```bash
curl -s -X POST https://<herald-host>/v1/inbound-routes \
  -H "Authorization: Bearer hk_admin_..." \
  -H 'Content-Type: application/json' \
  -d '{"name":"invoices to hooks",
       "conditions":{"recipient":"billing@in.example.com",
                     "subject_contains":"invoice"},
       "action":"webhook",
       "action_config":{"endpoint_id":"we_..."}}'
```

Conditions are `recipient` (exact mailbox, case-insensitive), `sender`,
`sender_domain`, `subject_contains`, and `header` (`{"name",
"value_contains"?}`); an empty `conditions` object matches everything.
The other actions are `store` (store and emit `inbound.received`, but
queue no webhook delivery), `drop` (store with status `dropped`, no event
or webhook), and `forward` (re-send the raw message as a normal outbound
email to `action_config.forward_to`).

**3. Test before relying on it.** `POST /v1/inbound-routes/test`
evaluates the enabled rules against a sample you pass in
(`recipients`, optional `to`, `from`, `subject`, `headers`) and answers
the matched rule and action plus every rule's verdict. Nothing is
persisted, so test freely.

With no matching rule, the default fan-out applies. Full detail:
[API guide → Inbound routing rules](../../api.md#inbound-routing-rules-v04).
