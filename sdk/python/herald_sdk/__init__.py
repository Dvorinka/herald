"""herald-sdk: clean-room Python client for the herald API (stdlib only)."""

from .client import HeraldClient, HeraldError
from .webhooks import WebhookVerificationError, verify_webhook_signature

__all__ = ["HeraldClient", "HeraldError", "WebhookVerificationError", "verify_webhook_signature"]
__version__ = "0.1.0"
