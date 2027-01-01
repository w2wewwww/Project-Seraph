"""Build a signed, complete client/resource update; keys and outputs stay outside source."""
from __future__ import annotations
import argparse
import hashlib
import json
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
import zipfile

from axml import Manifest
from client_profiles import describe_apks, ANDROID, PACKAGE, VERSION, fingerprint, program, registry, validate_client_profile

sys.path.insert(0, str(ANDROID / "resource-bridge/tools"))
from inspect_addressables_catalog import BUNDLE_TYPE, canonical_bundle, parse_catalog

MAX_TOTAL = 20 * 1024**3
CACHE_PATH = re.compile(r"(?:UnityCache/Shared/[a-f0-9]{32}/[a-f0-9]{32}/__(?:data|info)|Sound/[A-F0-9]{32})\Z")

def require(value: bool, reason: str) -> None:
    if not value:
        raise ValueError(reason)

def stable_hash(path: Path) -> tuple[int, str]:
    require(path.is_file() and not path.is_symlink(), "Payload must be a regular non-symlink file")
    with path.open("rb") as stream:
        before = path.stat()
        require(stat.S_ISREG(before.st_mode) and 0 < before.st_size <= 2 * 1024**3, "Payload size boundary")
        digest = hashlib.sha256()
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
        after = path.stat()
    require((before.st_size, before.st_mtime_ns, before.st_ino) == (after.st_size, after.st_mtime_ns, after.st_ino), "Payload changed during verification")
    return before.st_size, digest.hexdigest()

def run(argv: list[str]) -> str:
    result = subprocess.run(argv, check=True, capture_output=True, text=True, encoding="utf-8", errors="replace")
    return result.stdout

def prepared_apks(root: Path, selected: dict, toolchain: Path) -> list[tuple[str, Path]]:
    files = sorted(root.glob("*.apk"))
    require(1 <= len(files) <= 64 and any(p.name == "base.apk" for p in files), "Complete APK set required")
    java = toolchain / "jdk/bin/java.exe"
    apksigner = toolchain / "sdk/build-tools/36.0.0/lib/apksigner.jar"
    zipalign = toolchain / "sdk/build-tools/36.0.0/zipalign.exe"
    splits, dependencies, authorities = set(), set(), set()
    for path in files:
        require(re.fullmatch(r"(?:base|split_[A-Za-z0-9_.-]+)\.apk", path.name) is not None and ".." not in path.name,
                "APK filename boundary")
        stable_hash(path)
        signing = run([str(java), "-jar", str(apksigner), "verify", "--verbose", "--print-certs", str(path)])
        signers = re.findall(r"^Signer #\d+ certificate SHA-256 digest: ([a-f0-9]{64})$", signing, re.M)
        require(signers == [registry()["signerSha256"]], "APK signer must match the existing Seraph identity")
        run([str(zipalign), "-c", "-P", "16", "4", str(path)])
        with zipfile.ZipFile(path) as apk:
            require(len(apk.namelist()) == len(set(apk.namelist())), "Duplicate APK entry")
            manifest = Manifest(apk.read("AndroidManifest.xml"))
            identity = manifest.identity()
            require(identity.get("package") == PACKAGE and identity.get("versionCode") == selected["versionCode"], "APK program identity")
            split = identity.get("split") or "base"
            require(split not in splits and (path.name == "base.apk") == (split == "base"), "APK split identity")
            splits.add(split)
            for chunk in manifest.chunks:
                if chunk.kind != 0x102:
                    continue
                _, tag_index, attributes, _ = manifest.start(chunk)
                tag = manifest.strings[tag_index]
                attrs = {manifest.strings[attr.name]: manifest.text(attr) for attr in attributes}
                if tag == "manifest":
                    require("sharedUserId" not in attrs, "Shared UID is forbidden")
                    dependency = attrs.get("configForSplit")
                    if dependency:
                        dependencies.add(dependency)
                if tag == "uses-split":
                    dependencies.add(attrs.get("name"))
                if tag == "provider":
                    for authority in (attrs.get("authorities") or "").split(";"):
                        require(authority.startswith(PACKAGE + ".") and authority not in authorities, "APK provider isolation")
                        authorities.add(authority)
            if split == "base":
                profile = json.loads(apk.read("assets/seraph/profile.json"))
                validate_client_profile(profile)
                require(profile.get("programProfileId") == selected["id"] and profile.get("updateProtocol") == 1 and
                        profile.get("officialCdnEnabled") is True and profile.get("sdkMode") is True, "Update-aware CDN client profile required")
                metadata = apk.read("assets/bin/Data/Managed/Metadata/global-metadata.dat")
                require(hashlib.sha256(metadata).hexdigest() == selected["metadataSha256"], "APK metadata fingerprint")
                require(identity.get("versionName") == selected["versionName"], "APK version name")
    require(dependencies.issubset(splits | {"base"}) and "config.arm64_v8a" in splits and "android_assetpack" in splits,
            "Complete ARM64/assets/feature split graph required")
    with zipfile.ZipFile(root / "split_config.arm64_v8a.apk") as apk:
        require(hashlib.sha256(apk.read("lib/arm64-v8a/libil2cpp.so")).hexdigest() == selected["il2cppSha256"], "APK IL2CPP fingerprint")
    return [("apks/" + path.name, path) for path in files]

def resource_selection(catalog: Path, hash_file: Path, version: str, catalog_id: str, selected: dict) -> dict:
    require(VERSION.fullmatch(version) is not None and re.fullmatch(r"[a-f0-9]{40}", catalog_id) is not None, "Resource identity boundary")
    require(0 < catalog.stat().st_size <= 64 * 1024 * 1024 and 0 < hash_file.stat().st_size <= 128, "Catalog size boundary")
    data = catalog.read_bytes()
    md5 = hashlib.md5(data).hexdigest()
    require(hash_file.read_text(encoding="ascii").strip() == md5, "Catalog .hash does not match binary MD5")
    _, locations, _ = parse_catalog(data)
    bundles = [item for item in locations.values() if item.resource_type == BUNDLE_TYPE]
    require(bundles and all(canonical_bundle(item, version) is not None for item in bundles),
            "Catalog contains bundles outside the selected Android resource version")
    selection = {"schemaVersion": 1, "kind": "seraph-resource-selection", "package": PACKAGE,
            
            "resourceVersion": version, "catalogId": catalog_id, "catalogMd5": md5,
            "catalogSha256": hashlib.sha256(data).hexdigest()}
    if selected is not None: selection.update(programProfileId=selected["id"], programFingerprint=fingerprint(selected))
    return selection

def exact_json(value: dict) -> bytes:
    return (json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=True) + "\n").encode("utf-8")

def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--program-id", help="Optional historical program description for provenance")
    parser.add_argument("--program-description", type=Path, help="Actual client descriptor; no registry entry required")
    parser.add_argument("--apks", type=Path, help="Prepared, signed, complete clone APK set")
    parser.add_argument("--catalog", type=Path)
    parser.add_argument("--catalog-hash", type=Path)
    parser.add_argument("--resource-version")
    parser.add_argument("--catalog-id")
    parser.add_argument("--cache", type=Path, help="Optional explicitly curated resource cache; no automatic official-data copying")
    parser.add_argument("--toolchain", type=Path, default=Path(r"E:\seraph-build-cache\android-toolchain"))
    parser.add_argument("--key-root", type=Path, default=Path(r"E:\seraph-build-cache\android-keys"))
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    selected = describe_apks(args.apks.resolve()) if args.apks else json.loads(args.program_description.read_text(encoding="utf-8")) if args.program_description else program(args.program_id) if args.program_id else None
    output = args.output.resolve()
    require(not output.is_relative_to(ANDROID.parent.resolve()) and not output.exists(), "Use a new output path outside source")
    resources = [args.catalog, args.catalog_hash, args.resource_version, args.catalog_id]
    require(not any(resources) or all(resources), "Resource update needs catalog/hash/version/id together")
    require(args.apks is not None or all(resources), "Client and/or resource update required")
    payloads = prepared_apks(args.apks.resolve(), selected, args.toolchain) if args.apks else []
    selection = resource_selection(args.catalog, args.catalog_hash, args.resource_version, args.catalog_id, selected) if all(resources) else None
    if selection:
        payloads += [("resources/catalog.bin", args.catalog), ("resources/catalog.hash", args.catalog_hash)]
    if args.cache:
        require(selection is not None and not args.cache.is_symlink(), "Cache payload needs a signed catalog selection")
        for path in sorted(args.cache.rglob("*")):
            require(not path.is_symlink(), "Symlink in resource cache")
            if path.is_file():
                relative = path.relative_to(args.cache).as_posix()
                require(CACHE_PATH.fullmatch(relative) is not None, "Cache contains a non-resource file: " + relative)
                payloads.append(("resources/cache/" + relative, path))
    require(len(payloads) <= 50000, "Update entry count boundary")
    entries = []
    for name, path in payloads:
        size, digest = stable_hash(path)
        entries.append({"path": name, "bytes": size, "sha256": digest})
    require(sum(item["bytes"] for item in entries) <= MAX_TOTAL, "Update total size boundary")
    manifest = {"schemaVersion": 1, "kind": "seraph-android-update", "package": PACKAGE, "entries": entries}
    if args.apks:
        manifest["program"] = {"profileId": selected["id"], "updateProtocol": 1, "fingerprint": fingerprint(selected)}
    raw_selection = exact_json(selection) if selection else None
    if raw_selection:
        manifest["selectionSha256"] = hashlib.sha256(raw_selection).hexdigest()
    raw_manifest = exact_json(manifest)
    require(len(raw_manifest) <= 8 * 1024 * 1024, "Update manifest size boundary")
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="seraph-sign-update-", dir=output.parent) as tmp:
        stage = Path(tmp)
        run([str(args.toolchain / "jdk/bin/javac.exe"), "--release", "8", "-d", str(stage), str(Path(__file__).with_name("SignUpdate.java"))])
        for name, raw in [("update", raw_manifest), ("selection", raw_selection)]:
            if raw is None:
                continue
            (stage / (name + ".json")).write_bytes(raw)
            run([str(args.toolchain / "jdk/bin/java.exe"), "-cp", str(stage), "SignUpdate", str(args.key_root / "seraph-android.p12"),
                 str(args.key_root / "keystore-password.txt"), "seraph-android", str(stage / (name + ".json")),
                 str(stage / (name + ".sig")), str(stage / "signer.der")])
        require(hashlib.sha256((stage / "signer.der").read_bytes()).hexdigest() == registry()["signerSha256"], "Update signing identity mismatch")
        partial = stage / "bundle.partial"
        with zipfile.ZipFile(partial, "w", compression=zipfile.ZIP_STORED, allowZip64=True) as archive:
            for name in ["update.json", "update.sig", "signer.der"] + (["selection.json", "selection.sig"] if selection else []):
                archive.write(stage / name, name)
            for item, (_, path) in zip(entries, payloads):
                require(stable_hash(path) == (item["bytes"], item["sha256"]), "Payload changed before bundle creation")
                archive.write(path, item["path"])
        # Verify actual archived payloads, including changes during ZIP writing.
        with zipfile.ZipFile(partial) as archive:
            for item in entries:
                digest = hashlib.sha256()
                with archive.open(item["path"]) as stream:
                    for block in iter(lambda: stream.read(1024 * 1024), b""):
                        digest.update(block)
                require(archive.getinfo(item["path"]).file_size == item["bytes"] and digest.hexdigest() == item["sha256"], "Archived payload changed")
        partial.rename(output)
    print(json.dumps({"bundle": str(output), "bundleId": hashlib.sha256(raw_manifest).hexdigest(), "programProfileId": selected["id"] if selected else None,
                      "clientUpdate": bool(args.apks), "resourceVersion": selection["resourceVersion"] if selection else None,
                      "entries": len(entries), "payloadBytes": sum(e["bytes"] for e in entries)}, indent=2))

if __name__ == "__main__":
    main()
