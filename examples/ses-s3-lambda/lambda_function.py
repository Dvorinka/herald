"""Push SES inbound mail stored in S3 to herald.

The receipt rule must write the message to S3 before this function runs. The
function intentionally has no durable fallback of its own: if herald or S3
fails, the error propagates so Lambda retries and the untouched S3 object
remains available for replay.
"""

import base64
import json
import os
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


def inbound_url(base_url):
    parts = urllib.parse.urlsplit(base_url)
    loopback = parts.hostname in {"localhost", "127.0.0.1", "::1"}
    if not parts.netloc or (parts.scheme != "https" and not (parts.scheme == "http" and loopback)):
        raise ValueError("HERALD_URL must use https; plain http is only for loopback tests")
    path = parts.path.rstrip("/") + "/v1/inbound"
    return urllib.parse.urlunsplit((parts.scheme, parts.netloc, path, "", ""))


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


def post_to_herald(raw, recipients, base_url, api_key, timeout=10):
    payload = json.dumps({
        "raw": base64.b64encode(raw).decode("ascii"),
        "recipients": recipients,
    }).encode("utf-8")
    request = urllib.request.Request(
        inbound_url(base_url),
        data=payload,
        method="POST",
        headers={
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
        },
    )
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            body = response.read()
    except urllib.error.HTTPError as exc:
        exc.close()
        raise RuntimeError(f"herald inbound answered HTTP {exc.code}") from exc
    except urllib.error.URLError as exc:
        raise RuntimeError("herald inbound could not be reached") from exc
    try:
        return json.loads(body)
    except (json.JSONDecodeError, UnicodeDecodeError):
        return {}


def lambda_handler(event, context):
    del context
    base_url = required_env("HERALD_URL")
    api_key = required_env("HERALD_API_KEY")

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
        accepted = post_to_herald(raw, recipients, base_url, api_key)
        pushed.append({"bucket": bucket, "key": key, "id": accepted.get("id")})
    return {"pushed": pushed, "setup_notifications": setup_notifications}
