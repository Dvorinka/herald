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
4. Create a Python 3.12+ Lambda function from `lambda_function.py`. Set:

   - `HERALD_URL` - herald's base URL, for example `https://herald.example.com`
   - `HERALD_API_KEY` - a herald key with only the `inbound` scope

   Store the key in Lambda environment encryption or your secret-injection
   mechanism of choice; do not commit it. The execution role needs
   `s3:GetObject` on `arn:aws:s3:::YOUR_BUCKET/*` plus basic Lambda logging.
5. Subscribe the Lambda function to the SNS topic.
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
