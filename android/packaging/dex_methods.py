"""Bounded declaration/code-item reader for the two assessed SDK methods (no code execution)."""
from __future__ import annotations
import hashlib
import struct

class DexMethods:
    def __init__(self, data: bytes):
        self.data = data
        if len(data) < 112 or data[:8] not in (b"dex\n035\0", b"dex\n037\0", b"dex\n038\0", b"dex\n039\0", b"dex\n040\0"):
            raise ValueError("Normal DEX header required")
        if self.u32(32) != len(data) or self.u32(36) != 112 or self.u32(40) != 0x12345678:
            raise ValueError("DEX file/header/endian mismatch")
        self.strings = self.table(56, 4); self.types = self.table(64, 4); self.protos = self.table(72, 12)
        self.methods = self.table(88, 8); self.classes = self.table(96, 32)
        self.fields = self.table(80, 8)
    def span(self, offset: int, size: int) -> None:
        if offset < 0 or size < 0 or offset > len(self.data) - size:
            raise ValueError("DEX range out of bounds")
    def u32(self, offset: int) -> int:
        self.span(offset, 4); return struct.unpack_from("<I", self.data, offset)[0]
    def uleb(self, offset: int) -> tuple[int, int]:
        value = 0
        for i in range(5):
            self.span(offset, 1); byte = self.data[offset]; offset += 1
            if i == 4 and byte > 15:
                raise ValueError("DEX ULEB32 overflow")
            value |= (byte & 127) << (i * 7)
            if byte < 128:
                return value, offset
        raise ValueError("DEX ULEB32 unterminated")
    def table(self, offset: int, record: int) -> tuple[int, int]:
        count, start = self.u32(offset), self.u32(offset + 4)
        if count > 2000000 or start < 112 and count:
            raise ValueError("DEX table count/offset")
        self.span(start, count * record); return start, count
    def string(self, index: int) -> str:
        if not 0 <= index < self.strings[1]: raise ValueError("DEX string index")
        offset = self.u32(self.strings[0] + index * 4); length, offset = self.uleb(offset)
        end = self.data.find(b"\0", offset, min(len(self.data), offset + 16385))
        if end < 0 or length > 16384: raise ValueError("DEX declaration string")
        return self.data[offset:end].decode("utf-8")
    def type(self, index: int) -> str:
        if not 0 <= index < self.types[1]: raise ValueError("DEX type index")
        return self.string(self.u32(self.types[0] + index * 4))
    def method(self, index: int) -> tuple[str, str]:
        if not 0 <= index < self.methods[1]: raise ValueError("DEX method index")
        owner, proto, name = struct.unpack_from("<HHI", self.data, self.methods[0] + index * 8)
        if proto >= self.protos[1]: raise ValueError("DEX proto index")
        _, result, parameters = struct.unpack_from("<III", self.data, self.protos[0] + proto * 12)
        types = []
        if parameters:
            count = self.u32(parameters); self.span(parameters + 4, count * 2)
            if count > 256: raise ValueError("DEX parameter count")
            types = [self.type(struct.unpack_from("<H", self.data, parameters + 4 + i * 2)[0]) for i in range(count)]
        return self.type(owner), self.string(name) + "(" + "".join(types) + ")" + self.type(result)
    def field(self, index: int) -> str:
        if not 0 <= index < self.fields[1]: raise ValueError("DEX field index")
        owner, kind, name = struct.unpack_from("<HHI", self.data, self.fields[0] + index * 8)
        return self.type(owner) + '.' + self.string(name) + ':' + self.type(kind)
    def semantic_instructions(self, selected: dict) -> list:
        data = bytes.fromhex(selected["instructionsHex"]); result = []; cursor = 0
        widths = {0x0c:1,0x0d:1,0x0e:1,0x12:1,0x13:2,0x1a:2,0x1f:2,0x21:1,0x22:2,0x23:2,0x24:3,0x25:3,
                  0x28:1,0x35:2,0x38:2,0x39:2,0x46:2,0x54:2,0x5b:2,0x6e:3,0x70:3,0x71:3,0x72:3,0xd8:2}
        refs = {0x1a:self.string,0x1f:self.type,0x22:self.type,0x23:self.type,0x24:self.type,0x25:self.type,
                0x54:self.field,0x5b:self.field,0x6e:self.method,0x70:self.method,0x71:self.method,0x72:self.method}
        while cursor < len(data):
            opcode = data[cursor]; width = widths.get(opcode)
            if width is None or cursor + width * 2 > len(data): raise ValueError("Unreviewed selected SDK opcode")
            words = list(struct.unpack_from('<' + 'H' * width, data, cursor)); reference = None
            if opcode in refs: reference = refs[opcode](words[1]); words[1] = 0
            result.append([words, reference]); cursor += width * 2
        return result
    def definitions(self, prefix: str, name: str | None = None) -> list[dict]:
        found = []
        for i in range(self.classes[1]):
            record = self.classes[0] + i * 32
            owner = self.type(self.u32(record))
            if not owner.startswith(prefix): continue
            offset = self.u32(record + 24)
            if not offset: continue
            counts = []
            for _ in range(4): count, offset = self.uleb(offset); counts.append(count)
            if sum(counts) > 200000: raise ValueError("DEX class data count")
            for _ in range(counts[0] + counts[1]):
                _, offset = self.uleb(offset); _, offset = self.uleb(offset)
            for count in counts[2:]:
                index = 0
                for _ in range(count):
                    delta, offset = self.uleb(offset); index += delta; flags, offset = self.uleb(offset); code, offset = self.uleb(offset)
                    actual_owner, actual_name = self.method(index)
                    if actual_owner != owner or name is not None and actual_name != name or not code: continue
                    if not code or code % 4: raise ValueError("DEX selected code item")
                    self.span(code, 16); registers, inputs, outputs, tries, debug, units = struct.unpack_from("<4H2I", self.data, code)
                    self.span(code + 16, units * 2)
                    instructions = self.data[code + 16:code + 16 + units * 2]
                    found.append({"owner": owner, "method": actual_name, "methodIndex": index, "accessFlags": flags, "codeOffset": code, "codeUnits": units,
                                  "registers": registers, "inputs": inputs, "outputs": outputs, "tries": tries,
                                  "instructionsSha256": hashlib.sha256(instructions).hexdigest(), "instructionsHex": instructions.hex()})
        return found
    def find(self, owner: str, name: str) -> dict:
        found = [item for item in self.definitions(owner, name) if item["owner"] == owner]
        if len(found) != 1: raise ValueError(f"Selected DEX method {owner}:{name} has {len(found)} matches")
        return found[0]
