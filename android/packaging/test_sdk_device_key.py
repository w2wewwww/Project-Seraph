"""Boundary checks against assessed APK inputs; no original DEX files in source."""
from __future__ import annotations

import argparse
import hashlib
import struct
import unittest
import zipfile
import zlib
from pathlib import Path

from test_sdk_fixture_values import CONST_INSTRUCTION_OFFSET, SDK_DEX_ENTRY, SOURCE_APK_SHA256, UPGRADED_DEX_SHA256
from sdk_device_key import upgrade_device_key_dex, verify_device_key_dex
from repackage import validate_network_mode


class SdkDeviceKeyTests(unittest.TestCase):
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

    def test_only_key_size_immediate_and_dex_integrity_fields_change(self):
        upgraded, record = upgrade_device_key_dex(self.source)
        self.assertEqual(len(upgraded), len(self.source))
        self.assertEqual(struct.unpack_from("<H", self.source, CONST_INSTRUCTION_OFFSET)[0], 0x0213)
        self.assertEqual(struct.unpack_from("<H", upgraded, CONST_INSTRUCTION_OFFSET)[0], 0x0213)
        self.assertEqual(struct.unpack_from("<h", self.source, CONST_INSTRUCTION_OFFSET + 2)[0], 512)
        self.assertEqual(struct.unpack_from("<h", upgraded, CONST_INSTRUCTION_OFFSET + 2)[0], 2048)
        self.assertEqual(upgraded[:8], self.source[:8])
        self.assertEqual(upgraded[32:CONST_INSTRUCTION_OFFSET + 3], self.source[32:CONST_INSTRUCTION_OFFSET + 3])
        self.assertEqual(upgraded[CONST_INSTRUCTION_OFFSET + 4:], self.source[CONST_INSTRUCTION_OFFSET + 4:])
        self.assertEqual(upgraded[12:32], hashlib.sha1(upgraded[32:]).digest())
        self.assertEqual(struct.unpack_from("<I", upgraded, 8)[0], zlib.adler32(upgraded[12:]) & 0xFFFFFFFF)
        self.assertEqual(hashlib.sha256(upgraded).hexdigest(), UPGRADED_DEX_SHA256)
        self.assertFalse(record["signatureImplementationChanged"])

    def test_modified_or_different_source_dex_is_rejected(self):
        for offset in (0, 24, 2048, CONST_INSTRUCTION_OFFSET, len(self.source) - 1):
            with self.subTest(offset=offset):
                changed = bytearray(self.source)
                changed[offset] ^= 1
                with self.assertRaises(ValueError):
                    upgrade_device_key_dex(bytes(changed))

    def test_truncated_source_is_rejected(self):
        for data in (b"", self.source[:112], self.source[:-1]):
            with self.assertRaises(ValueError):
                upgrade_device_key_dex(data)

    def test_already_upgraded_or_stronger_official_generator_is_preserved(self):
        from sdk_semantic import repair
        upgraded, _ = upgrade_device_key_dex(self.source)
        self.assertEqual(upgrade_device_key_dex(upgraded)[0], upgraded)
        stronger = bytearray(self.source)
        struct.pack_into('<H', stronger, CONST_INSTRUCTION_OFFSET + 2, 4096)
        stronger = repair(stronger)
        actual, record = upgrade_device_key_dex(stronger)
        self.assertEqual(actual, stronger)
        self.assertEqual(record['selectedRsaBits'], 4096)

    def test_verifier_requires_exact_complete_upgraded_dex(self):
        upgraded, _ = upgrade_device_key_dex(self.source)
        self.assertEqual(verify_device_key_dex(self.source, upgraded)["selectedRsaBits"], 2048)
        with self.assertRaisesRegex(ValueError, "differs beyond"):
            verify_device_key_dex(self.source, self.source)
        for offset in (8, 12, 2048, CONST_INSTRUCTION_OFFSET + 3, len(upgraded) - 1):
            changed = bytearray(upgraded)
            changed[offset] ^= 1
            with self.subTest(offset=offset), self.assertRaises(ValueError):
                verify_device_key_dex(self.source, bytes(changed))

    def test_key_upgrade_profile_requires_exact_clone_sdk_opt_in(self):
        profile = {"package": "com.heavenburnsred.seraph", "networkEnabled": True,
                   "sdkMode": True, "sdkDeviceKeyBits": 2048}
        self.assertTrue(validate_network_mode(profile, profile["package"], True, True))
        for bits in (True, "2048", 512, 1024, 4096, None):
            with self.subTest(bits=bits), self.assertRaises(ValueError):
                validate_network_mode(dict(profile, sdkDeviceKeyBits=bits), profile["package"], True, True)
        with self.assertRaises(ValueError):
            validate_network_mode(dict(profile, networkEnabled=False, sdkMode=False), profile["package"], False, False)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--inputs", type=Path, required=True)
    args, remaining = parser.parse_known_args()
    SdkDeviceKeyTests.input_root = args.inputs
    unittest.main(argv=[__file__, *remaining])
