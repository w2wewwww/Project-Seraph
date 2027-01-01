"""Boundary checks for a declaration-only metadata reader; no game files needed."""

import struct
import unittest

from inspect_metadata import MetadataError, MetadataV31, NONE


def fixture() -> bytes:
    names = ["", "Probe", "Test", "Read", "path", "value", "Demo.dll"]
    strings = bytearray()
    indices = {}
    for name in names:
        indices[name] = len(strings)
        strings.extend(name.encode() + b"\0")
    sections = {
        0x18: bytes(strings),
        0x30: struct.pack("<7I4H", indices["Read"], 0, 1015, 0x08000000,
                          0, NONE, 0x06000001, 0x96, 0, 0xFFFF, 1),
        0x58: struct.pack("<3I", indices["path"], 0x08000001, 1015),
        0x60: struct.pack("<3I", indices["value"], 1015, 0x04000001),
        0xA0: struct.pack("<16I8H2I", indices["Probe"], indices["Test"], 1015,
                          NONE, NONE, 1015, NONE, 0x100001, 0, 0,
                          NONE, NONE, NONE, NONE, NONE, NONE,
                          1, 0, 1, 0, 0, 0, 0, 0, 0, 0x02000001),
        0xA8: struct.pack("<10I", indices["Demo.dll"], 0, 0, 1,
                          NONE, 0, NONE, 0x00000001, 0, 0),
    }
    data = bytearray(256)
    struct.pack_into("<II", data, 0, 0xFAB11BAF, 31)
    for position, section in sections.items():
        data.extend(b"\0" * (-len(data) % 4))
        struct.pack_into("<II", data, position, len(data), len(section))
        data.extend(section)
    return bytes(data)


def mutate_record(data: bytes, position: int, relative: int, layout: str, value: int) -> bytes:
    result = bytearray(data)
    offset = struct.unpack_from("<I", data, position)[0]
    struct.pack_into(layout, result, offset + relative, value)
    return bytes(result)


class MetadataTests(unittest.TestCase):
    def test_selected_declarations_have_owner_and_parameter_identity(self):
        metadata = MetadataV31(fixture())
        self.assertEqual(metadata.selected_indices(["Test.Probe"], ["Demo"], 2), [0])
        declaration = metadata.describe(0)
        self.assertEqual(declaration["full_name"], "Test.Probe")
        self.assertEqual(declaration["methods"][0]["parameters"][0]["name"], "path")
        self.assertEqual(declaration["methods"][0]["return_type_name_when_directly_mapped"], "Test.Probe")
        self.assertTrue(declaration["methods"][0]["static"])
        self.assertFalse(declaration["methods"][0]["abstract"])
        self.assertEqual(declaration["fields"][0]["name"], "value")
        self.assertEqual(declaration["methods"][0]["native_entry"], "unverified")

    def test_fingerprint_rejects_other_inputs(self):
        with self.assertRaisesRegex(MetadataError, "SHA-256"):
            MetadataV31(fixture(), "0" * 64)

    def test_truncated_header(self):
        with self.assertRaisesRegex(MetadataError, "truncated"):
            MetadataV31(fixture()[:100])

    def test_other_metadata_version(self):
        data = bytearray(fixture())
        struct.pack_into("<I", data, 4, 32)
        with self.assertRaisesRegex(MetadataError, "v31"):
            MetadataV31(bytes(data))

    def test_out_of_file_table(self):
        data = bytearray(fixture())
        struct.pack_into("<II", data, 0x18, len(data) + 1, 4)
        with self.assertRaisesRegex(MetadataError, "out of bounds"):
            MetadataV31(bytes(data))

    def test_partial_method_record(self):
        data = bytearray(fixture())
        struct.pack_into("<I", data, 0x34, 35)
        with self.assertRaisesRegex(MetadataError, "incomplete record"):
            MetadataV31(bytes(data))

    def test_overlapping_sections(self):
        data = bytearray(fixture())
        fields_offset = struct.unpack_from("<I", data, 0x60)[0]
        struct.pack_into("<I", data, 0x58, fields_offset)
        with self.assertRaisesRegex(MetadataError, "overlap"):
            MetadataV31(bytes(data))

    def test_out_of_table_name(self):
        metadata = MetadataV31(mutate_record(fixture(), 0xA0, 0, "<I", NONE))
        with self.assertRaisesRegex(MetadataError, "string index"):
            metadata.describe(0)

    def test_unterminated_image_name(self):
        data = bytearray(fixture())
        offset, size = struct.unpack_from("<II", data, 0x18)
        data[offset + size - 1] = 65
        with self.assertRaisesRegex(MetadataError, "unterminated"):
            MetadataV31(bytes(data))

    def test_method_owner_mismatch(self):
        metadata = MetadataV31(mutate_record(fixture(), 0x30, 4, "<I", 1))
        with self.assertRaisesRegex(MetadataError, "declaring type"):
            metadata.describe(0)

    def test_parameter_span_cannot_run_into_next_table(self):
        metadata = MetadataV31(mutate_record(fixture(), 0x30, 34, "<H", 2))
        with self.assertRaisesRegex(MetadataError, "parameters.*out of bounds"):
            metadata.describe(0)

    def test_field_span_cannot_run_into_next_table(self):
        metadata = MetadataV31(mutate_record(fixture(), 0xA0, 68, "<H", 2))
        with self.assertRaisesRegex(MetadataError, "fields.*out of bounds"):
            metadata.describe(0)

    def test_image_cannot_claim_other_types(self):
        with self.assertRaisesRegex(MetadataError, "types.*out of bounds"):
            MetadataV31(mutate_record(fixture(), 0xA8, 12, "<I", 2))

    def test_nested_type_cycle(self):
        metadata = MetadataV31(mutate_record(fixture(), 0xA0, 12, "<I", 1015))
        with self.assertRaisesRegex(MetadataError, "cyclic"):
            metadata.full_name(0)

    def test_query_must_stay_within_declared_limit(self):
        metadata = MetadataV31(fixture())
        with self.assertRaisesRegex(MetadataError, "narrower"):
            metadata.selected_indices(["*"], [], 0)
        self.assertEqual(metadata.selected_indices(["Probe"], ["Other"], 2), [])


if __name__ == "__main__":
    unittest.main()
