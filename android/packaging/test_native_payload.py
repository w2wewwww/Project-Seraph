from __future__ import annotations

import struct
import unittest

from native_payload import BOOTSTRAP, SHADOWHOOK, SHADOWHOOK_NOTHING, inspect_elf, validate_payload


def library(needed=(), alignment=16384, machine=183):
    strings = b"\0"
    offsets = []
    for name in needed:
        offsets.append(len(strings))
        strings += name.encode("ascii") + b"\0"
    dynamic_offset = 64 + 2 * 56
    dynamic_size = (len(offsets) + 3) * 16
    string_offset = dynamic_offset + dynamic_size
    size = string_offset + len(strings)
    ident = b"\x7fELF\x02\x01\x01" + bytes(9)
    header = struct.pack("<16sHHIQQQIHHHHHH", ident, 3, machine, 1, 0, 64, 0, 0, 64, 56, 2, 0, 0, 0)
    load = struct.pack("<IIQQQQQQ", 1, 5, 0, 0, 0, size, size, alignment)
    dynamic = struct.pack("<IIQQQQQQ", 2, 4, dynamic_offset, dynamic_offset, 0, dynamic_size, dynamic_size, 8)
    entries = [(1, offset) for offset in offsets] + [(5, string_offset), (10, len(strings)), (0, 0)]
    return header + load + dynamic + b"".join(struct.pack("<qQ", tag, value) for tag, value in entries) + strings


class NativePayloadBoundaries(unittest.TestCase):
    def test_bootstrap_without_observer_dependencies(self):
        result = validate_payload({BOOTSTRAP: library(("libc.so",))})
        self.assertEqual(result[BOOTSTRAP]["neededLibraries"], ["libc.so"])

    def test_observer_requires_both_libraries(self):
        with self.assertRaises(ValueError):
            validate_payload({BOOTSTRAP: library(("libshadowhook.so",))})
        with self.assertRaises(ValueError):
            validate_payload({BOOTSTRAP: library(("libshadowhook.so",)), SHADOWHOOK: library()})

    def test_complete_observer_payload(self):
        result = validate_payload({BOOTSTRAP: library(("libshadowhook.so", "libc.so")),
                                   SHADOWHOOK: library(("libc.so",)), SHADOWHOOK_NOTHING: library()})
        self.assertEqual(len(result), 3)

    def test_unused_and_unknown_libraries_rejected(self):
        with self.assertRaises(ValueError):
            validate_payload({BOOTSTRAP: library(), SHADOWHOOK: library(), SHADOWHOOK_NOTHING: library()})
        with self.assertRaises(ValueError):
            validate_payload({BOOTSTRAP: library(), "lib/arm64-v8a/libother.so": library()})

    def test_wrong_architecture_rejected(self):
        with self.assertRaises(ValueError):
            inspect_elf(library(machine=62))

    def test_four_kib_alignment_rejected(self):
        with self.assertRaises(ValueError):
            inspect_elf(library(alignment=4096))

    def test_truncated_program_headers_rejected(self):
        with self.assertRaises(ValueError):
            inspect_elf(library()[:100])

    def test_truncated_file_backed_segment_rejected(self):
        with self.assertRaises(ValueError):
            inspect_elf(library(("libc.so",))[:-1])

    def test_dependency_offset_out_of_bounds_rejected(self):
        payload = bytearray(library(("libc.so",)))
        struct.pack_into("<Q", payload, 64 + 2 * 56 + 8, 99999)
        with self.assertRaises(ValueError):
            inspect_elf(payload)

    def test_dependency_paths_rejected(self):
        with self.assertRaises(ValueError):
            inspect_elf(library(("../libshadowhook.so",)))


if __name__ == "__main__":
    unittest.main()
