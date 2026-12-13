# Recipe: send an email via the API

The smallest send: one `POST /v1/emails` with a key that has the `send`
scope. The full walkthrough (including domain verification) is
[First send](../../first-send.md).

```bash
curl -s -X POST https://<herald-host>/v1/emails \
  -H "Authorization: Bearer hk_..." \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: welcome-1' \
  -d '{"from":"you@example.com","to":["someone@example.net"],
       "subject":"Hello from herald","text":"It arrived."}'
```

`202` with an `em_...` id means accepted and queued — herald stores the
message before attempting delivery, so a crash mid-send retries instead of
losing it. Watch it land:

```bash
curl -s https://<herald-host>/v1/emails/em_... \
  -H "Authorization: Bearer hk_..."   # status: queued -> sending -> sent
curl -s "https://<herald-host>/v1/events?subject_id=em_..." \
  -H "Authorization: Bearer hk_..."   # email.queued, email.sent, ...
```

Retrying with the same `Idempotency-Key` and the same body returns the
original email instead of sending twice; the same key with a different
body is `409 idempotency_conflict`. Errors use the shape
`{ "error": { "code": "...", "message": "..." } }` throughout the API.
