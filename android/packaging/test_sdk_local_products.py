"""Fixed DEX and opt-in boundaries for the clone's local product catalogue."""
from __future__ import annotations

import argparse
import hashlib
import struct
import unittest
import zipfile
import zlib
from pathlib import Path

from repackage import validate_network_mode
from test_sdk_fixture_values import CONST_INSTRUCTION_OFFSET, SDK_DEX_ENTRY, SOURCE_APK_SHA256, BRANCH_OFFSET, LOCAL_CATALOG_DEX_SHA256
from sdk_device_key import upgrade_device_key_dex
from sdk_local_products import local_product_catalog_dex, verify_local_product_catalog_dex
from test_sdk_mode import TEST_PKCS1_PUBLIC_KEY


class LocalProductTests(unittest.TestCase):
    input_root: Path

    @classmethod
    def setUpClass(cls):
        if not hasattr(cls, 'input_root'):
            raise unittest.SkipTest('Original SDK APK fixture is external; supply --inputs')
        path = cls.input_root / "base.apk"
        with path.open("rb") as stream:
            if hashlib.file_digest(stream, "sha256").hexdigest() != SOURCE_APK_SHA256:
                raise ValueError("Tests require the assessed source APK")
        with zipfile.ZipFile(path) as apk:
            cls.source = apk.read(SDK_DEX_ENTRY)

    def test_changes_are_confined_to_device_key_and_post_parse_catalogue_branch(self):
        actual, record = local_product_catalog_dex(self.source)
        allowed = set(range(8, 32)) | {CONST_INSTRUCTION_OFFSET + 3} | set(range(BRANCH_OFFSET, BRANCH_OFFSET + 4))
        changed = {index for index, (before, after) in enumerate(zip(self.source, actual)) if before != after}
        self.assertEqual(len(actual), len(self.source))
        self.assertLessEqual(changed, allowed)
        self.assertEqual(len(changed - set(range(8, 32))), 3)
        self.assertEqual(actual[BRANCH_OFFSET:BRANCH_OFFSET + 4], b"\0" * 4)
        self.assertEqual(actual[12:32], hashlib.sha1(actual[32:]).digest())
        self.assertEqual(struct.unpack_from("<I", actual, 8)[0], zlib.adler32(actual[12:]) & 0xFFFFFFFF)
        self.assertEqual(hashlib.sha256(actual).hexdigest(), LOCAL_CATALOG_DEX_SHA256)
        self.assertFalse(record["productParserChanged"])
        self.assertFalse(record["httpSignatureImplementationChanged"])
        self.assertFalse(record["purchaseOrReceiptCallbacksChanged"])

    def test_other_or_prepatched_dex_sources_are_rejected(self):
        key_only, _ = upgrade_device_key_dex(self.source)
        local, _ = local_product_catalog_dex(self.source)
        self.assertEqual(local_product_catalog_dex(key_only)[0], local)
        for source in (b"", self.source[:112], self.source[:-1], local):
            with self.subTest(size=len(source)), self.assertRaises(ValueError):
                local_product_catalog_dex(source)
        for offset in (32, BRANCH_OFFSET, len(self.source) - 1):
            changed = bytearray(self.source)
            changed[offset] ^= 1
            with self.subTest(offset=offset), self.assertRaises(ValueError):
                local_product_catalog_dex(bytes(changed))

    def test_verifier_rejects_missing_mode_and_unrelated_mutations(self):
        actual, _ = local_product_catalog_dex(self.source)
        self.assertEqual(verify_local_product_catalog_dex(self.source, actual)["localCatalogDexSha256"], LOCAL_CATALOG_DEX_SHA256)
        key_only, _ = upgrade_device_key_dex(self.source)
        for other in (self.source, key_only):
            with self.assertRaises(ValueError):
                verify_local_product_catalog_dex(self.source, other)
        for offset in (8, 12, 2048, CONST_INSTRUCTION_OFFSET + 3, BRANCH_OFFSET, len(actual) - 1):
            changed = bytearray(actual)
            changed[offset] ^= 1
            with self.subTest(offset=offset), self.assertRaises(ValueError):
                verify_local_product_catalog_dex(self.source, bytes(changed))

    def profile(self):
        return {"package": "com.heavenburnsred.seraph", "networkEnabled": True,
                "sdkMode": True, "redirectEnabled": True, "sdkDeviceKeyBits": 2048,
                "apiBase": "http://127.0.0.1:18443", "sdkLocalProductCatalog": True,
                "gameServerPublicKeyPkcs1Base64": TEST_PKCS1_PUBLIC_KEY}

    def test_profile_and_cli_must_enable_the_mode_together(self):
        profile = self.profile()
        self.assertTrue(validate_network_mode(profile, profile["package"], True, True, False, True))
        with self.assertRaises(ValueError):
            validate_network_mode(profile, profile["package"], True, True)
        with self.assertRaises(ValueError):
            validate_network_mode(dict(profile, sdkLocalProductCatalog=False), profile["package"], True, True, False, True)
        for value in (0, 1, "true", "false", None, {}):
            with self.subTest(value=value), self.assertRaises(ValueError):
                validate_network_mode(dict(profile, sdkLocalProductCatalog=value), profile["package"], True, True, False, True)

    def test_mode_cannot_target_original_other_package_or_nonlocal_service(self):
        profile = self.profile()
        for package in ("com.heavenburnsred", "com.example.other"):
            with self.subTest(package=package), self.assertRaises(ValueError):
                validate_network_mode(dict(profile, package=package), package, True, True, False, True)
        for field, value in (("redirectEnabled", False), ("sdkDeviceKeyBits", 0),
                             ("apiBase", "http://example.test:18443"),
                             ("gameServerPublicKeyPkcs1Base64", "invalid")):
            with self.subTest(field=field), self.assertRaises(ValueError):
                validate_network_mode(dict(profile, **{field: value}), profile["package"], True, True, False, True)
        with self.assertRaises(ValueError):
            validate_network_mode(dict(profile, sdkMode=False, networkEnabled=False), profile["package"], False, False, False, True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--inputs", type=Path, required=True)
    args, remaining = parser.parse_known_args()
    LocalProductTests.input_root = args.inputs
    unittest.main(argv=[__file__, *remaining])
