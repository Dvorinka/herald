"""Clean-room Python client for the herald API (api/openapi.yaml).

Stdlib only: urllib.request for transport, json for bodies. Every method
maps to a /v1 operation verified against the spec.
"""

from __future__ import annotations

import json
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from typing import Any


class HeraldError(Exception):
    """The spec's error shape: {"error":{"code","message","request_id"}}."""

    def __init__(self, status: int, code: str, message: str, request_id: str = ""):
        super().__init__(f"herald: {message} ({code}) status={status} request_id={request_id}")
        self.status = status
        self.code = code
        self.message = message
        self.request_id = request_id


class _NoCrossOriginRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Reject redirects that change origin or downgrade https -> http.

    The Authorization header is installed as an *unredirected* header, so
    urllib already drops it on redirect; this handler additionally refuses
    to follow a redirect to a different (scheme, hostname, port) at all, so
    a compromised or misbehaving endpoint can never bounce the request
    (and its body, e.g. a send payload) to a third party.
    """

    def redirect_request(self, req, fp, code, msg, headers, newurl):  # noqa: N802 - stdlib name
        old = urllib.parse.urlparse(req.full_url)
        new = urllib.parse.urlparse(urllib.parse.urljoin(req.full_url, newurl))
        if new.scheme not in ("http", "https"):
            raise HeraldError(0, "redirect_invalid_scheme", f"refusing redirect to {newurl}")
        old_port = old.port or (443 if old.scheme == "https" else 80)
        new_port = new.port or (443 if new.scheme == "https" else 80)
        if old.scheme == "https" and new.scheme == "http":
            raise HeraldError(0, "redirect_downgrade", f"refusing https -> http redirect to {newurl}")
        if (old.scheme, old.hostname, old_port) != (new.scheme, new.hostname, new_port):
            raise HeraldError(0, "redirect_cross_origin", f"refusing cross-origin redirect to {newurl}")
        redirected = super().redirect_request(req, fp, code, msg, headers, newurl)
        if redirected is not None:
            auth = req.unredirected_hdrs.get("Authorization")
            if auth:
                redirected.add_unredirected_header("Authorization", auth)
        return redirected


@dataclass
class HeraldClient:
    base_url: str
    api_key: str
    project: str = ""
    timeout: float = 30.0
    _opener: Any = field(default=None, repr=False)

    def __post_init__(self) -> None:
        self.base_url = self.base_url.rstrip("/")

    # -- transport ------------------------------------------------------
    def _request(
        self,
        method: str,
        path: str,
        body: Any = None,
        params: dict[str, Any] | None = None,
        idempotency_key: str = "",
        raw: bool = False,
    ) -> Any:
        url = self.base_url + path
        if params:
            url += "?" + urllib.parse.urlencode({k: v for k, v in params.items() if v is not None})
        data = json.dumps(body).encode() if body is not None else None
        req = urllib.request.Request(url, data=data, method=method)
        # Unredirected: urllib strips this on any redirect, same-origin or
        # not, so the key can never leak to a redirect target.
        req.add_unredirected_header("Authorization", f"Bearer {self.api_key}")
        if self.project:
            req.add_header("Herald-Project", self.project)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        if idempotency_key:
            req.add_header("Idempotency-Key", idempotency_key)
        if self._opener is not None:
            opener = self._opener
        else:
            opener = urllib.request.build_opener(_NoCrossOriginRedirectHandler()).open
        try:
            with opener(req, timeout=self.timeout) as resp:
                payload = resp.read()
        except urllib.error.HTTPError as exc:
            with exc:
                payload = exc.read()
            code, message, request_id = "unknown", payload.decode("utf-8", "replace").strip(), ""
            try:
                err = json.loads(payload).get("error", {})
                code = err.get("code", code)
                message = err.get("message", message)
                request_id = err.get("request_id", "")
            except Exception:
                pass
            raise HeraldError(exc.code, code, message, request_id) from exc
        if raw:
            return payload
        if not payload:
            return {}
        return json.loads(payload)

    # -- emails ---------------------------------------------------------
    def send_email(self, req: dict, idempotency_key: str = "") -> dict:
        return self._request("POST", "/v1/emails", req, idempotency_key=idempotency_key)

    def get_email(self, email_id: str) -> dict:
        return self._request("GET", f"/v1/emails/{urllib.parse.quote(email_id, safe='')}")

    def list_emails(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/emails", params=params)

    def batch_send(self, emails: list) -> dict:
        return self._request("POST", "/v1/emails/batch", {"emails": emails})

    def cancel_email(self, email_id: str) -> dict:
        return self._request("POST", f"/v1/emails/{urllib.parse.quote(email_id, safe='')}/cancel")

    def resend_email(self, email_id: str) -> dict:
        return self._request("POST", f"/v1/emails/{urllib.parse.quote(email_id, safe='')}/resend")

    # -- inbound --------------------------------------------------------
    def list_inbound(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/inbound", params=params)

    def get_inbound(self, inbound_id: str) -> dict:
        return self._request("GET", f"/v1/inbound/{urllib.parse.quote(inbound_id, safe='')}")

    def get_inbound_raw(self, inbound_id: str) -> bytes:
        return self._request("GET", f"/v1/inbound/{urllib.parse.quote(inbound_id, safe='')}/raw", raw=True)

    def get_inbound_attachment(self, inbound_id: str, part: str) -> bytes:
        return self._request(
            "GET",
            f"/v1/inbound/{urllib.parse.quote(inbound_id, safe='')}/attachments/{urllib.parse.quote(part, safe='')}",
            raw=True,
        )

    def reprocess_inbound(self, inbound_id: str) -> dict:
        return self._request("POST", f"/v1/inbound/{urllib.parse.quote(inbound_id, safe='')}/reprocess")

    def list_inbound_routes(self) -> dict:
        return self._request("GET", "/v1/inbound-routes")

    def test_inbound_route(self, req: dict) -> dict:
        return self._request("POST", "/v1/inbound-routes/test", req)

    def list_inbound_sources(self) -> dict:
        return self._request("GET", "/v1/inbound-sources")

    def get_inbound_source(self, source_id: str) -> dict:
        return self._request("GET", f"/v1/inbound-sources/{urllib.parse.quote(source_id, safe='')}")

    def create_inbound_source(self, req: dict) -> dict:
        return self._request("POST", "/v1/inbound-sources", req)

    def update_inbound_source(self, source_id: str, req: dict) -> dict:
        return self._request("PATCH", f"/v1/inbound-sources/{urllib.parse.quote(source_id, safe='')}", req)

    def delete_inbound_source(self, source_id: str) -> dict:
        return self._request("DELETE", f"/v1/inbound-sources/{urllib.parse.quote(source_id, safe='')}")

    def rotate_inbound_source_token(self, source_id: str) -> dict:
        return self._request("POST", f"/v1/inbound-sources/{urllib.parse.quote(source_id, safe='')}/rotate-token")

    def test_inbound_source(self, source_id: str) -> dict:
        """Probe an SES inbound source's S3 bucket access."""
        return self._request("POST", f"/v1/inbound-sources/{urllib.parse.quote(source_id, safe='')}/test")

    def get_email_attachment(self, email_id: str, index: int) -> bytes:
        return self._request("GET", f"/v1/emails/{urllib.parse.quote(email_id, safe='')}/attachments/{index}", raw=True)

    # -- inbound addresses ------------------------------------------------
    def list_inbound_addresses(self) -> dict:
        return self._request("GET", "/v1/inbound-addresses")

    def get_inbound_address(self, address_id: str) -> dict:
        return self._request("GET", f"/v1/inbound-addresses/{urllib.parse.quote(address_id, safe='')}")

    def create_inbound_address(self, req: dict) -> dict:
        return self._request("POST", "/v1/inbound-addresses", req)

    def delete_inbound_address(self, address_id: str) -> dict:
        return self._request("DELETE", f"/v1/inbound-addresses/{urllib.parse.quote(address_id, safe='')}")

    # -- domains ----------------------------------------------------------
    def list_domains(self) -> dict:
        return self._request("GET", "/v1/domains")

    def create_domain(self, req: dict) -> dict:
        return self._request("POST", "/v1/domains", req)

    def update_domain(self, domain_id: str, req: dict) -> dict:
        return self._request("PATCH", f"/v1/domains/{urllib.parse.quote(domain_id, safe='')}", req)

    def delete_domain(self, domain_id: str) -> dict:
        return self._request("DELETE", f"/v1/domains/{urllib.parse.quote(domain_id, safe='')}")

    def get_domain_records(self, domain_id: str) -> dict:
        return self._request("GET", f"/v1/domains/{urllib.parse.quote(domain_id, safe='')}/records")

    def verify_domain(self, domain_id: str) -> dict:
        return self._request("POST", f"/v1/domains/{urllib.parse.quote(domain_id, safe='')}/verify")

    def get_domain_health_history(self, domain_id: str, params: dict | None = None) -> dict:
        return self._request(
            "GET", f"/v1/domains/{urllib.parse.quote(domain_id, safe='')}/health-history", params=params
        )

    # -- suppressions -----------------------------------------------------
    def list_suppressions(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/suppressions", params=params)

    def create_suppression(self, req: dict) -> dict:
        return self._request("POST", "/v1/suppressions", req)

    def delete_suppression(self, suppression_id: str) -> dict:
        return self._request("DELETE", f"/v1/suppressions/{urllib.parse.quote(suppression_id, safe='')}")

    # -- webhooks ---------------------------------------------------------
    def list_webhooks(self) -> dict:
        return self._request("GET", "/v1/webhook-endpoints")

    def create_webhook(self, req: dict) -> dict:
        return self._request("POST", "/v1/webhook-endpoints", req)

    def update_webhook(self, webhook_id: str, req: dict) -> dict:
        return self._request("PATCH", f"/v1/webhook-endpoints/{urllib.parse.quote(webhook_id, safe='')}", req)

    def rotate_webhook_secret(self, webhook_id: str) -> dict:
        return self._request("POST", f"/v1/webhook-endpoints/{urllib.parse.quote(webhook_id, safe='')}/rotate-secret")

    def delete_webhook(self, webhook_id: str) -> dict:
        return self._request("DELETE", f"/v1/webhook-endpoints/{urllib.parse.quote(webhook_id, safe='')}")

    def list_webhook_deliveries(self, endpoint_id: str, params: dict | None = None) -> dict:
        return self._request(
            "GET", f"/v1/webhook-endpoints/{urllib.parse.quote(endpoint_id, safe='')}/deliveries", params=params
        )

    def replay_webhook_delivery(self, delivery_id: str) -> dict:
        return self._request("POST", f"/v1/webhook-deliveries/{urllib.parse.quote(delivery_id, safe='')}/replay")

    # -- templates --------------------------------------------------------
    def list_templates(self) -> dict:
        return self._request("GET", "/v1/templates")

    def create_template(self, req: dict) -> dict:
        return self._request("POST", "/v1/templates", req)

    def preview_template(self, template_id: str, req: dict | None = None) -> dict:
        return self._request(
            "POST", f"/v1/templates/{urllib.parse.quote(template_id, safe='')}/preview", req or {}
        )

    # -- audience ---------------------------------------------------------
    def list_contacts(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/contacts", params=params)

    def create_contact(self, req: dict) -> dict:
        return self._request("POST", "/v1/contacts", req)

    def delete_contact(self, contact_id: str) -> dict:
        return self._request("DELETE", f"/v1/contacts/{urllib.parse.quote(contact_id, safe='')}")

    def list_broadcasts(self) -> dict:
        return self._request("GET", "/v1/broadcasts")

    def get_broadcast(self, broadcast_id: str) -> dict:
        return self._request("GET", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}")

    def create_broadcast(self, req: dict) -> dict:
        return self._request("POST", "/v1/broadcasts", req)

    def update_broadcast(self, broadcast_id: str, req: dict) -> dict:
        """Change a broadcast that has not started; None clears an optional field."""
        return self._request("PATCH", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}", req)

    def preflight_broadcast(self, broadcast_id: str) -> dict:
        """Who it would reach and every campaign check. Sends nothing."""
        return self._request("GET", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/preflight")

    def get_broadcast_insights(self, broadcast_id: str) -> dict:
        return self._request("GET", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/insights")

    def test_broadcast(self, broadcast_id: str, to: list[str]) -> dict:
        """Send the rendered broadcast to these addresses only."""
        return self._request("POST", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/test", {"to": to})

    def start_broadcast(self, broadcast_id: str) -> dict:
        return self._request("POST", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/start", {})

    def pause_broadcast(self, broadcast_id: str) -> dict:
        return self._request("POST", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/pause", {})

    def resume_broadcast(self, broadcast_id: str) -> dict:
        return self._request("POST", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/resume", {})

    def cancel_broadcast(self, broadcast_id: str) -> dict:
        return self._request("POST", f"/v1/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/cancel", {})

    # -- stats / search / audit / providers -------------------------------
    def get_retention_settings(self) -> dict:
        return self._request("GET", "/v1/settings/retention")

    def update_retention_settings(self, req: dict) -> dict:
        return self._request("PATCH", "/v1/settings/retention", req)

    def get_alert_thresholds(self) -> dict:
        return self._request("GET", "/v1/settings/alert-thresholds")

    def update_alert_thresholds(self, req: dict) -> dict:
        return self._request("PATCH", "/v1/settings/alert-thresholds", req)

    def get_campaign_settings(self) -> dict:
        return self._request("GET", "/v1/settings/campaigns")

    def update_campaign_settings(self, req: dict) -> dict:
        return self._request("PATCH", "/v1/settings/campaigns", req)

    def get_usage_limits(self) -> dict:
        return self._request("GET", "/v1/settings/usage-limits")

    def update_usage_limits(self, req: dict) -> dict:
        return self._request("PATCH", "/v1/settings/usage-limits", req)

    def get_stats(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/stats", params=params)

    def search(self, q: str) -> dict:
        return self._request("GET", "/v1/search", params={"q": q})

    def get_audit_log(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/audit-log", params=params)

    def list_providers(self) -> dict:
        return self._request("GET", "/v1/providers")

    def list_events(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/events", params=params)

    # -- sms & push ---------------------------------------------------------
    def send_sms(self, req: dict, idempotency_key: str = "") -> dict:
        return self._request("POST", "/v1/sms/messages", req, idempotency_key=idempotency_key)

    def list_sms(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/sms/messages", params=params)

    def list_sms_inbound(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/sms/inbound", params=params)

    def send_sms_batch(self, messages: list[dict]) -> dict:
        return self._request("POST", "/v1/sms/batch", {"messages": messages})

    def lookup_sms_number(self, number: str, sender_id: str = "") -> dict:
        body = {"number": number}
        if sender_id:
            body["sender_id"] = sender_id
        return self._request("POST", "/v1/sms/lookup", body)

    def list_sms_templates(self) -> dict:
        return self._request("GET", "/v1/sms/templates")

    def create_sms_template(self, name: str, body: str) -> dict:
        return self._request("POST", "/v1/sms/templates", {"name": name, "body": body})

    def get_sms_template(self, template_id: str) -> dict:
        return self._request("GET", f"/v1/sms/templates/{urllib.parse.quote(template_id, safe='')}")

    def update_sms_template(self, template_id: str, patch: dict) -> dict:
        return self._request("PATCH", f"/v1/sms/templates/{urllib.parse.quote(template_id, safe='')}", patch)

    def delete_sms_template(self, template_id: str) -> None:
        self._request("DELETE", f"/v1/sms/templates/{urllib.parse.quote(template_id, safe='')}")

    def list_sms_template_versions(self, template_id: str) -> dict:
        return self._request("GET", f"/v1/sms/templates/{urllib.parse.quote(template_id, safe='')}/versions")

    def preview_sms_template(self, template_id: str, variables: dict | None = None, version: int = 0) -> dict:
        body: dict = {"variables": variables or {}}
        if version:
            body["version"] = version
        return self._request("POST", f"/v1/sms/templates/{urllib.parse.quote(template_id, safe='')}/preview", body)

    def list_sms_broadcasts(self) -> dict:
        return self._request("GET", "/v1/sms/broadcasts")

    def create_sms_broadcast(self, req: dict) -> dict:
        return self._request("POST", "/v1/sms/broadcasts", req)

    def get_sms_broadcast(self, broadcast_id: str) -> dict:
        return self._request("GET", f"/v1/sms/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}")

    def send_sms_broadcast(self, broadcast_id: str) -> dict:
        return self._request("POST", f"/v1/sms/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/send", {})

    def cancel_sms_broadcast(self, broadcast_id: str) -> dict:
        return self._request("POST", f"/v1/sms/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}/cancel", {})

    def delete_sms_broadcast(self, broadcast_id: str) -> None:
        self._request("DELETE", f"/v1/sms/broadcasts/{urllib.parse.quote(broadcast_id, safe='')}")

    def get_instance_posture(self) -> dict:
        return self._request("GET", "/v1/instance/posture")

    def send_push(self, req: dict, idempotency_key: str = "") -> dict:
        return self._request("POST", "/v1/push/messages", req, idempotency_key=idempotency_key)

    def list_push_messages(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/push/messages", params=params)

    # Rationales kept as aliases mirroring sibling SDKs' naming.
    list_push = list_push_messages

    # --- Verifications (OTP) ---

    def create_verification(self, req: dict, idempotency_key: str = "") -> dict:
        return self._request("POST", "/v1/verifications", req, idempotency_key=idempotency_key)

    def list_verifications(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/verifications", params=params)

    def get_verification(self, verification_id: str) -> dict:
        return self._request("GET", f"/v1/verifications/{urllib.parse.quote(verification_id, safe='')}")

    def check_verification(self, verification_id: str, code: str) -> dict:
        return self._request("POST", f"/v1/verifications/{urllib.parse.quote(verification_id, safe='')}/check", {"code": code})

    def cancel_verification(self, verification_id: str) -> dict:
        return self._request("POST", f"/v1/verifications/{urllib.parse.quote(verification_id, safe='')}/cancel", {})

    # --- Voice calls ---

    def list_voice_senders(self) -> dict:
        return self._request("GET", "/v1/voice/senders")

    def get_voice_sender(self, sender_id: str) -> dict:
        return self._request("GET", f"/v1/voice/senders/{urllib.parse.quote(sender_id, safe='')}")

    def create_voice_sender(self, req: dict) -> dict:
        return self._request("POST", "/v1/voice/senders", req)

    def update_voice_sender(self, sender_id: str, patch: dict) -> dict:
        return self._request("PATCH", f"/v1/voice/senders/{urllib.parse.quote(sender_id, safe='')}", patch)

    def delete_voice_sender(self, sender_id: str) -> None:
        self._request("DELETE", f"/v1/voice/senders/{urllib.parse.quote(sender_id, safe='')}")

    def create_voice_call(self, req: dict, idempotency_key: str = "") -> dict:
        return self._request("POST", "/v1/voice/calls", req, idempotency_key=idempotency_key)

    def list_voice_calls(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/voice/calls", params=params)

    def get_voice_call(self, call_id: str) -> dict:
        return self._request("GET", f"/v1/voice/calls/{urllib.parse.quote(call_id, safe='')}")

    def cancel_voice_call(self, call_id: str) -> dict:
        return self._request("POST", f"/v1/voice/calls/{urllib.parse.quote(call_id, safe='')}/cancel", {})

    def get_voice_call_recording(self, call_id: str) -> bytes:
        return self._request("GET", f"/v1/voice/calls/{urllib.parse.quote(call_id, safe='')}/recording", raw=True)

    def list_voice_inbound(self, params: dict | None = None) -> dict:
        return self._request("GET", "/v1/voice/inbound", params=params)

    def get_voice_inbound(self, inbound_id: str) -> dict:
        return self._request("GET", f"/v1/voice/inbound/{urllib.parse.quote(inbound_id, safe='')}")

    # --- Security & instance settings & SMS conversations ---

    def get_security_settings(self) -> dict:
        return self._request("GET", "/v1/settings/security")

    def update_security_settings(self, req: dict) -> dict:
        return self._request("PATCH", "/v1/settings/security", req)

    def list_instance_settings(self) -> dict:
        return self._request("GET", "/v1/settings/instance")

    def update_instance_setting(self, key: str, value: str, dry_run: bool = False) -> dict:
        body: dict = {"values": {key: value}}
        if dry_run:
            body["dry_run"] = True
        return self._request("PATCH", "/v1/settings/instance", body)

    def mark_sms_conversation_read(self, number: str) -> dict:
        return self._request("POST", f"/v1/sms/conversations/{urllib.parse.quote(number, safe='')}/read", {})
