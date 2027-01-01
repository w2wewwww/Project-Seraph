"""Create unsigned coexistence APKs while retaining game bytes and resource IDs."""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import re
import shutil
import zipfile
from pathlib import Path

from axml import Manifest
from arsc import rename_package
from native_payload import BOOTSTRAP, SHADOWHOOK, SHADOWHOOK_NOTHING, NATIVE_NOTICES, validate_payload
from sdk_device_key import upgrade_device_key_dex
from sdk_semantic import sdk_dex
from sdk_local_products import local_product_catalog_dex
from client_profiles import VERSION, validate_client_profile

IL2CPP_MEMBER = "lib/arm64-v8a/libil2cpp.so"


def find_native_apk(paths: list[Path]) -> str:
    """Select the actual ARM64 runtime owner, including a monolithic base APK."""
    matches = []
    for path in paths:
        with zipfile.ZipFile(path) as archive:
            names = archive.namelist()
            if len(names) != len(set(names)):
                raise ValueError("Source APK contains duplicate entries")
            if IL2CPP_MEMBER in names:
                if archive.getinfo(IL2CPP_MEMBER).is_dir():
                    raise ValueError("ARM64 IL2CPP member must be a file")
                matches.append(path.name)
    if len(matches) != 1:
        raise ValueError("Complete APK set must contain one actual ARM64 IL2CPP owner")
    return matches[0]


def sha256(path: Path) -> str:
    value = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            value.update(block)
    return value.hexdigest()


def signature_entry(name: str) -> bool:
    upper = name.upper()
    # apksigner removes this source-stamp certificate digest when re-signing.
    # Match the exact root entry only; similarly named game assets stay protected.
    return name == "stamp-cert-sha256" or upper == "META-INF/MANIFEST.MF" or bool(re.fullmatch(r"META-INF/[^/]+\.(SF|RSA|DSA|EC)", upper))


def _der_length(data: bytes, offset: int) -> tuple[int, int] | None:
    if offset >= len(data):
        return None
    first = data[offset]
    offset += 1
    if first < 0x80:
        return first, offset
    count = first & 0x7F
    if count not in (1, 2) or count > len(data) - offset or data[offset] == 0:
        return None
    length = int.from_bytes(data[offset:offset + count], "big")
    if length < 128:
        return None
    return length, offset + count


def valid_pkcs1_public_key(encoded: str) -> bool:
    if not isinstance(encoded, str) or not 128 <= len(encoded) <= 1024 or len(encoded) % 4:
        return False
    try:
        data = base64.b64decode(encoded, validate=True)
    except (ValueError, base64.binascii.Error):
        return False
    if len(data) < 8 or data[0] != 0x30:
        return False
    sequence = _der_length(data, 1)
    if sequence is None or sequence[0] != len(data) - sequence[1]:
        return False
    offset = sequence[1]
    values: list[bytes] = []
    for _ in range(2):
        if offset >= len(data) or data[offset] != 0x02:
            return False
        item = _der_length(data, offset + 1)
        if item is None:
            return False
        size, start = item
        end = start + size
        if size == 0 or end > len(data):
            return False
        values.append(data[start:end])
        offset = end
    if offset != len(data):
        return False
    modulus, exponent = values
    if exponent != b"\x01\x00\x01":
        return False
    if modulus[0] == 0:
        if len(modulus) < 2 or modulus[1] & 0x80 == 0:
            return False
        modulus = modulus[1:]
    elif modulus[0] & 0x80:
        return False
    if not modulus or modulus[0] & 0x80 == 0:
        return False
    bits = (len(modulus) - 1) * 8 + modulus[0].bit_length()
    return 2048 <= bits <= 4096


def validate_network_mode(profile: dict, package: str, allow_network: bool, enable_sdk: bool,
                          allow_official_cdn: bool = False,
                          local_sdk_product_catalog: bool = False) -> bool:
    """Require independent CLI/profile SDK opt-ins while retaining the legacy gate."""
    if not isinstance(profile, dict) or profile.get("package") != package:
        raise ValueError("Profile package does not match packaging options")
    validate_client_profile(profile)
    if any(key in profile for key in ("adminToken", "password", "db", "keystore", "consumerSecret", "sdkSecret")):
        raise ValueError("Private server or SDK credentials cannot be embedded in the profile")
    for key in ("networkEnabled", "sdkMode", "redirectEnabled", "officialCdnEnabled", "sdkLocalProductCatalog"):
        if type(profile.get(key, False)) is not bool:
            raise ValueError("Network and SDK profile switches must be exact Booleans")
    network, sdk, redirect, official_cdn = (profile.get(key, False) for key in (
        "networkEnabled", "sdkMode", "redirectEnabled", "officialCdnEnabled"))
    key_bits = profile.get("sdkDeviceKeyBits", 0)
    local_catalog = profile.get("sdkLocalProductCatalog", False)
    if type(key_bits) is not int or key_bits not in (0, 2048):
        raise ValueError("SDK device-key profile must be absent/zero or the fixed 2048-bit upgrade")
    if (type(allow_network) is not bool or type(enable_sdk) is not bool or
            type(allow_official_cdn) is not bool or type(local_sdk_product_catalog) is not bool or
            network != allow_network or sdk != enable_sdk or official_cdn != allow_official_cdn or
            local_catalog != local_sdk_product_catalog):
        raise ValueError("Profile network/SDK mode does not match explicit packaging options")
    if network != sdk or (sdk and package != "com.heavenburnsred.seraph"):
        raise ValueError("SDK mode requires clone networking in the coexistence package")
    if key_bits and not sdk:
        raise ValueError("SDK device-key upgrade requires the explicit clone SDK mode")
    if local_catalog and (not sdk or not redirect or key_bits != 2048):
        raise ValueError("Local SDK products require clone SDK mode, local game redirect and the 2048-bit device key")
    if official_cdn and (not sdk or not network or not redirect or package != "com.heavenburnsred.seraph"):
        raise ValueError("Official CDN mode requires the clone SDK, game redirect and local API")
    if official_cdn and (not isinstance(profile.get("gameVersion"), str) or
            not VERSION.fullmatch(profile["gameVersion"]) or
            not isinstance(profile.get("assetHash"), str) or
            not re.fullmatch(r"[0-9a-fA-F]{40}", profile["assetHash"])):
        raise ValueError("Official CDN mode requires the pinned 40-hex catalog hash")
    if redirect:
        if not sdk or not network or profile.get("apiBase") != "http://127.0.0.1:18443":
            raise ValueError("Game API redirect requires SDK mode and the fixed local game service")
        if not valid_pkcs1_public_key(profile.get("gameServerPublicKeyPkcs1Base64")):
            raise ValueError("Game API redirect requires a valid RSA-2048–4096 PKCS#1 public key")
    return sdk


def rebuild(source_path: Path, destination: Path, package: str, label: str, allow_network: bool,
            dex: Path | None, native: dict[str, bytes] | None, profile: bytes | None,
            native_notices: bytes | None = None, *, sdk_mode: bool = False,
            sdk_device_key_upgrade: bool = False, sdk_local_product_catalog: bool = False) -> dict:
    if destination.exists() or destination.resolve() == source_path.resolve():
        raise ValueError("Unsigned APK destination must be new and different from the original")
    with zipfile.ZipFile(source_path) as source:
        if len(source.namelist()) != len(set(source.namelist())):
            raise ValueError("Original APK contains duplicate entries")
        if native and any(name in source.namelist() for name in native):
            raise ValueError("Added native libraries cannot replace an original game library")
        if native_notices is not None and NATIVE_NOTICES in source.namelist():
            raise ValueError("Native notices cannot replace original game assets")
        manifest = Manifest(source.read("AndroidManifest.xml"))
        base = source_path.name == "base.apk"
        device_key_dex, device_key_record, catalog_record = None, None, None
        sdk_entry = None
        if sdk_device_key_upgrade or sdk_local_product_catalog:
            if not base or not sdk_mode or not allow_network or package != "com.heavenburnsred.seraph":
                raise ValueError("SDK device-key upgrade requires the explicit clone SDK base")
            if sdk_local_product_catalog:
                if not sdk_device_key_upgrade or profile is None:
                    raise ValueError("Local SDK products require their explicit profile and device-key upgrade")
                document = json.loads(profile)
                validate_network_mode(document, package, allow_network, sdk_mode,
                                      document.get("officialCdnEnabled", False), True)
                sdk_entry, sdk_source = sdk_dex(source)
                device_key_dex, catalog_record = local_product_catalog_dex(sdk_source, entry=sdk_entry)
                device_key_record = catalog_record["deviceKeyUpgrade"]
            else:
                sdk_entry, sdk_source = sdk_dex(source)
                device_key_dex, device_key_record = upgrade_device_key_dex(sdk_source, entry=sdk_entry)
        summary = manifest.coexistence(package, label, allow_network, base, sdk_mode=sdk_mode and base)
        changed = manifest.encode()
        # Reparse the result before writing any APK.
        Manifest(changed)
        with zipfile.ZipFile(destination, "w", allowZip64=True) as output:
            for entry in source.infolist():
                if signature_entry(entry.filename):
                    continue
                if entry.filename == "AndroidManifest.xml":
                    output.writestr(entry, changed)
                    continue
                if entry.filename == "resources.arsc":
                    resource_table, resource_summary = rename_package(source.read(entry), "com.heavenburnsred", package)
                    output.writestr(entry, resource_table)
                    summary["resources"] = resource_summary
                    continue
                if entry.filename == sdk_entry and device_key_dex is not None:
                    output.writestr(entry, device_key_dex)
                    continue
                with source.open(entry) as incoming, output.open(entry, "w", force_zip64=entry.file_size >= 0xFFFFFFFF) as outgoing:
                    shutil.copyfileobj(incoming, outgoing, 1024 * 1024)
            if dex is not None:
                existing = [int(match.group(1) or "1") for name in source.namelist()
                            if (match := re.fullmatch(r"classes(\d*)\.dex", name))]
                next_index = max(existing, default=0) + 1
                output.write(dex, f"classes{next_index if next_index > 1 else ''}.dex", compress_type=zipfile.ZIP_DEFLATED)
            if profile is not None:
                output.writestr("assets/seraph/profile.json", profile, compress_type=zipfile.ZIP_DEFLATED)
            if native is not None:
                for name, data in native.items():
                    output.writestr(name, data, compress_type=zipfile.ZIP_STORED)
            if native_notices is not None:
                output.writestr(NATIVE_NOTICES, native_notices, compress_type=zipfile.ZIP_DEFLATED)
    summary.update({"source": str(source_path), "sourceSha256": sha256(source_path),
                    "output": str(destination), "unsignedSha256": sha256(destination),
                    "sdkDeviceKeyDexUpgrade": device_key_record,
                    "sdkLocalProductCatalogDex": catalog_record})
    return summary


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--apks", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--dex", type=Path, required=True)
    parser.add_argument("--native", type=Path, required=True)
    parser.add_argument("--shadowhook", type=Path)
    parser.add_argument("--shadowhook-nothing", type=Path)
    parser.add_argument("--native-notices", type=Path)
    parser.add_argument("--profile", type=Path, required=True)
    parser.add_argument("--package", default="com.heavenburnsred.seraph")
    parser.add_argument("--label", default="Seraph 离线测试")
    parser.add_argument("--allow-local-network", action="store_true")
    parser.add_argument("--enable-android-sdk", action="store_true")
    parser.add_argument("--allow-official-cdn", action="store_true",
                        help="Explicitly permit the profile's official CDN online mode")
    parser.add_argument("--upgrade-sdk-device-key", action="store_true")
    parser.add_argument("--local-sdk-product-catalog", action="store_true")
    parser.add_argument("--splits", nargs="+", help="Explicit split selection; default uses the complete source APK set")
    args = parser.parse_args()
    if not re.fullmatch(r"[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z][A-Za-z0-9_]*)+", args.package) or args.package == "com.heavenburnsred":
        raise ValueError("Coexistence package must be a distinct valid application ID")
    profile = json.loads(args.profile.read_text(encoding="utf-8"))
    sdk_mode = validate_network_mode(profile, args.package, args.allow_local_network,
                                     args.enable_android_sdk, args.allow_official_cdn,
                                     args.local_sdk_product_catalog)
    if args.upgrade_sdk_device_key != (profile.get("sdkDeviceKeyBits", 0) == 2048):
        raise ValueError("SDK device-key upgrade must match both explicit CLI and profile opt-ins")
    discovered = sorted(path.name for path in args.apks.glob("*.apk"))
    inputs = args.splits or discovered
    if (not 1 <= len(discovered) <= 64 or "base.apk" not in discovered or
            any(re.fullmatch(r"(?:base|split_[A-Za-z0-9_.-]+)\.apk", name) is None for name in discovered + inputs)):
        raise ValueError("Invalid or incomplete source APK set")
    if len(inputs) != len(set(inputs)):
        raise ValueError("Select distinct APK splits")
    if not set(inputs).issubset(discovered):
        raise ValueError("Selected split is absent from the source APK set")
    if sdk_mode and set(inputs) != set(discovered):
        raise ValueError("SDK mode requires the complete source APK set, including feature splits")
    source_version = None
    for name in discovered:
        path = args.apks / name
        if path.is_symlink() or not path.is_file():
            raise ValueError("Source APK must be a regular non-symlink file")
        with zipfile.ZipFile(path) as archive:
            identity = Manifest(archive.read("AndroidManifest.xml")).identity()
        if identity.get("package") != "com.heavenburnsred" or type(identity.get("versionCode")) is not int:
            raise ValueError("Source APK identity is not the official client")
        if source_version is None:
            source_version = identity["versionCode"]
        if identity["versionCode"] != source_version:
            raise ValueError("Source APK splits have different program versions")
    if sdk_mode and "base.apk" not in inputs:
        raise ValueError("SDK mode requires its base manifest and profile")
    if bool(args.shadowhook) != bool(args.shadowhook_nothing):
        raise ValueError("Supply both ShadowHook libraries together")
    if bool(args.shadowhook) != bool(args.native_notices):
        raise ValueError("ShadowHook payload requires its reference third-party notices")
    native_name = find_native_apk([args.apks / name for name in discovered])
    if native_name not in inputs:
        raise ValueError("Selected APK set omits the actual ARM64 IL2CPP owner")
    native_notices = args.native_notices.read_bytes() if args.native_notices else None
    if native_notices is not None and (not native_notices or len(native_notices) > 128 * 1024 or b"\0" in native_notices):
        raise ValueError("Native notices must be bounded nonempty UTF-8 text")
    if native_notices is not None:
        native_notices.decode("utf-8")
    native = {BOOTSTRAP: args.native.read_bytes()}
    if args.shadowhook:
        native[SHADOWHOOK] = args.shadowhook.read_bytes()
        native[SHADOWHOOK_NOTHING] = args.shadowhook_nothing.read_bytes()
    native_record = validate_payload(native)
    args.output.mkdir(parents=True, exist_ok=True)
    results = []
    for name in inputs:
        result = rebuild(args.apks / name, args.output / name, args.package, args.label,
                         args.allow_local_network, args.dex if name == "base.apk" else None,
                         native if name == native_name else None,
                         json.dumps(profile, indent=2).encode("utf-8") if name == "base.apk" else None,
                         native_notices if name == native_name else None, sdk_mode=sdk_mode,
                         sdk_device_key_upgrade=args.upgrade_sdk_device_key and name == "base.apk",
                         sdk_local_product_catalog=args.local_sdk_product_catalog and name == "base.apk")
        results.append(result)
        print(f"Rebuilt: {name}", flush=True)
    (args.output / "repackage-result.json").write_text(json.dumps({"completeSplitSet": set(inputs) == set(discovered),
        "sourceVersionCode": source_version, "sourceSplits": discovered, "nativeSplit": native_name, "nativePayload": native_record,
        "nativeNoticesSha256": hashlib.sha256(native_notices).hexdigest() if native_notices is not None else None, "apks": results}, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
