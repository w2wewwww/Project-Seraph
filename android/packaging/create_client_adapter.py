"""Build small, fingerprint-bound local APK adapters; original game payloads stay outside source."""
from __future__ import annotations

import argparse
import difflib
import hashlib
import json
import re
import struct
import zipfile
from pathlib import Path

from axml import Manifest
from client_profiles import ANDROID, PACKAGE, fingerprint, program
from repackage import sha256, signature_entry

MAX_BYTES = 64 * 1024 * 1024
REPLACE = {"AndroidManifest.xml", "resources.arsc", "classes2.dex"}
ADD = {"assets/seraph/profile.json", "assets/seraph/THIRD_PARTY_NOTICES.md",
       "lib/arm64-v8a/libseraph_bootstrap.so", "lib/arm64-v8a/libshadowhook.so",
       "lib/arm64-v8a/libshadowhook_nothing.so"}

def require(value: bool, reason: str) -> None:
    if not value:
        raise ValueError(reason)

def binary_patch(source: bytes, target: bytes) -> bytes:
    require(0 < len(source) <= MAX_BYTES and 0 < len(target) <= MAX_BYTES, "Patch size boundary")
    edits = []
    if len(source) == len(target):
        start = None
        for i, (a, b) in enumerate(zip(source, target)):
            if a != b and start is None:
                start = i
            elif a == b and start is not None:
                edits.append((start, i, start, i)); start = None
        if start is not None:
            edits.append((start, len(source), start, len(target)))
        merged = []
        for item in edits:
            if merged and item[0] - merged[-1][1] <= 8:
                prior = merged.pop(); item = (prior[0], item[1], prior[2], item[3])
            merged.append(item)
        edits = merged
    else:
        require(max(len(source), len(target)) <= 1024 * 1024, "Only bounded manifest edits may change length")
        # The original and rebuilt AXML are small. Larger DEX/resource-table edits retain their length.
        edits = [(i, j, a, b) for op, i, j, a, b in
                 difflib.SequenceMatcher(None, source, target, autojunk=True).get_opcodes() if op != "equal"]
    require(len(edits) <= 8192, "Too many patch records")
    header = struct.pack(">4sII32s32sI", b"SBP1", len(source), len(target),
                         hashlib.sha256(source).digest(), hashlib.sha256(target).digest(), len(edits))
    result = header + b"".join(struct.pack(">III", i, j-i, b-a) + target[a:b] for i, j, a, b in edits)
    require(len(result) <= MAX_BYTES, "Patch literal size boundary")
    return result

def stable_entry_hash(archive: zipfile.ZipFile, name: str) -> str:
    digest = hashlib.sha256()
    with archive.open(name) as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()

def create(source_root: Path, target_root: Path, selected: dict, output: Path) -> dict:
    require(not output.exists() and not output.resolve().is_relative_to(ANDROID.parent.resolve()), "Use a new adapter output outside source")
    inputs = sorted(source_root.glob("*.apk"))
    require(1 <= len(inputs) <= 64 and {p.name for p in inputs} == {p.name for p in target_root.glob("*.apk")} and
            any(p.name == "base.apk" for p in inputs), "Complete original and target APK sets required")
    output.mkdir(parents=True)
    sources, assets = [], {}
    def asset(data: bytes) -> dict:
        digest = hashlib.sha256(data).hexdigest(); name = "payloads/" + digest
        if name not in assets:
            path = output / name; path.parent.mkdir(exist_ok=True); path.write_bytes(data); assets[name] = len(data)
        return {"asset": name, "bytes": len(data), "sha256": digest}
    for path in inputs:
        require(not path.is_symlink() and re.fullmatch(r"(?:base|split_[A-Za-z0-9_.-]+)\.apk", path.name) is not None, "Original APK boundary")
        target = target_root / path.name
        require(not target.is_symlink(), "Target APK boundary")
        with zipfile.ZipFile(path) as original, zipfile.ZipFile(target) as rebuilt:
            a, b = original.namelist(), rebuilt.namelist()
            require(len(a) == len(set(a)) and len(b) == len(set(b)), "Duplicate APK entry")
            identity = Manifest(original.read("AndroidManifest.xml")).identity()
            clone = Manifest(rebuilt.read("AndroidManifest.xml")).identity()
            require(identity.get("package") == "com.heavenburnsred" and clone.get("package") == PACKAGE and
                    identity.get("versionCode") == clone.get("versionCode") == selected["versionCode"] and
                    identity.get("split", "") == clone.get("split", ""), "Adapter APK identity mismatch")
            source_names = {n for n in a if not signature_entry(n)}
            target_names = {n for n in b if not signature_entry(n)}
            require(source_names <= target_names, "Adapter cannot remove original game entries")
            next_dex = max([int(m.group(1) or "1") for n in a if (m := re.fullmatch(r"classes(\d*)\.dex", n))], default=0) + 1
            dex_name = f"classes{next_dex if next_dex > 1 else ''}.dex"
            additions, replacements = [], []
            for name in sorted(target_names - source_names):
                require(name in ADD or name == dex_name, "Unapproved adapter addition: " + name)
                data = rebuilt.read(name)
                require(0 < len(data) <= MAX_BYTES, "Adapter addition size")
                additions.append({"entry": name, **asset(data)})
            for name in sorted(source_names):
                if name.endswith("/"):
                    continue
                old, new = original.getinfo(name), rebuilt.getinfo(name)
                if old.file_size == new.file_size and old.CRC == new.CRC:
                    # CRC is a fast filter only; retained game entries are also compared by SHA-256.
                    require(stable_entry_hash(original, name) == stable_entry_hash(rebuilt, name), "Retained payload changed")
                    continue
                require(name in REPLACE and (name != "classes2.dex" or path.name == "base.apk"), "Unapproved adapter replacement: " + name)
                source, result = original.read(name), rebuilt.read(name)
                replacements.append({"entry": name, "targetBytes": len(result), "targetSha256": hashlib.sha256(result).hexdigest(),
                                     **asset(binary_patch(source, result))})
            if path.name == "base.apk":
                profile = json.loads(rebuilt.read("assets/seraph/profile.json"))
                require(profile.get("programProfileId") == selected["id"] and profile.get("updateProtocol") == 1, "Update-aware client profile required")
            sources.append({"name": path.name, "split": identity.get("split") or "base", "bytes": path.stat().st_size,
                            "sha256": sha256(path), "replacements": replacements, "additions": additions})
    document = {"schemaVersion": 1, "kind": "seraph-local-client-adapter", "sourcePackage": "com.heavenburnsred",
                "package": PACKAGE, "programProfileId": selected["id"], "fingerprint": fingerprint(selected), "sources": sources}
    (output / "adapter.json").write_text(json.dumps(document, sort_keys=True, separators=(",", ":")) + "\n", encoding="utf-8")
    return {"adapter": str(output), "programProfileId": selected["id"], "apks": len(sources), "assetBytes": sum(assets.values()),
            "adapterSha256": sha256(output / "adapter.json")}

def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True); parser.add_argument("--target", type=Path, required=True)
    parser.add_argument("--program-id", required=True); parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(create(args.source, args.target, program(args.program_id), args.output), indent=2))

if __name__ == "__main__":
    main()
