"""SDK opt-in, signing-record and physical ZIP alignment boundaries."""
from __future__ import annotations

import itertools
import base64
from pathlib import Path
import tempfile
import unittest
import zipfile

from repackage import IL2CPP_MEMBER, find_native_apk, validate_network_mode, sha256
from verify_set import signing_evidence, check_added_native_zip_alignment

PACKAGE = "com.heavenburnsred.seraph"


def der_length(size):
    if size < 128:
        return bytes((size,))
    encoded = size.to_bytes((size.bit_length() + 7) // 8, "big")
    return bytes((0x80 | len(encoded),)) + encoded


def der_value(tag, value):
    return bytes((tag,)) + der_length(len(value)) + value


TEST_PKCS1_PUBLIC_KEY = base64.b64encode(der_value(0x30,
    der_value(0x02, b"\x00\x80" + b"\x11" * 255) + der_value(0x02, b"\x01\x00\x01"))).decode("ascii")


class ModeTests(unittest.TestCase):
    def profile(self, network=False, sdk=False, redirect=False, official_cdn=False):
        return {"package": PACKAGE, "gameVersion": "6.13.0", "assetHash": "a" * 40,
                "networkEnabled": network, "sdkMode": sdk,
                "redirectEnabled": redirect, "officialCdnEnabled": official_cdn,
                "apiBase": "http://127.0.0.1:18443",
                "gameServerPublicKeyPkcs1Base64": TEST_PKCS1_PUBLIC_KEY}

    def test_mode_matrix_requires_independent_flags(self):
        for network, sdk, redirect, network_flag, sdk_flag in itertools.product((False, True), repeat=5):
            accepted = network == network_flag and sdk == sdk_flag and (
                network == sdk and (not redirect or (network and sdk)))
            with self.subTest(network=network, sdk=sdk, redirect=redirect, flags=(network_flag, sdk_flag)):
                if accepted:
                    self.assertEqual(validate_network_mode(self.profile(network, sdk, redirect), PACKAGE, network_flag, sdk_flag), sdk)
                else:
                    with self.assertRaises(ValueError):
                        validate_network_mode(self.profile(network, sdk, redirect), PACKAGE, network_flag, sdk_flag)

    def test_legacy_off_profile_remains_compatible(self):
        self.assertFalse(validate_network_mode({"package": PACKAGE}, PACKAGE, False, False))

    def test_non_boolean_switches_fail(self):
        for key in ("networkEnabled", "sdkMode", "redirectEnabled"):
            for value in (0, 1, "false", "true", None, [], {}):
                profile = self.profile()
                profile[key] = value
                with self.subTest(key=key, value=value), self.assertRaises(ValueError):
                    validate_network_mode(profile, PACKAGE, False, False)

    def test_sdk_cannot_target_a_different_package(self):
        profile = self.profile(True, True)
        profile["package"] = "com.example.other"
        with self.assertRaises(ValueError):
            validate_network_mode(profile, profile["package"], True, True)

    def test_game_redirect_requires_pinned_local_origin_and_valid_rsa_key(self):
        valid = self.profile(True, True, True)
        self.assertTrue(validate_network_mode(valid, PACKAGE, True, True))
        for field, value in (("apiBase", "http://example.test:18443"),
                             ("gameServerPublicKeyPkcs1Base64", "A" * 216)):
            profile = dict(valid)
            profile[field] = value
            with self.subTest(field=field), self.assertRaises(ValueError):
                validate_network_mode(profile, PACKAGE, True, True)
        with self.assertRaises(ValueError):
            validate_network_mode(self.profile(False, False, True), PACKAGE, False, False)

    def test_private_credentials_fail_before_packaging(self):
        for field in ("adminToken", "password", "db", "keystore", "consumerSecret", "sdkSecret"):
            with self.subTest(field=field), self.assertRaises(ValueError):
                validate_network_mode(dict(self.profile(True, True), **{field: "public disposable test text"}), PACKAGE, True, True)

    def test_official_cdn_requires_explicit_clone_online_opt_in(self):
        profile = self.profile(True, True, True, True)
        with self.assertRaises(ValueError):
            validate_network_mode(profile, PACKAGE, True, True)
        self.assertTrue(validate_network_mode(profile, PACKAGE, True, True, True))
        for network, sdk, redirect in ((False, False, False), (True, True, False), (True, False, True)):
            with self.subTest(network=network, sdk=sdk, redirect=redirect):
                with self.assertRaises(ValueError):
                    validate_network_mode(self.profile(network, sdk, redirect, True), PACKAGE,
                                          network, sdk, True)

    def test_cdn_labels_do_not_require_a_release_number(self):
        for version in ('2027.1-beta+2', 'old.catalog+1', '6.12.0'):
            profile = dict(self.profile(True, True, True, True), gameVersion=version)
            self.assertTrue(validate_network_mode(profile, PACKAGE, True, True, True))
        for version in ('../client', '2027/assets', 'x\n', 'a'*65):
            with self.assertRaises(ValueError):
                validate_network_mode(dict(self.profile(True, True, True, True), gameVersion=version),
                                      PACKAGE, True, True, True)


class NativeOwnerTests(unittest.TestCase):
    def test_runtime_owner_comes_from_members_even_in_a_monolithic_base(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ('split_future.runtime.apk', 'base.apk'):
                owner = root / name
                decoy = root / 'split_config.arm64_v8a.apk'
                with zipfile.ZipFile(owner, 'w') as archive:
                    archive.writestr(IL2CPP_MEMBER, b'public member-selection fixture')
                with zipfile.ZipFile(decoy, 'w') as archive:
                    archive.writestr('lib/arm64-v8a/libother.so', b'public decoy')
                self.assertEqual(find_native_apk([decoy, owner]), name)
                owner.unlink()
            with self.assertRaises(ValueError):
                find_native_apk([decoy])

    def test_two_actual_owners_are_ambiguous(self):
        with tempfile.TemporaryDirectory() as directory:
            paths = [Path(directory) / name for name in ('base.apk', 'split_runtime.apk')]
            for path in paths:
                with zipfile.ZipFile(path, 'w') as archive:
                    archive.writestr(IL2CPP_MEMBER, b'public member-selection fixture')
            with self.assertRaises(ValueError):
                find_native_apk(paths)


class SigningBoundaryTests(unittest.TestCase):
    def test_signing_evidence_binds_current_bytes_path_and_certificate(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "base.apk"
            path.write_bytes(b"disposable unsigned bytes; record-binding fixture only")
            certificate = "a" * 64
            entry = {"apk": path.name, "path": str(path), "bytes": path.stat().st_size,
                     "sha256": sha256(path), "certificateSha256": certificate, "nativeAlignmentBytes": 16384}
            self.assertTrue(signing_evidence(path, entry, certificate)["signedBytesMatchVerifiedRecord"])
            for key, value in (("apk", "other.apk"), ("path", str(path.with_name("other.apk"))),
                               ("bytes", 0), ("sha256", "b" * 64),
                               ("certificateSha256", "b" * 64), ("nativeAlignmentBytes", 4096)):
                with self.subTest(field=key), self.assertRaises(ValueError):
                    signing_evidence(path, dict(entry, **{key: value}), certificate)
            path.write_bytes(b"changed current bytes")
            with self.assertRaises(ValueError):
                signing_evidence(path, entry, certificate)

    def test_native_zip_offsets_are_checked_independently_of_record(self):
        name = "lib/arm64-v8a/libfixture.so"
        with tempfile.TemporaryDirectory() as directory:
            for aligned, compressed in ((True, False), (False, False), (True, True)):
                path = Path(directory) / f"{aligned}-{compressed}.apk"
                info = zipfile.ZipInfo(name)
                info.compress_type = zipfile.ZIP_DEFLATED if compressed else zipfile.ZIP_STORED
                if aligned:
                    padding = (-30 - len(name.encode())) % 16384
                    info.extra = b"\xff\xff" + (padding - 4).to_bytes(2, "little") + b"\0" * (padding - 4)
                with zipfile.ZipFile(path, "w") as archive:
                    archive.writestr(info, b"fixture bytes")
                with zipfile.ZipFile(path) as archive:
                    if aligned and not compressed:
                        check_added_native_zip_alignment(path, archive, [name])
                    else:
                        with self.assertRaises(ValueError):
                            check_added_native_zip_alignment(path, archive, [name])


if __name__ == "__main__":
    unittest.main()
