"""Standard Webhooks verification (clean-room, stdlib only).

Signed content is ``{msg_id}.{timestamp}.{body}``; the signature header
holds one or more ``v1,<base64 HMAC-SHA256>`` entries separated by spaces
(multiple entries appear during secret rotation; any match passes).
"""

from __future__ import annotations

import base64
import hashlib
import hmac
import time


class WebhookVerificationError(ValueError):
    """Raised when a webhook signature or timestamp does not verify."""


def _key(secret: str) -> bytes:
    if secret.startswith("whsec_"):
        encoded = secret[len("whsec_"):]
        if not encoded:
            raise WebhookVerificationError("empty webhook secret")
        try:
            key = base64.b64decode(encoded, validate=True)
        except Exception as exc:
            try:
                key = base64.b64decode(encoded + "=" * (-len(encoded) % 4))
            except Exception:
                raise WebhookVerificationError("invalid webhook secret encoding") from exc
        if not key:
            raise WebhookVerificationError("empty webhook secret")
        return key
    if not secret:
        raise WebhookVerificationError("empty webhook secret")
    return secret.encode()


def verify_webhook_signature(
    secret: str,
    msg_id: str,
    timestamp: str,
    body: bytes,
    signature_header: str,
    tolerance: float = 300,
) -> None:
    """Verify a delivery; raise WebhookVerificationError on failure.

    ``tolerance`` is in seconds (default 5 minutes, the Standard Webhooks
    recommendation); ``0`` or negative disables the freshness check is
    NOT supported - pass a large value to effectively disable it.
    """
    key = _key(secret)
    try:
        ts = int(timestamp)
    except (TypeError, ValueError) as exc:
        raise WebhookVerificationError(f"invalid webhook timestamp {timestamp!r}") from exc
    tol = 300 if tolerance is None or tolerance <= 0 else tolerance
    if abs(time.time() - ts) > tol:
        raise WebhookVerificationError("webhook timestamp outside tolerance")
    signed = f"{msg_id}.{timestamp}.".encode() + body
    expected = hmac.new(key, signed, hashlib.sha256).digest()
    for part in signature_header.split():
        if not part.startswith("v1,"):
            continue
        sig_b64 = part[3:]
        try:
            got = base64.b64decode(sig_b64, validate=True)
        except Exception:
            try:
                got = base64.b64decode(sig_b64 + "=" * (-len(sig_b64) % 4))
            except Exception:
                continue
        if hmac.compare_digest(got, expected):
            return
    raise WebhookVerificationError("webhook signature mismatch")
