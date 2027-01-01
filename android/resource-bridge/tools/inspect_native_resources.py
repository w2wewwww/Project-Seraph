"""Read-only native resource I/O evidence from the verified Android APK."""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import shutil
import struct
import subprocess
import zipfile


LIBRARIES = (
    "lib/arm64-v8a/libcri_ware_unity.so",
    "lib/arm64-v8a/libunity.so",
)
FILE_IO_NAMES = {
    "open", "open64", "openat", "fopen", "fopen64", "fdopen", "fclose",
    "read", "pread", "pread64", "lseek", "lseek64", "fseek", "fseeko",
    "ftell", "ftello", "fread", "write", "pwrite", "fwrite", "stat",
    "stat64", "lstat", "fstat", "fstat64", "fstatat", "access", "faccessat",
    "mmap", "munmap", "close", "mkdir", "remove", "unlink", "rename",
    "fsync", "syscall", "__open_2", "__openat_2", "__read_chk",
    "__pread_chk", "__fread_chk",
}


def file_hash(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        while chunk := source.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


def symbols(nm: Path, path: Path, undefined: bool) -> list[dict]:
    output = subprocess.run(
        [str(nm), "-D", "--undefined-only" if undefined else "--defined-only", str(path)],
        check=True, text=True, encoding="utf-8", capture_output=True,
    ).stdout
    result = []
    for line in output.splitlines():
        fields = line.split()
        if len(fields) < 2:
            continue
        name = fields[-1]
        address = None
        if len(fields) >= 3:
            try:
                address = int(fields[0], 16)
            except ValueError:
                pass
        result.append({"name": name, "plain_name": name.split("@", 1)[0], "address": address})
    return result


def elf_evidence(path: Path) -> dict:
    data = path.read_bytes()
    if data[:6] != b"\x7fELF\x02\x01":
        raise ValueError(f"{path.name}: expected little-endian ELF64")
    header = struct.unpack_from("<HHIQQQIHHHHHH", data, 16)
    if header[1] != 183:
        raise ValueError(f"{path.name}: expected AArch64")
    program_offset, program_size, program_count = header[4], header[8], header[9]
    loads = []
    for index in range(program_count):
        p_type, flags, offset, vaddr, _paddr, file_size, memory_size, align = struct.unpack_from(
            "<IIQQQQQQ", data, program_offset + index * program_size,
        )
        if p_type == 1:
            loads.append({"file_offset": offset, "virtual_address": vaddr,
                          "file_size": file_size, "memory_size": memory_size,
                          "flags": flags, "alignment": align})
    markers = {}
    for marker in (b"__info\0", b"__data\0", b"UnityCache\0", b"Shared\0"):
        entries = []
        start = 0
        while len(entries) < 16 and (offset := data.find(marker, start)) >= 0:
            address = next((load["virtual_address"] + offset - load["file_offset"]
                            for load in loads
                            if load["file_offset"] <= offset < load["file_offset"] + load["file_size"]), None)
            entries.append({"file_offset": offset, "virtual_address": address})
            start = offset + len(marker)
        markers[marker[:-1].decode("ascii")] = entries
    return {"elf_class": 64, "machine": "AArch64", "elf_type": header[0],
            "load_segments": loads, "markers": markers}


def inspect(path: Path, nm: Path) -> dict:
    imported = symbols(nm, path, True)
    exported = symbols(nm, path, False)
    resource_exports = [entry for entry in exported
                        if entry["plain_name"].startswith("criFs")]
    return {"file": path.name, "bytes": path.stat().st_size,
            "sha256": file_hash(path), "elf": elf_evidence(path),
            "file_io_imports": [entry for entry in imported if entry["plain_name"] in FILE_IO_NAMES],
            "cri_fs_exports": resource_exports,
            "all_imports": imported,
            "evidence_scope": "Static Android symbols and literal locations, not hooks or runtime behavior"}


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apk", type=Path, required=True)
    parser.add_argument("--expect-apk-sha256", required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--llvm-nm", type=Path, required=True)
    parser.add_argument("--il2cpp", type=Path)
    arguments = parser.parse_args()
    apk_hash = file_hash(arguments.apk)
    if apk_hash != arguments.expect_apk_sha256.lower():
        raise ValueError("APK SHA-256 does not match verified input")
    arguments.output.mkdir(parents=True, exist_ok=True)
    native_output = arguments.output / "native-inputs"
    native_output.mkdir(exist_ok=True)
    inputs = []
    with zipfile.ZipFile(arguments.apk, "r") as archive:
        for entry in LIBRARIES:
            info = archive.getinfo(entry)
            destination = native_output / Path(entry).name
            if destination.is_symlink():
                raise ValueError("refuse symlink extraction target")
            if not destination.exists():
                with archive.open(info, "r") as source, destination.open("xb") as target:
                    shutil.copyfileobj(source, target, 1024 * 1024)
            else:
                digest = hashlib.sha256()
                with archive.open(info, "r") as source:
                    while chunk := source.read(1024 * 1024):
                        digest.update(chunk)
                if file_hash(destination) != digest.hexdigest():
                    raise ValueError(f"existing {destination.name} differs from APK input")
            evidence = inspect(destination, arguments.llvm_nm)
            evidence["apk_entry"] = entry
            evidence["zip_compression"] = info.compress_type
            inputs.append(evidence)
    if arguments.il2cpp is not None:
        inputs.append(inspect(arguments.il2cpp, arguments.llvm_nm))
    result = {"apk_sha256": apk_hash, "inputs": inputs,
              "original_resource_or_save_read": False,
              "runtime_or_gameplay_tested": False}
    (arguments.output / "native-resource-io-evidence.json").write_text(
        json.dumps(result, indent=2, ensure_ascii=False) + "\n", encoding="utf-8",
    )
    for item in inputs:
        print(json.dumps({"file": item["file"], "sha256": item["sha256"],
                          "io_imports": [entry["plain_name"] for entry in item["file_io_imports"]],
                          "cri_fs_export_count": len(item["cri_fs_exports"]),
                          "cache_marker_count": {key: len(value) for key, value in item["elf"]["markers"].items()}},
                         ensure_ascii=False))


if __name__ == "__main__":
    main()
