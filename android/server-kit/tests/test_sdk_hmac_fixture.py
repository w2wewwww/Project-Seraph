import json
from pathlib import Path
import sys
import tempfile
import unittest

TOOLS = Path(__file__).resolve().parents[1] / "tools"
sys.path.insert(0, str(TOOLS))
import sdk_hmac_fixture as sdk


class SdkContextBoundaryTests(unittest.TestCase):
    def test_uri_keeps_nondefault_port_raw_path_and_strips_default_port(self):
        self.assertEqual(sdk.canonical_uri("http://127.0.0.1:18767/a%2Fb?x=1"), "http://127.0.0.1:18767/a%2Fb")
        self.assertEqual(sdk.canonical_uri("https://example.test:443"), "https://example.test/")
        self.assertEqual(sdk.canonical_uri("http://example.test:80/a"), "http://example.test/a")
        for url in ("file:///tmp/data", "http://u@host/a", "http://example.test/a#fragment"):
            with self.assertRaises(ValueError):
                sdk.canonical_uri(url)

    def test_raw_query_is_encoded_twice_and_last_duplicate_overrides(self):
        expected = "GET&http%3A%2F%2F127.0.0.1%3A18767%2Fp&a%3Draw%25252F%252Bone%26flag%3Dnull%26oauth_nonce%3Dx"
        self.assertEqual(sdk.base_string("GET", "http://127.0.0.1:18767/p?a=discard&a=raw%2F+one&flag", {"oauth_nonce": "x"}), expected)

    def test_signature_binds_key_method_listener_query_and_nonce(self):
        parameters = {"oauth_nonce": "fixture", "oauth_timestamp": "123"}
        url = "http://127.0.0.1:18767/p?platform=android"
        header = sdk.make_header("GET", url, parameters, "synthetic-key")
        self.assertTrue(sdk.verify_context("GET", url, header, "synthetic-key"))
        for method, location, reply_header, key in (("POST", url, header, "synthetic-key"), ("GET", url.replace("18767", "18443"), header, "synthetic-key"), ("GET", url.replace("android", "google"), header, "synthetic-key"), ("GET", url, header.replace("fixture", "changed"), "synthetic-key"), ("GET", url, header, "wrong-key")):
            self.assertFalse(sdk.verify_context(method, location, reply_header, key))

    def test_malformed_headers_cannot_authorize_a_context(self):
        for header in ("", "OAuth", "Bearer fixture", 'OAuth oauth_nonce="x"', 'OAuth oauth_signature="a", oauth_nonce="x", oauth_nonce="x"', 'OAuth oauth_signature="a\r\n", oauth_nonce="x"'):
            self.assertFalse(sdk.verify_context("GET", "http://127.0.0.1:18767/p", header, "synthetic-key"))

    def test_only_a_signature_parameter_is_refused_before_client_substring_failure(self):
        with self.assertRaises(ValueError):
            sdk.base_string("GET", "http://127.0.0.1:18767/p", {"oauth_signature": "x"})

    def test_fixture_generation_records_body_limit_and_no_live_sdk_evidence(self):
        with tempfile.TemporaryDirectory() as parent:
            output = Path(parent) / "fixtures"
            result = sdk.generate(output)
            self.assertEqual(result["sampleCount"], 8)
            self.assertFalse(result["nativeSdkExecutionTested"])
            self.assertFalse(result["bodyIntegrityClaimed"])
            changed = json.loads((output / "body-changed-context-only.json").read_text())
            self.assertTrue(changed["expectedContextAccepted"])
            self.assertFalse(changed["actualAndroidSdkExecutionObserved"])
            with self.assertRaises(ValueError):
                sdk.generate(output)

    def test_fixture_outputs_cannot_be_created_inside_source(self):
        with self.assertRaises(ValueError):
            sdk.generate(TOOLS.parent / "fixture-output")


if __name__ == "__main__":
    unittest.main()
