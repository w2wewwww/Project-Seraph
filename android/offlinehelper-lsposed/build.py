"""Build a standalone LSPosed APK with the installed Android tools; no game payload is packaged."""
from __future__ import annotations
import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import xml.etree.ElementTree as ET
import zipfile

ROOT = Path(__file__).resolve().parent
VERSION = "0.2.6"
API_SHA256 = "f48c635f1c7469fdec0e00ad2ea0b7a6b2f5b55065784a35b7ca3a84615e8e25"
TARGET = "com.heavenburnsred.seraph"


def sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def run(arguments, env=None, cwd=None):
    result = subprocess.run([str(item) for item in arguments], env=env, cwd=cwd, text=True,
                            encoding="utf-8", errors="replace", stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if result.returncode:
        print(result.stdout, file=sys.stderr)
        raise RuntimeError(f"{Path(arguments[0]).name} failed ({result.returncode})")
    return result.stdout


def source_identity():
    inputs = [ROOT / "AndroidManifest.xml", ROOT / "build.py"]
    for folder in ("src", "native", "res", "assets"):
        inputs.extend(path for path in (ROOT / folder).rglob("*") if path.is_file())
    inputs.append(ROOT.parent / "lsposed-shared/runtime_bridge.h")
    rows = [{"path": Path(os.path.relpath(path, ROOT)).as_posix(), "sha256": sha256(path)} for path in sorted(inputs)]
    fingerprint = hashlib.sha256(json.dumps(rows, separators=(",", ":"), ensure_ascii=True).encode()).hexdigest()
    return fingerprint, rows


def elf_check(path):
    data = path.read_bytes()
    if len(data) < 64 or data[:6] != b"\x7fELF\x02\x01":
        raise RuntimeError("Native payload is not a little-endian ELF64")
    machine = struct.unpack_from("<H", data, 18)[0]
    phoff = struct.unpack_from("<Q", data, 32)[0]
    phentsize, phnum = struct.unpack_from("<HH", data, 54)
    if machine != 183 or phentsize != 56 or phnum < 2 or phoff + phnum * phentsize > len(data):
        raise RuntimeError("Native payload is not a bounded ARM64 ELF")
    segments, relro, no_exec_stack = [], False, False
    for index in range(phnum):
        kind, flags, offset, address, _, size, _, alignment = struct.unpack_from("<IIQQQQQQ", data, phoff + index * phentsize)
        if kind == 1:
            if alignment < 16384 or address % 16384 != offset % 16384 or offset + size > len(data):
                raise RuntimeError("ELF LOAD segment is not 16 KiB compatible")
            segments.append({"alignment": alignment, "flags": flags})
        if kind == 0x6474E552:
            relro = True
        if kind == 0x6474E551:
            no_exec_stack = flags & 1 == 0
    if len(segments) < 2 or not relro or not no_exec_stack:
        raise RuntimeError("ELF load or hardening checks failed")
    return {"machine": "AArch64", "loadSegments": segments, "relro": relro, "nonExecutableStack": no_exec_stack}


def dex_classes(data):
    if data[:4] != b"dex\n" or len(data) < 112:
        raise RuntimeError("Invalid DEX header")
    strings_count, strings_offset = struct.unpack_from("<II", data, 56)
    types_count, types_offset = struct.unpack_from("<II", data, 64)
    classes_count, classes_offset = struct.unpack_from("<II", data, 96)
    for offset, size in ((strings_offset, strings_count * 4), (types_offset, types_count * 4), (classes_offset, classes_count * 32)):
        if offset + size > len(data):
            raise RuntimeError("DEX table is out of bounds")
    names = []
    for index in range(classes_count):
        type_index = struct.unpack_from("<I", data, classes_offset + index * 32)[0]
        if type_index >= types_count:
            raise RuntimeError("Invalid DEX class type")
        string_index = struct.unpack_from("<I", data, types_offset + type_index * 4)[0]
        if string_index >= strings_count:
            raise RuntimeError("Invalid DEX type string")
        offset = struct.unpack_from("<I", data, strings_offset + string_index * 4)[0]
        for _ in range(5):
            if offset >= len(data):
                raise RuntimeError("Invalid DEX string length")
            value = data[offset]; offset += 1
            if value < 0x80:
                break
        else:
            raise RuntimeError("Invalid DEX ULEB128")
        end = data.find(b"\0", offset, min(len(data), offset + 4096))
        if end < 0:
            raise RuntimeError("Invalid DEX string")
        names.append(data[offset:end].decode("ascii"))
    if not names or any(not name.startswith("Lorg/seraph/offlinehelper/") for name in names):
        raise RuntimeError("DEX would bundle an API stub or non-module class")
    return names


def validate_source_metadata():
    android = "{http://schemas.android.com/apk/res/android}"
    manifest = ET.parse(ROOT / "AndroidManifest.xml").getroot()
    if manifest.attrib.get("package") != "org.seraph.offlinehelper" or manifest.findall("uses-permission"):
        raise RuntimeError("Module package or permission boundary changed")
    if any(manifest.findall("application/" + component) for component in ("activity", "activity-alias", "service", "receiver", "provider")):
        raise RuntimeError("The helper must use only the in-game panel, without standalone components")
    metadata = {node.attrib[android + "name"]: node.attrib for node in manifest.findall("application/meta-data")}
    if metadata["xposedmodule"].get(android + "value") != "true" or metadata["xposedminversion"].get(android + "value") != "93":
        raise RuntimeError("LSPosed shared preferences metadata is missing")
    scopes = ET.parse(ROOT / "res/values/arrays.xml").getroot().findall("string-array/item")
    if [item.text for item in scopes] != [TARGET]:
        raise RuntimeError("Scope must contain only the coexistence client")
    if (ROOT / "assets/xposed_init").read_text().strip() != "org.seraph.offlinehelper.ModuleEntry" or (ROOT / "assets/native_init").read_text().strip() != "libseraph_offlinehelper.so":
        raise RuntimeError("Module entry points differ")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--toolchain", type=Path, default=Path(r"E:\seraph-build-cache\android-toolchain"))
    parser.add_argument("--cache", type=Path, default=Path(r"E:\seraph-build-cache\android-lsposed-offlinehelper"))
    parser.add_argument("--keys", type=Path, default=Path(r"E:\seraph-build-cache\android-keys"))
    parser.add_argument("--output", type=Path)
    parser.add_argument("--version-code", type=int, default=50)
    args = parser.parse_args()
    validate_source_metadata()
    if args.version_code < 1:
        raise RuntimeError("Version code must be positive")
    fingerprint, sources = source_identity()
    output = (args.output or args.cache / "builds" / datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")).resolve()
    if output == ROOT or ROOT in output.parents:
        raise RuntimeError("Build output belongs in the external cache")
    output.mkdir(parents=True, exist_ok=False)
    stage = output / "stage"; stage.mkdir()
    jdk = args.toolchain / "jdk"
    java, javac = jdk / "bin/java.exe", jdk / "bin/javac.exe"
    build_tools = args.toolchain / "sdk/build-tools/36.0.0"
    android_jar = args.toolchain / "sdk/platforms/android-36/android.jar"
    ndk = args.toolchain / "sdk/ndk/30.0.16248370"
    cmake_root = args.toolchain / "sdk/cmake/4.1.2/bin"
    cmake, ninja = cmake_root / "cmake.exe", cmake_root / "ninja.exe"
    aapt, zipalign = build_tools / "aapt2.exe", build_tools / "zipalign.exe"
    d8, apksigner = build_tools / "lib/d8.jar", build_tools / "lib/apksigner.jar"
    api_jar = args.cache / "dependencies/api-82.jar"
    keystore, password_file = args.keys / "seraph-android.p12", args.keys / "keystore-password.txt"
    for item in (java, javac, android_jar, cmake, ninja, aapt, zipalign, d8, apksigner, api_jar, keystore, password_file, ndk / "build/cmake/android.toolchain.cmake"):
        if not item.is_file():
            raise RuntimeError(f"Missing build input: {item}")
    if sha256(api_jar) != API_SHA256:
        raise RuntimeError("Compile-only Xposed API JAR fingerprint differs")
    env = os.environ.copy(); env["JAVA_HOME"] = str(jdk)
    env["PATH"] = str(cmake_root) + os.pathsep + str(jdk / "bin") + os.pathsep + env.get("PATH", "")
    print("Compiling ARM64 runtime...", flush=True)
    native = stage / "native"
    run([cmake, "-S", ROOT / "native", "-B", native, "-G", "Ninja", f"-DCMAKE_MAKE_PROGRAM={ninja}",
         f"-DCMAKE_TOOLCHAIN_FILE={ndk / 'build/cmake/android.toolchain.cmake'}", "-DANDROID_ABI=arm64-v8a", "-DANDROID_PLATFORM=android-24",
         "-DANDROID_STL=c++_static", "-DCMAKE_BUILD_TYPE=Release", f"-DHELPER_VERSION={VERSION}", f"-DHELPER_SOURCE={fingerprint}"], env)
    run([cmake, "--build", native, "--parallel", "2"], env)
    library = native / "libseraph_offlinehelper.so"
    shutil.copyfile(library, native / "libseraph_offlinehelper.unstripped.so")
    strip = ndk / "toolchains/llvm/prebuilt/windows-x86_64/bin/llvm-strip.exe"
    run([strip, "--strip-unneeded", library], env)
    elf = elf_check(library)
    readelf = ndk / "toolchains/llvm/prebuilt/windows-x86_64/bin/llvm-readelf.exe"
    symbols = run([readelf, "--dyn-syms", library], env)
    if not re.search(r"\bGLOBAL\s+DEFAULT\s+\d+\s+native_init\b", symbols):
        raise RuntimeError("LSPosed native_init is not exported")
    if not re.search(r"\bJava_org_seraph_offlinehelper_NativeController_arm\b", symbols):
        raise RuntimeError("JNI control surface is not exported")
    if not re.search(r"\bGLOBAL\s+DEFAULT\s+\d+\s+seraph_offlinehelper_bridge_v1\b", symbols):
        raise RuntimeError("ShopFix lifecycle provider is not exported")
    dynamic = run([readelf, "--dynamic", library], env)
    if "BIND_NOW" not in dynamic:
        raise RuntimeError("Native payload is missing eager relocation hardening")
    dependencies = re.findall(r"Shared library: \[(.*?)\]", dynamic)
    if any(name not in {"libc.so", "libm.so", "libdl.so", "liblog.so"} for name in dependencies):
        raise RuntimeError(f"Unpackaged native dependency: {dependencies}")
    print("Compiling module Java and DEX (Xposed API stays compile-only)...", flush=True)
    classes = stage / "classes"; classes.mkdir()
    java_sources = sorted((ROOT / "src").rglob("*.java"))
    run([javac, "--release", "8", "-Xlint:-options", "-encoding", "UTF-8", "-classpath", str(android_jar) + os.pathsep + str(api_jar), "-d", classes, *java_sources], env)
    class_jar = stage / "module-classes.jar"
    with zipfile.ZipFile(class_jar, "w", zipfile.ZIP_DEFLATED) as archive:
        for item in sorted(classes.rglob("*.class")):
            relative = item.relative_to(classes).as_posix()
            if not relative.startswith("org/seraph/offlinehelper/"):
                raise RuntimeError("A non-module class would be packaged")
            archive.write(item, relative)
    dex = stage / "dex"; dex.mkdir()
    run([java, "-cp", d8, "com.android.tools.r8.D8", "--release", "--min-api", "28", "--lib", android_jar, "--classpath", api_jar, "--output", dex, class_jar], env)
    dex_files = sorted(dex.glob("classes*.dex"))
    packaged_classes = []
    for item in dex_files:
        packaged_classes += dex_classes(item.read_bytes())
    print("Packaging and signing standalone module...", flush=True)
    resources = stage / "resources.zip"
    run([aapt, "compile", "--dir", ROOT / "res", "-o", resources], env)
    asset_stage = stage / "assets"
    shutil.copytree(ROOT / "assets", asset_stage)
    licenses = asset_stage / "licenses"; licenses.mkdir(exist_ok=True)
    license_hashes = {}
    for source_name in ("NOTICE", "NOTICE.toolchain"):
        item = ndk / source_name
        if not item.is_file():
            raise RuntimeError(f"Missing Android NDK third-party notice: {item}")
        destination = licenses / ("Android-NDK-" + source_name + ".txt")
        shutil.copyfile(item, destination); license_hashes[destination.name] = sha256(destination)
    xposed_notice = args.cache / "dependencies/XposedBridge-NOTICE.txt"
    if xposed_notice.is_file() and xposed_notice.stat().st_size > 1000:
        shutil.copyfile(xposed_notice, licenses / xposed_notice.name)
        license_hashes[xposed_notice.name] = sha256(xposed_notice)
    raw = stage / "raw.apk"
    run([aapt, "link", "-o", raw, "--manifest", ROOT / "AndroidManifest.xml", "-I", android_jar, "-A", asset_stage,
         "--min-sdk-version", "28", "--target-sdk-version", "36", "--version-code", args.version_code, "--version-name", VERSION, resources], env)
    unsigned = stage / "unsigned.apk"
    with zipfile.ZipFile(raw) as original, zipfile.ZipFile(unsigned, "w") as archive:
        for item in original.infolist():
            archive.writestr(item, original.read(item.filename))
        for item in dex_files:
            archive.write(item, item.name, compress_type=zipfile.ZIP_DEFLATED)
        archive.write(library, "lib/arm64-v8a/libseraph_offlinehelper.so", compress_type=zipfile.ZIP_STORED)
    aligned = stage / "aligned.apk"
    run([zipalign, "-P", "16", "4", unsigned, aligned], env)
    apk = output / f"Seraph.OfflineHelper-LSPosed-{VERSION}.apk"
    run([java, "-jar", apksigner, "sign", "--ks", keystore, "--ks-key-alias", "seraph-android", "--ks-pass", "file:" + str(password_file),
         "--v4-signing-enabled", "false", "--out", apk, aligned], env)
    certificate_output = run([java, "-jar", apksigner, "verify", "--verbose", "--print-certs", apk], env)
    certificates = re.findall(r"Signer #1 certificate SHA-256 digest: ([0-9a-fA-F]+)", certificate_output)
    if len(certificates) != 1:
        raise RuntimeError("Signing certificate cannot be verified")
    run([zipalign, "-c", "-P", "16", "4", apk], env)
    badging = run([aapt, "dump", "badging", apk], env)
    if "package: name='org.seraph.offlinehelper'" not in badging or "native-code: 'arm64-v8a'" not in badging or "uses-permission:" in badging or "launchable-activity:" in badging:
        raise RuntimeError("Packaged module identity, ABI or permission checks failed")
    with zipfile.ZipFile(apk) as archive:
        names = archive.namelist()
        if archive.read("assets/xposed_init").decode().strip() != "org.seraph.offlinehelper.ModuleEntry" or archive.read("assets/native_init").decode().strip() != "libseraph_offlinehelper.so":
            raise RuntimeError("Packaged entry metadata differs")
        if any(name.endswith((".dll", ".jar")) or (name.startswith("lib/") and name != "lib/arm64-v8a/libseraph_offlinehelper.so") for name in names):
            raise RuntimeError("Unexpected game/API/native payload is packaged")
    if source_identity()[0] != fingerprint:
        raise RuntimeError("Sources changed during the build")
    report = {"module": "org.seraph.offlinehelper", "scope": [TARGET], "versionName": VERSION, "versionCode": args.version_code,
              "apk": str(apk), "sha256": sha256(apk), "bytes": apk.stat().st_size, "certificateSha256": certificates[0].lower(),
              "sourceFingerprint": fingerprint, "sources": sources, "xposedApiCompileOnlySha256": API_SHA256,
              "dexClassCount": len(packaged_classes), "dexClassesOnlyModule": True, "elf": elf,
              "nativeDependencies": dependencies, "apkAlignment": 16384, "apkSignatureVerified": True,
              "thirdPartyNotices": license_hashes,
              "deviceInjectionVerified": False, "gameFeaturesVerified": False}
    (output / "build-report.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    (output / "apk-badging.txt").write_text(badging, encoding="utf-8")
    (output / "signature-verification.txt").write_text(certificate_output, encoding="utf-8")
    print(json.dumps({key: report[key] for key in ("apk", "sha256", "bytes", "sourceFingerprint", "dexClassCount", "deviceInjectionVerified")}, indent=2), flush=True)


if __name__ == "__main__":
    main()
