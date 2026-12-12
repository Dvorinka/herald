"""Push SES inbound mail stored in S3 to herald.

Two entry points, one push contract:

- ``lambda_handler`` (primary): SES receipt rule writes the raw object to
  S3 and publishes the Received notification to SNS; SNS invokes this
  function, which reads the named object and pushes it with the envelope
  recipients from ``receipt.recipients`` — the exact RCPT TO list.
- ``s3_lambda_handler``: for buckets that already receive mail with an S3
  ObjectCreated notification instead of (or besides) SNS. An S3 event
  carries no envelope, so recipients are derived from the Delivered-To /
  X-Original-To / To headers (see ``recipients_from_raw``); prefer the SNS
  entry point when you control the receipt rule.

Herald commits the raw message before it answers 202, so this function
raises on any S3 or herald failure and never acknowledges early: Lambda's
async retry (and SNS redelivery) re-invokes it, and herald's SHA-256
dedupe makes the retry safe. The untouched S3 object remains the durable
copy for manual replay.

Operators who need no Lambda at all can skip this example: a managed
``ses`` source receives the same SNS notification directly at
``POST /v1/inbound/ses/{token}`` and reads the S3 object itself
(docs/transports.md, "provider").
"""

import base64
import json
import os
import re
import urllib.error
import urllib.parse
import urllib.request


class InvalidNotification(ValueError):
    pass


def required_env(name):
    value = os.environ.get(name, "").strip()
    if not value:
        raise RuntimeError(f"{name} is not configured")
    return value


def _herald_url(base_url, path):
    parts = urllib.parse.urlsplit(base_url)
    loopback = parts.hostname in {"localhost", "127.0.0.1", "::1"}
    if not parts.netloc or (parts.scheme != "https" and not (parts.scheme == "http" and loopback)):
        raise ValueError("HERALD_URL must use https; plain http is only for loopback tests")
    full_path = parts.path.rstrip("/") + path
    return urllib.parse.urlunsplit((parts.scheme, parts.netloc, full_path, "", ""))


def inbound_url(base_url):
    return _herald_url(base_url, "/v1/inbound")


def push_source_url(base_url, source_id):
    if not source_id:
        raise RuntimeError("HERALD_PUSH_SOURCE_ID is not configured")
    return _herald_url(base_url, "/v1/inbound-sources/" + urllib.parse.quote(source_id, safe="") + "/push")


def push_config():
    """Resolve the push credential: a managed push source's ins_ token when
    HERALD_SOURCE_TOKEN is set (then HERALD_PUSH_SOURCE_ID is required),
    otherwise an inbound-scope hk_ API key."""
    token = os.environ.get("HERALD_SOURCE_TOKEN", "").strip()
    if token:
        source_id = os.environ.get("HERALD_PUSH_SOURCE_ID", "").strip()
        if not source_id:
            raise RuntimeError("HERALD_PUSH_SOURCE_ID is not configured for push-source mode")
        return ("source", source_id, token)
    return ("api_key", None, required_env("HERALD_API_KEY"))


def notifications_from(event):
    records = event.get("Records")
    if not isinstance(records, list) or not records:
        raise InvalidNotification("the event has no records")
    for index, record in enumerate(records):
        sns = record.get("Sns")
        if not isinstance(sns, dict) or not isinstance(sns.get("Message"), str):
            raise InvalidNotification(f"record {index} is not an SNS notification")
        try:
            yield json.loads(sns["Message"])
        except json.JSONDecodeError as exc:
            raise InvalidNotification(f"record {index} does not contain JSON") from exc


def is_setup_notification(notification):
    return notification.get("mail", {}).get("messageId") == "AMAZON_SES_SETUP_NOTIFICATION"


def s3_reference(notification):
    if notification.get("notificationType") != "Received":
        raise InvalidNotification("the notification is not an SES Received notification")
    receipt = notification.get("receipt") or {}
    action = receipt.get("action") or {}
    if action.get("type") != "S3":
        raise InvalidNotification("the receipt action is not S3; store the raw message before invoking Lambda")
    bucket = action.get("bucketName")
    object_key = action.get("objectKey")
    if not bucket or not object_key:
        raise InvalidNotification("the S3 action does not name its bucket and object")
    # The notification's objectKey is already the full S3 key. The optional
    # objectKeyPrefix field only records how the receipt rule was configured.
    key = object_key
    # receipt.recipients is the envelope RCPT TO list matched by this rule;
    # mail.destination is only recipient data copied from MIME headers.
    recipients = receipt.get("recipients")
    if not isinstance(recipients, list) or not all(isinstance(x, str) and x for x in recipients):
        raise InvalidNotification("the notification has no envelope recipients")
    return bucket, key, recipients


def _post(url, body, headers, timeout=10):
    request = urllib.request.Request(url, data=body, method="POST", headers=headers)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            payload = response.read()
    except urllib.error.HTTPError as exc:
        exc.close()
        raise RuntimeError(f"herald inbound answered HTTP {exc.code}") from exc
    except urllib.error.URLError as exc:
        raise RuntimeError("herald inbound could not be reached") from exc
    try:
        return json.loads(payload)
    except (json.JSONDecodeError, UnicodeDecodeError):
        return {}


def post_to_herald(raw, recipients, base_url, api_key, timeout=10):
    """API-key mode: JSON/base64 push to POST /v1/inbound."""
    payload = json.dumps({
        "raw": base64.b64encode(raw).decode("ascii"),
        "recipients": recipients,
    }).encode("utf-8")
    return _post(
        inbound_url(base_url),
        payload,
        {"Authorization": f"Bearer {api_key}", "Content-Type": "application/json"},
        timeout,
    )


def post_to_herald_push_source(raw, recipients, base_url, source_id, token, timeout=10):
    """Push-source mode: raw MIME + X-Herald-Rcpt-To to
    POST /v1/inbound-sources/{id}/push, authorized by the ins_ token.
    Herald splits the header on commas, so a quoted-comma localpart
    cannot ride this shape; use API-key mode for such addresses."""
    return _post(
        push_source_url(base_url, source_id),
        raw,
        {
            "Authorization": f"Bearer {token}",
            "Content-Type": "message/rfc822",
            "X-Herald-Rcpt-To": ", ".join(recipients),
        },
        timeout,
    )


def dispatch_push(raw, recipients, base_url, config):
    mode, source_id, credential = config
    if mode == "source":
        return post_to_herald_push_source(raw, recipients, base_url, source_id, credential)
    return post_to_herald(raw, recipients, base_url, credential)


_ADDRESS_RE = re.compile(r"[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+@[A-Za-z0-9.-]+")


def _unfolded_headers(raw):
    text = raw.decode("latin-1")
    block = re.split(r"\r\n\r\n|\n\n", text, maxsplit=1)[0]
    headers = {}
    current = None
    for line in re.split(r"\r\n|\n", block):
        if line[:1] in (" ", "\t") and current is not None:
            headers[current] = headers[current] + " " + line.strip()
            continue
        name, sep, value = line.partition(":")
        if not sep:
            current = None
            continue
        current = name.strip().lower()
        headers.setdefault(current, value.strip())
    return headers


def recipients_from_raw(raw):
    """Best-effort envelope recipients for the S3-trigger entry point, in
    order: Delivered-To, X-Original-To, then the To header. An S3 event has
    no envelope, so a recipient that arrived only as a BCC (no header)
    cannot be recovered here — use the SNS entry point for exactness."""
    headers = _unfolded_headers(raw)
    for name in ("delivered-to", "x-original-to", "to"):
        value = headers.get(name)
        if not value:
            continue
        found = []
        for address in _ADDRESS_RE.findall(value):
            if address not in found:
                found.append(address)
        if found:
            return found
    return []


def s3_references(event):
    records = event.get("Records")
    if not isinstance(records, list) or not records:
        raise InvalidNotification("the event has no records")
    for index, record in enumerate(records):
        s3 = record.get("s3") or {}
        bucket = (s3.get("bucket") or {}).get("name")
        # S3 URL-encodes the key in event notifications.
        key = urllib.parse.unquote_plus((s3.get("object") or {}).get("key") or "")
        if not bucket or not key:
            raise InvalidNotification(f"record {index} is not an S3 ObjectCreated notification")
        yield bucket, key


def lambda_handler(event, context):
    del context
    base_url = required_env("HERALD_URL")
    config = push_config()

    import boto3

    s3 = boto3.client("s3")
    pushed = []
    setup_notifications = 0
    for notification in notifications_from(event):
        if is_setup_notification(notification):
            setup_notifications += 1
            continue
        bucket, key, recipients = s3_reference(notification)
        response = s3.get_object(Bucket=bucket, Key=key)
        raw = response["Body"].read()
        accepted = dispatch_push(raw, recipients, base_url, config)
        pushed.append({"bucket": bucket, "key": key, "id": accepted.get("id")})
    return {"pushed": pushed, "setup_notifications": setup_notifications}


def s3_lambda_handler(event, context):
    """S3 ObjectCreated entry point: push each new object, deriving the
    recipients from its headers (or HERALD_FALLBACK_RECIPIENT when no
    header names one). Configure the function as the bucket's notification
    target, or point a second Lambda at this handler."""
    del context
    base_url = required_env("HERALD_URL")
    config = push_config()
    fallback = os.environ.get("HERALD_FALLBACK_RECIPIENT", "").strip()

    import boto3

    s3 = boto3.client("s3")
    pushed = []
    for bucket, key in s3_references(event):
        response = s3.get_object(Bucket=bucket, Key=key)
        raw = response["Body"].read()
        recipients = recipients_from_raw(raw)
        if not recipients and fallback:
            recipients = [fallback]
        if not recipients:
            raise InvalidNotification(
                f"no envelope recipient could be derived for s3://{bucket}/{key}; "
                "use the SNS entry point or set HERALD_FALLBACK_RECIPIENT")
        accepted = dispatch_push(raw, recipients, base_url, config)
        pushed.append({"bucket": bucket, "key": key, "id": accepted.get("id")})
    return {"pushed": pushed}
