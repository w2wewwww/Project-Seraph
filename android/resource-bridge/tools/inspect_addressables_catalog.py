"""Offline, bounded inspection of Addressables 2.9.1 binary catalog locations.

Format evidence: Unity com.unity.addressables 2.9.1, ContentCatalogData.cs and
BinaryStorageBuffer.cs. This independent data parser never loads an assembly,
initializes a provider, accesses a device, downloads data, or reads app state.
"""
from __future__ import annotations

import argparse
from collections import Counter, deque
from dataclasses import asdict, dataclass
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import struct
import sys
import zipfile

TOOL_VERSION = "0.1.0"
NULL = 0xFFFFFFFF
UNICODE = 0x80000000
DYNAMIC = 0x40000000
OFFSET_MASK = 0x3FFFFFFF
# This Android catalog's observed magic is nameof(ContentCatalogData).GetHashCode().
# The source does not specify a portable numeric magic; version/fingerprint gates
# are mandatory and a different build/platform must supply its verified magic.
ANDROID_MAGIC = 0x0DE38942
MEMBERS = {
    "catalog.bin": "assets/assetpack/aa/catalog.bin",
    "catalog.hash": "assets/assetpack/aa/catalog.hash",
    "settings.json": "assets/assetpack/aa/settings.json",
}
HEX32 = re.compile(r"[0-9a-f]{32}\Z")
HEX64 = re.compile(r"[0-9a-f]{64}\Z")
BUNDLE_PROVIDER = "UnityEngine.ResourceManagement.ResourceProviders.AssetBundleProvider"
BUNDLE_TYPE = "UnityEngine.ResourceManagement.ResourceProviders.IAssetBundleResource"
BUNDLE_OPTIONS = "UnityEngine.ResourceManagement.ResourceProviders.AssetBundleRequestOptions"


class CatalogError(ValueError):
    """Fixed diagnostic code, without resource/SDK contents."""


def require(condition: bool, code: str) -> None:
    if not condition:
        raise CatalogError(code)


@dataclass(frozen=True)
class Limits:
    catalog_bytes: int = 64 * 1024 * 1024
    json_bytes: int = 16 * 1024 * 1024
    keys: int = 250_000
    locations: int = 250_000
    array_items: int = 250_000
    total_array_items: int = 2_000_000
    dependency_edges: int = 2_000_000
    string_bytes: int = 16_384
    dynamic_parts: int = 128
    decoded_chars: int = 32_000_000
    operations: int = 8_000_000
    graph_depth: int = 256
    graph_steps: int = 4_000_000


class Reader:
    def __init__(self, data: bytes, limits: Limits):
        require(32 <= len(data) <= limits.catalog_bytes, "catalog-size-out-of-range")
        self.data, self.limits = data, limits
        self.operations = self.decoded_chars = self.total_array_items = 0
        self.strings: dict[tuple[int, str], str | None] = {}
        self.arrays: dict[tuple[int, str], tuple] = {}
        self.types: dict[int, tuple[str, str]] = {}

    def tick(self) -> None:
        self.operations += 1
        require(self.operations <= self.limits.operations, "reader-operation-limit")

    def span(self, offset: int, size: int) -> memoryview:
        self.tick()
        require(isinstance(offset, int) and isinstance(size, int) and
                0 <= offset <= OFFSET_MASK and 0 <= size <= len(self.data) and
                offset <= len(self.data) - size, "offset-or-length-out-of-bounds")
        return memoryview(self.data)[offset:offset + size]

    def value(self, offset: int, fmt: str) -> tuple:
        return struct.unpack(fmt, self.span(offset, struct.calcsize(fmt)))

    def array(self, offset: int, fmt: str, maximum: int | None = None) -> tuple:
        if offset == NULL:
            return ()
        key = (offset, fmt)
        if key in self.arrays:
            result = self.arrays[key]
            require(maximum is None or len(result) <= maximum, "array-count-limit")
            return result
        require(4 <= offset <= OFFSET_MASK, "array-offset-invalid")
        byte_count, = self.value(offset - 4, "<I")
        item_size = struct.calcsize(fmt)
        require(byte_count % item_size == 0, "array-length-not-divisible")
        count = byte_count // item_size
        require(count <= min(maximum or self.limits.array_items, self.limits.array_items),
                "array-count-limit")
        self.total_array_items += count
        require(self.total_array_items <= self.limits.total_array_items, "total-array-item-limit")
        payload = self.span(offset, byte_count)
        result = tuple(struct.iter_unpack(fmt, payload))
        self.arrays[key] = result
        return result

    def plain_string(self, identifier: int) -> str | None:
        if identifier == NULL:
            return None
        require(identifier & DYNAMIC == 0, "dynamic-leaf-string-invalid")
        offset = identifier & OFFSET_MASK
        require(offset >= 4, "string-offset-invalid")
        size, = self.value(offset - 4, "<I")
        require(size <= self.limits.string_bytes, "string-byte-limit")
        payload = self.span(offset, size)
        try:
            if identifier & UNICODE:
                require(size % 2 == 0, "utf16-length-invalid")
                text = bytes(payload).decode("utf-16-le", "strict")
            else:
                text = bytes(payload).decode("ascii", "strict")
        except UnicodeError:
            raise CatalogError("string-encoding-invalid") from None
        require("\0" not in text, "string-nul-invalid")
        return text

    def string(self, identifier: int, separator: str = "") -> str | None:
        key = (identifier, separator)
        if key in self.strings:
            return self.strings[key]
        if identifier == NULL:
            result = None
        elif identifier & DYNAMIC:
            require(separator and identifier & UNICODE == 0, "dynamic-string-flags-invalid")
            parts, visited = [], set()
            current = identifier
            while current != NULL:
                self.tick()
                require(current & UNICODE == 0, "dynamic-next-flags-invalid")
                offset = current & OFFSET_MASK
                require(offset not in visited, "dynamic-string-cycle")
                visited.add(offset)
                require(len(visited) <= self.limits.dynamic_parts, "dynamic-string-depth-limit")
                string_id, current = self.value(offset, "<II")
                part = self.plain_string(string_id)
                require(part is not None, "dynamic-string-null-part")
                parts.append(part)
                require(sum(map(len, parts)) + len(parts) - 1 <= self.limits.string_bytes,
                        "dynamic-string-length-limit")
            result = separator.join(reversed(parts))
        else:
            result = self.plain_string(identifier)
        if result is not None:
            self.decoded_chars += len(result)
            require(self.decoded_chars <= self.limits.decoded_chars, "decoded-character-limit")
        self.strings[key] = result
        return result

    def declared_type(self, offset: int) -> tuple[str, str]:
        require(offset != NULL, "type-offset-null")
        if offset in self.types:
            return self.types[offset]
        assembly_id, class_id = self.value(offset, "<II")
        assembly = self.string(assembly_id, ".")
        class_name = self.string(class_id, ".")
        require(assembly is not None and class_name is not None, "declared-type-null")
        result = (assembly, class_name)
        self.types[offset] = result
        return result

    def typed_object(self, offset: int) -> tuple[tuple[str, str], int] | None:
        if offset == NULL:
            return None
        type_id, payload_id = self.value(offset, "<II")
        declared = self.declared_type(type_id)
        if payload_id != NULL:
            self.span(payload_id, 1)
        return declared, payload_id

    def key(self, offset: int) -> tuple:
        typed = self.typed_object(offset)
        require(typed is not None and typed[1] != NULL, "key-object-null")
        (_assembly, name), payload = typed
        if name == "System.String":
            string_id, separator_value, _padding = self.value(payload, "<IHH")
            require(separator_value in [0, 47, 92, 46, 45, 95, 44], "key-separator-unsupported")
            text = self.string(string_id, chr(separator_value) if separator_value else "")
            require(text is not None, "key-string-null")
            return name, text
        if name in {"System.Int32", "System.Int64", "System.Boolean"}:
            fmt = {"System.Int32": "<i", "System.Int64": "<q", "System.Boolean": "<B"}[name]
            value, = self.value(payload, fmt)
            require(name != "System.Boolean" or value in {0, 1}, "key-boolean-invalid")
            return name, value
        if name == "UnityEngine.Hash128":
            return name, bytes(self.span(payload, 16)).hex()
        raise CatalogError("key-type-unsupported")


@dataclass(frozen=True)
class Location:
    offset: int
    primary_key: str | None
    internal_id: str | None
    provider: str | None
    resource_type: str
    dependency_set_offset: int
    dependency_offsets: tuple[int, ...]
    extra_type: str | None
    bundle_name: str | None
    bundle_hash_memory_hex: str | None
    bundle_size: int | None


def parse_catalog(data: bytes, limits: Limits = Limits(), magic: int = ANDROID_MAGIC) -> tuple[Reader, dict[int, Location], dict]:
    reader = Reader(data, limits)
    actual_magic, version, keys_id, locator_id, instance_id, scene_id, init_id, build_id = reader.value(0, "<8I")
    require(actual_magic == magic, "catalog-magic-mismatch")
    require(version == 2, "catalog-format-version-unsupported")
    reader.string(locator_id)
    reader.string(build_id)
    # Validate declared header references; provider initialization records remain
    # opaque and are never instantiated or interpreted as code.
    for offset in [instance_id, scene_id]:
        if offset != NULL:
            reader.span(offset, 1)
    for (offset,) in reader.array(init_id, "<I"):
        reader.span(offset, 1)
    key_rows = reader.array(keys_id, "<II", limits.keys)
    require(bool(key_rows), "catalog-key-table-empty")
    keys, pending, queued = set(), deque(), set()
    def enqueue(offset: int) -> None:
        require(offset != NULL, "location-offset-null")
        if offset not in queued:
            require(len(queued) < limits.locations, "queued-location-limit")
            reader.span(offset, 28)
            queued.add(offset)
            pending.append(offset)
    for key_id, set_id in key_rows:
        key = reader.key(key_id)
        require(key not in keys, "duplicate-catalog-key")
        keys.add(key)
        roots = reader.array(set_id, "<I")
        require(bool(roots), "key-location-set-empty")
        for (offset,) in roots:
            enqueue(offset)
    locations: dict[int, Location] = {}
    dependency_sets: dict[int, tuple[int, ...]] = {}
    edges = 0
    while pending:
        offset = pending.popleft()
        if offset in locations:
            continue
        require(offset != NULL and len(locations) < limits.locations, "location-count-or-null-limit")
        primary_id, internal_id, provider_id, dep_id, _dep_hash, extra_id, type_id = reader.value(offset, "<IIIIiII")
        if dep_id not in dependency_sets:
            dependencies = tuple(value for (value,) in reader.array(dep_id, "<I"))
            require(len(set(dependencies)) == len(dependencies), "duplicate-location-dependency")
            require(NULL not in dependencies, "dependency-offset-null")
            dependency_sets[dep_id] = dependencies
        dependencies = dependency_sets[dep_id]
        edges += len(dependencies)
        require(edges <= limits.dependency_edges, "dependency-edge-limit")
        resource_type = reader.declared_type(type_id)[1]
        typed = reader.typed_object(extra_id)
        extra_type = typed[0][1] if typed else None
        bundle_name = bundle_hash = bundle_size = None
        if extra_type == BUNDLE_OPTIONS:
            require(typed[1] != NULL, "bundle-options-null")
            hash_id, name_id, _crc, bundle_size, common_id = reader.value(typed[1], "<5I")
            bundle_hash = bytes(reader.span(hash_id, 16)).hex()
            bundle_name = reader.string(name_id, "_")
            require(bundle_name is not None, "bundle-name-null")
            reader.value(common_id, "<hBBi")
        location = Location(offset, reader.string(primary_id, "/"), reader.string(internal_id, "/"),
                            reader.string(provider_id, "."), resource_type, dep_id, dependencies,
                            extra_type, bundle_name, bundle_hash, bundle_size)
        locations[offset] = location
        for dependency in dependencies:
            enqueue(dependency)
    validate_graph(locations, limits)
    return reader, locations, {"formatVersion": version, "magic": f"{actual_magic:08x}",
        "keyCount": len(keys), "locationCount": len(locations), "dependencyEdges": edges,
        "declaredTypes": len(reader.types), "readerOperations": reader.operations,
        "decodedCharacters": reader.decoded_chars, "totalArrayItems": reader.total_array_items,
        "providerInitializationRecordsDecoded": False, "assembliesLoaded": False}


def validate_graph(locations: dict[int, Location], limits: Limits) -> None:
    colors: dict[int, int] = {}
    steps = 0
    for root in locations:
        if colors.get(root) == 2:
            continue
        colors[root] = 1
        stack = [(root, iter(locations[root].dependency_offsets))]
        while stack:
            steps += 1
            require(steps <= limits.graph_steps, "graph-step-limit")
            require(len(stack) <= limits.graph_depth, "graph-depth-limit")
            node, iterator = stack[-1]
            target = next(iterator, None)
            if target is None:
                colors[node] = 2
                stack.pop()
                continue
            require(target in locations, "dependency-target-not-parsed")
            require(colors.get(target) != 1, "dependency-graph-cycle")
            if colors.get(target) != 2:
                colors[target] = 1
                stack.append((target, iter(locations[target].dependency_offsets)))


def canonical_bundle(location: Location, game_version: str) -> tuple[str, str] | None:
    if location.resource_type != BUNDLE_TYPE or location.provider != BUNDLE_PROVIDER or location.extra_type != BUNDLE_OPTIONS:
        return None
    require(re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", game_version) is not None, "game-version-invalid")
    remote = re.fullmatch(r"https://assets/" + re.escape(game_version) + r"/Android/([0-9a-f]{32})\.bundle", location.internal_id or "")
    if remote:
        return "remote-public-bundle", remote[1]
    local = re.fullmatch(r"\{UnityEngine.AddressableAssets.Addressables.RuntimePath\}/Android/([0-9a-f]{32})\.bundle", location.internal_id or "")
    return ("apk-local-bundle", local[1]) if local else None


def analyze_coverage(locations: dict[int, Location], known: dict, inventory: dict, limits: Limits) -> tuple[dict, dict | None]:
    require(isinstance(known, dict) and isinstance(inventory, dict), "known-or-inventory-schema-invalid")
    require(isinstance(known.get("entries"), list) and isinstance(inventory.get("entries"), list),
            "known-or-inventory-entry-schema-invalid")
    entries = known["entries"]
    require(0 < len(entries) <= limits.locations, "known-count-invalid")
    for entry in entries:
        require(isinstance(entry, dict) and isinstance(entry.get("cacheKey"), str) and
                isinstance(entry.get("version"), str) and type(entry.get("expectedSize")) is int and
                type(entry.get("expectedMtimeUnix")) is int and
                8 <= entry["expectedSize"] <= (1 << 63) - 1 and
                0 <= entry["expectedMtimeUnix"] <= (1 << 31) - 1, "known-entry-schema-invalid")
    pairs = {(entry["cacheKey"], entry["version"]) for entry in entries}
    require(len(pairs) == len(entries), "known-duplicate-pair")
    require(all(HEX32.fullmatch(k) and HEX32.fullmatch(v) for k, v in pairs), "known-identifier-invalid")
    game_version = inventory["gameVersion"]
    require(isinstance(game_version, str) and re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", game_version) is not None,
            "inventory-game-version-invalid")
    by_version: dict[str, list[dict]] = {}
    for item in inventory["entries"]:
        require(isinstance(item, dict) and isinstance(item.get("cacheKey"), str) and
                isinstance(item.get("version"), str) and isinstance(item.get("relativePath"), str) and
                type(item.get("size")) is int and type(item.get("mtimeUnix")) is int,
                "inventory-entry-schema-invalid")
        require(HEX32.fullmatch(item["cacheKey"]) is not None and HEX32.fullmatch(item["version"]) is not None,
                "inventory-identifier-invalid")
        require(item["relativePath"] == f'{item["cacheKey"]}/{item["version"]}/__data', "inventory-path-invalid")
        require(item["regularFileObserved"] is True and 8 <= item["size"] <= (1 << 63) - 1 and
                0 <= item["mtimeUnix"] <= (1 << 31) - 1, "inventory-metadata-invalid")
        by_version.setdefault(item["version"], []).append(item)
    bundle_locations: dict[str, list[int]] = {}
    recognized = {}
    for offset, location in locations.items():
        identity = canonical_bundle(location, game_version)
        if identity:
            recognized[offset] = identity
            if identity[0] == "remote-public-bundle":
                bundle_locations.setdefault(identity[1], []).append(offset)
    rows, seed_offsets = [], []
    for entry in entries:
        matches = bundle_locations.get(entry["version"], [])
        mapped = by_version.get(entry["version"], [])
        exact = len(matches) == 1 and len(mapped) == 1 and mapped[0]["cacheKey"] == entry["cacheKey"] and \
            mapped[0]["size"] == entry["expectedSize"] and mapped[0]["mtimeUnix"] == entry["expectedMtimeUnix"]
        rows.append({"cacheKey": entry["cacheKey"], "version": entry["version"],
                     "semanticLocationCount": len(matches), "inventoryMatchCount": len(mapped),
                     "uniqueLocationAndKnownMetadataMatch": exact})
        if exact:
            seed_offsets.extend(matches)
    reliable = all(row["uniqueLocationAndKnownMetadataMatch"] for row in rows)
    summary = {"knownCount": len(entries), "knownSemanticMatches": sum(row["semanticLocationCount"] > 0 for row in rows),
               "knownReliableMatches": sum(row["uniqueLocationAndKnownMetadataMatch"] for row in rows),
               "canonicalRemoteBundleLocations": sum(kind == "remote-public-bundle" for kind, _ in recognized.values()),
               "canonicalApkBundleLocations": sum(kind == "apk-local-bundle" for kind, _ in recognized.values()),
               "allKnownCoverageReliable": reliable, "rows": rows,
               "candidateOutputEligible": reliable, "candidateOutputWritten": False,
               "knownBundleLocationsWithDependencies": sum(bool(locations[offset].dependency_offsets) for offset in seed_offsets),
               "candidateGraphScope": "forward closure of known bundle locations only",
               "cachedOrRemoteCatalogClosureProven": False}
    if not reliable:
        summary["candidateSuppressionReason"] = "known-semantic-location-or-metadata-coverage-incomplete"
        return summary, None
    visited, pending = set(), deque(seed_offsets)
    while pending:
        offset = pending.popleft()
        if offset in visited:
            continue
        require(len(visited) < limits.locations, "candidate-traversal-node-limit")
        visited.add(offset)
        pending.extend(locations[offset].dependency_offsets)
        require(len(pending) <= limits.dependency_edges, "candidate-traversal-queue-limit")
    candidates, missing, ambiguous, unsupported = [], [], [], []
    for offset in sorted(visited):
        location = locations[offset]
        if location.resource_type != BUNDLE_TYPE:
            continue
        identity = recognized.get(offset)
        if identity is None:
            unsupported.append({"locationOffset": offset, "reason": "bundle-location-not-canonical-supported-remote-or-apk"})
            continue
        kind, version = identity
        if kind == "apk-local-bundle" or any(pair[1] == version for pair in pairs):
            continue
        matched = by_version.get(version, [])
        if not matched:
            missing.append({"version": version, "locationOffset": offset})
        elif len(matched) != 1:
            ambiguous.append({"version": version, "locationOffset": offset, "inventoryMatches": len(matched)})
        else:
            item = matched[0]
            candidates.append({"cacheKey": item["cacheKey"], "version": version,
                "relativePath": item["relativePath"], "expectedSize": item["size"],
                "expectedMtimeUnix": item["mtimeUnix"], "locationOffset": offset,
                "dependencyLocationOffsets": list(location.dependency_offsets),
                "freshRootSourceObservationRequired": True, "approvedForProfile": False})
    result = {"candidateCount": len(candidates), "candidateBytes": sum(c["expectedSize"] for c in candidates),
              "reachableLocationsFromKnownSeeds": len(visited), "entries": candidates,
              "missingInventory": missing, "ambiguousInventory": ambiguous, "unsupportedBundleLocations": unsupported,
              "approvedForProfile": False, "freshSourceValidationPerformed": False,
              "graphScope": "reachable graph in this pinned APK catalog only", "fullDependencyClosureProven": False}
    return summary, result


def stable_bytes(path: Path, maximum: int, expected_sha: str | None = None) -> tuple[bytes, dict]:
    require(path.is_absolute() and not path.is_symlink(), "input-path-invalid-or-symlink")
    with path.open("rb") as stream:
        before = os.fstat(stream.fileno())
        require(stat.S_ISREG(before.st_mode) and before.st_size <= maximum, "input-size-or-type-invalid")
        data = stream.read(maximum + 1)
        after = os.fstat(stream.fileno())
    current = path.stat()
    fields = lambda value: (value.st_dev, value.st_ino, value.st_size, value.st_mtime_ns)
    require(fields(before) == fields(after) == fields(current) and len(data) == before.st_size, "input-changed-during-read")
    digest = hashlib.sha256(data).hexdigest()
    require(expected_sha is None or digest == expected_sha, "input-sha256-mismatch")
    return data, {"path": str(path), "bytes": len(data), "sha256": digest}


def apk_hash(path: Path) -> tuple[str, tuple]:
    require(path.is_absolute() and not path.is_symlink(), "apk-path-invalid-or-symlink")
    with path.open("rb") as source:
        before = os.fstat(source.fileno())
        require(stat.S_ISREG(before.st_mode) and before.st_size <= 2 * 1024**3, "apk-size-or-type-invalid")
        digest = hashlib.sha256()
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
        after = os.fstat(source.fileno())
    signature = lambda st: (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    require(signature(before) == signature(after) == signature(path.stat()), "apk-changed-during-hash")
    return digest.hexdigest(), signature(before)


def extract_metadata(apk: Path, expected: dict[str, str], output: Path, limits: Limits) -> tuple[bytes, dict, dict]:
    digest, signature = apk_hash(apk)
    require(digest == expected["apk"], "apk-sha256-mismatch")
    records, extracted = [], {}
    with zipfile.ZipFile(apk) as archive:
        require(len(archive.infolist()) <= 100_000, "apk-entry-count-limit")
        for short, member in MEMBERS.items():
            selected = [item for item in archive.infolist() if item.filename == member]
            require(len(selected) == 1, "apk-member-missing-or-duplicate")
            info = selected[0]
            cap = limits.catalog_bytes if short == "catalog.bin" else (64 if short == "catalog.hash" else 64 * 1024)
            require(0 < info.file_size <= cap and info.compress_type in {0, 8} and not info.flag_bits & 1,
                    "apk-member-size-compression-or-encryption-invalid")
            require(stat.S_IFMT(info.external_attr >> 16) != stat.S_IFLNK, "apk-member-symlink")
            with archive.open(info) as source:
                data = source.read(cap + 1)
            require(len(data) == info.file_size, "apk-member-length-mismatch")
            member_sha = hashlib.sha256(data).hexdigest()
            require(member_sha == expected[short], "apk-member-sha256-mismatch")
            extracted[short] = data
            destination = output / short
            with destination.open("xb") as target:
                target.write(data)
            records.append({"member": member, "bytes": len(data), "sha256": member_sha,
                            "compression": info.compress_type, "crc32": f"{info.CRC:08x}"})
    current = apk.stat()
    require(signature == (current.st_dev, current.st_ino, current.st_size, current.st_mtime_ns), "apk-changed-during-extraction")
    require(re.fullmatch(rb"[0-9a-f]{32}", extracted["catalog.hash"]) is not None, "catalog-hash-text-invalid")
    settings = json.loads(extracted["settings.json"].decode("utf-8-sig"))
    require(settings.get("m_AddressablesVersion") == "2.9.1" and settings.get("m_buildTarget") == "Android",
            "settings-version-or-platform-mismatch")
    return extracted["catalog.bin"], settings, {"apkSha256": digest, "members": records,
        "catalogHashText": extracted["catalog.hash"].decode("ascii"),
        "catalogHashVerifiedAgainstUnityHashAlgorithm": False}


def write_json(path: Path, value: dict) -> None:
    """Commit one complete JSON artifact; a failure leaves only a .pending file."""
    require(not path.exists(), "output-artifact-already-exists")
    pending = path.with_name(path.name + ".pending")
    with pending.open("x", encoding="utf-8") as target:
        json.dump(value, target, ensure_ascii=False, indent=2)
        target.write("\n")
        target.flush()
        os.fsync(target.fileno())
    # Hard-link publication is no-replace on NTFS and POSIX local filesystems.
    # Do not downgrade this to rename-overwrite if the output filesystem rejects it.
    os.link(pending, path)
    try:
        pending.unlink()
    except OSError:
        # The full final JSON is already published; a retained owned staging
        # hard link does not turn a successful commit into an unreported one.
        pass


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apk", type=Path, required=True)
    for name in ["apk", "catalog", "hash", "settings", "known", "inventory"]:
        parser.add_argument(f"--expect-{name}-sha256", required=True)
    parser.add_argument("--known", type=Path, required=True)
    parser.add_argument("--inventory", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--expected-magic", type=lambda text: int(text, 0), default=ANDROID_MAGIC)
    args = parser.parse_args()
    limits = Limits()
    require(args.output.is_absolute() and not args.output.exists(), "output-must-be-new-absolute-directory")
    # This project's generated files and third-party/reference data belong on E:.
    require(os.name != "nt" or args.output.drive.lower() == "e:", "windows-output-must-use-e-drive")
    for name in ["apk", "catalog", "hash", "settings", "known", "inventory"]:
        require(HEX64.fullmatch(getattr(args, f"expect_{name}_sha256")) is not None, "expected-sha256-invalid")
    args.output.mkdir(parents=True, exist_ok=False)
    report = {"toolVersion": TOOL_VERSION, "limits": asdict(limits),
              "formatReference": "com.unity.addressables 2.9.1 binary catalog version 2",
              "sourceReadOnly": True, "networkUsed": False, "deviceAccessed": False,
              "providersInitialized": False, "sdkOrAccountDirectoriesRead": False,
              "brokerPermissionsChanged": False, "profileChanged": False,
              "officialPublishedContentDigestsVerified": False,
              "cachedOrRemoteCatalogClosureProven": False, "gameDecodeVerified": False,
              "candidateOutputWritten": False, "committedArtifacts": []}
    try:
        known_data, known_identity = stable_bytes(args.known, limits.json_bytes, args.expect_known_sha256)
        inventory_data, inventory_identity = stable_bytes(args.inventory, limits.json_bytes, args.expect_inventory_sha256)
        known, inventory = json.loads(known_data), json.loads(inventory_data)
        require(isinstance(known, dict) and isinstance(inventory, dict) and
                isinstance(inventory.get("entries"), list) and type(inventory.get("entryCount")) is int and
                len(inventory["entries"]) == inventory["entryCount"] <= limits.locations, "inventory-count-invalid")
        expected = {"apk": args.expect_apk_sha256, "catalog.bin": args.expect_catalog_sha256,
                    "catalog.hash": args.expect_hash_sha256, "settings.json": args.expect_settings_sha256}
        data, _settings, identity = extract_metadata(args.apk, expected, args.output, limits)
        report["inputs"] = {"apk": str(args.apk), "metadata": identity, "known": known_identity, "inventory": inventory_identity}
        _reader, locations, report["formatEvidence"] = parse_catalog(data, limits, args.expected_magic)
        coverage, candidates = analyze_coverage(locations, known, inventory, limits)
        report["coverage"] = coverage
        report["parsedLocationTypes"] = dict(Counter(location.resource_type for location in locations.values()))
        report["status"] = "parsed-known-coverage-reliable" if candidates is not None else "parsed-known-coverage-incomplete"
        # Graph contains offsets and type/provider metadata only, never full keys,
        # arbitrary InternalId strings, account contents or provider payload data.
        dependency_sets = {node.dependency_set_offset: node.dependency_offsets for node in locations.values()}
        write_json(args.output / "location-dependency-graph.json", {"graphScope": "this pinned APK catalog",
            "dependencySets": [{"offset": offset, "targets": list(targets)} for offset, targets in dependency_sets.items()],
            "locations": [{"offset": node.offset, "resourceType": node.resource_type,
                "provider": node.provider, "extraType": node.extra_type,
                "dependencySetOffset": node.dependency_set_offset} for node in locations.values()]})
        report["committedArtifacts"].append("location-dependency-graph.json")
        if candidates is not None:
            candidates["inputs"] = report["inputs"]
            write_json(args.output / "dependency-candidates.json", candidates)
            report["committedArtifacts"].append("dependency-candidates.json")
            report["candidateOutputWritten"] = coverage["candidateOutputWritten"] = True
        assessment_path = args.output / "assessment.json"
        if assessment_path.exists() or assessment_path.with_name(assessment_path.name + ".pending").exists():
            assessment_path = args.output / "failure-assessment.json"
        write_json(assessment_path, report)
        print(json.dumps({"status": report["status"], "formatEvidence": report["formatEvidence"],
            "knownCount": coverage["knownCount"], "knownReliableMatches": coverage["knownReliableMatches"],
            "candidateOutputWritten": coverage["candidateOutputWritten"]}, indent=2))
        return 0 if candidates is not None else 3
    except (CatalogError, ValueError, KeyError, TypeError, AttributeError, IndexError, OverflowError,
            OSError, zipfile.BadZipFile, struct.error) as error:
        report["status"] = "rejected"
        report["errorCode"] = str(error) if isinstance(error, CatalogError) else type(error).__name__
        # A successfully committed candidate remains accurately reported if a
        # later assessment write fails. A rejected assessment grants no approval.
        assessment_path = args.output / "assessment.json"
        if assessment_path.exists() or assessment_path.with_name(assessment_path.name + ".pending").exists():
            assessment_path = args.output / "failure-assessment.json"
        write_json(assessment_path, report)
        print(json.dumps({"status": "rejected", "errorCode": report["errorCode"]}))
        return 2


if __name__ == "__main__":
    sys.exit(main())
