# herald-sdk (Python)

Clean-room Python client for the [herald](https://github.com/Dvorinka/herald)
API (`api/openapi.yaml`). Zero runtime dependencies — Python 3.10+ standard
library only (`urllib.request`, `json`, `hmac`, `hashlib`, `base64`).

```python
from herald_sdk import HeraldClient

client = HeraldClient("http://localhost:8080", api_key="hk_live_...", project="acme")
out = client.send_email(
    {"from": "hi@app.example", "to": ["user@example.com"], "subject": "Welcome", "text": "..."},
    idempotency_key="welcome-123",
)
print(out["id"])
```

Methods mirror the Go and TypeScript SDKs: emails (send/batch/get/list/
cancel/resend), inbound (list/get/raw/reprocess), domains
(list/create/records/verify/health-history), suppressions,
webhooks (list/create/delete/deliveries/replay), templates,
contacts, broadcasts, stats, search, audit log, SMS, and push.
`project` sends the `Herald-Project` header; errors raise `HeraldError`
with the spec's `code`, HTTP status, and `request_id`.

## Webhook verification

```python
from herald_sdk import verify_webhook_signature

verify_webhook_signature(
    secret,               # whsec_... endpoint secret
    headers["webhook-id"],
    headers["webhook-timestamp"],
    raw_body,             # bytes, exactly as received
    headers["webhook-signature"],
    tolerance=300,        # seconds
)
```

Raises `WebhookVerificationError` on mismatch or stale timestamp.
Multiple `v1,...` signatures (secret rotation grace window) are accepted
when any one matches.

## Tests

```sh
python3 -m unittest discover -s tests -v
```
