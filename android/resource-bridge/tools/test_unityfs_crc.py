"""Disposable UnityFS format/codec/CRC fixtures; no game or SDK data in source."""
from dataclasses import replace
import hashlib
import json
import lzma
from pathlib import Path
import struct
import sys
import tempfile
import unittest
from unittest.mock import patch
import zlib

import unityfs_crc as c


def lz4_literal(data):
    count = len(data)
    encoded = bytearray((min(count, 15) << 4,))
    if count >= 15:
        count -= 15
        while count >= 255:
            encoded.append(255)
            count -= 255
        encoded.append(count)
    return bytes(encoded) + data


def compress(data, codec):
    if codec == 0:
        return data
    if codec in (2, 3):
        return lz4_literal(data)
    encoded = lzma.compress(data, format=lzma.FORMAT_RAW, filters=[{
        "id": lzma.FILTER_LZMA1, "dict_size": 4096, "lc": 3, "lp": 0, "pb": 2}])
    return b"\x5d\x00\x10\x00\x00" + encoded


def serialized(target=13):
    metadata = b"2022.3.27f1\0" + struct.pack("<i", target)
    offset = (48 + len(metadata) + 15) // 16 * 16
    payload = b"disposable synthetic object bytes; never interpreted"
    size = offset + len(payload)
    return (struct.pack(">4I", 0, 0, 22, 0) + b"\0" * 4 +
            struct.pack(">Iqqq", len(metadata), size, offset, 0) + metadata +
            b"\0" * (offset - 48 - len(metadata)) + payload)


def fixture(codec=0, info_codec=0, at_end=False, padding=False, split=False, target=13, node_name=b"fixture-node",
            engine=b"2022.3.27f1", format_version=7):
    payload = serialized(target)
    chunks = [payload[:57], payload[57:]] if split else [payload]
    packed = [compress(data, codec) for data in chunks]
    info = b"\0" * 16 + struct.pack(">i", len(chunks))
    for plain, block in zip(chunks, packed):
        info += struct.pack(">IIH", len(plain), len(block), codec)
    info += struct.pack(">iqqI", 1, 0, len(payload), 4) + node_name + b"\0"
    compressed_info = compress(info, info_codec)
    flags = 0x40 | info_codec | (0x80 if at_end else 0) | (0x200 if padding else 0)
    prefix = b"UnityFS\0" + struct.pack(">I", format_version) + b"5.x.x\0" + engine + b"\0"
    fixed_offset = len(prefix)
    header = prefix + struct.pack(">q3I", 0, len(compressed_info), len(info), flags)
    header += b"\0" * (-len(header) % 16)
    body = b"" if at_end else compressed_info
    if padding:
        body += b"\0" * (-(len(header) + len(body)) % 16)
    body += b"".join(packed)
    if at_end:
        body += compressed_info
    result = bytearray(header + body)
    struct.pack_into(">q", result, fixed_offset, len(result))
    return bytes(result), payload, {"fixed": fixed_offset, "info": len(header), "info_size": len(info)}


class UnityFSTests(unittest.TestCase):
    def rejected(self, action, code):
        with self.assertRaisesRegex(c.FormatError, "^" + code + "$"):
            action()

    def test_crc_codecs_and_info_placement(self):
        for codec in range(4):
            for at_end in (False, True):
                with self.subTest(codec=codec, at_end=at_end):
                    data, plain, _ = fixture(codec, codec, at_end, True, True)
                    report = c.inspect_unityfs(data)
                    self.assertEqual(report["computedCrc32"], zlib.crc32(plain))
                    self.assertEqual(report["blockCount"], 2)
                    self.assertEqual(report["serializedMetadata"][0]["declaredBuildTarget"], 13)
                    self.assertFalse(report["runtimeBundleDecodeVerified"])

    def test_crc_excludes_header_and_directory_metadata(self):
        first, payload, _ = fixture(node_name=b"short")
        second, _, _ = fixture(node_name=b"different-disposable-directory-name")
        second = second.replace(b"2022.3.27f1", b"2022.3.28f1", 1)
        self.assertNotEqual(zlib.crc32(first), zlib.crc32(second))
        self.assertEqual(c.inspect_unityfs(first)["computedCrc32"], zlib.crc32(payload))
        self.assertEqual(c.inspect_unityfs(second)["computedCrc32"], zlib.crc32(payload))

    def test_lz4_overlap_and_extension(self):
        # one literal, seven overlapping matches, then five terminal literals
        self.assertEqual(c.lz4_raw(b"\x13a\x01\x00\x50bcdef", 13), b"aaaaaaaa" + b"bcdef")
        self.assertEqual(c.lz4_raw(lz4_literal(b"a" * 600), 600), b"a" * 600)

    def test_lz4_zero_offset(self):
        self.rejected(lambda: c.lz4_raw(b"\x10a\x00\x00\x00", 5), "lz4-offset-invalid")

    def test_lz4_past_output_offset(self):
        self.rejected(lambda: c.lz4_raw(b"\x10a\x02\x00\x00", 5), "lz4-offset-invalid")

    def test_lz4_truncated_extension(self):
        self.rejected(lambda: c.lz4_raw(b"\xf0", 20), "lz4-length-extension-truncated")

    def test_lz4_declared_output_bound(self):
        self.rejected(lambda: c.lz4_raw(lz4_literal(b"abcdef"), 5), "lz4-literal-out-of-bounds")

    def test_lzma_dictionary_bound_before_decode(self):
        self.rejected(lambda: c.decompress(b"\x5d" + struct.pack("<I", 64 * 1024**2) + b"x", 1, 1, 10, c.Limits()),
                      "lzma-properties-or-dictionary-limit")

    def test_lzma_trailing_bytes_rejected(self):
        self.rejected(lambda: c.decompress(compress(b"abc", 1) + b"trailing", 3, 1, 10, c.Limits()),
                      "lzma-stream-or-output-size-mismatch")

    def test_none_exact_length(self):
        self.rejected(lambda: c.decompress(b"abc", 4, 0, 10, c.Limits()), "none-size-mismatch")

    def test_unknown_codec(self):
        self.rejected(lambda: c.decompress(b"abc", 3, 4, 10, c.Limits()), "codec-unsupported")

    def test_signature(self):
        data, _, _ = fixture()
        self.rejected(lambda: c.inspect_unityfs(data.replace(b"UnityFS", b"UnityXX", 1)), "signature-unsupported")

    def test_bundle_size(self):
        data, _, info = fixture()
        damaged = bytearray(data)
        struct.pack_into(">q", damaged, info["fixed"], len(data) + 1)
        self.rejected(lambda: c.inspect_unityfs(bytes(damaged)), "declared-bundle-size-mismatch")

    def test_old_padding_semantics_unknown(self):
        data, _, _ = fixture(padding=True)
        data = data.replace(b"2022.3.27f1", b"2018.3.27f1", 1)
        self.rejected(lambda: c.inspect_unityfs(data), "old-or-unknown-padding-encryption-semantics")

    def test_stripped_format8_crc_resolves_candidate_without_default_fallback(self):
        for codec in range(4):
            for at_end in (False, True):
                with self.subTest(codec=codec, at_end=at_end):
                    data, plain, _ = fixture(codec, codec, at_end, True, True,
                                             engine=b"0.0.0", format_version=8)
                    expected = zlib.crc32(plain)
                    self.rejected(lambda: c.inspect_unityfs(data), "old-or-unknown-padding-encryption-semantics")
                    report = c.inspect_unityfs(data, stripped_catalog_crc=expected)
                    self.assertEqual(report["computedCrc32"], expected)
                    self.assertTrue(report["strippedHeaderAlignmentResolvedByCatalogCrc"])
                    self.assertEqual(report["unityVersion"], "unknown")
                    self.assertFalse(report["runtimeBundleDecodeVerified"])
                    self.rejected(lambda: c.inspect_unityfs(data, stripped_catalog_crc=expected ^ 1),
                                  "stripped-header-catalog-crc-mismatch")

    def test_stripped_candidate_requires_nonzero_integer_crc(self):
        data, plain, _ = fixture(padding=True, engine=b"0.0.0", format_version=8)
        for value in (0, -1, 0x100000000, True, 1.0, "123"):
            with self.subTest(value=value):
                self.rejected(lambda: c.inspect_unityfs(data, stripped_catalog_crc=value), "stripped-catalog-crc-invalid")

    def test_catalog_crc_cannot_resolve_old_or_arbitrary_header_version(self):
        for engine, version in ((b"2018.3.27f1", 8), (b"unknown", 8), (b"0.0.0", 7)):
            data, plain, _ = fixture(padding=True, engine=engine, format_version=version)
            self.rejected(lambda: c.inspect_unityfs(data, stripped_catalog_crc=zlib.crc32(plain)),
                          "old-or-unknown-padding-encryption-semantics")

    def test_stripped_candidate_keeps_declared_size_and_output_limits(self):
        data, plain, info = fixture(padding=True, engine=b"0.0.0", format_version=8)
        damaged = bytearray(data)
        struct.pack_into(">q", damaged, info["fixed"], len(data) + 1)
        self.rejected(lambda: c.inspect_unityfs(bytes(damaged), stripped_catalog_crc=zlib.crc32(plain)),
                      "declared-bundle-size-mismatch")
        self.rejected(lambda: c.inspect_unityfs(data, replace(c.Limits(), total_uncompressed=10),
                                              stripped_catalog_crc=zlib.crc32(plain)), "total-block-size-limit")

    def test_archive_unknown_flags(self):
        data, _, info = fixture()
        damaged = bytearray(data)
        struct.pack_into(">I", damaged, info["fixed"] + 16, 0x440)
        self.rejected(lambda: c.inspect_unityfs(bytes(damaged)), "archive-flags-or-codec-unsupported")

    def test_block_count_bound(self):
        data, _, info = fixture()
        damaged = bytearray(data)
        struct.pack_into(">i", damaged, info["info"] + 16, 4097)
        self.rejected(lambda: c.inspect_unityfs(bytes(damaged)), "block-count-limit")

    def test_block_size_bound(self):
        data, _, info = fixture()
        damaged = bytearray(data)
        struct.pack_into(">I", damaged, info["info"] + 20, 9 * 1024**2)
        self.rejected(lambda: c.inspect_unityfs(bytes(damaged)), "block-size-flags-or-codec-limit")

    def test_node_offset_bound(self):
        data, plain, info = fixture()
        damaged = bytearray(data)
        struct.pack_into(">q", damaged, info["info"] + 34, len(plain) + 1)
        self.rejected(lambda: c.inspect_unityfs(bytes(damaged)), "directory-node-out-of-bounds")

    def test_total_output_limit(self):
        data, _, _ = fixture()
        self.rejected(lambda: c.inspect_unityfs(data, replace(c.Limits(), total_uncompressed=10)), "total-block-size-limit")

    def test_metadata_type_unknown_does_not_fabricate_platform(self):
        data = bytearray(serialized())
        struct.pack_into(">I", data, 8, 99)
        report = c.serialized_metadata(bytes(data[:128]), len(data), c.Limits())
        self.assertEqual(report["status"], "unknown")
        self.assertNotIn("declaredBuildTarget", report)

    def test_non_android_target_is_only_declared_metadata(self):
        data, _, _ = fixture(target=19)
        report = c.inspect_unityfs(data)["serializedMetadata"][0]
        self.assertEqual(report["declaredBuildTargetName"], "StandaloneWindows64")
        self.assertFalse(report["declaredTargetIsAndroid"])
        self.assertFalse(report["runtimeTargetCompatibilityVerified"])

    def cli_report(self, data, catalog_crc):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source, output = root / "disposable.bundle", root / "result.json"
            source.write_bytes(data)
            args = ["tool", "--input", str(source), "--expect-sha256", hashlib.sha256(data).hexdigest(),
                    "--expect-size", str(len(data)), "--catalog-crc", str(catalog_crc), "--output", str(output)]
            with patch.object(sys, "argv", args):
                code = c.main()
            return code, json.loads(output.read_text())

    def test_cli_stripped_format8_pinned_crc_match(self):
        data, plain, _ = fixture(2, 2, True, True, True, engine=b"0.0.0", format_version=8)
        code, report = self.cli_report(data, zlib.crc32(plain))
        self.assertEqual(code, 0)
        self.assertEqual(report["status"], "crc-match")
        self.assertTrue(report["sourceSha256Verified"])
        self.assertTrue(report["catalogCrcEnabled"])
        self.assertTrue(report["catalogCrcMatches"])
        self.assertTrue(report["unityfs"]["strippedHeaderAlignmentResolvedByCatalogCrc"])
        self.assertFalse(report["providerExecuted"])
        self.assertFalse(report["runtimeBundleDecodeVerified"])

    def test_cli_stripped_format8_crc_mismatch_keeps_layout_unknown(self):
        data, plain, _ = fixture(padding=True, engine=b"0.0.0", format_version=8)
        code, report = self.cli_report(data, zlib.crc32(plain) ^ 1)
        self.assertEqual(code, 2)
        self.assertEqual(report["status"], "unknown")
        self.assertEqual(report["errorCode"], "stripped-header-catalog-crc-mismatch")
        self.assertTrue(report["sourceSha256Verified"])
        self.assertIsNone(report["catalogCrcMatches"])
        self.assertNotIn("unityfs", report)
        self.assertFalse(report["runtimeBundleDecodeVerified"])

    def test_cli_disabled_crc_does_not_resolve_stripped_format8(self):
        data, _, _ = fixture(padding=True, engine=b"0.0.0", format_version=8)
        code, report = self.cli_report(data, 0)
        self.assertEqual(code, 2)
        self.assertEqual(report["status"], "unknown")
        self.assertEqual(report["errorCode"], "old-or-unknown-padding-encryption-semantics")
        self.assertIsNone(report["catalogCrcMatches"])

    def test_cli_disabled_crc_retains_known_layout_computation(self):
        data, plain, _ = fixture(padding=True)
        code, report = self.cli_report(data, 0)
        self.assertEqual(code, 0)
        self.assertEqual(report["status"], "crc-computed-catalog-disabled")
        self.assertFalse(report["catalogCrcEnabled"])
        self.assertIsNone(report["catalogCrcMatches"])
        self.assertEqual(report["unityfs"]["computedCrc32"], zlib.crc32(plain))
        self.assertFalse(report["unityfs"]["strippedHeaderAlignmentResolvedByCatalogCrc"])

    def test_fingerprint_and_cli_crc_mismatch(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source, output = root / "disposable.bundle", root / "result.json"
            data, plain, _ = fixture()
            source.write_bytes(data)
            args = ["tool", "--input", str(source), "--expect-sha256", hashlib.sha256(data).hexdigest(),
                    "--expect-size", str(len(data)), "--catalog-crc", str(zlib.crc32(plain) ^ 1), "--output", str(output)]
            with patch.object(sys, "argv", args):
                self.assertEqual(c.main(), 3)
            report = json.loads(output.read_text())
            self.assertEqual(report["status"], "crc-mismatch")
            self.assertTrue(report["sourceSha256Verified"])
            self.assertFalse(report["providerExecuted"])
            self.rejected(lambda: c.stable_input(source, "0" * 64, len(data), c.Limits()), "input-sha256-mismatch")


if __name__ == "__main__":
    unittest.main()
