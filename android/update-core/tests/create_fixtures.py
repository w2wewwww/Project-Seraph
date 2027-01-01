"""Generate disposable signed boundary fixtures outside source; never installs APKs."""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import warnings
import zipfile

ANDROID = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ANDROID / "packaging"))
from axml import Manifest, NONE, ANDROID_URI
from create_update_bundle import exact_json

def main():
    parser = argparse.ArgumentParser(); parser.add_argument("--good", type=Path, required=True); parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True); parser.add_argument("--toolchain", type=Path, required=True); parser.add_argument("--keys", type=Path, required=True)
    args = parser.parse_args(); out = args.output.resolve(); out.mkdir(parents=True, exist_ok=False)
    if out.is_relative_to(ANDROID.parent.resolve()): raise ValueError("fixtures must be outside source")
    shutil.copy2(args.good, out / "good.zip")
    with zipfile.ZipFile(args.good) as archive: data = {name: archive.read(name) for name in archive.namelist()}
    classes = out / "signer-classes"; classes.mkdir()
    subprocess.run([str(args.toolchain / "jdk/bin/javac.exe"), "--release", "8", "-d", str(classes), str(ANDROID / "packaging/SignUpdate.java")], check=True, capture_output=True)
    def sign(name, raw):
        source = out / (name + ".json"); signature = out / (name + ".sig"); source.write_bytes(raw)
        subprocess.run([str(args.toolchain / "jdk/bin/java.exe"), "-cp", str(classes), "SignUpdate", str(args.keys / "seraph-android.p12"),
                        str(args.keys / "keystore-password.txt"), "seraph-android", str(source), str(signature), str(out / "test-signer.der")], check=True, capture_output=True)
        return signature.read_bytes()
    def write(name, items, duplicate=False):
        with zipfile.ZipFile(out / (name + ".zip"), "w", compression=zipfile.ZIP_DEFLATED, compresslevel=1) as archive:
            for key, value in items.items(): archive.writestr(key, value)
            if duplicate:
                with warnings.catch_warnings(): warnings.simplefilter("ignore", UserWarning); archive.writestr("update.json", items["update.json"])
    changed = dict(data); changed["update.json"] += b" "; write("manifest-tamper", changed)
    changed = dict(data); changed["signer.der"] = data["signer.der"][:-1] + bytes([data["signer.der"][-1] ^ 1]); write("cert-tamper", changed)
    changed = dict(data); changed["resources/cache/DeltaComm/accounts.db"] = b"not-account-data"; write("extra-entry", changed)
    write("duplicate-entry", data, True)
    changed = dict(data); changed["resources/catalog.bin"] = bytes([data["resources/catalog.bin"][0] ^ 1]) + data["resources/catalog.bin"][1:]; write("payload-tamper", changed)
    changed = dict(data); manifest = json.loads(data["update.json"]); manifest["entries"][0]["path"] = "resources/cache/DeltaComm/accounts.db"
    changed[manifest["entries"][0]["path"]] = changed.pop("resources/catalog.bin"); changed["update.json"] = exact_json(manifest); changed["update.sig"] = sign("state-path", changed["update.json"]); write("state-path", changed)
    changed = dict(data); selection = json.loads(data["selection.json"]); selection["resourceVersion"] = "6.13.10/../"
    changed["selection.json"] = exact_json(selection); changed["selection.sig"] = sign("invalid-selection", changed["selection.json"])
    manifest = json.loads(data["update.json"]); manifest["selectionSha256"] = hashlib.sha256(changed["selection.json"]).hexdigest()
    changed["update.json"] = exact_json(manifest); changed["update.sig"] = sign("invalid-selection-manifest", changed["update.json"]); write("invalid-selection", changed)
    # Public, non-installable APK bytes exercise the signed envelope only.
    # Installation validation separately requires a real complete APK set.
    for name, combined in (("no-provenance", False), ("cross-program", True)):
        changed = dict(data); selection = json.loads(data["selection.json"])
        manifest = json.loads(data["update.json"])
        if not combined:
            selection.pop("programProfileId", None); selection.pop("programFingerprint", None)
            selection["resourceVersion"] = "old.catalog+1"
        else:
            actual = dict(selection["programFingerprint"], versionName="2027.1-beta+2", versionCode=9001,
                          metadataVersion=32, il2cppBuildId="ab" * 32, il2cppSha256="a" * 64, metadataSha256="b" * 64)
            manifest["program"] = dict(updateProtocol=1, profileId="hbr-unregistered-client", fingerprint=actual)
            payload = b"Public contract fixture; no AndroidManifest.xml or client payload."
            changed["apks/base.apk"] = payload
            manifest["entries"].append(dict(path="apks/base.apk", bytes=len(payload), sha256=hashlib.sha256(payload).hexdigest()))
        changed["selection.json"] = exact_json(selection)
        changed["selection.sig"] = sign(name + "-selection", changed["selection.json"])
        manifest["selectionSha256"] = hashlib.sha256(changed["selection.json"]).hexdigest()
        changed["update.json"] = exact_json(manifest)
        changed["update.sig"] = sign(name + "-manifest", changed["update.json"])
        write(name, changed)
    for path in sorted((args.evidence / "apks/com.heavenburnsred").glob("*.apk")):
        with zipfile.ZipFile(path) as archive: source = Manifest(archive.read("AndroidManifest.xml"))
        source.coexistence("com.heavenburnsred.seraph", "Seraph", True, path.name == "base.apk")
        identity = source.identity(); split = identity.get("split") or "base"; (out / ("manifest-" + split + ".bin")).write_bytes(source.encode())
        if split == "gpdeku":
            provider = next(chunk for chunk in source.chunks if chunk.kind == 0x102 and source.strings[source.start(chunk)[1]] == "provider")
            bad = Manifest(source.encode()); target = next(chunk for chunk in bad.chunks if chunk.kind == 0x102 and bad.strings[bad.start(chunk)[1]] == "provider")
            bad.set_attribute(target, "authorities", "com.heavenburnsred.gpdeku.contentprovider0"); (out / "provider-official.bin").write_bytes(bad.encode())
            bad = Manifest(source.encode()); target = next(chunk for chunk in bad.chunks if chunk.kind == 0x102 and bad.strings[bad.start(chunk)[1]] == "provider")
            ns, tag, attrs, indices = bad.start(target)
            for attr in attrs:
                if bad.strings[attr.name] == "authorities": attr.namespace = NONE
            bad._set_start(target, ns, tag, attrs, indices); (out / "wrong-namespace.bin").write_bytes(bad.encode())
        if split == "base":
            bad = Manifest(source.encode()); target = next(chunk for chunk in bad.chunks if chunk.kind == 0x102 and bad.strings[bad.start(chunk)[1]] == "manifest")
            bad.set_attribute(target, "sharedUserId", "org.seraph.test.shared"); (out / "shared-uid.bin").write_bytes(bad.encode())
            raw = bytearray(source.encode()); offset = 8
            while struct.unpack_from("<H", raw, offset)[0] != 1: offset += struct.unpack_from("<I", raw, offset + 4)[0]
            header = struct.unpack_from("<H", raw, offset + 2)[0]; size = struct.unpack_from("<I", raw, offset + 4)[0]
            struct.pack_into("<I", raw, offset + header, size + 16); (out / "pool-escape.bin").write_bytes(raw)
    print(json.dumps({"fixtures": str(out), "zipCases": 10, "manifestCases": 9}))

if __name__ == "__main__": main()
