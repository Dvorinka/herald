# Recipe: verify a webhook signature

Herald signs every webhook delivery with the
[Standard Webhooks](https://www.standardwebhooks.com/) scheme. Each
delivery carries three headers:

- `webhook-id` — the unique delivery (message) id; dedupe on it.
- `webhook-timestamp` — Unix seconds when the delivery was signed.
- `webhook-signature` — `v1,<base64>` HMAC-SHA256 over
  `{webhook-id}.{webhook-timestamp}.{raw body}`.

The signing secret is a `whsec_…` value (base64, 32-byte key) returned
exactly once by `POST /v1/webhook-endpoints` or
`POST /v1/webhook-endpoints/:id/rotate-secret` — save it then; herald
never returns it again. During a rotation grace period,
`webhook-signature` carries the current signature first, followed by each
unexpired replaced secret's signature as one space-delimited list, so
accept the request when **any** signature verifies.

Minimal verification in Python (standard library only). Verify over the
raw body bytes exactly as received — before any JSON parsing:

```python
import base64, hashlib, hmac

def verify(secret: str, headers, body: bytes) -> bool:
    key = base64.b64decode(secret.removeprefix("whsec_"))
    signed = f"{headers['webhook-id']}.{headers['webhook-timestamp']}.".encode() + body
    expected = "v1," + base64.b64encode(
        hmac.new(key, signed, hashlib.sha256).digest()).decode()
    given = headers["webhook-signature"].split(" ")
    return any(hmac.compare_digest(expected, g) for g in given)
```

Reject on any mismatch — and on a timestamp far from your clock, which is
the replay protection the timestamp is there for.
