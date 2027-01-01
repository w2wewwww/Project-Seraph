"""Validate the explicitly added Android native payload and its dependencies."""
from __future__ import annotations

import hashlib
import struct


BOOTSTRAP = "lib/arm64-v8a/libseraph_bootstrap.so"
SHADOWHOOK = "lib/arm64-v8a/libshadowhook.so"
SHADOWHOOK_NOTHING = "lib/arm64-v8a/libshadowhook_nothing.so"
NATIVE_NAMES = frozenset((BOOTSTRAP, SHADOWHOOK, SHADOWHOOK_NOTHING))
NATIVE_NOTICES = "assets/seraph/THIRD_PARTY_NOTICES.md"


def inspect_elf(data: bytes) -> dict:
    if len(data) < 64 or data[:7] != b"\x7fELF\x02\x01\x01":
        raise ValueError("Added native library must be a complete little-endian ELF64")
    _, kind, machine, version, _, phoff, _, _, ehsize, phsize, phcount, _, _, _ = struct.unpack_from("<16sHHIQQQIHHHHHH", data)
    if (kind, machine, version, ehsize, phsize) != (3, 183, 1, 64, 56):
        raise ValueError("Added native library must be an ARM64 shared library")
    if phcount == 0 or phcount > 256 or phoff < 64 or phoff + phcount * phsize > len(data):
        raise ValueError("Added native library has invalid program headers")
    loads, dynamics = [], []
    for index in range(phcount):
        segment, _, offset, address, _, file_size, memory_size, alignment = struct.unpack_from("<IIQQQQQQ", data, phoff + index * phsize)
        if segment not in (1, 2):
            continue
        if file_size > memory_size or offset + file_size > len(data):
            raise ValueError("Added native library has a truncated segment")
        if segment == 1:
            if alignment < 16384 or alignment & (alignment - 1) or offset % alignment != address % alignment:
                raise ValueError("Added native library must retain 16 KiB LOAD alignment")
            loads.append((offset, address, file_size, alignment))
        else:
            dynamics.append((offset, file_size))
    if not loads or len(dynamics) > 1:
        raise ValueError("Added native library has invalid load/dynamic segments")
    needed, string_address, string_size = [], None, None
    if dynamics:
        offset, size = dynamics[0]
        if size % 16 or size > 1024 * 1024:
            raise ValueError("Added native library has invalid dynamic entries")
        terminated = False
        for position in range(offset, offset + size, 16):
            tag, value = struct.unpack_from("<qQ", data, position)
            if tag == 0:
                terminated = True
                break
            if tag == 1:
                needed.append(value)
            elif tag == 5:
                if string_address is not None:
                    raise ValueError("Duplicate native string table")
                string_address = value
            elif tag == 10:
                if string_size is not None:
                    raise ValueError("Duplicate native string size")
                string_size = value
        if not terminated:
            raise ValueError("Unterminated native dynamic table")
    libraries = []
    if needed:
        if string_address is None or string_size is None:
            raise ValueError("Native dependencies have no bounded string table")
        mappings = [offset + string_address - address for offset, address, size, _ in loads
                    if address <= string_address and string_address + string_size <= address + size]
        if len(mappings) != 1:
            raise ValueError("Native string table is not in one file-backed LOAD segment")
        strings = data[mappings[0]:mappings[0] + string_size]
        for index in needed:
            if index >= len(strings):
                raise ValueError("Native dependency string is outside its table")
            end = strings.find(b"\0", index)
            if end < 0:
                raise ValueError("Unterminated native dependency string")
            name = strings[index:end].decode("ascii")
            if not name or "/" in name or "\\" in name:
                raise ValueError("Native dependency must be a library name")
            libraries.append(name)
    return {"bytes": len(data), "sha256": hashlib.sha256(data).hexdigest(),
            "abi": "arm64-v8a", "minimumLoadAlignmentBytes": min(item[3] for item in loads),
            "neededLibraries": libraries}


def validate_payload(payload: dict[str, bytes]) -> dict[str, dict]:
    names = frozenset(payload)
    if names not in (frozenset((BOOTSTRAP,)), NATIVE_NAMES):
        raise ValueError("Native payload requires bootstrap and either both or neither ShadowHook libraries")
    result = {name: inspect_elf(data) for name, data in payload.items()}
    requires_hook = "libshadowhook.so" in result[BOOTSTRAP]["neededLibraries"]
    if requires_hook != (names == NATIVE_NAMES):
        raise ValueError("Bootstrap dependency and packaged ShadowHook libraries differ")
    return result
