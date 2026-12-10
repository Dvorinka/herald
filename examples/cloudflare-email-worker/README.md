# Cloudflare Email Worker pusher

A Cloudflare Email Routing Worker that stores every incoming message in R2
first, then pushes the same bytes to herald's `POST /v1/inbound`.

The failure behavior matters:

1. If the R2 write fails, the Worker throws before touching herald.
2. If herald does not answer 2xx, the Worker throws after the R2 object is
   safely stored.
3. Cloudflare turns that exception into a temporary SMTP error, so the sending
   server retries. Herald's hash and Message-ID dedupe absorbs the retry; the
   R2 object remains the operator's backup if the bytes change between attempts.

Cloudflare invokes the Worker once per envelope recipient. This reference
passes the recipient for that invocation in the JSON recipient array and does
not attempt cross-invocation batching: if one SMTP transaction has several
matching recipients, herald's dedupe returns the first accepted inbound id for
the later pushes. The R2 object key percent-encodes the recipient; the exact
recipient stays in custom metadata and in the JSON push.

No message body or API key is logged.

## Setup

1. Install and sign in to [Wrangler](https://developers.cloudflare.com/workers/wrangler/).
2. Create the private backup bucket:

   ```bash
   cd examples/cloudflare-email-worker
   wrangler r2 bucket create herald-inbound-raw
   ```

3. Edit `wrangler.toml`: set `HERALD_URL` to herald's base URL, for example
   `https://herald.example.com`. Do not put the API key there.
4. Create a herald API key with only the `inbound` scope, then store it as a
   Worker secret:

   ```bash
   wrangler secret put HERALD_API_KEY
   ```

5. Deploy and attach the Worker to the Email Routing address or catch-all
   route in Cloudflare:

   ```bash
   wrangler deploy
   ```

6. Send a real message to the routed address. It should appear in
   `GET /v1/inbound`, and `GET /v1/inbound/:id/raw` should return it byte for
   byte.

## Replaying the backup

R2 is a backup, not the primary store. Add a bucket lifecycle rule that matches
your recovery window; 30 days is a reasonable starting point. To replay an
object after an outage, download it and push it with the same contract:

```bash
python3 - <<'PY' | curl -X POST "$HERALD_URL/v1/inbound" \
  -H "Authorization: Bearer $HERALD_API_KEY" \
  -H "Content-Type: application/json" \
  --data-binary @-
import base64, json
raw = base64.b64encode(open("message.eml", "rb").read()).decode("ascii")
print(json.dumps({"raw": raw, "recipients": ["inbound@example.com"]}))
PY
```

Use the envelope recipient in the JSON recipient array; it is in the object's custom
metadata. Replaying an already accepted byte-identical message is safe: herald
returns the original id with `duplicate: true`.

## Local test

The example has no npm dependencies. Node's test runner posts to a real local
HTTP server and checks byte identity and write ordering:

```bash
cd examples/cloudflare-email-worker
npm test
```

The backend test suite additionally runs `TestCloudflareWorkerToHeraldEndToEnd`.
It boots the real `herald serve` process against a scratch Postgres database,
uses this exact Worker module to write the backup and push the message twice,
verifies the JSON retry contract, and reads `GET /v1/inbound/:id/raw` back byte
for byte. That is the repeatable local proof of the reference-pusher path; it is
not evidence that any particular production domain is already routed to herald.
