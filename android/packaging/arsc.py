"""Rename an Android resource package in-place while retaining every resource ID."""
from __future__ import annotations

import struct


def package_name(data: bytes, offset: int) -> str:
    raw = data[offset:offset + 256]
    if len(raw) != 256:
        raise ValueError("Truncated Android resource package name")
    text = raw.decode("utf-16-le")
    return text.split("\0", 1)[0]


def write_name(data: bytearray, offset: int, name: str) -> None:
    raw = name.encode("utf-16-le")
    if len(raw) > 254:
        raise ValueError("Android resource package name is too long")
    data[offset:offset + 256] = raw + b"\0" * (256 - len(raw))


def rename_package(source: bytes, original: str, replacement: str) -> tuple[bytes, dict]:
    if len(source) < 12:
        raise ValueError("Invalid Android resource table")
    kind, header, size = struct.unpack_from("<HHI", source)
    if kind != 2 or header != 12 or size != len(source):
        raise ValueError("Invalid Android resource table envelope")
    declared_packages = struct.unpack_from("<I", source, 8)[0]
    data = bytearray(source)
    packages, changed, offset = [], 0, header
    while offset < size:
        child_kind, child_header, child_size = struct.unpack_from("<HHI", source, offset)
        if child_header < 8 or child_size < child_header or offset + child_size > size:
            raise ValueError("Invalid Android resource table chunk")
        if child_kind == 0x200:
            if child_header < 268:
                raise ValueError("Unsupported Android resource package header")
            package_id = struct.unpack_from("<I", source, offset + 8)[0]
            old_name = package_name(source, offset + 12)
            packages.append({"id": package_id, "originalName": old_name})
            if old_name == original:
                write_name(data, offset + 12, replacement)
                changed += 1
            child_offset = offset + child_header
            while child_offset < offset + child_size:
                nested_kind, nested_header, nested_size = struct.unpack_from("<HHI", source, child_offset)
                if nested_header < 8 or nested_size < nested_header or child_offset + nested_size > offset + child_size:
                    raise ValueError("Invalid resource package child chunk")
                if nested_kind == 0x203:
                    if nested_header != 12:
                        raise ValueError("Unsupported resource library map")
                    count = struct.unpack_from("<I", source, child_offset + 8)[0]
                    if nested_header + count * 260 > nested_size:
                        raise ValueError("Truncated resource library map")
                    for index in range(count):
                        name_offset = child_offset + nested_header + index * 260 + 4
                        if package_name(source, name_offset) == original:
                            write_name(data, name_offset, replacement)
                child_offset += nested_size
        offset += child_size
    if len(packages) != declared_packages:
        raise ValueError("Android resource package count differs")
    if not changed:
        raise ValueError("Original game resource package was not found")
    if len(data) != len(source):
        raise AssertionError("Resource package rename changed the table size")
    return bytes(data), {"packages": packages, "renamed": changed, "newName": replacement,
                         "resourceIdsPreserved": True, "tableSizePreserved": True}
