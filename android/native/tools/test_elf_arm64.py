"""Synthetic ELF boundaries; no original game code is executed."""

from __future__ import annotations

import hashlib
import struct
import unittest

from elf_arm64 import Arm64Elf, ElfError


BUILD_ID = bytes.fromhex("4618a298c531e54fcff819fbf369619749e3b3c5")
PROGRAM_OFFSET = 0x40
SECTION_OFFSET = 0x500
RELOCATION_OFFSET = 0x3E0


def fixture(*, padding_name: bool = False) -> bytearray:
    data = bytearray(0x900)
    ident = b"\x7fELF\x02\x01\x01" + bytes(9)
    Arm64Elf.HEADER.pack_into(data, 0, ident, 3, 183, 1, 0, PROGRAM_OFFSET,
                             SECTION_OFFSET, 0, 64, 56, 4, 64, 7, 1)
    programs = [
        (1, 4, 0, 0, 0, 0x200, 0x200, 0x1000),
        (1, 5, 0x200, 0x1200, 0x1200, 0x100, 0x100, 0x1000),
        (1, 6, 0x300, 0x2300, 0x2300, 0x600, 0x680, 0x1000),
        (4, 4, 0x180, 0x180, 0x180, 36, 36, 4),
    ]
    for index, program in enumerate(programs):
        Arm64Elf.PROGRAM.pack_into(data, PROGRAM_OFFSET + index * 56, *program)
    struct.pack_into("<III", data, 0x180, 4, 20, 3)
    data[0x18C:0x190] = b"GNU\0"
    data[0x190:0x1A4] = BUILD_ID
    data[0x200:0x204] = bytes.fromhex("1f2003d5")  # ARM64 nop
    data[0x340:0x350] = b"Assembly.dll\0\0\0\0"
    names = ["", ".shstrtab", ".note.gnu.build-id", ".text",
             ".relro_padding" if padding_name else ".rodata", ".data", ".rela.dyn"]
    strings = b""
    name_offsets = []
    for name in names:
        name_offsets.append(len(strings))
        strings += name.encode("ascii") + b"\0"
    data[0x390:0x390 + len(strings)] = strings
    sections = [
        (name_offsets[0], 0, 0, 0, 0, 0, 0, 0, 0, 0),
        (name_offsets[1], 3, 0, 0, 0x390, len(strings), 0, 0, 1, 0),
        (name_offsets[2], 7, 2, 0x180, 0x180, 36, 0, 0, 4, 0),
        (name_offsets[3], 1, 6, 0x1200, 0x200, 0x40, 0, 0, 4, 0),
        (name_offsets[4], 1, 2, 0x2340, 0x340, 0x20, 0, 0, 8, 0),
        (name_offsets[5], 1, 3, 0x2320, 0x320, 0x10, 0, 0, 8, 0),
        (name_offsets[6], 4, 2, 0x23E0, RELOCATION_OFFSET, 24, 0, 0, 8, 24),
    ]
    for index, section in enumerate(sections):
        Arm64Elf.SECTION.pack_into(data, SECTION_OFFSET + index * 64, *section)
    Arm64Elf.RELA.pack_into(data, RELOCATION_OFFSET, 0x2320, 1027, 0x1200)
    return data


def section_value(data: bytearray, index: int, field: int, value: int) -> None:
    offset = SECTION_OFFSET + index * 64
    record = list(Arm64Elf.SECTION.unpack_from(data, offset))
    record[field] = value
    Arm64Elf.SECTION.pack_into(data, offset, *record)


class Arm64ElfBoundaries(unittest.TestCase):
    def test_separate_file_offset_and_virtual_address(self):
        elf = Arm64Elf(bytes(fixture()))
        self.assertEqual(elf.file_offset(0x1200, 4), 0x200)
        self.assertEqual(elf.read(0x1200, 4), bytes.fromhex("1f2003d5"))
        self.assertEqual(elf.build_id, BUILD_ID.hex())
        self.assertEqual(elf.section_at(0x1200), ".text")

    def test_relative_pointer_uses_addend(self):
        elf = Arm64Elf(bytes(fixture()))
        self.assertEqual(elf.u64(0x2320), 0)
        self.assertEqual(elf.pointer(0x2320), 0x1200)

    def test_pinned_fingerprints(self):
        data = bytes(fixture())
        elf = Arm64Elf(data, hashlib.sha256(data).hexdigest(), BUILD_ID.hex())
        self.assertEqual(elf.sha256, hashlib.sha256(data).hexdigest())

    def test_wrong_hash(self):
        with self.assertRaisesRegex(ElfError, "SHA-256"):
            Arm64Elf(bytes(fixture()), "0" * 64)

    def test_wrong_build_id(self):
        with self.assertRaisesRegex(ElfError, "Build ID"):
            Arm64Elf(bytes(fixture()), expected_build_id="00" * 20)

    def test_truncated_header(self):
        with self.assertRaises(ElfError):
            Arm64Elf(bytes(63))

    def test_architecture_and_byte_order_gate(self):
        for kind in ("architecture", "byte_order", "executable"):
            data = fixture()
            if kind == "architecture": struct.pack_into("<H", data, 18, 62)
            elif kind == "byte_order": data[5] = 2
            else: struct.pack_into("<H", data, 16, 2)
            with self.subTest(kind=kind), self.assertRaises(ElfError):
                Arm64Elf(bytes(data))

    def test_program_table_outside_file(self):
        data = fixture()
        struct.pack_into("<Q", data, 32, len(data) - 1)
        with self.assertRaises(ElfError): Arm64Elf(bytes(data))

    def test_section_table_outside_file(self):
        data = fixture()
        struct.pack_into("<Q", data, 40, len(data) - 1)
        with self.assertRaises(ElfError): Arm64Elf(bytes(data))

    def test_non_power_of_two_load_alignment(self):
        data = fixture()
        struct.pack_into("<Q", data, PROGRAM_OFFSET + 56 + 48, 24)
        with self.assertRaisesRegex(ElfError, "power of two"): Arm64Elf(bytes(data))

    def test_load_file_memory_size_consistency(self):
        data = fixture()
        struct.pack_into("<Q", data, PROGRAM_OFFSET + 40, 1)
        with self.assertRaisesRegex(ElfError, "memory size"): Arm64Elf(bytes(data))

    def test_unmapped_and_bss_ranges(self):
        elf = Arm64Elf(bytes(fixture()))
        for address, size in ((0x1000, 4), (0x2920, 8), (0x12FF, 2), (-1, 4), (0, -1)):
            with self.subTest(address=address, size=size), self.assertRaises(ElfError):
                elf.read(address, size)

    def test_executable_alignment_and_segment(self):
        elf = Arm64Elf(bytes(fixture()))
        self.assertTrue(elf.executable(0x1200))
        for address in (0x1201, 0x180, 0x2340, 0x2920, -4):
            self.assertFalse(elf.executable(address))

    def test_truncated_relocation_record(self):
        data = fixture()
        section_value(data, 6, 5, 23)
        with self.assertRaisesRegex(ElfError, "RELA"): Arm64Elf(bytes(data))

    def test_duplicate_relocation_pointer_slot(self):
        data = fixture()
        section_value(data, 6, 5, 48)
        data[RELOCATION_OFFSET + 24:RELOCATION_OFFSET + 48] = data[RELOCATION_OFFSET:RELOCATION_OFFSET + 24]
        with self.assertRaisesRegex(ElfError, "same pointer"): Arm64Elf(bytes(data))

    def test_non_relative_or_negative_pointer_rejected_at_access(self):
        for info, addend in ((1025, 0x1200), (1027 | (1 << 32), 0x1200), (1027, -1)):
            data = fixture()
            Arm64Elf.RELA.pack_into(data, RELOCATION_OFFSET, 0x2320, info, addend)
            elf = Arm64Elf(bytes(data))
            with self.subTest(info=info, addend=addend), self.assertRaises(ElfError):
                elf.pointer(0x2320)

    def test_relocation_slot_in_bss_rejected(self):
        data = fixture()
        Arm64Elf.RELA.pack_into(data, RELOCATION_OFFSET, 0x2920, 1027, 0x1200)
        with self.assertRaisesRegex(ElfError, "BSS"): Arm64Elf(bytes(data))

    def test_rel_and_compressed_relr_rejected(self):
        for kind in (9, 19, 0x6FFFFF00, 0x60000001, 0x60000002):
            data = fixture()
            section_value(data, 6, 1, kind)
            with self.subTest(kind=kind), self.assertRaises(ElfError): Arm64Elf(bytes(data))

    def test_relro_padding_is_not_a_relr_section(self):
        self.assertIn(".relro_padding", Arm64Elf(bytes(fixture(padding_name=True))).by_name)

    def test_string_table_boundaries(self):
        for offset in (-1, 9):
            with self.subTest(offset=offset), self.assertRaises(ElfError):
                Arm64Elf.string_from(b"name\0", offset)
        for value in (b"no-null", b"\xff\0"):
            with self.subTest(value=value), self.assertRaises(ElfError):
                Arm64Elf.string_from(value, 0)

    def test_missing_or_truncated_build_note(self):
        for field, value in ((2, 4), (0, 4096), (1, 4096)):
            data = fixture()
            struct.pack_into("<I", data, 0x180 + field * 4, value)
            with self.subTest(field=field), self.assertRaises(ElfError): Arm64Elf(bytes(data))

    def test_conflicting_build_notes(self):
        data = fixture()
        note = bytearray(data[0x180:0x1A4])
        note[-1] ^= 1
        data[0x1A4:0x1C8] = note
        struct.pack_into("<Q", data, PROGRAM_OFFSET + 3 * 56 + 32, 72)
        struct.pack_into("<Q", data, PROGRAM_OFFSET + 3 * 56 + 40, 72)
        with self.assertRaisesRegex(ElfError, "unambiguous"): Arm64Elf(bytes(data))


if __name__ == "__main__":
    unittest.main()
