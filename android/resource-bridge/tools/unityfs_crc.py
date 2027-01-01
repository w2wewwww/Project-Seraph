"""Bounded, read-only CRC32 of ordered uncompressed UnityFS data blocks.

Independent parser based on UnityPy 1.25.4's MIT-licensed BundleFile,
CompressionHelper and SerializedFile format definitions. It never loads Unity,
providers, SDKs or serialized objects. Directory names are skipped, not decoded.
"""
from __future__ import annotations

import argparse
from dataclasses import asdict, dataclass
import hashlib
import json
import lzma
import os
from pathlib import Path
import re
import stat
import struct
import sys
import zlib

TOOL_VERSION = "0.1.0"
HEX64 = re.compile(r"[0-9a-f]{64}\Z")
UNITY_VERSION = re.compile(rb"([0-9]{1,4})\.([0-9]{1,3})\.([0-9]{1,3})[abfp][0-9]{1,5}(?:[a-zA-Z0-9_.-]{0,16})\Z")
CODECS = {0: "none", 1: "lzma-raw-unity", 2: "lz4-raw", 3: "lz4hc-raw"}


class FormatError(ValueError):
    """Fixed error code; never include unclassified source strings."""


def require(condition: bool, code: str) -> None:
    if not condition:
        raise FormatError(code)


@dataclass(frozen=True)
class Limits:
    file_bytes: int = 64 * 1024 * 1024
    info_bytes: int = 4 * 1024 * 1024
    block_bytes: int = 8 * 1024 * 1024
    total_uncompressed: int = 256 * 1024 * 1024
    block_count: int = 4096
    node_count: int = 4096
    string_bytes: int = 512
    version_bytes: int = 64
    lzma_dictionary: int = 32 * 1024 * 1024
    serialized_prefix: int = 128


class Reader:
    def __init__(self, data: bytes | memoryview):
        self.data, self.position = data, 0

    def take(self, size: int) -> memoryview:
        require(type(size) is int and 0 <= size <= len(self.data) and self.position <= len(self.data) - size,
                "read-out-of-bounds")
        start = self.position
        self.position += size
        return memoryview(self.data)[start:self.position]

    def value(self, fmt: str) -> tuple:
        return struct.unpack(fmt, self.take(struct.calcsize(fmt)))

    def cstring(self, maximum: int, *, decode_version: bool = False) -> bytes | None:
        start = self.position
        end = min(len(self.data), start + maximum + 1)
        while self.position < end and self.data[self.position] != 0:
            self.position += 1
        require(self.position < end, "string-unterminated-or-over-limit")
        self.position += 1
        return bytes(self.data[start:self.position - 1]) if decode_version else None

    def align(self, boundary: int) -> None:
        padding = (-self.position) % boundary
        require(not any(self.take(padding)), "alignment-padding-not-zero")


def lz4_raw(data: bytes | memoryview, expected: int) -> bytes:
    """Decode a raw LZ4 block with exact input/output and overlap bounds."""
    source = memoryview(data)
    index, output, terminal = 0, bytearray(), False
    def extended(initial: int) -> int:
        nonlocal index
        size = initial
        if initial == 15:
            while True:
                require(index < len(source), "lz4-length-extension-truncated")
                value = source[index]
                index += 1
                size += value
                require(size <= expected, "lz4-length-over-output-limit")
                if value != 255:
                    break
        return size
    while index < len(source):
        token = source[index]
        index += 1
        literal = extended(token >> 4)
        require(literal <= len(source) - index and literal <= expected - len(output), "lz4-literal-out-of-bounds")
        output.extend(source[index:index + literal])
        index += literal
        if index == len(source):
            terminal = True
            break
        require(index <= len(source) - 2, "lz4-offset-truncated")
        offset = source[index] | source[index + 1] << 8
        index += 2
        require(0 < offset <= len(output), "lz4-offset-invalid")
        match = extended(token & 15) + 4
        require(match <= expected - len(output), "lz4-match-out-of-bounds")
        seed = bytes(output[-offset:])
        repeats = (match + offset - 1) // offset
        output.extend((seed * repeats)[:match])
    require(terminal and index == len(source) and len(output) == expected, "lz4-stream-or-output-size-mismatch")
    return bytes(output)


def decompress(data: bytes | memoryview, expected: int, codec: int, cap: int, limits: Limits) -> bytes:
    require(0 <= expected <= cap and 0 < len(data) <= limits.file_bytes, "codec-size-limit")
    require(codec in CODECS, "codec-unsupported")
    if codec == 0:
        require(len(data) == expected, "none-size-mismatch")
        return bytes(data)
    if codec in (2, 3):
        return lz4_raw(data, expected)
    require(len(data) >= 6, "lzma-properties-truncated")
    properties, dictionary = struct.unpack_from("<BI", data)
    require(properties < 225 and 4096 <= dictionary <= limits.lzma_dictionary, "lzma-properties-or-dictionary-limit")
    lc, remainder = properties % 9, properties // 9
    lp, pb = remainder % 5, remainder // 5
    require(lc <= 4 and lp <= 4 and pb <= 4 and lc + lp <= 4, "lzma-properties-unsupported")
    try:
        decoder = lzma.LZMADecompressor(format=lzma.FORMAT_RAW, filters=[{
            "id": lzma.FILTER_LZMA1, "dict_size": dictionary, "lc": lc, "lp": lp, "pb": pb}])
        output = decoder.decompress(bytes(data[5:]), max_length=expected + 1)
    except (lzma.LZMAError, ValueError):
        raise FormatError("lzma-decode-invalid") from None
    require(len(output) == expected and decoder.eof and not decoder.unused_data, "lzma-stream-or-output-size-mismatch")
    return output


def public_version(value: bytes) -> tuple[str | None, tuple[int, int, int] | None]:
    matched = UNITY_VERSION.fullmatch(value)
    return (value.decode("ascii"), tuple(int(matched[i]) for i in (1, 2, 3))) if matched else (None, None)


def modern_padding(version: tuple[int, int, int] | None) -> bool:
    return version is not None and (version[0] > 2022 or
        version[0] == 2022 and version >= (2022, 1, 1) or
        version[0] == 2021 and version >= (2021, 3, 2) or
        version[0] == 2020 and version >= (2020, 3, 34))


def serialized_metadata(prefix: bytes, size: int, limits: Limits) -> dict:
    """Only public version and integer header/platform fields; no type/object parser."""
    result = {"status": "unknown", "serializedObjectsRead": False}
    try:
        reader = Reader(prefix)
        metadata_size, file_size, version, data_offset = reader.value(">4I")
        require(9 <= version <= 23, "serialized-format-unsupported")
        endian, reserved = reader.value(">B3s")
        require(endian in (0, 1) and reserved == b"\0\0\0", "serialized-endian-or-reserved-invalid")
        if version >= 22:
            metadata_size, file_size, data_offset, _unused = reader.value(">Iqqq")
        metadata_start = reader.position
        require(file_size == size and 0 < metadata_size <= size - metadata_start and
                metadata_start + metadata_size <= data_offset <= size, "serialized-header-bounds-invalid")
        engine = reader.cstring(limits.version_bytes, decode_version=True)
        unity, _parsed = public_version(engine)
        require(unity is not None, "serialized-unity-version-unknown")
        target, = reader.value((">" if endian else "<") + "i")
        require(reader.position <= metadata_start + metadata_size, "serialized-platform-outside-metadata")
        result.update(status="integer-header-known", formatVersion=version, unityVersion=unity,
            metadataSize=metadata_size, fileSize=file_size, dataOffset=data_offset,
            declaredBuildTarget=target, declaredBuildTargetName={13: "Android", 5: "StandaloneWindows", 19: "StandaloneWindows64", 9: "iOS"}.get(target, "unknown"),
            declaredTargetIsAndroid=target == 13, runtimeTargetCompatibilityVerified=False)
    except (FormatError, struct.error) as error:
        result["errorCode"] = str(error) if isinstance(error, FormatError) else "serialized-header-truncated"
    return result


def inspect_unityfs(data: bytes, limits: Limits = Limits(), *, stripped_catalog_crc: int | None = None) -> dict:
    # A stripped format-8 header can be examined as a padding candidate only
    # with an independently pinned, nonzero catalog CRC. Acceptance requires
    # complete payload decoding and that exact CRC below. Default calls remain
    # strict; old/other unknown versions never enter this candidate path.
    require(stripped_catalog_crc is None or type(stripped_catalog_crc) is int and
            0 < stripped_catalog_crc <= 0xFFFFFFFF, "stripped-catalog-crc-invalid")
    require(32 <= len(data) <= limits.file_bytes, "file-size-limit")
    reader = Reader(data)
    signature = reader.cstring(16, decode_version=True)
    require(signature == b"UnityFS", "signature-unsupported")
    format_version, = reader.value(">I")
    require(format_version in (6, 7, 8), "unityfs-format-unsupported")
    player = reader.cstring(limits.version_bytes, decode_version=True)
    engine = reader.cstring(limits.version_bytes, decode_version=True)
    unity, version = public_version(engine)
    bundle_size, info_compressed, info_uncompressed, flags = reader.value(">q3I")
    require(bundle_size == len(data), "declared-bundle-size-mismatch")
    require(flags & ~0x3FF == 0 and flags & 0x40 and flags & 0x3F in CODECS, "archive-flags-or-codec-unsupported")
    stripped_candidate = bool(flags & 0x200 and not modern_padding(version) and
        format_version == 8 and engine == b"0.0.0" and player in (b"0.0.0", b"5.x.x") and
        stripped_catalog_crc is not None)
    require(not flags & 0x200 or modern_padding(version) or stripped_candidate,
            "old-or-unknown-padding-encryption-semantics")
    require(0 < info_compressed <= limits.info_bytes and 24 <= info_uncompressed <= limits.info_bytes,
            "block-info-size-limit")
    if format_version >= 7 or version is not None and version[0] == 2019 and version >= (2019, 4, 15):
        reader.align(16)
    header_end = reader.position
    at_end = bool(flags & 0x80)
    info_offset = len(data) - info_compressed if at_end else header_end
    require(header_end <= info_offset <= len(data) - info_compressed, "block-info-offset-invalid")
    info = decompress(memoryview(data)[info_offset:info_offset + info_compressed], info_uncompressed,
                      flags & 0x3F, limits.info_bytes, limits)
    metadata = Reader(info)
    metadata.take(16) # Reserved uncompressed-data hash is not a CRC and is not emitted.
    count, = metadata.value(">i")
    require(0 < count <= limits.block_count, "block-count-limit")
    blocks, total_uncompressed, total_compressed = [], 0, 0
    for _ in range(count):
        uncompressed, compressed, block_flags = metadata.value(">IIH")
        require(0 < uncompressed <= limits.block_bytes and 0 < compressed <= limits.block_bytes and
                block_flags & ~0x7F == 0 and block_flags & 0x3F in CODECS, "block-size-flags-or-codec-limit")
        total_uncompressed += uncompressed
        total_compressed += compressed
        require(total_uncompressed <= limits.total_uncompressed and total_compressed <= len(data), "total-block-size-limit")
        blocks.append((uncompressed, compressed, block_flags & 0x3F))
    nodes_count, = metadata.value(">i")
    require(0 <= nodes_count <= limits.node_count, "directory-node-count-limit")
    nodes = []
    for ordinal in range(nodes_count):
        offset, size, node_flags = metadata.value(">qqI")
        require(0 <= offset <= total_uncompressed and 0 <= size <= total_uncompressed - offset, "directory-node-out-of-bounds")
        metadata.cstring(limits.string_bytes) # Skip bytes; no resource/object names decoded.
        nodes.append((ordinal, offset, size, node_flags))
    require(metadata.position == len(info), "block-info-trailing-data-unknown")
    reader.position = header_end if at_end else info_offset + info_compressed
    if flags & 0x200:
        reader.align(16)
    data_offset = reader.position
    payload_end = info_offset if at_end else len(data)
    require(data_offset <= payload_end and total_compressed == payload_end - data_offset, "compressed-payload-coverage-mismatch")
    prefixes = {ordinal: bytearray() for ordinal, _offset, _size, node_flags in nodes if node_flags == 4}
    crc, decoded_offset = 0, 0
    for uncompressed, compressed, codec in blocks:
        block = decompress(reader.take(compressed), uncompressed, codec, limits.block_bytes, limits)
        crc = zlib.crc32(block, crc)
        for ordinal, offset, size, _flags in nodes:
            if ordinal not in prefixes:
                continue
            begin = max(offset, decoded_offset)
            end = min(offset + min(size, limits.serialized_prefix), decoded_offset + uncompressed)
            if begin < end:
                prefixes[ordinal].extend(block[begin - decoded_offset:end - decoded_offset])
        decoded_offset += uncompressed
    require(reader.position == payload_end and decoded_offset == total_uncompressed, "decoded-payload-coverage-mismatch")
    if stripped_candidate:
        require(crc & 0xFFFFFFFF == stripped_catalog_crc, "stripped-header-catalog-crc-mismatch")
    serialized = []
    for ordinal, _offset, size, node_flags in nodes:
        if node_flags == 4:
            serialized.append(dict(ordinal=ordinal, **serialized_metadata(bytes(prefixes[ordinal]), size, limits)))
    return {"formatVersion": format_version, "unityVersion": unity or "unknown",
        "playerVersion": "5.x.x" if player == b"5.x.x" else "unknown",
        "archiveFlags": flags, "blockInfoAtEnd": at_end, "dataOffset": data_offset,
        "strippedHeaderAlignmentResolvedByCatalogCrc": stripped_candidate,
        "blockInfoCodec": CODECS[flags & 0x3F], "blockCodecs": sorted({CODECS[b[2]] for b in blocks}),
        "blockCount": count, "directoryNodeCount": nodes_count,
        "uncompressedDataBytes": total_uncompressed, "computedCrc32": crc & 0xFFFFFFFF,
        "computedCrc32Hex": f"{crc & 0xFFFFFFFF:08x}",
        "crcScope": "ordered uncompressed data blocks, excluding UnityFS header and block/directory metadata",
        "directoryNamesDecoded": False, "serializedMetadata": serialized,
        "serializedHeaderAssessmentComplete": bool(serialized) and all(item["status"] == "integer-header-known" for item in serialized),
        "runtimeBundleDecodeVerified": False, "runtimeIoCallerVerified": False}


def stable_input(path: Path, expected_sha: str, expected_size: int, limits: Limits) -> bytes:
    require(path.is_absolute() and not path.is_symlink(), "input-path-invalid")
    require(os.name != "nt" or path.drive.lower() == "e:", "actual-input-must-be-e-drive-copy")
    require(HEX64.fullmatch(expected_sha) is not None and type(expected_size) is int and
            32 <= expected_size <= limits.file_bytes, "input-fingerprint-or-size-invalid")
    with path.open("rb") as stream:
        before = os.fstat(stream.fileno())
        require(stat.S_ISREG(before.st_mode) and before.st_size == expected_size, "input-type-or-size-mismatch")
        data = stream.read(limits.file_bytes + 1)
        after = os.fstat(stream.fileno())
    signature = lambda value: (value.st_dev, value.st_ino, value.st_size, value.st_mtime_ns)
    require(signature(before) == signature(after) == signature(path.stat()) and len(data) == expected_size,
            "input-changed-during-read")
    require(hashlib.sha256(data).hexdigest() == expected_sha, "input-sha256-mismatch")
    return data


def write_json(path: Path, document: dict) -> None:
    require(path.is_absolute() and path.parent.is_dir() and not path.exists(), "output-must-be-new-absolute-file")
    require(os.name != "nt" or path.drive.lower() == "e:", "output-must-use-e-drive")
    pending = path.with_name(path.name + ".pending")
    with pending.open("x", encoding="utf-8") as target:
        json.dump(document, target, ensure_ascii=True, indent=2)
        target.write("\n")
        target.flush()
        os.fsync(target.fileno())
    os.link(pending, path)
    try:
        pending.unlink()
    except OSError:
        pass


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path)
    parser.add_argument("--expect-sha256", required=True)
    parser.add_argument("--expect-size", required=True, type=int)
    parser.add_argument("--catalog-crc", required=True, type=lambda value: int(value, 0))
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    limits = Limits()
    report = {"schemaVersion": 1, "toolVersion": TOOL_VERSION, "status": "unknown", "limits": asdict(limits),
        "source": str(args.input), "expectedSha256": args.expect_sha256, "expectedSize": args.expect_size,
        "catalogCrc32": args.catalog_crc, "catalogCrcMatches": None, "sourceSha256Verified": False,
        "providerExecuted": False, "deviceAccessed": False, "networkUsed": False,
        "serializedObjectsRead": False, "runtimeBundleDecodeVerified": False, "runtimeIoCallerVerified": False}
    code = 2
    try:
        require(0 <= args.catalog_crc <= 0xFFFFFFFF, "catalog-crc-out-of-range")
        data = stable_input(args.input, args.expect_sha256, args.expect_size, limits)
        report["sourceSha256Verified"] = True
        # Zero disables comparison and cannot establish stripped-header layout.
        evidence = report["unityfs"] = inspect_unityfs(
            data, limits, stripped_catalog_crc=args.catalog_crc or None)
        report["catalogCrcEnabled"] = args.catalog_crc != 0
        matched = evidence["computedCrc32"] == args.catalog_crc if args.catalog_crc else None
        report["catalogCrcMatches"] = matched
        report["status"] = "crc-match" if matched is True else "crc-mismatch" if matched is False else "crc-computed-catalog-disabled"
        code = 3 if matched is False else 0
    except (FormatError, ValueError, TypeError, OSError, struct.error) as error:
        report["errorCode"] = str(error) if isinstance(error, FormatError) else type(error).__name__
    write_json(args.output, report)
    print(json.dumps({key: report[key] for key in ("status", "sourceSha256Verified", "catalogCrcMatches")}, sort_keys=True))
    return code


if __name__ == "__main__":
    sys.exit(main())
