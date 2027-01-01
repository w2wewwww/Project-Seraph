"""Inspect selected Android IL2CPP metadata-v31 declarations without executing code.

This reads declaration tables only. It does not read string literals, infer native
entry addresses, decode credentials, or mutate the metadata/game installation.
Keep JSON reports in the external build cache, and pass the verified input hash.
"""

from __future__ import annotations

import argparse
import fnmatch
import hashlib
import json
from pathlib import Path
import struct
import sys


MAGIC = 0xFAB11BAF
VERSION = 31
HEADER_SIZE = 256
NONE = 0xFFFFFFFF
TABLES = {
    "strings": (0x18, 1),
    "methods": (0x30, 36),
    "parameters": (0x58, 12),
    "fields": (0x60, 12),
    "types": (0xA0, 88),
    "images": (0xA8, 40),
}
TYPE_RECORD = struct.Struct("<16I8H2I")
METHOD_RECORD = struct.Struct("<7I4H")
FIELD_RECORD = struct.Struct("<3I")
PARAMETER_RECORD = struct.Struct("<3I")
IMAGE_RECORD = struct.Struct("<10I")


class MetadataError(ValueError):
    pass


def matches(value: str, patterns: list[str]) -> bool:
    return not patterns or any(fnmatch.fnmatchcase(value, pattern) for pattern in patterns)


class MetadataV31:
    def __init__(self, data: bytes, expected_sha256: str | None = None):
        if len(data) < HEADER_SIZE:
            raise MetadataError("metadata header is truncated")
        if struct.unpack_from("<II", data) != (MAGIC, VERSION):
            raise MetadataError("only normal little-endian IL2CPP metadata v31 is supported")
        self.data = data
        self.sha256 = hashlib.sha256(data).hexdigest()
        if expected_sha256 is not None and self.sha256 != expected_sha256.lower():
            raise MetadataError("metadata SHA-256 does not match the verified input")
        self.tables: dict[str, tuple[int, int]] = {}
        intervals = []
        for position in range(8, HEADER_SIZE, 8):
            offset, size = struct.unpack_from("<II", data, position)
            if offset > len(data) or size > len(data) - offset or (size and offset < HEADER_SIZE):
                raise MetadataError(f"metadata table at header 0x{position:x} is out of bounds")
            if size:
                intervals.append((offset, offset + size))
        intervals.sort()
        if any(right[0] < left[1] for left, right in zip(intervals, intervals[1:])):
            raise MetadataError("metadata table intervals overlap")
        for name, (position, record_size) in TABLES.items():
            offset, size = struct.unpack_from("<II", data, position)
            if size % record_size:
                raise MetadataError(f"{name} table has an incomplete record")
            self.tables[name] = (offset, size // record_size)
        if not self.tables["strings"][1] or not self.tables["types"][1] or not self.tables["images"][1]:
            raise MetadataError("string, type and image tables must be nonempty")
        self.raw_types = [self.record("types", index, TYPE_RECORD)
                          for index in range(self.tables["types"][1])]
        self.byval_definitions: dict[int, int] = {}
        ambiguous = set()
        for index, record in enumerate(self.raw_types):
            byval = record[2]
            if byval in self.byval_definitions:
                ambiguous.add(byval)
            self.byval_definitions[byval] = index
        for byval in ambiguous:
            self.byval_definitions.pop(byval)
        self.full_names: dict[int, str] = {}
        self.type_images: dict[int, str] = {}
        self.images = []
        for index in range(self.tables["images"][1]):
            image = self.record("images", index, IMAGE_RECORD)
            name = self.string(image[0])
            start, count = image[2:4]
            self.span("types", start, count)
            self.images.append({"name": name, "type_start": start, "type_count": count})
            for type_index in range(start, start + count):
                if type_index in self.type_images:
                    raise MetadataError("image type ranges overlap")
                self.type_images[type_index] = name
        if len(self.type_images) != len(self.raw_types):
            raise MetadataError("image ranges do not cover the type definitions")

    def span(self, table: str, start: int, count: int) -> None:
        if count == 0 and start == NONE:
            return
        total = self.tables[table][1]
        if start > total or count > total - start:
            raise MetadataError(f"{table} declaration span is out of bounds")

    def record(self, table: str, index: int, layout: struct.Struct) -> tuple[int, ...]:
        self.span(table, index, 1)
        offset, _ = self.tables[table]
        return layout.unpack_from(self.data, offset + index * layout.size)

    def string(self, index: int) -> str:
        offset, size = self.tables["strings"]
        if index >= size:
            raise MetadataError("declaration string index is out of bounds")
        start = offset + index
        end = self.data.find(b"\0", start, min(offset + size, start + 16385))
        if end < 0:
            raise MetadataError("declaration string is unterminated or too long")
        try:
            return self.data[start:end].decode("utf-8")
        except UnicodeDecodeError as error:
            raise MetadataError("declaration name is not valid UTF-8") from error

    def full_name(self, index: int, visiting: set[int] | None = None) -> str:
        if index in self.full_names:
            return self.full_names[index]
        visiting = set() if visiting is None else visiting
        if index in visiting or len(visiting) >= 64:
            raise MetadataError("nested declaration chain is cyclic or too deep")
        visiting.add(index)
        record = self.raw_types[index]
        name, namespace = self.string(record[0]), self.string(record[1])
        declaring = self.byval_definitions.get(record[3])
        if declaring is not None:
            result = self.full_name(declaring, visiting) + "/" + name
        else:
            result = (namespace + "." if namespace else "") + name
        visiting.remove(index)
        self.full_names[index] = result
        return result

    def direct_type_name(self, index: int) -> str | None:
        definition = self.byval_definitions.get(index)
        return None if definition is None else self.full_name(definition)

    def selected_indices(self, patterns: list[str], assemblies: list[str], limit: int) -> list[int]:
        selected = []
        for index, record in enumerate(self.raw_types):
            assembly = self.type_images[index].removesuffix(".dll")
            if assemblies and assembly not in assemblies:
                continue
            name = self.full_name(index)
            if matches(name, patterns) or matches(self.string(record[0]), patterns):
                selected.append(index)
                if len(selected) > limit:
                    raise MetadataError("type query exceeds the limit; use a narrower selector")
        return selected

    def describe(self, index: int, methods: list[str] | None = None,
                 fields: list[str] | None = None, list_only: bool = False) -> dict:
        record = self.raw_types[index]
        result = {
            "type_index": index, "assembly": self.type_images[index],
            "namespace": self.string(record[1]), "class": self.string(record[0]),
            "full_name": self.full_name(index), "byval_metadata_type_index": record[2],
            "declaring_metadata_type_index": record[3], "parent_metadata_type_index": record[4],
            "parent_type_name_when_directly_mapped": self.direct_type_name(record[4]),
            "flags": hex(record[7]), "token": hex(record[25]),
            "method_count": record[16], "field_count": record[18],
        }
        if list_only:
            return result
        self.span("methods", record[9], record[16])
        self.span("fields", record[8], record[18])
        result["methods"] = []
        for method_index in range(record[9], record[9] + record[16]):
            method = self.record("methods", method_index, METHOD_RECORD)
            if method[1] != index:
                raise MetadataError("method declaring type does not match its type range")
            name = self.string(method[0])
            if not matches(name, methods or []):
                continue
            self.span("parameters", method[4], method[10])
            parameters = []
            for parameter_index in range(method[4], method[4] + method[10]):
                parameter = self.record("parameters", parameter_index, PARAMETER_RECORD)
                parameters.append({
                    "name": self.string(parameter[0]), "token": hex(parameter[1]),
                    "metadata_type_index": parameter[2],
                    "type_name_when_directly_mapped": self.direct_type_name(parameter[2]),
                })
            result["methods"].append({
                "index": method_index, "name": name, "parameter_count": method[10],
                "parameters": parameters, "return_metadata_type_index": method[2],
                "return_type_name_when_directly_mapped": self.direct_type_name(method[2]),
                "return_parameter_token": hex(method[3]), "flags": hex(method[7]),
                "implementation_flags": hex(method[8]), "slot": method[9],
                "static": bool(method[7] & 0x10), "abstract": bool(method[7] & 0x400),
                "generic": method[5] != NONE, "metadata_token": hex(method[6]),
                "native_entry": "unverified",
            })
        result["fields"] = []
        for field_index in range(record[8], record[8] + record[18]):
            field = self.record("fields", field_index, FIELD_RECORD)
            name = self.string(field[0])
            if not matches(name, fields or []):
                continue
            result["fields"].append({
                "index": field_index, "name": name, "metadata_type_index": field[1],
                "type_name_when_directly_mapped": self.direct_type_name(field[1]),
                "metadata_token": hex(field[2]),
                "note": "Field flags/type/offset need runtime APIs; no field value was read.",
            })
        return result


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("metadata", type=Path)
    parser.add_argument("--expect-sha256")
    parser.add_argument("--class", dest="classes", action="append", required=True,
                        help="Case-sensitive wildcard over a class or namespace/full nested name")
    parser.add_argument("--assembly", action="append", default=[])
    parser.add_argument("--method", action="append", default=[])
    parser.add_argument("--field", action="append", default=[])
    parser.add_argument("--list-only", action="store_true")
    parser.add_argument("--limit", type=int, default=256)
    parser.add_argument("--json", dest="output", type=Path)
    arguments = parser.parse_args()
    try:
        if arguments.limit < 1 or arguments.limit > 4096:
            raise MetadataError("limit must be between 1 and 4096")
        if arguments.output and arguments.output.resolve() == arguments.metadata.resolve():
            raise MetadataError("report output must not replace the metadata input")
        metadata = MetadataV31(arguments.metadata.read_bytes(), arguments.expect_sha256)
        selected = metadata.selected_indices(arguments.classes, arguments.assembly, arguments.limit)
        report = {
            "metadata_version": VERSION, "metadata_sha256": metadata.sha256,
            "metadata_image_count": len(metadata.images), "metadata_type_count": len(metadata.raw_types),
            "static_only": True, "runtime_resolution_verified": False,
            "native_entries_verified": False, "game_files_modified": False,
            "types": [metadata.describe(index, arguments.method, arguments.field, arguments.list_only)
                      for index in selected],
        }
        encoded = json.dumps(report, ensure_ascii=False, indent=2)
        if arguments.output:
            arguments.output.write_text(encoded + "\n", encoding="utf-8")
            print(json.dumps({"report": str(arguments.output), "selected_type_count": len(selected),
                              "metadata_sha256": metadata.sha256, "static_only": True}))
        else:
            print(encoded)
        return 0
    except (MetadataError, OSError) as error:
        print(f"metadata inspection failed: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
