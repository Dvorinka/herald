# Amazon SES S3-to-Lambda pusher

A Python AWS Lambda function that reads raw inbound mail from the S3 object
written by an SES receipt rule, then pushes those exact bytes to herald's
`POST /v1/inbound` using the JSON/base64 shape. Envelope recipients travel as
a JSON array, not as a comma-separated header.

Use the S3 action, not the SNS action that embeds the message in JSON. The S3
object is durable before Lambda starts and preserves the raw bytes; embedded
JSON content is size-limited and cannot be treated as byte-identical MIME.

The function deliberately raises on S3 or herald failure. Lambda retries the
invocation, and the original object remains in S3 for manual replay. Configure
a dead-letter destination or alarm in production so a persistent failure is
visible rather than silent.

If you need no Lambda at all, skip this example: a managed `ses` source
receives the same SNS notification directly at `POST /v1/inbound/ses/{token}`
and reads the S3 object itself (see [docs/transports.md](../../docs/transports.md)).
This Lambda is for operators who already have mail landing in S3, or who
want the push to go through their own function.

## Entry points

| Handler | Trigger | Envelope recipients |
|---|---|---|
| `lambda_handler` (primary) | SNS topic the receipt rule publishes to | `receipt.recipients` from the SES notification — the exact RCPT TO list |
| `s3_lambda_handler` | S3 `ObjectCreated` notification on the mail bucket | Derived from the message headers: `Delivered-To`, then `X-Original-To`, then `To` |

An S3 event carries no envelope, so the second handler is best-effort: a
recipient that arrived only as a BCC (named in no header) cannot be
recovered from it. Prefer the SNS entry point when you control the receipt
rule; use the S3 entry point when the bucket already collects mail that
way. `HERALD_FALLBACK_RECIPIENT` (one address) covers the S3 path when no
header names a recipient.

## Retry semantics

Herald commits the raw message before it answers `202`, and neither handler
acknowledges before that `202`: any S3 or herald failure raises, Lambda's
async retry (and SNS redelivery) re-invokes the function, and herald's
SHA-256 dedupe returns the original inbound id for a byte-identical retry
instead of storing a second copy. The S3 object is untouched throughout,
so a message that exhausts Lambda's retries stays replayable by hand (see
below). Configure a dead-letter queue or alarm on the function so an
exhausted retry is visible.

## Configuration

| Variable | Required | Meaning |
|---|---|---|
| `HERALD_URL` | always | Herald's base URL, e.g. `https://herald.example.com` (https only; plain http is accepted for loopback tests) |
| `HERALD_API_KEY` | API-key mode | An `hk_` key with only the `inbound` scope; pushes JSON/base64 to `POST /v1/inbound` |
| `HERALD_SOURCE_TOKEN` | push-source mode | A managed `push` source's `ins_...` token (shown once at creation or rotation) |
| `HERALD_PUSH_SOURCE_ID` | push-source mode | That source's `in_src_...` id; pushes raw MIME with `X-Herald-Rcpt-To` to `POST /v1/inbound-sources/{id}/push` |
| `HERALD_FALLBACK_RECIPIENT` | S3 entry point, optional | Single envelope recipient used when no header names one |

Push-source mode is selected by `HERALD_SOURCE_TOKEN` being set; it then
requires `HERALD_PUSH_SOURCE_ID`. Caveat: herald splits `X-Herald-Rcpt-To`
on commas, so a quoted-comma localpart cannot ride the raw shape — use
API-key mode for such addresses. Store credentials in Lambda environment
encryption or your secret-injection mechanism of choice; never commit them.

Least-privilege execution role policy (reads the mail bucket and writes
only its own log group — replace the bucket ARN):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ReadInboundMailObjects",
      "Effect": "Allow",
      "Action": "s3:GetObject",
      "Resource": "arn:aws:s3:::YOUR_BUCKET/*"
    },
    {
      "Sid": "WriteLambdaLogs",
      "Effect": "Allow",
      "Action": ["logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"],
      "Resource": "arn:aws:logs:REGION:ACCOUNT_ID:log-group:/aws/lambda/YOUR_FUNCTION:*"
    }
  ]
}
```

With the S3 entry point, the bucket notification also needs permission to
invoke the function (the console offers to create it). The function itself
needs no SES or SNS permissions: SNS invokes it, and it only reads S3 and
calls herald over HTTPS.

## Setup

1. Create a private S3 bucket for inbound mail. Block all public access and
   add a lifecycle expiration that matches your recovery window; 30 days is a
   reasonable starting point.
2. Let SES write to it. The bucket policy shape is:

   ```json
   {
     "Version": "2012-10-17",
     "Statement": [{
       "Sid": "AllowSESInboundWrite",
       "Effect": "Allow",
       "Principal": { "Service": "ses.amazonaws.com" },
       "Action": "s3:PutObject",
       "Resource": "arn:aws:s3:::YOUR_BUCKET/*",
       "Condition": { "StringEquals": { "AWS:SourceAccount": "123456789012" } }
     }]
   }
   ```

   Replace the bucket and account id. If an object key prefix is used, SES
   reports the complete key in each notification's `objectKey` field.
3. Create a standard SNS topic in the same region as SES email receiving.
4. Create a Python 3.12+ Lambda function from `lambda_function.py` with the
   [execution policy above](#configuration) and the environment variables in
   the configuration table (`HERALD_URL` plus either `HERALD_API_KEY` or the
   push-source pair). Do not commit the credential.
5. Subscribe the Lambda function to the SNS topic (primary entry point), or
   add an S3 `ObjectCreated` notification for the bucket prefix SES writes
   to, targeting `s3_lambda_handler`.
6. In SES, create or edit the receipt rule for the domain. Add one **S3
   action** that writes to the bucket and publishes to the SNS topic. Activate
   the rule set.
7. Send a real message. It should appear in `GET /v1/inbound`, and
   `GET /v1/inbound/:id/raw` should return it byte for byte.

## Replaying the backup

The S3 object key is durable input. Download it and push it with the same
contract when manual recovery is needed:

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

Use the envelope recipients from SES (`receipt.recipients`) in the JSON array,
not the `To` or `Cc` headers or `mail.destination`. Replaying an already accepted
byte-identical message is safe: herald returns the original id with
`duplicate: true`.

## Local test

The test uses only the Python standard library and posts to a real local HTTP
server:

```bash
cd examples/ses-s3-lambda
python3 -m unittest -v
```
