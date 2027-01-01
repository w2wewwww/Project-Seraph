"""Verify coexistence identity and unchanged game payloads before device installation."""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import struct
import zipfile
from pathlib import Path

from arsc import rename_package
from axml import Manifest, STRING, CLONE_LAUNCHER_ACTIVITY
from repackage import IL2CPP_MEMBER, find_native_apk, signature_entry, validate_network_mode, sha256
from native_payload import NATIVE_NAMES, NATIVE_NOTICES, SHADOWHOOK, validate_payload
from sdk_device_key import verify_device_key_dex
from sdk_semantic import sdk_dex
from sdk_local_products import verify_local_product_catalog_dex


def digest_entry(archive: zipfile.ZipFile, name: str) -> str:
    value = hashlib.sha256()
    with archive.open(name) as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            value.update(block)
    return value.hexdigest()


def dex_classes(data: bytes) -> list[str]:
    if len(data) < 112 or not data.startswith(b"dex\n"):
        raise ValueError("Invalid launcher DEX")
    string_count, string_offset, type_count, type_offset = struct.unpack_from("<IIII", data, 56)
    class_count, class_offset = struct.unpack_from("<II", data, 96)
    if string_offset + string_count * 4 > len(data) or type_offset + type_count * 4 > len(data) or class_offset + class_count * 32 > len(data):
        raise ValueError("Truncated launcher DEX tables")
    strings = []
    for index in range(string_count):
        offset = struct.unpack_from("<I", data, string_offset + index * 4)[0]
        for _ in range(5):
            byte = data[offset]
            offset += 1
            if byte < 0x80:
                break
        strings.append(data[offset:data.index(b"\0", offset)].decode("utf-8", errors="replace"))
    types = [strings[struct.unpack_from("<I", data, type_offset + index * 4)[0]] for index in range(type_count)]
    return [types[struct.unpack_from("<I", data, class_offset + index * 32)[0]] for index in range(class_count)]


def signing_evidence(path: Path, entry: dict, expected_certificate: str) -> dict:
    """Bind current bytes to sign-apks.ps1's actual apksigner/zipalign result."""
    if (not isinstance(entry, dict) or entry.get("apk") != path.name or
            not isinstance(entry.get("path"), str) or Path(entry["path"]).resolve() != path.resolve() or
            entry.get("bytes") != path.stat().st_size or entry.get("sha256") != sha256(path) or
            entry.get("certificateSha256") != expected_certificate or
            type(entry.get("nativeAlignmentBytes")) is not int or entry["nativeAlignmentBytes"] != 16384):
        raise ValueError("Current APK does not match the verified signing/alignment record")
    if re.fullmatch(r"[0-9a-f]{64}", expected_certificate) is None:
        raise ValueError("Expected clone certificate must be an explicit SHA-256 digest")
    # This record is produced by the project's signing tool. It does not replace
    # cryptographic signature verification of an arbitrary untrusted APK/record.
    return {"certificateSha256": expected_certificate, "signedBytesMatchVerifiedRecord": True}


def check_added_native_zip_alignment(path: Path, archive: zipfile.ZipFile, names: list[str]) -> None:
    with path.open("rb") as stream:
        for name in names:
            entry = archive.getinfo(name)
            if entry.compress_type != zipfile.ZIP_STORED or entry.flag_bits & 1:
                raise ValueError("Added native libraries must be stored and unencrypted")
            stream.seek(entry.header_offset)
            header = stream.read(30)
            if len(header) != 30 or struct.unpack_from("<I", header)[0] != 0x04034B50:
                raise ValueError("Added native library has an invalid local ZIP header")
            name_size, extra_size = struct.unpack_from("<HH", header, 26)
            if stream.read(name_size) != name.encode("utf-8") or (entry.header_offset + 30 + name_size + extra_size) % 16384:
                raise ValueError("Added native library APK data must retain 16 KiB alignment")


def verify(original_path: Path, signed_path: Path, package: str, expected_network: bool,
           native_notices: bytes | None = None, *, expected_sdk: bool = False,
           signing_entry: dict | None = None, expected_certificate: str | None = None,
           expected_sdk_device_key_upgrade: bool = False,
           expected_official_cdn: bool = False,
           expected_sdk_local_product_catalog: bool = False, expected_local_rebuild: bool = False) -> dict:
    if expected_sdk and (signing_entry is None or expected_certificate is None):
        raise ValueError("SDK APK verification requires the explicit verified signing record and clone certificate")
    signing_record = signing_evidence(signed_path, signing_entry, expected_certificate) if signing_entry is not None and expected_certificate is not None else None
    with zipfile.ZipFile(original_path) as original, zipfile.ZipFile(signed_path) as signed:
        if len(original.namelist()) != len(set(original.namelist())):
            raise ValueError("Original APK contains duplicate entries")
        if len(signed.namelist()) != len(set(signed.namelist())):
            raise ValueError("Signed APK contains duplicate entries")
        manifest = Manifest(signed.read("AndroidManifest.xml"))
        roots = []
        providers = []
        network = False
        for chunk in manifest.chunks:
            if chunk.kind != 0x102:
                continue
            _, name, attrs, _ = manifest.start(chunk)
            tag = manifest.strings[name]
            values = {manifest.strings[attr.name]: manifest.strings[attr.data] if attr.data_type == STRING else attr.data for attr in attrs}
            if tag == "manifest":
                roots.append(values)
            elif tag == "uses-permission" and values.get("name") == "android.permission.INTERNET":
                network = True
            elif tag == "provider":
                providers.append(values.get("authorities"))
        source_identity = Manifest(original.read("AndroidManifest.xml")).identity()
        if (len(roots) != 1 or roots[0].get("package") != package or
                roots[0].get("versionCode") != source_identity.get("versionCode") or
                roots[0].get("versionName") != source_identity.get("versionName")):
            raise ValueError("Signed split has an unexpected application ID or game version")
        base = original_path.name == "base.apk"
        device_key_record, catalog_record = None, None
        sdk_entry = None
        if expected_sdk_device_key_upgrade or expected_sdk_local_product_catalog:
            if not base or not expected_sdk or not expected_network or package != "com.heavenburnsred.seraph":
                raise ValueError("SDK device-key verification requires the explicit clone SDK base")
            sdk_entry, sdk_source = sdk_dex(original)
            if expected_sdk_local_product_catalog:
                if not expected_sdk_device_key_upgrade:
                    raise ValueError("Local SDK product verification requires the device-key upgrade")
                catalog_record = verify_local_product_catalog_dex(sdk_source, signed.read(sdk_entry), entry=sdk_entry)
                device_key_record = catalog_record["deviceKeyUpgrade"]
            else:
                device_key_record = verify_device_key_dex(sdk_source, signed.read(sdk_entry), entry=sdk_entry)
        notification_activity = manifest.notification_open_activity()
        if notification_activity != (CLONE_LAUNCHER_ACTIVITY if base else None):
            raise ValueError("Notification activity must enter the coexistence launcher before Unity")
        sdk_metadata = manifest.sdk_direct_mode_metadata()
        if sdk_metadata is not (True if base and expected_sdk else None):
            raise ValueError("SDK manifest Boolean differs from the explicitly selected mode")
        if ((base and network != expected_network) or
                any(not isinstance(value, str) or not value or
                    any(not authority.startswith(package + ".") for authority in value.split(";"))
                    for value in providers)):
            raise ValueError("Provider or network isolation differs from the selected profile")
        preserved, critical, payload_hashes = 0, 0, 0
        for entry in original.infolist():
            if signature_entry(entry.filename) or entry.filename == "AndroidManifest.xml":
                continue
            if entry.filename not in signed.namelist():
                raise ValueError(f"Original game payload is missing: {entry.filename}")
            if entry.filename == "resources.arsc":
                expected, _ = rename_package(original.read(entry), "com.heavenburnsred", package)
                if signed.read(entry.filename) != expected:
                    raise ValueError("Resource table differs beyond its package name")
                continue
            after = signed.getinfo(entry.filename)
            if entry.filename == sdk_entry and device_key_record is not None:
                if entry.file_size != after.file_size or after.compress_type != (zipfile.ZIP_STORED if expected_local_rebuild else entry.compress_type):
                    raise ValueError("SDK device-key DEX size or compression changed")
                critical += 1  # Exact complete patched SHA-256 was checked above.
                continue
            if (entry.CRC, entry.file_size) != (after.CRC, after.file_size) or after.compress_type != (zipfile.ZIP_STORED if expected_local_rebuild else entry.compress_type):
                raise ValueError(f"Original game entry changed: {entry.filename}")
            preserved += 1
            critical_entry = bool(re.fullmatch(r"classes\d*\.dex", entry.filename) or entry.filename.endswith(".so") or "global-metadata.dat" in entry.filename)
            if expected_local_rebuild or critical_entry:
                if digest_entry(original, entry.filename) != digest_entry(signed, entry.filename):
                    raise ValueError(f"Critical game bytes changed: {entry.filename}")
                payload_hashes += 1
                if critical_entry: critical += 1
        additions = [name for name in signed.namelist() if name not in original.namelist() and not signature_entry(name)]
        abi = IL2CPP_MEMBER in original.namelist()
        allowed = ({"assets/seraph/profile.json"} if base else set()) | (NATIVE_NAMES | {NATIVE_NOTICES} if abi else set())
        new_dex = [name for name in additions if re.fullmatch(r"classes\d*\.dex", name)]
        if (new_dex and not base) or any(name not in allowed and name not in new_dex for name in additions):
            raise ValueError("Unexpected entry was added to the APK")
        native_record = validate_payload({name: signed.read(name) for name in additions if name in NATIVE_NAMES}) if abi else {}
        if expected_sdk and abi:
            check_added_native_zip_alignment(signed_path, signed, list(native_record))
        notices_hash = None
        if SHADOWHOOK in native_record:
            if not native_notices or NATIVE_NOTICES not in additions or signed.read(NATIVE_NOTICES) != native_notices:
                raise ValueError("Observer payload must retain the exact reference third-party notices")
            notices_hash = hashlib.sha256(native_notices).hexdigest()
        elif NATIVE_NOTICES in additions:
            raise ValueError("Unexpected native observer notices without its libraries")
        launcher_classes = []
        if base:
            if len(new_dex) != 1:
                raise ValueError("Expected one additional launcher DEX")
            launcher_classes = dex_classes(signed.read(new_dex[0]))
            if not launcher_classes or not all(name.startswith("Lorg/seraph/offline/") for name in launcher_classes):
                raise ValueError("Launcher DEX contains an original Unity stub or unexpected class")
            profile = json.loads(signed.read("assets/seraph/profile.json"))
            validate_network_mode(profile, package, expected_network, expected_sdk,
                                  expected_official_cdn, expected_sdk_local_product_catalog)
            if expected_sdk_device_key_upgrade != (profile.get("sdkDeviceKeyBits", 0) == 2048):
                raise ValueError("SDK device-key DEX does not match the explicit profile/verification opt-ins")
            if profile.get("networkEnabled", False) != network:
                raise ValueError("Embedded profile does not match the installed manifest")
            if any(key in profile for key in ("adminToken", "password", "db", "keystore", "consumerSecret", "sdkSecret")):
                raise ValueError("A private server or signing credential was embedded in the client")
        return {"apk": signed_path.name, "package": package, "networkEnabled": network if base else None,
                "notificationOpenActivity": notification_activity,
                "sdkMode": expected_sdk if base else None, "sdkDirectModeMetadata": sdk_metadata,
                "signingEvidence": signing_record,
                "sdkDeviceKeyDexUpgrade": device_key_record,
                "sdkLocalProductCatalogDex": catalog_record,
                "originalEntriesPreserved": preserved, "criticalEntriesSha256Checked": critical,
                "payloadEntriesSha256Checked": payload_hashes, "localStoredRebuild": expected_local_rebuild,
                "signatureMetadataIgnored": [entry.filename for entry in original.infolist() if signature_entry(entry.filename)],
                "newEntries": additions, "launcherClasses": launcher_classes,
                "addedNativeLibraries": native_record, "nativeNoticesSha256": notices_hash}


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--originals", type=Path, required=True)
    parser.add_argument("--signed", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--package", default="com.heavenburnsred.seraph")
    parser.add_argument("--network-enabled", action="store_true")
    parser.add_argument("--enable-android-sdk", action="store_true")
    parser.add_argument("--allow-official-cdn", action="store_true")
    parser.add_argument("--upgrade-sdk-device-key", action="store_true")
    parser.add_argument("--local-sdk-product-catalog", action="store_true")
    parser.add_argument("--local-rebuild", action="store_true", help="Verify on-device STORED repacking with SHA-256 for every unchanged game entry")
    parser.add_argument("--signing-record", type=Path)
    parser.add_argument("--expect-certificate-sha256")
    parser.add_argument("--native-notices", type=Path)
    parser.add_argument("--splits", nargs="+", help="Default verifies every source split")
    args = parser.parse_args()
    discovered = sorted(path.name for path in args.originals.glob("*.apk"))
    names = args.splits or discovered
    if (not 1 <= len(discovered) <= 64 or "base.apk" not in discovered or
        any(re.fullmatch(r"(?:base|split_[A-Za-z0-9_.-]+)\.apk", name) is None for name in discovered + names) or
        not set(names).issubset(discovered)):
        raise ValueError("Invalid source split set")
    if len(names) != len(set(names)):
        raise ValueError("Select distinct APK splits")
    if args.enable_android_sdk and set(names) != set(discovered):
        raise ValueError("SDK installation requires the complete source split set")
    if find_native_apk([args.originals / name for name in discovered]) not in names:
        raise ValueError("Verified APK set omits the actual ARM64 IL2CPP owner")
    native_notices = args.native_notices.read_bytes() if args.native_notices else None
    if args.enable_android_sdk and not args.network_enabled:
        raise ValueError("SDK verification requires explicit network and SDK options")
    if args.upgrade_sdk_device_key and not args.enable_android_sdk:
        raise ValueError("SDK device-key verification requires explicit SDK opt-in")
    if args.local_sdk_product_catalog and (not args.enable_android_sdk or not args.upgrade_sdk_device_key):
        raise ValueError("Local SDK product verification requires explicit SDK and device-key opt-ins")
    if args.enable_android_sdk and "base.apk" not in names:
        raise ValueError("SDK verification requires the base manifest and profile")
    if bool(args.signing_record) != bool(args.expect_certificate_sha256) or args.enable_android_sdk and not args.signing_record:
        raise ValueError("SDK verification requires a signing record and explicit clone certificate together")
    signing_entries = {}
    if args.signing_record:
        signing_document = json.loads(args.signing_record.read_text(encoding="utf-8-sig"))
        if not isinstance(signing_document, dict) or signing_document.get("package") != args.package or not isinstance(signing_document.get("apks"), list):
            raise ValueError("Unexpected signing record package or schema")
        for entry in signing_document["apks"]:
            if not isinstance(entry, dict) or not isinstance(entry.get("apk"), str) or entry["apk"] in signing_entries:
                raise ValueError("Ambiguous signing record APK entries")
            signing_entries[entry["apk"]] = entry
        if any(name not in signing_entries for name in names):
            raise ValueError("Signing record is missing a selected APK")
    results = [verify(args.originals / name, args.signed / name, args.package, args.network_enabled, native_notices,
                      expected_sdk=args.enable_android_sdk, signing_entry=signing_entries.get(name),
                      expected_certificate=args.expect_certificate_sha256,
                      expected_sdk_device_key_upgrade=args.upgrade_sdk_device_key and name == "base.apk",
                      expected_official_cdn=args.allow_official_cdn,
                      expected_sdk_local_product_catalog=args.local_sdk_product_catalog and name == "base.apk",
                      expected_local_rebuild=args.local_rebuild) for name in names]
    record = {"schemaVersion": 1, "verified": True, "package": args.package,
              "completeSplitSet": set(names) == set(discovered), "sourceSplits": discovered, "apks": results}
    args.output.write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
    print(json.dumps({"verified": True, "apks": [{"apk": item["apk"], "criticalSha256Checked": item["criticalEntriesSha256Checked"],
                                                  "entriesPreserved": item["originalEntriesPreserved"]} for item in results]}, indent=2))


if __name__ == "__main__":
    main()
