import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
import prepare_instance as prepare


class PrepareTests(unittest.TestCase):
    def test_empty_private_instance_does_not_import_or_start(self):
        with tempfile.TemporaryDirectory() as parent:
            root = Path(parent) / "isolated"
            result = prepare.prepare(root, "6.13.0")
            marker = prepare.read_instance(root)
            self.assertFalse(result["databaseStarted"])
            self.assertFalse(result["accountsImported"])
            self.assertFalse(marker["containsImportedAccounts"])
            self.assertFalse(marker["readyForStart"])
            self.assertEqual(marker["ports"], {"game": 18443, "postgres": 15432, "admin": 18767})
            token = (root / "private" / "admin-token").read_text().strip()
            password = (root / "private" / "db-password").read_text().strip()
            self.assertEqual(len(token), 64)
            self.assertNotEqual(token, password)
            config = (root / "lilypad" / "config.android-test.yaml").read_text()
            self.assertIn("127.0.0.1:15432/seraph_android_test", config)
            self.assertIn('data_dir: "../master"', config)
            self.assertNotIn("@ADMIN_TOKEN@", config)
            self.assertNotIn(token, json.dumps(result))
            self.assertFalse((root / "pgdata").exists())
            if os.name != "nt":
                self.assertEqual((root / "private" / "admin-token").stat().st_mode & 0o777, 0o600)

    def test_existing_directory_and_official_directory_are_refused(self):
        with tempfile.TemporaryDirectory() as parent:
            root = Path(parent)
            sentinel = root / "original.txt"
            sentinel.write_text("preserve")
            with self.assertRaises(ValueError):
                prepare.prepare(root, "6.13.0")
            self.assertEqual(sentinel.read_text(), "preserve")
            with self.assertRaises(ValueError):
                prepare.prepare(root / "com.heavenburnsred" / "files" / "test", "6.13.0")

    def test_input_validation_happens_before_directory_creation(self):
        with tempfile.TemporaryDirectory() as parent:
            for kwargs in ({"asset_version": "bad\nversion"}, {"asset_version": "6.13.0", "game_port": 15432}, {"asset_version": "6.13.0", "asset_hash": '"unsafe"'}):
                root = Path(parent) / "invalid"
                with self.assertRaises(ValueError):
                    prepare.prepare(root, **kwargs)
                self.assertFalse(root.exists())

    def test_master_copy_is_opt_in_and_skips_non_master_state(self):
        with tempfile.TemporaryDirectory() as parent:
            source = Path(parent) / "master-source"
            source.mkdir()
            for name in prepare.REQUIRED_MASTER:
                (source / f"{name}.json").write_text('{"items":[]}')
            (source / "account.db").write_text("must not copy")
            (source / "_decode-report.json").write_text('{"decoderReport":true}')
            root = Path(parent) / "instance"
            result = prepare.prepare(root, "6.13.0", master_source=source)
            self.assertEqual(result["masterFiles"], len(prepare.REQUIRED_MASTER))
            self.assertFalse((root / "master" / "account.db").exists())
            self.assertFalse((root / "master" / "_decode-report.json").exists())
            self.assertFalse((root / "pgdata").exists())

    def test_inherited_production_overrides_are_removed(self):
        key = "LILYPAD_DB_DSN"
        previous = os.environ.get(key)
        try:
            os.environ[key] = "synthetic-production-override"
            self.assertNotIn(key, prepare.safe_environment())
        finally:
            if previous is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = previous

    def test_rsa_signing_requires_a_fingerprinted_windows_bundle(self):
        with tempfile.TemporaryDirectory() as parent:
            root = Path(parent) / "instance"
            with self.assertRaisesRegex(ValueError, "fingerprinted Windows test bundle"):
                prepare.prepare(root, "6.13.0", signing_mode="rsa")
            self.assertFalse(root.exists())

    def test_rsa_test_profile_uses_instance_private_key_and_exports_only_public_key(self):
        with tempfile.TemporaryDirectory() as parent:
            parent = Path(parent)
            bundle = parent / "bundle"
            binary_dir = bundle / "bin"
            binary_dir.mkdir(parents=True)
            names = (*prepare.binary_names("windows-amd64"), "lilypad-keygen-windows-amd64.exe")
            artifacts = {}
            for name in names:
                path = binary_dir / name
                path.write_bytes(("fingerprinted fixture " + name).encode())
                artifacts[name] = {"sha256": prepare.hashlib.sha256(path.read_bytes()).hexdigest()}
            (bundle / "manifest.json").write_text(json.dumps({
                "kind": "seraph-android-server-kit", "target": "windows-amd64",
                "artifacts": artifacts,
            }))

            private_bytes = b"synthetic private test key"
            public_bytes = b"synthetic public test key"

            def fake_keygen(command, **kwargs):
                output = Path(command[command.index("-out") + 1])
                output.mkdir(parents=True)
                (output / "lilypad_signing_private.pem").write_bytes(private_bytes)
                (output / "lilypad_signing_public.pem").write_bytes(public_bytes)
                return SimpleNamespace(returncode=0)

            root = parent / "isolated"
            with mock.patch.object(prepare.subprocess, "run", side_effect=fake_keygen) as run:
                result = prepare.prepare(root, "6.13.0", bundle=bundle,
                                         target="windows-amd64", signing_mode="rsa")

            config = (root / "lilypad" / "config.android-test.yaml").read_text()
            self.assertIn('mode: "rsa"', config)
            self.assertIn('private_key_pem: "../private/signing/lilypad_signing_private.pem"', config)
            self.assertEqual((root / "private" / "signing" / "lilypad_signing_private.pem").read_bytes(), private_bytes)
            exported = root / "client-config" / "game-server-public-key.pem"
            self.assertEqual(exported.read_bytes(), public_bytes)
            self.assertEqual(result["clientPublicKey"], str(exported))
            self.assertEqual(result["clientPublicKeySha256"], prepare.hashlib.sha256(public_bytes).hexdigest())
            self.assertNotIn(private_bytes.decode(), json.dumps(result))
            marker = prepare.read_instance(root)
            self.assertEqual(marker["signingMode"], "rsa")
            self.assertEqual(marker["clientPublicKeySha256"], result["clientPublicKeySha256"])
            run.assert_called_once()
            self.assertEqual(run.call_args.kwargs["stdin"], prepare.subprocess.DEVNULL)
            self.assertEqual(run.call_args.kwargs["stdout"], prepare.subprocess.DEVNULL)
            exported.write_bytes(public_bytes + b"changed")
            with self.assertRaisesRegex(ValueError, "public key is missing or changed"):
                prepare.read_instance(root)

    def test_marker_cannot_select_wildcard_or_duplicate_ports(self):
        with tempfile.TemporaryDirectory() as parent:
            root = Path(parent) / "instance"
            prepare.prepare(root, "6.13.0")
            marker = prepare.read_instance(root)
            marker["ports"]["game"] = marker["ports"]["postgres"]
            (root / "instance.json").write_text(json.dumps(marker))
            with self.assertRaises(ValueError):
                prepare.read_instance(root)


if __name__ == "__main__":
    unittest.main()
