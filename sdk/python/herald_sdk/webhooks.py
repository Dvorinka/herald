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


WEBHOOK_PQ_PUBLIC_KEY_PREFIX = "hmldsa65pk_"
WEBHOOK_PQ_CONTEXT = b"herald-webhook-v1"
_MLDSA65_PUBLIC_KEY_LEN = 1952
_MLDSA65_SIG_LEN = 3309


def parse_webhook_pq_public_key(encoded: str) -> tuple[bytes, str]:
    """Decode an ``hmldsa65pk_`` public key and return ``(raw_bytes, key_id)``."""
    text = (encoded or "").strip()
    if not text.startswith(WEBHOOK_PQ_PUBLIC_KEY_PREFIX):
        raise WebhookVerificationError("ML-DSA-65 public key must start with hmldsa65pk_")
    raw_b64 = text[len(WEBHOOK_PQ_PUBLIC_KEY_PREFIX):]
    if not raw_b64:
        raise WebhookVerificationError("empty ML-DSA-65 public key")
    try:
        pub = base64.urlsafe_b64decode(raw_b64 + "=" * (-len(raw_b64) % 4))
    except Exception as exc:
        raise WebhookVerificationError("invalid ML-DSA-65 public key encoding") from exc
    if len(pub) != _MLDSA65_PUBLIC_KEY_LEN:
        raise WebhookVerificationError(
            f"invalid ML-DSA-65 public key length: got {len(pub)}, want {_MLDSA65_PUBLIC_KEY_LEN}"
        )
    key_id = hashlib.sha256(pub).digest()[:8].hex()
    return pub, key_id


def webhook_pq_signing_input(msg_id: str, timestamp: str, body: bytes) -> bytes:
    """Return the signed bytes covered by ``webhook-signature-pq``."""
    return f"{msg_id}.{timestamp}.".encode() + body


def verify_webhook_pq_signature(
    public_key: str,
    msg_id: str,
    timestamp: str,
    body: bytes,
    pq_signature_header: str,
    *,
    tolerance: float = 300,
    key_id_header: str | None = None,
    verifier=None,
) -> None:
    """Verify an ML-DSA-65 webhook signature using a pluggable ``verifier``.

    ``verifier(pub_bytes, message_bytes, sig_bytes, context_bytes) -> bool``
    must be supplied because the Python stdlib has no ML-DSA-65 primitive.
    The function fails closed when ``verifier`` is None.
    """
    pub_bytes, key_id = parse_webhook_pq_public_key(public_key)
    if key_id_header and key_id_header.strip() and key_id_header.strip() != key_id:
        raise WebhookVerificationError("webhook PQ key id mismatch")
    try:
        ts = int(timestamp)
    except (TypeError, ValueError) as exc:
        raise WebhookVerificationError(f"invalid webhook timestamp {timestamp!r}") from exc
    tol = 300 if tolerance is None or tolerance <= 0 else tolerance
    if abs(time.time() - ts) > tol:
        raise WebhookVerificationError("webhook timestamp outside tolerance")
    if not pq_signature_header:
        raise WebhookVerificationError("missing webhook-signature-pq header")
    signed = webhook_pq_signing_input(msg_id, timestamp, body)
    parsed_sigs: list[bytes] = []
    for part in pq_signature_header.split():
        if not part.startswith("mldsa65,"):
            continue
        sig_b64 = part[len("mldsa65,"):]
        try:
            sig = base64.b64decode(sig_b64, validate=True)
        except Exception:
            try:
                sig = base64.b64decode(sig_b64 + "=" * (-len(sig_b64) % 4))
            except Exception:
                continue
        if len(sig) == _MLDSA65_SIG_LEN:
            parsed_sigs.append(sig)
    if not parsed_sigs:
        raise WebhookVerificationError("no valid ML-DSA-65 signature entry in header")
    if verifier is None:
        raise WebhookVerificationError(
            "no ML-DSA-65 verifier supplied; pass verifier(pub_bytes, msg, sig, context) -> bool"
        )
    for sig in parsed_sigs:
        if bool(verifier(pub_bytes, signed, sig, WEBHOOK_PQ_CONTEXT)):
            return
    raise WebhookVerificationError("webhook PQ signature mismatch")


def verify_webhook_dual_signature(
    secret: str,
    public_key: str,
    msg_id: str,
    timestamp: str,
    body: bytes,
    signature_header: str,
    pq_signature_header: str,
    *,
    tolerance: float = 300,
    key_id_header: str | None = None,
    verifier=None,
) -> None:
    """Verify both Standard Webhooks HMAC-SHA256 and ML-DSA-65 signatures."""
    verify_webhook_signature(secret, msg_id, timestamp, body, signature_header, tolerance=tolerance)
    verify_webhook_pq_signature(
        public_key,
        msg_id,
        timestamp,
        body,
        pq_signature_header,
        tolerance=tolerance,
        key_id_header=key_id_header,
        verifier=verifier,
    )
