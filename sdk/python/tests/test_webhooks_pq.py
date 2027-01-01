import base64
import hashlib
import hmac
import time
import unittest

from herald_sdk.webhooks import (
    WEBHOOK_PQ_CONTEXT,
    WEBHOOK_PQ_PUBLIC_KEY_PREFIX,
    WebhookVerificationError,
    parse_webhook_pq_public_key,
    verify_webhook_dual_signature,
    verify_webhook_pq_signature,
    webhook_pq_signing_input,
)


class WebhookPQTests(unittest.TestCase):
    def setUp(self):
        self.raw_pub = bytes([i % 251 for i in range(1952)])
        self.pub_enc = WEBHOOK_PQ_PUBLIC_KEY_PREFIX + base64.urlsafe_b64encode(self.raw_pub).rstrip(b"=").decode()
        self.key_id = hashlib.sha256(self.raw_pub).digest()[:8].hex()
        self.sig = b"\x42" * 3309
        self.sig_header = "mldsa65," + base64.b64encode(self.sig).decode()
        self.secret_raw = b"\x11" * 32
        self.secret = "whsec_" + base64.b64encode(self.secret_raw).decode()
        self.msg_id = "whd_py_1"
        self.ts = str(int(time.time()))
        self.body = b'{"type":"email.delivered"}'
        signed = webhook_pq_signing_input(self.msg_id, self.ts, self.body)
        self.hmac_header = "v1," + base64.b64encode(hmac.new(self.secret_raw, signed, hashlib.sha256).digest()).decode()

    def test_parse_public_key_and_key_id(self):
        raw, kid = parse_webhook_pq_public_key(self.pub_enc)
        self.assertEqual(raw, self.raw_pub)
        self.assertEqual(kid, self.key_id)
        with self.assertRaises(WebhookVerificationError):
            parse_webhook_pq_public_key("badprefix_abc")

    def test_fails_closed_without_verifier(self):
        with self.assertRaises(WebhookVerificationError):
            verify_webhook_pq_signature(self.pub_enc, self.msg_id, self.ts, self.body, self.sig_header)

    def test_pluggable_verifier_and_dual_signature(self):
        seen = {}

        def fake_verifier(pub, msg, sig, ctx):
            seen["pub"] = pub
            seen["msg"] = msg
            seen["sig"] = sig
            seen["ctx"] = ctx
            return sig == self.sig

        verify_webhook_dual_signature(
            self.secret,
            self.pub_enc,
            self.msg_id,
            self.ts,
            self.body,
            self.hmac_header,
            self.sig_header,
            key_id_header=self.key_id,
            verifier=fake_verifier,
        )
        self.assertEqual(seen["pub"], self.raw_pub)
        self.assertEqual(seen["ctx"], WEBHOOK_PQ_CONTEXT)
        self.assertEqual(seen["sig"], self.sig)

        with self.assertRaises(WebhookVerificationError):
            verify_webhook_pq_signature(
                self.pub_enc,
                self.msg_id,
                self.ts,
                self.body,
                self.sig_header,
                key_id_header="deadbeefdeadbeef",
                verifier=fake_verifier,
            )


if __name__ == "__main__":
    unittest.main()
