"""Bounded, read-only ELF64/ARM64 access for pinned Android client inspection.

Virtual addresses are image-relative addresses, never live process addresses.
Only ordinary ELF64 RELA relocations are supported; compressed/RELR inputs are
rejected so a caller cannot silently interpret an unrelocated pointer as code.
"""

from __future__ import annotations

from dataclasses import dataclass
import hashlib
import struct


class ElfError(ValueError):
    pass


@dataclass(frozen=True)
class Segment:
    kind: int
    flags: int
    offset: int
    address: int
    file_size: int
    memory_size: int
    alignment: int


@dataclass(frozen=True)
class Section:
    name: str
    kind: int
    flags: int
    address: int
    offset: int
    size: int
    link: int
    entry_size: int


class Arm64Elf:
    HEADER = struct.Struct("<16sHHIQQQIHHHHHH")
    PROGRAM = struct.Struct("<IIQQQQQQ")
    SECTION = struct.Struct("<IIQQQQIIQQ")
    RELA = struct.Struct("<QQq")
    SYMBOL = struct.Struct("<IBBHQQ")
    RELATIVE = 1027

    def __init__(self, data: bytes, expected_sha256: str | None = None,
                 expected_build_id: str | None = None):
        self.data = data
        self.span(0, self.HEADER.size)
        header = self.HEADER.unpack_from(data)
        ident = header[0]
        if ident[:7] != b"\x7fELF\x02\x01\x01" or header[1:4] != (3, 183, 1):
            raise ElfError("only little-endian ARM64 ELF64 shared objects are supported")
        if header[8] != self.HEADER.size or header[9] != self.PROGRAM.size:
            raise ElfError("ELF header or program-record size is unsupported")
        if not 0 < header[10] <= 1024 or header[11] != self.SECTION.size:
            raise ElfError("program table is empty/too large or section-record size is unsupported")
        if not 0 < header[12] <= 4096 or header[13] >= header[12]:
            raise ElfError("extended or invalid section numbering is unsupported")
        self.span(header[5], header[10] * self.PROGRAM.size)
        self.span(header[6], header[12] * self.SECTION.size)
        self.segments = []
        for index in range(header[10]):
            item = self.PROGRAM.unpack_from(data, header[5] + index * self.PROGRAM.size)
            segment = Segment(item[0], item[1], item[2], item[3], item[5], item[6], item[7])
            self.span(segment.offset, segment.file_size)
            if segment.file_size > segment.memory_size:
                raise ElfError("program segment file size exceeds its memory size")
            if segment.kind == 1 and segment.alignment not in (0, 1):
                if segment.alignment & (segment.alignment - 1):
                    raise ElfError("load-segment alignment is not a power of two")
                if segment.offset % segment.alignment != segment.address % segment.alignment:
                    raise ElfError("load-segment file/virtual alignment disagrees")
            self.segments.append(segment)
        raw_sections = [self.SECTION.unpack_from(data, header[6] + index * self.SECTION.size)
                        for index in range(header[12])]
        string_section = raw_sections[header[13]]
        self.span(string_section[4], string_section[5])
        names = data[string_section[4]:string_section[4] + string_section[5]]
        self.sections = []
        self.by_name = {}
        for item in raw_sections:
            name = self.string_from(names, item[0], 256)
            section = Section(name, item[1], item[2], item[3], item[4], item[5], item[6], item[9])
            if section.kind != 8:  # SHT_NOBITS
                self.span(section.offset, section.size)
            if name in self.by_name:
                raise ElfError("duplicate ELF section name")
            self.sections.append(section)
            self.by_name[name] = section
        self.build_id = self.find_build_id()
        self.sha256 = hashlib.sha256(data).hexdigest()
        if expected_sha256 is not None and self.sha256 != expected_sha256.lower():
            raise ElfError("ELF SHA-256 does not match the pinned input")
        if expected_build_id is not None and self.build_id != expected_build_id.lower():
            raise ElfError("ELF GNU Build ID does not match the pinned input")
        self.relocations: dict[int, tuple[int, int, int]] = {}
        for section in self.sections:
            if section.kind in (19, 0x6FFFFF00, 0x60000001, 0x60000002) or (
                    section.name.startswith(".android.rel") or section.name.startswith(".relr.")):
                raise ElfError("compressed or RELR relocations are not supported")
            if section.kind == 9:
                raise ElfError("ELF REL relocations are not supported")
            if section.kind != 4:
                continue
            if section.entry_size != self.RELA.size or section.size % self.RELA.size:
                raise ElfError("RELA section has an unsupported/truncated record")
            for address, info, addend in self.RELA.iter_unpack(
                    memoryview(data)[section.offset:section.offset + section.size]):
                self.file_offset(address, 8)
                if address in self.relocations:
                    raise ElfError("multiple relocations occupy the same pointer slot")
                self.relocations[address] = (info & 0xFFFFFFFF, info >> 32, addend)

    def span(self, offset: int, size: int) -> None:
        if offset < 0 or size < 0 or offset > len(self.data) or size > len(self.data) - offset:
            raise ElfError("ELF file range is out of bounds")

    @staticmethod
    def string_from(data: bytes, offset: int, limit: int = 1024) -> str:
        if not 0 <= offset < len(data):
            raise ElfError("ELF string offset is out of bounds")
        end = data.find(b"\0", offset, min(len(data), offset + limit + 1))
        if end < 0:
            raise ElfError("ELF string is unterminated or exceeds its limit")
        try:
            return data[offset:end].decode("utf-8")
        except UnicodeDecodeError as error:
            raise ElfError("ELF string is not UTF-8") from error

    def file_offset(self, address: int, size: int = 1) -> int:
        if address < 0 or size < 0:
            raise ElfError("negative ELF virtual range")
        matches = [segment.offset + address - segment.address for segment in self.segments
                   if segment.kind == 1 and segment.address <= address and
                   size <= segment.file_size - (address - segment.address)]
        if len(matches) != 1:
            raise ElfError("ELF virtual range is absent, BSS-only, or ambiguous")
        return matches[0]

    def read(self, address: int, size: int) -> bytes:
        offset = self.file_offset(address, size)
        return self.data[offset:offset + size]

    def u32(self, address: int) -> int:
        return struct.unpack("<I", self.read(address, 4))[0]

    def u64(self, address: int) -> int:
        return struct.unpack("<Q", self.read(address, 8))[0]

    def pointer(self, address: int) -> int:
        relocation = self.relocations.get(address)
        if relocation is None:
            return self.u64(address)
        kind, symbol, addend = relocation
        if kind != self.RELATIVE or symbol != 0 or addend < 0:
            raise ElfError("pointer uses a non-relative or invalid relocation")
        return addend

    def executable(self, address: int, size: int = 4) -> bool:
        if address < 0 or size <= 0 or address % 4:
            return False
        matches = [segment for segment in self.segments if segment.kind == 1 and
                   segment.flags & 1 and segment.address <= address and
                   size <= segment.file_size - (address - segment.address)]
        return len(matches) == 1

    def section_at(self, address: int) -> str | None:
        matches = [section.name for section in self.sections if section.flags & 2 and
                   section.address <= address < section.address + section.size]
        return matches[0] if len(matches) == 1 else None

    def find_build_id(self) -> str:
        values = set()
        for segment in self.segments:
            if segment.kind != 4:
                continue
            cursor, end = segment.offset, segment.offset + segment.file_size
            while cursor < end:
                if end - cursor < 12:
                    raise ElfError("ELF note header is truncated")
                name_size, description_size, kind = struct.unpack_from("<III", self.data, cursor)
                cursor += 12
                name_end = cursor + name_size
                description = (name_end + 3) & ~3
                following = (description + description_size + 3) & ~3
                if following > end:
                    raise ElfError("ELF note payload is truncated")
                if self.data[cursor:name_end] == b"GNU\0" and kind == 3:
                    values.add(self.data[description:description + description_size].hex())
                cursor = following
        if len(values) != 1:
            raise ElfError("ELF must contain one unambiguous GNU Build ID")
        return values.pop()

    def symbols(self) -> dict[str, tuple[int, int]]:
        result = {}
        for section in self.sections:
            if section.kind not in (2, 11):
                continue
            if section.entry_size != self.SYMBOL.size or section.size % self.SYMBOL.size:
                raise ElfError("ELF symbol section has invalid records")
            if section.link >= len(self.sections):
                raise ElfError("ELF symbol section string-table link is invalid")
            names = self.sections[section.link]
            strings = self.data[names.offset:names.offset + names.size]
            for item in self.SYMBOL.iter_unpack(
                    memoryview(self.data)[section.offset:section.offset + section.size]):
                if item[3] == 0:
                    continue
                name = self.string_from(strings, item[0])
                if name in result and result[name] != (item[4], item[5]):
                    raise ElfError("ELF symbol name has inconsistent definitions")
                result[name] = (item[4], item[5])
        return result
