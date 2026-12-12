import base64
import http.server
import io
import json
import os
import sys
import threading
import types
import unittest
import urllib.error
import urllib.request

import lambda_function


TEST_API_KEY = "test-inbound-key"


class LambdaFunctionTest(unittest.TestCase):
    def test_inbound_url_keeps_base_path(self):
        self.assertEqual(
            lambda_function.inbound_url("https://mail.example.test/herald/"),
            "https://mail.example.test/herald/v1/inbound",
        )

    def test_inbound_url_refuses_plain_http_off_loopback(self):
        with self.assertRaises(ValueError):
            lambda_function.inbound_url("http://mail.example.test")

    def test_s3_reference_uses_envelope_recipients_and_exact_object_key(self):
        notification = {
            "notificationType": "Received",
            "mail": {"destination": ["inbound@example.com"], "messageId": "ses-message"},
            "receipt": {
                "recipients": ["inbound@example.com", "archive@example.com"],
                "action": {
                    "type": "S3",
                    "bucketName": "mail-bucket",
                    "objectKeyPrefix": "inbound",
                    "objectKey": "inbound/ses-message",
                }
            },
        }
        self.assertEqual(
            lambda_function.s3_reference(notification),
            ("mail-bucket", "inbound/ses-message", ["inbound@example.com", "archive@example.com"]),
        )

    def test_s3_reference_rejects_notifications_without_durable_s3_storage(self):
        with self.assertRaises(lambda_function.InvalidNotification):
            lambda_function.s3_reference({"notificationType": "Received", "mail": {}, "receipt": {"action": {"type": "SNS"}}})

    def test_notifications_unwrap_sns_and_recognize_setup_notification(self):
        inner = {"notificationType": "Received", "mail": {"messageId": "AMAZON_SES_SETUP_NOTIFICATION"}}
        event = {"Records": [{"Sns": {"Message": json.dumps(inner)}}]}
        notifications = list(lambda_function.notifications_from(event))
        self.assertEqual(notifications, [inner])
        self.assertTrue(lambda_function.is_setup_notification(notifications[0]))

    def test_post_to_herald_sends_byte_identical_raw_and_envelope(self):
        raw = b"From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: SES\r\n\r\nbody \x01\r\n"
        recipients = ["inbound@example.com", "archive@example.com", "\"quoted,name\"@example.com"]
        seen = {}

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers["Content-Length"])
                payload = json.loads(self.rfile.read(length))
                seen["path"] = self.path
                seen["authorization"] = self.headers["Authorization"]
                seen["content_type"] = self.headers["Content-Type"]
                seen["recipient_header"] = self.headers.get("X-Herald-Rcpt-To")
                seen["recipients"] = payload["recipients"]
                seen["body"] = base64.b64decode(payload["raw"])
                body = json.dumps({"id": "in_test"}).encode()
                self.send_response(202)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, format, *args):
                pass

        server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            result = lambda_function.post_to_herald(
                raw,
                recipients,
                f"http://127.0.0.1:{server.server_port}",
                TEST_API_KEY,
            )
        finally:
            server.shutdown()
            server.server_close()
            thread.join()
        self.assertEqual(result, {"id": "in_test"})
        self.assertEqual(seen["path"], "/v1/inbound")
        self.assertEqual(seen["authorization"], f"Bearer {TEST_API_KEY}")
        self.assertEqual(seen["content_type"], "application/json")
        self.assertIsNone(seen["recipient_header"])
        self.assertEqual(seen["recipients"], recipients)
        self.assertEqual(seen["body"], raw)

    def test_http_error_preserves_the_cause(self):
        original_urlopen = urllib.request.urlopen

        def failing_urlopen(request, timeout):
            raise urllib.error.HTTPError(request.full_url, 503, "unavailable", {}, None)

        urllib.request.urlopen = failing_urlopen
        try:
            with self.assertRaises(RuntimeError) as raised:
                lambda_function.post_to_herald(b"raw", ["inbound@example.com"], "https://mail.example.test", TEST_API_KEY)
        finally:
            urllib.request.urlopen = original_urlopen
        self.assertEqual(str(raised.exception), "herald inbound answered HTTP 503")
        self.assertIsInstance(raised.exception.__cause__, urllib.error.HTTPError)

    def test_lambda_handler_fetches_exact_s3_object_then_posts_it(self):
        raw = b"From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: Handler\r\n\r\nbody \x01\r\n"
        recipients = ["inbound@example.com", "archive@example.com"]
        inner = {
            "notificationType": "Received",
            "mail": {"destination": ["header-only@example.com"], "messageId": "ses-message"},
            "receipt": {
                "recipients": recipients,
                "action": {"type": "S3", "bucketName": "mail-bucket", "objectKey": "inbound/ses-message"},
            },
        }
        event = {"Records": [{"Sns": {"Message": json.dumps(inner)}}]}
        seen = {"order": []}

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers["Content-Length"])
                payload = json.loads(self.rfile.read(length))
                seen["order"].append("herald")
                seen["recipients"] = payload["recipients"]
                seen["body"] = base64.b64decode(payload["raw"])
                body = json.dumps({"id": "in_handler"}).encode()
                self.send_response(202)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, format, *args):
                pass

        class FakeS3:
            def get_object(self, Bucket, Key):
                seen["order"].append("s3")
                seen["s3"] = (Bucket, Key)
                return {"Body": io.BytesIO(raw)}

        fake_boto3 = types.ModuleType("boto3")
        fake_boto3.client = lambda service: FakeS3()
        server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        old_boto3 = sys.modules.get("boto3")
        old_url = os.environ.get("HERALD_URL")
        old_key = os.environ.get("HERALD_API_KEY")
        sys.modules["boto3"] = fake_boto3
        os.environ["HERALD_URL"] = f"http://127.0.0.1:{server.server_port}"
        os.environ["HERALD_API_KEY"] = TEST_API_KEY
        try:
            result = lambda_function.lambda_handler(event, None)
        finally:
            if old_boto3 is None:
                sys.modules.pop("boto3", None)
            else:
                sys.modules["boto3"] = old_boto3
            if old_url is None:
                os.environ.pop("HERALD_URL", None)
            else:
                os.environ["HERALD_URL"] = old_url
            if old_key is None:
                os.environ.pop("HERALD_API_KEY", None)
            else:
                os.environ["HERALD_API_KEY"] = old_key
            server.shutdown()
            server.server_close()
            thread.join()

        self.assertEqual(result, {"pushed": [{"bucket": "mail-bucket", "key": "inbound/ses-message", "id": "in_handler"}], "setup_notifications": 0})
        self.assertEqual(seen["order"], ["s3", "herald"])
        self.assertEqual(seen["s3"], ("mail-bucket", "inbound/ses-message"))
        self.assertEqual(seen["recipients"], recipients)
        self.assertEqual(seen["body"], raw)

    def test_push_source_url_keeps_base_path_and_refuses_plain_http(self):
        self.assertEqual(
            lambda_function.push_source_url("https://mail.example.test/herald/", "src_1"),
            "https://mail.example.test/herald/v1/inbound-sources/src_1/push",
        )
        with self.assertRaises(ValueError):
            lambda_function.push_source_url("http://mail.example.test", "src_1")
        with self.assertRaises(RuntimeError):
            lambda_function.push_source_url("https://mail.example.test", "")

    def test_push_config_source_mode_requires_source_id(self):
        old_token = os.environ.get("HERALD_SOURCE_TOKEN")
        old_id = os.environ.get("HERALD_PUSH_SOURCE_ID")
        os.environ["HERALD_SOURCE_TOKEN"] = "ins_test"
        os.environ.pop("HERALD_PUSH_SOURCE_ID", None)
        try:
            with self.assertRaises(RuntimeError):
                lambda_function.push_config()
            os.environ["HERALD_PUSH_SOURCE_ID"] = "src_1"
            self.assertEqual(lambda_function.push_config(), ("source", "src_1", "ins_test"))
        finally:
            if old_token is None:
                os.environ.pop("HERALD_SOURCE_TOKEN", None)
            else:
                os.environ["HERALD_SOURCE_TOKEN"] = old_token
            if old_id is None:
                os.environ.pop("HERALD_PUSH_SOURCE_ID", None)
            else:
                os.environ["HERALD_PUSH_SOURCE_ID"] = old_id

    def test_post_to_herald_push_source_sends_raw_bytes_and_rcpt_header(self):
        raw = b"From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: Source\r\n\r\nbody \x01\r\n"
        recipients = ["inbound@example.com", "archive@example.com"]
        seen = {}

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers["Content-Length"])
                seen["path"] = self.path
                seen["authorization"] = self.headers["Authorization"]
                seen["content_type"] = self.headers["Content-Type"]
                seen["rcpt_to"] = self.headers.get("X-Herald-Rcpt-To")
                seen["body"] = self.rfile.read(length)
                body = json.dumps({"id": "in_source"}).encode()
                self.send_response(202)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, format, *args):
                pass

        server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            result = lambda_function.post_to_herald_push_source(
                raw, recipients, f"http://127.0.0.1:{server.server_port}", "src_1", "ins_test")
        finally:
            server.shutdown()
            server.server_close()
            thread.join()
        self.assertEqual(result, {"id": "in_source"})
        self.assertEqual(seen["path"], "/v1/inbound-sources/src_1/push")
        self.assertEqual(seen["authorization"], "Bearer ins_test")
        self.assertEqual(seen["content_type"], "message/rfc822")
        self.assertEqual(seen["rcpt_to"], "inbound@example.com, archive@example.com")
        self.assertEqual(seen["body"], raw)

    def test_recipients_from_raw_prefers_delivered_to_over_to(self):
        raw = (b"From: sender@example.com\r\nTo: Display <header@example.com>\r\n"
               b"Delivered-To: envelope@example.com\r\nSubject: X\r\n\r\nbody\r\n")
        self.assertEqual(lambda_function.recipients_from_raw(raw), ["envelope@example.com"])

    def test_recipients_from_raw_falls_back_to_x_original_to_then_to(self):
        raw = b"From: s@example.com\r\nX-Original-To: orig@example.com\r\nTo: header@example.com\r\n\r\nbody\r\n"
        self.assertEqual(lambda_function.recipients_from_raw(raw), ["orig@example.com"])
        raw = b"From: s@example.com\r\nTo: A <a@example.com>, b@example.com\r\n\r\nbody\r\n"
        self.assertEqual(lambda_function.recipients_from_raw(raw), ["a@example.com", "b@example.com"])
        self.assertEqual(lambda_function.recipients_from_raw(b"From: s@example.com\r\n\r\nbody\r\n"), [])

    def test_s3_lambda_handler_reads_object_and_pushes_derived_recipient(self):
        raw = b"From: sender@example.com\r\nDelivered-To: envelope@example.com\r\nSubject: S3\r\n\r\nbody \x01\r\n"
        event = {"Records": [{"s3": {"bucket": {"name": "mail-bucket"}, "object": {"key": "inbound%2Fses-message"}}}]}
        seen = {"order": []}

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers["Content-Length"])
                payload = json.loads(self.rfile.read(length))
                seen["order"].append("herald")
                seen["recipients"] = payload["recipients"]
                seen["body"] = base64.b64decode(payload["raw"])
                body = json.dumps({"id": "in_s3"}).encode()
                self.send_response(202)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, format, *args):
                pass

        class FakeS3:
            def get_object(self, Bucket, Key):
                seen["order"].append("s3")
                seen["s3"] = (Bucket, Key)
                return {"Body": io.BytesIO(raw)}

        fake_boto3 = types.ModuleType("boto3")
        fake_boto3.client = lambda service: FakeS3()
        server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        old_boto3 = sys.modules.get("boto3")
        saved_env = {name: os.environ.get(name) for name in ("HERALD_URL", "HERALD_API_KEY", "HERALD_SOURCE_TOKEN")}
        sys.modules["boto3"] = fake_boto3
        os.environ["HERALD_URL"] = f"http://127.0.0.1:{server.server_port}"
        os.environ["HERALD_API_KEY"] = TEST_API_KEY
        os.environ.pop("HERALD_SOURCE_TOKEN", None)
        try:
            result = lambda_function.s3_lambda_handler(event, None)
        finally:
            if old_boto3 is None:
                sys.modules.pop("boto3", None)
            else:
                sys.modules["boto3"] = old_boto3
            for name, value in saved_env.items():
                if value is None:
                    os.environ.pop(name, None)
                else:
                    os.environ[name] = value
            server.shutdown()
            server.server_close()
            thread.join()
        self.assertEqual(result, {"pushed": [{"bucket": "mail-bucket", "key": "inbound/ses-message", "id": "in_s3"}]})
        self.assertEqual(seen["order"], ["s3", "herald"])
        self.assertEqual(seen["s3"], ("mail-bucket", "inbound/ses-message"))
        self.assertEqual(seen["recipients"], ["envelope@example.com"])
        self.assertEqual(seen["body"], raw)


if __name__ == "__main__":
    unittest.main()
