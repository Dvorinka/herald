import json
import sys
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from herald_sdk import HeraldClient


class Handler(BaseHTTPRequestHandler):
    seen = []

    def _handle(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else b""
        type(self).seen.append({
            "method": self.command,
            "path": self.path,
            "idem": self.headers.get("Idempotency-Key"),
            "body": body.decode(),
        })
        if self.path.endswith("/recording"):
            payload = b"AUDIO"
            self.send_response(200)
            self.send_header("Content-Type", "audio/mpeg")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            return
        payload = json.dumps({"id": "vc_1", "data": []}).encode()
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


class VoiceTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = HTTPServer(("127.0.0.1", 0), Handler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.client = HeraldClient(f"http://127.0.0.1:{cls.server.server_address[1]}", "hk_test_x")

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def setUp(self):
        Handler.seen = []

    def test_voice_resource_paths(self):
        cases = [
            (lambda: self.client.list_voice_senders(), "GET", "/v1/voice/senders"),
            (lambda: self.client.get_voice_sender("vcs_1"), "GET", "/v1/voice/senders/vcs_1"),
            (lambda: self.client.create_voice_sender({"kind": "http"}), "POST", "/v1/voice/senders"),
            (lambda: self.client.update_voice_sender("vcs_1", {"name": "N"}), "PATCH", "/v1/voice/senders/vcs_1"),
            (lambda: self.client.delete_voice_sender("vcs_1"), "DELETE", "/v1/voice/senders/vcs_1"),
            (lambda: self.client.create_voice_call({"to": "+1000", "tts_text": "hi"}, idempotency_key="vk-1"), "POST", "/v1/voice/calls"),
            (lambda: self.client.list_voice_calls({"status": "test"}), "GET", "/v1/voice/calls?status=test"),
            (lambda: self.client.get_voice_call("vc_1"), "GET", "/v1/voice/calls/vc_1"),
            (lambda: self.client.cancel_voice_call("vc_1"), "POST", "/v1/voice/calls/vc_1/cancel"),
            (lambda: self.client.list_voice_inbound({"sender_id": "vcs_1"}), "GET", "/v1/voice/inbound?sender_id=vcs_1"),
            (lambda: self.client.get_voice_inbound("vcin_1"), "GET", "/v1/voice/inbound/vcin_1"),
        ]
        for fn, method, path in cases:
            Handler.seen = []
            fn()
            self.assertEqual(len(Handler.seen), 1, path)
            seen = Handler.seen[0]
            self.assertEqual((seen["method"], seen["path"]), (method, path))
        # Idempotency key was sent on create_voice_call above.
        Handler.seen = []
        self.client.create_voice_call({"to": "+1000", "tts_text": "hi"}, idempotency_key="vk-2")
        self.assertEqual(Handler.seen[0]["idem"], "vk-2")

    def test_voice_recording_raw(self):
        Handler.seen = []
        data = self.client.get_voice_call_recording("vc_1")
        self.assertEqual(data, b"AUDIO")
        self.assertEqual(Handler.seen[0]["path"], "/v1/voice/calls/vc_1/recording")


if __name__ == "__main__":
    unittest.main()
