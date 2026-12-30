import base64
import hashlib
import hmac
import json
import sys
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from herald_sdk import HeraldClient, HeraldError, WebhookVerificationError, verify_webhook_signature


class Handler(BaseHTTPRequestHandler):
    seen = []

    def _handle(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else b""
        type(self).seen.append({
            "method": self.command,
            "path": self.path,
            "project": self.headers.get("Herald-Project"),
            "idem": self.headers.get("Idempotency-Key"),
            "auth": self.headers.get("Authorization"),
            "body": body,
        })
        if "/missing" in self.path:
            payload = json.dumps({"error": {"code": "not_found", "message": "nope", "request_id": "r1"}}).encode()
            self.send_response(404)
        elif self.path.endswith("/raw"):
            payload = b"From: a@b.co\r\n\r\nhello"
            self.send_response(200)
            self.send_header("Content-Type", "message/rfc822")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            return
        else:
            payload = json.dumps({"id": "x_1", "status": "ok", "data": [], "next_cursor": "cur_2"}).encode()
            self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    do_GET = _handle
    do_POST = _handle
    do_PATCH = _handle
    do_DELETE = _handle

    def log_message(self, *args):
        pass


def sign(secret_b64: str, msg_id: str, ts: str, body: bytes) -> str:
    key = base64.b64decode(secret_b64)
    mac = hmac.new(key, f"{msg_id}.{ts}.".encode() + body, hashlib.sha256).digest()
    return "v1," + base64.b64encode(mac).decode()


class ClientTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = HTTPServer(("127.0.0.1", 0), Handler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.base = f"http://127.0.0.1:{cls.server.server_address[1]}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def setUp(self):
        Handler.seen = []
        self.client = HeraldClient(self.base, "hk_test_x", project="acme")

    def test_send_email_headers(self):
        out = self.client.send_email(
            {"from": "a@b.co", "to": ["c@d.co"], "subject": "hi", "text": "x"},
            idempotency_key="k-1",
        )
        self.assertEqual(out["id"], "x_1")
        seen = Handler.seen[0]
        self.assertEqual(seen["method"], "POST")
        self.assertEqual(seen["path"], "/v1/emails")
        self.assertEqual(seen["project"], "acme")
        self.assertEqual(seen["idem"], "k-1")
        self.assertEqual(seen["auth"], "Bearer hk_test_x")

    def test_resource_paths(self):
        calls = [
            (lambda: self.client.cancel_email("em_1"), "POST", "/v1/emails/em_1/cancel"),
            (lambda: self.client.resend_email("em_1"), "POST", "/v1/emails/em_1/resend"),
            (lambda: self.client.batch_send([{"from": "a@b.co", "to": ["c@d.co"], "text": "x"}]), "POST", "/v1/emails/batch"),
            (lambda: self.client.list_inbound({"limit": 5}), "GET", "/v1/inbound?limit=5"),
            (lambda: self.client.reprocess_inbound("in_1"), "POST", "/v1/inbound/in_1/reprocess"),
            (lambda: self.client.create_domain({"name": "mail.acme.test"}), "POST", "/v1/domains"),
            (lambda: self.client.get_domain_records("d_1"), "GET", "/v1/domains/d_1/records"),
            (lambda: self.client.verify_domain("d_1"), "POST", "/v1/domains/d_1/verify"),
            (lambda: self.client.get_domain_health_history("d_1"), "GET", "/v1/domains/d_1/health-history"),
            (lambda: self.client.create_suppression({"reason": "blocked"}), "POST", "/v1/suppressions"),
            (lambda: self.client.delete_suppression("s_1"), "DELETE", "/v1/suppressions/s_1"),
            (lambda: self.client.list_webhooks(), "GET", "/v1/webhook-endpoints"),
            (lambda: self.client.list_webhook_deliveries("we_1"), "GET", "/v1/webhook-endpoints/we_1/deliveries"),
            (lambda: self.client.replay_webhook_delivery("wd_1"), "POST", "/v1/webhook-deliveries/wd_1/replay"),
            (lambda: self.client.list_templates(), "GET", "/v1/templates"),
            (lambda: self.client.preview_template("t_1", {"variables": {"n": "x"}}), "POST", "/v1/templates/t_1/preview"),
            (lambda: self.client.list_contacts(), "GET", "/v1/contacts"),
            (lambda: self.client.list_broadcasts(), "GET", "/v1/broadcasts"),
            (lambda: self.client.create_broadcast({}), "POST", "/v1/broadcasts"),
            (lambda: self.client.update_broadcast("b_1", {}), "PATCH", "/v1/broadcasts/b_1"),
            (lambda: self.client.preflight_broadcast("b_1"), "GET", "/v1/broadcasts/b_1/preflight"),
            (lambda: self.client.get_broadcast_insights("b_1"), "GET", "/v1/broadcasts/b_1/insights"),
            (lambda: self.client.test_broadcast("b_1", ["a@b.co"]), "POST", "/v1/broadcasts/b_1/test"),
            (lambda: self.client.start_broadcast("b_1"), "POST", "/v1/broadcasts/b_1/start"),
            (lambda: self.client.pause_broadcast("b_1"), "POST", "/v1/broadcasts/b_1/pause"),
            (lambda: self.client.resume_broadcast("b_1"), "POST", "/v1/broadcasts/b_1/resume"),
            (lambda: self.client.cancel_broadcast("b_1"), "POST", "/v1/broadcasts/b_1/cancel"),
            (lambda: self.client.get_campaign_settings(), "GET", "/v1/settings/campaigns"),
            (lambda: self.client.update_campaign_settings({}), "PATCH", "/v1/settings/campaigns"),
            (lambda: self.client.get_usage_limits(), "GET", "/v1/settings/usage-limits"),
            (lambda: self.client.update_usage_limits({}), "PATCH", "/v1/settings/usage-limits"),
            (lambda: self.client.get_retention_settings(), "GET", "/v1/settings/retention"),
            (lambda: self.client.update_retention_settings({}), "PATCH", "/v1/settings/retention"),
            (lambda: self.client.get_alert_thresholds(), "GET", "/v1/settings/alert-thresholds"),
            (lambda: self.client.update_alert_thresholds({}), "PATCH", "/v1/settings/alert-thresholds"),
            (lambda: self.client.get_stats({"range": "24h"}), "GET", "/v1/stats?range=24h"),
            (lambda: self.client.search("acme"), "GET", "/v1/search?q=acme"),
            (lambda: self.client.get_audit_log(), "GET", "/v1/audit-log"),
            (lambda: self.client.send_sms({"to": "+1000", "body": "hi"}, idempotency_key="sms-1"), "POST", "/v1/sms/messages"),
            (lambda: self.client.list_sms_inbound(), "GET", "/v1/sms/inbound"),
            (lambda: self.client.send_push({"subscription_id": "ps_1", "title": "t", "body": "b"}), "POST", "/v1/push/messages"),
            (lambda: self.client.list_push_messages(), "GET", "/v1/push/messages"),
            (lambda: self.client.list_inbound_routes(), "GET", "/v1/inbound-routes"),
            (lambda: self.client.test_inbound_route({"recipients": ["a@b.co"]}), "POST", "/v1/inbound-routes/test"),
            (lambda: self.client.list_inbound_sources(), "GET", "/v1/inbound-sources"),
            (lambda: self.client.get_inbound_source("src_1"), "GET", "/v1/inbound-sources/src_1"),
            (lambda: self.client.create_inbound_source({}), "POST", "/v1/inbound-sources"),
            (lambda: self.client.update_inbound_source("src_1", {}), "PATCH", "/v1/inbound-sources/src_1"),
            (lambda: self.client.delete_inbound_source("src_1"), "DELETE", "/v1/inbound-sources/src_1"),
            (lambda: self.client.rotate_inbound_source_token("src_1"), "POST", "/v1/inbound-sources/src_1/rotate-token"),
            (lambda: self.client.test_inbound_source("src_1"), "POST", "/v1/inbound-sources/src_1/test"),
            (lambda: self.client.get_email_attachment("em_1", 0), "GET", "/v1/emails/em_1/attachments/0"),
            (lambda: self.client.list_inbound_addresses(), "GET", "/v1/inbound-addresses"),
            (lambda: self.client.get_inbound_address("in_a_1"), "GET", "/v1/inbound-addresses/in_a_1"),
            (lambda: self.client.create_inbound_address({"domain": "in.acme.test", "expires_in": 3600}), "POST", "/v1/inbound-addresses"),
            (lambda: self.client.delete_inbound_address("in_a_1"), "DELETE", "/v1/inbound-addresses/in_a_1"),
        ]
        for fn, method, path in calls:
            Handler.seen = []
            fn()
            self.assertEqual(len(Handler.seen), 1, path)
            seen = Handler.seen[0]
            self.assertEqual((seen["method"], seen["path"]), (method, path))

    def test_cross_origin_redirect_rejected_and_auth_not_forwarded(self):
        seen_target = []

        class Target(BaseHTTPRequestHandler):
            def do_GET(self):
                seen_target.append(self.headers.get("Authorization"))
                payload = b'{"id":"leaked"}'
                self.send_response(200)
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def log_message(self, *args):
                pass

        target2 = HTTPServer(("127.0.0.1", 0), Target)
        threading.Thread(target=target2.serve_forever, daemon=True).start()
        target2_port = target2.server_address[1]

        class Redir(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(302)
                self.send_header("Location", f"http://127.0.0.1:{target2_port}/v1/emails")
                self.end_headers()

            def log_message(self, *args):
                pass

        redir = HTTPServer(("127.0.0.1", 0), Redir)
        threading.Thread(target=redir.serve_forever, daemon=True).start()
        try:
            client = HeraldClient(f"http://127.0.0.1:{redir.server_address[1]}", "hk_test_secret")
            with self.assertRaises(Exception) as cm:
                client.get_email("em_1")
            self.assertIn("redirect", str(cm.exception).lower())
            self.assertEqual(seen_target, [])
            # HTTPS -> HTTP downgrade is also rejected by the handler directly.
            from herald_sdk.client import _NoCrossOriginRedirectHandler
            import urllib.request

            handler = _NoCrossOriginRedirectHandler()
            req = urllib.request.Request("https://example.com/v1/emails")
            with self.assertRaises(Exception):
                handler.redirect_request(req, None, 302, "Found", {}, "http://example.com/v1/emails")
            # Cross-origin (different host) also rejected.
            with self.assertRaises(Exception):
                handler.redirect_request(
                    urllib.request.Request("https://example.com/v1/emails"),
                    None, 302, "Found", {}, "https://evil.test/v1/emails",
                )
        finally:
            redir.shutdown(); redir.server_close(); target2.shutdown(); target2.server_close()

    def test_same_origin_redirect_preserves_authorization(self):
        seen_auth = []

        class SameOriginRedir(BaseHTTPRequestHandler):
            def do_GET(self):
                if self.path == "/v1/emails/em_1":
                    self.send_response(307)
                    self.send_header("Location", "/v1/emails/redirected")
                    self.end_headers()
                    return
                if self.path == "/v1/emails/redirected":
                    auth = self.headers.get("Authorization")
                    seen_auth.append(auth)
                    if auth != "Bearer hk_test_secret":
                        self.send_response(401)
                        self.end_headers()
                        return
                    payload = b'{"id":"em_1","ok":true}'
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(payload)))
                    self.end_headers()
                    self.wfile.write(payload)
                    return
                self.send_response(404)
                self.end_headers()

            def log_message(self, *args):
                pass

        srv = HTTPServer(("127.0.0.1", 0), SameOriginRedir)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        try:
            client = HeraldClient(f"http://127.0.0.1:{srv.server_address[1]}", "hk_test_secret")
            res = client.get_email("em_1")
            self.assertEqual(res, {"id": "em_1", "ok": True})
            self.assertEqual(seen_auth, ["Bearer hk_test_secret"])
        finally:
            srv.shutdown(); srv.server_close()

    def test_raw_and_error(self):
        self.assertEqual(self.client.get_inbound_raw("in_1"), b"From: a@b.co\r\n\r\nhello")
        with self.assertRaises(HeraldError) as cm:
            self.client.get_email("missing")
        self.assertEqual(cm.exception.code, "not_found")
        self.assertEqual(cm.exception.status, 404)

    def test_inbound_domain_and_webhook_parity_paths(self):
        calls = [
            (lambda: self.client.get_inbound_attachment("in_1", "1.2"), "GET", "/v1/inbound/in_1/attachments/1.2"),
            (lambda: self.client.update_domain("dom_1", {"mta_sts_mode": "testing"}), "PATCH", "/v1/domains/dom_1"),
            (lambda: self.client.delete_domain("dom_1"), "DELETE", "/v1/domains/dom_1"),
            (lambda: self.client.update_webhook("we_1", {"description": "prod"}), "PATCH", "/v1/webhook-endpoints/we_1"),
            (lambda: self.client.rotate_webhook_secret("we_1"), "POST", "/v1/webhook-endpoints/we_1/rotate-secret"),
        ]
        for fn, method, path in calls:
            Handler.seen = []
            fn()
            self.assertEqual(len(Handler.seen), 1)
            self.assertEqual(Handler.seen[0]["method"], method)
            self.assertEqual(Handler.seen[0]["path"], path)


class WebhookTests(unittest.TestCase):
    secret = "whsec_" + base64.b64encode(b"01234567890123456789012345678901").decode()
    other = "whsec_" + base64.b64encode(b"abcdefghijklmnopqrstuvwxyzabcdef").decode()

    def test_valid_rotated_tampered_expired(self):
        body = b'{"type":"email.sent"}'
        ts = str(int(time.time()))
        good = sign(self.secret[6:], "msg_1", ts, body)
        verify_webhook_signature(self.secret, "msg_1", ts, body, good)
        rotated = sign(self.other[6:], "msg_1", ts, body) + " " + good
        verify_webhook_signature(self.secret, "msg_1", ts, body, rotated)
        with self.assertRaises(WebhookVerificationError):
            verify_webhook_signature(self.secret, "msg_1", ts, b"tampered", good)
        with self.assertRaises(WebhookVerificationError):
            verify_webhook_signature(self.other, "msg_1", ts, body, good)
        old = str(int(time.time()) - 3600)
        with self.assertRaises(WebhookVerificationError):
            verify_webhook_signature(self.secret, "msg_1", old, body, sign(self.secret[6:], "msg_1", old, body), tolerance=300)

    def test_empty_whsec_prefix_rejected(self):
        ts = str(int(time.time()))
        for secret in ("", "whsec_"):
            with self.assertRaises(WebhookVerificationError):
                verify_webhook_signature(secret, "msg_1", ts, b"{}", "v1,AAAA")


if __name__ == "__main__":
    unittest.main()
