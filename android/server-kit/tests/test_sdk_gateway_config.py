from __future__ import annotations

import importlib.util
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
import prepare_sdk_gateway as sdk
HISTORICAL_FINGERPRINT = sdk.program_fingerprint()


class SDKConfigurationTests(unittest.TestCase):
    def make_instance(self, root: Path, **updates) -> dict:
        root.mkdir(mode=0o700)
        (root / "private").mkdir(mode=0o700)
        (root / "lilypad").mkdir(mode=0o700)
        marker = {"schemaVersion": 1, "kind": "seraph-android-test", "state": "prepared", "instanceId": "a" * 32,
                  "assetVersion": "6.13.0", "containsImportedAccounts": False, "ports": {"game": 18443, "admin": 18767, "postgres": 15432}}
        marker.update(updates)
        (root / "instance.json").write_text(json.dumps(marker), encoding="ascii")
        (root / "lilypad" / "config.android-test.yaml").write_text("# isolated fixture\n", encoding="ascii")
        return marker

    def test_configs_are_private_distinct_and_client_remains_disabled(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "test-instance"
            self.make_instance(root)
            result = sdk.prepare(root, "explicit-public-synthetic-app-id", enable_gateway=True)
            gateway_path, client_path = Path(result["gatewayConfig"]), Path(result["clientConfig"])
            gateway, client = json.loads(gateway_path.read_bytes()), json.loads(client_path.read_bytes())
            self.assertRegex(gateway["consumerSecret"], r"^[0-9a-f]{64}$")
            self.assertEqual(client["consumerSecret"], gateway["consumerSecret"])
            self.assertEqual(gateway["serverUrl"], "http://127.0.0.1:18767")
            self.assertEqual(gateway["lilypadOrigin"], "http://127.0.0.1:18443")
            self.assertTrue(gateway["enabled"])
            self.assertFalse(gateway["enableMigration"])
            self.assertFalse(client["enabled"])
            self.assertFalse(result["servicesStarted"])
            self.assertNotIn(gateway["consumerSecret"], json.dumps(result))
            self.assertNotIn(b"\r", gateway_path.read_bytes())
            self.assertEqual(client["clientFingerprint"], HISTORICAL_FINGERPRINT)

    def test_defaults_and_exclusive_creation_preserve_existing_secret(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "test-instance"
            self.make_instance(root)
            result = sdk.prepare(root, "synthetic-app-id")
            before = Path(result["gatewayConfig"]).read_bytes()
            self.assertFalse(json.loads(before)["enabled"])
            with self.assertRaises(ValueError):
                sdk.prepare(root, "another-public-id", enable_gateway=True)
            self.assertEqual(Path(result["gatewayConfig"]).read_bytes(), before)

    def test_imported_account_and_bad_consumer_fail_before_writing(self):
        with tempfile.TemporaryDirectory() as temp:
            for name, updates, consumer in [("imported", {"containsImportedAccounts": True}, "synthetic-id"),
                                            ("bad-consumer", {}, "value\nnot-an-id")]:
                root = Path(temp) / name
                self.make_instance(root, **updates)
                with self.assertRaises(ValueError):
                    sdk.prepare(root, consumer, enable_gateway=True)
                self.assertFalse((root / "private" / "sdk-gateway.json").exists())

    def test_migration_needs_explicit_gateway_enablement(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "test-instance"
            self.make_instance(root)
            with self.assertRaises(ValueError):
                sdk.prepare(root, "synthetic-id", enable_migration=True)
            self.assertFalse((root / "private" / "sdk-gateway.json").exists())

    def test_new_client_binds_marker_without_relabeling_master_resources(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "new-program"
            self.make_instance(root)
            actual = dict(HISTORICAL_FINGERPRINT, versionName='2027.1-beta+2', versionCode=9001, metadataVersion=32,
                          il2cppBuildId='ab'*32, il2cppSha256='c'*64, metadataSha256='d'*64)
            with patch.object(sdk, 'program_fingerprint', side_effect=AssertionError('explicit descriptor must not query release registry')):
                result = sdk.prepare(root,"synthetic-id",enable_gateway=True,client_fingerprint=actual)
            gateway = json.loads(Path(result["gatewayConfig"]).read_bytes())
            marker = json.loads((root / "instance.json").read_bytes())
            self.assertEqual(gateway["clientFingerprint"],actual)
            self.assertEqual(marker["clientFingerprint"],gateway["clientFingerprint"])
            self.assertEqual(marker["assetVersion"],"6.13.0")
            self.assertFalse(result["servicesStarted"])
            self.assertNotEqual(gateway["clientFingerprint"],HISTORICAL_FINGERPRINT)

    def test_missing_description_is_rejected_before_configuration_writes(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "unknown-program"
            self.make_instance(root)
            before = (root / "instance.json").read_bytes()
            with self.assertRaises(ValueError): sdk.prepare(root,"synthetic-id",program_id="hbr-unknown")
            self.assertEqual((root / "instance.json").read_bytes(),before)
            self.assertFalse((root / "private" / "sdk-gateway.json").exists())

    def test_invalid_actual_descriptor_cannot_write_configuration(self):
        for change in ({'versionName':'../client'}, {'metadataVersion':0}, {'il2cppBuildId':'ab123'}, {'il2cppSha256':'bad'}):
            with tempfile.TemporaryDirectory() as temp:
                root=Path(temp)/'bad-descriptor'; self.make_instance(root)
                with self.assertRaises(ValueError): sdk.prepare(root,'synthetic-id',client_fingerprint=dict(HISTORICAL_FINGERPRINT,**change))
                self.assertFalse((root/'private/sdk-gateway.json').exists())


if __name__ == "__main__":
    unittest.main()
