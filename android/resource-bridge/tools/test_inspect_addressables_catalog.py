"""Synthetic boundary tests; write any fixtures only to an explicit E: directory."""
from __future__ import annotations

import argparse
import contextlib
from dataclasses import replace
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import struct
import sys
import unittest
from unittest import mock
import zipfile

sys.dont_write_bytecode = True
SPEC = importlib.util.spec_from_file_location("catalog_under_test", Path(__file__).with_name("inspect_addressables_catalog.py"))
c = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = c
SPEC.loader.exec_module(c)
ARTIFACTS: Path


class Writer:
    """Independent minimal fixture writer for documented version-2 fields."""
    def __init__(self):
        self.data = bytearray(32)
        self.types = {}

    def write(self, value: bytes) -> int:
        offset = len(self.data)
        self.data.extend(value)
        return offset

    def array(self, values: list[int]) -> int:
        self.write(struct.pack("<I", 4 * len(values)))
        return self.write(struct.pack("<" + "I" * len(values), *values))

    def string(self, value: str, unicode: bool = False) -> int:
        raw = value.encode("utf-16-le" if unicode else "ascii")
        self.write(struct.pack("<I", len(raw)))
        return self.write(raw) | (c.UNICODE if unicode else 0)

    def type(self, name: str) -> int:
        if name not in self.types:
            self.types[name] = self.write(struct.pack("<II", self.string("fixture.assembly"), self.string(name)))
        return self.types[name]

    def key(self, value: str) -> int:
        payload = self.write(struct.pack("<IHH", self.string(value), 0, 0))
        return self.write(struct.pack("<II", self.type("System.String"), payload))

    def finish(self, keys: list[tuple[str, list[int]]]) -> bytes:
        rows = []
        for text, locations in keys:
            rows.extend([self.key(text), self.array(locations)])
        self.write(struct.pack("<I", 4 * len(rows)))
        key_offset = self.write(struct.pack("<" + "I" * len(rows), *rows))
        struct.pack_into("<8I", self.data, 0, c.ANDROID_MAGIC, 2, key_offset,
                         c.NULL, c.NULL, c.NULL, c.NULL, c.NULL)
        return bytes(self.data)


def fixture(cycle: bool = False, duplicate_dependency: bool = False, duplicate_key: bool = False):
    w = Writer()
    offsets = [w.write(bytes(28)), w.write(bytes(28))]
    for i, offset in enumerate(offsets):
        dependencies = ([offsets[1], offsets[1]] if duplicate_dependency else [offsets[1]]) if i == 0 else ([offsets[0]] if cycle else [])
        dep = w.array(dependencies) if dependencies else c.NULL
        common = w.write(bytes(8))
        hash_id = w.write(bytes(16))
        name_id = w.string("fixture_bundle_" + str(i))
        options = w.write(struct.pack("<5I", hash_id, name_id, 0, 8, common))
        typed = w.write(struct.pack("<II", w.type(c.BUNDLE_OPTIONS), options))
        primary = w.string("fixture/root" if i == 0 else "fixture/dependency")
        internal = w.string("https://assets/6.13.0/Android/" + ("a" if i == 0 else "b") * 32 + ".bundle")
        provider = w.string(c.BUNDLE_PROVIDER)
        resource_type = w.type(c.BUNDLE_TYPE)
        struct.pack_into("<IIIIiII", w.data, offset, primary, internal, provider, dep, 0, typed, resource_type)
    keys = [("root", [offsets[0]]), ("root" if duplicate_key else "dependency", [offsets[1]])]
    return fixture_result(w.finish(keys), offsets)


def fixture_result(data, offsets):
    known = {"entries": [{"cacheKey": "1" * 32, "version": "a" * 32,
                           "expectedSize": 8, "expectedMtimeUnix": 100}]}
    entries = [{"cacheKey": str(i + 1) * 32, "version": version * 32,
                "relativePath": str(i + 1) * 32 + "/" + version * 32 + "/__data",
                "size": 8, "mtimeUnix": 100, "regularFileObserved": True} for i, version in enumerate("ab")]
    inventory = {"gameVersion": "6.13.0", "entryCount": 2, "entries": entries}
    return data, offsets, known, inventory


class ParserTests(unittest.TestCase):
    def setUp(self):
        self.data, self.offsets, self.known, self.inventory = fixture()

    def rejected(self, function, code: str):
        with self.assertRaisesRegex(c.CatalogError, "^" + code + "$"):
            function()

    def test_valid_catalog_has_semantic_locations_and_edge(self):
        _reader, locations, stats = c.parse_catalog(self.data)
        self.assertEqual((stats["keyCount"], stats["locationCount"], stats["dependencyEdges"]), (2, 2, 1))
        self.assertEqual(locations[self.offsets[0]].dependency_offsets, (self.offsets[1],))

    def test_known_coverage_produces_only_unapproved_dependency(self):
        _reader, locations, _ = c.parse_catalog(self.data)
        report, candidates = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertTrue(report["allKnownCoverageReliable"])
        self.assertEqual(candidates["candidateCount"], 1)
        self.assertEqual(candidates["entries"][0]["version"], "b" * 32)
        self.assertFalse(candidates["approvedForProfile"])
        self.assertTrue(candidates["entries"][0]["freshRootSourceObservationRequired"])

    def test_header_short(self):
        self.rejected(lambda: c.parse_catalog(bytes(31)), "catalog-size-out-of-range")

    def test_catalog_byte_limit(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), catalog_bytes=32)), "catalog-size-out-of-range")

    def test_magic_mismatch(self):
        self.rejected(lambda: c.parse_catalog(bytes(4) + self.data[4:]), "catalog-magic-mismatch")

    def test_version_unsupported(self):
        self.rejected(lambda: c.parse_catalog(self.data[:4] + struct.pack("<I", 3) + self.data[8:]), "catalog-format-version-unsupported")

    def test_key_array_null(self):
        altered = bytearray(self.data); struct.pack_into("<I", altered, 8, c.NULL)
        self.rejected(lambda: c.parse_catalog(bytes(altered)), "catalog-key-table-empty")

    def test_key_count_limit(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), keys=1)), "array-count-limit")

    def test_duplicate_key(self):
        self.rejected(lambda: c.parse_catalog(fixture(duplicate_key=True)[0]), "duplicate-catalog-key")

    def test_dependency_duplicate(self):
        self.rejected(lambda: c.parse_catalog(fixture(duplicate_dependency=True)[0]), "duplicate-location-dependency")

    def test_dependency_cycle(self):
        self.rejected(lambda: c.parse_catalog(fixture(cycle=True)[0]), "dependency-graph-cycle")

    def test_location_cap(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), locations=1)), "queued-location-limit")

    def test_dependency_edges_cap(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), dependency_edges=0)), "dependency-edge-limit")

    def test_graph_depth_cap(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), graph_depth=1)), "graph-depth-limit")

    def test_graph_step_cap(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), graph_steps=1)), "graph-step-limit")

    def test_total_array_cap(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), total_array_items=1)), "total-array-item-limit")

    def test_operation_cap(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), operations=1)), "reader-operation-limit")

    def test_decoded_character_cap(self):
        self.rejected(lambda: c.parse_catalog(self.data, replace(c.Limits(), decoded_chars=1)), "decoded-character-limit")

    def test_array_bad_divisibility(self):
        reader = c.Reader(bytes(32) + struct.pack("<I", 3) + b"abc", c.Limits())
        self.rejected(lambda: reader.array(36, "<I"), "array-length-not-divisible")

    def test_array_offset_before_prefix(self):
        reader = c.Reader(bytes(32), c.Limits())
        self.rejected(lambda: reader.array(3, "<I"), "array-offset-invalid")

    def test_array_out_of_bounds(self):
        reader = c.Reader(bytes(32) + struct.pack("<I", 100), c.Limits())
        self.rejected(lambda: reader.array(36, "<I"), "offset-or-length-out-of-bounds")

    def test_full_span_tail_checked(self):
        reader = c.Reader(bytes(32), c.Limits())
        self.rejected(lambda: reader.value(31, "<I"), "offset-or-length-out-of-bounds")

    def test_string_ascii_invalid(self):
        reader = c.Reader(bytes(32) + struct.pack("<I", 1) + b"\xff", c.Limits())
        self.rejected(lambda: reader.string(36), "string-encoding-invalid")

    def test_string_nul(self):
        reader = c.Reader(bytes(32) + struct.pack("<I", 1) + b"\0", c.Limits())
        self.rejected(lambda: reader.string(36), "string-nul-invalid")

    def test_unicode_odd_length(self):
        reader = c.Reader(bytes(32) + struct.pack("<I", 1) + b"a", c.Limits())
        self.rejected(lambda: reader.string(36 | c.UNICODE), "utf16-length-invalid")

    def test_unicode_invalid_surrogate(self):
        reader = c.Reader(bytes(32) + struct.pack("<I", 2) + b"\0\xd8", c.Limits())
        self.rejected(lambda: reader.string(36 | c.UNICODE), "string-encoding-invalid")

    def test_unicode_valid(self):
        writer = Writer(); identifier = writer.string("资源", True)
        self.assertEqual(c.Reader(bytes(writer.data), c.Limits()).string(identifier), "资源")

    def test_dynamic_chain_reverses_components(self):
        w = Writer(); prefix = w.string("parent"); suffix = w.string("child")
        first = w.write(struct.pack("<II", prefix, c.NULL)); second = w.write(struct.pack("<II", suffix, first))
        self.assertEqual(c.Reader(bytes(w.data), c.Limits()).string(second | c.DYNAMIC, "/"), "parent/child")

    def test_dynamic_cycle(self):
        w = Writer(); leaf = w.string("part"); node = w.write(struct.pack("<II", leaf, len(w.data)))
        self.rejected(lambda: c.Reader(bytes(w.data), c.Limits()).string(node | c.DYNAMIC, "/"), "dynamic-string-cycle")

    def test_dynamic_parts_limit(self):
        w = Writer(); leaf = w.string("part"); first = w.write(struct.pack("<II", leaf, c.NULL)); second = w.write(struct.pack("<II", leaf, first))
        self.rejected(lambda: c.Reader(bytes(w.data), replace(c.Limits(), dynamic_parts=1)).string(second | c.DYNAMIC, "/"), "dynamic-string-depth-limit")

    def test_dynamic_flags_invalid(self):
        self.rejected(lambda: c.Reader(bytes(32), c.Limits()).string(c.DYNAMIC | c.UNICODE, "/"), "dynamic-string-flags-invalid")

    def test_missing_known_suppresses_candidates(self):
        _, locations, _ = c.parse_catalog(self.data); self.known["entries"][0]["version"] = "c" * 32
        report, candidate = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertFalse(report["allKnownCoverageReliable"]); self.assertIsNone(candidate)

    def test_mismatched_known_metadata_suppresses_candidates(self):
        _, locations, _ = c.parse_catalog(self.data); self.known["entries"][0]["expectedSize"] = 9
        _, candidate = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertIsNone(candidate)

    def test_ambiguous_inventory_suppresses_candidates(self):
        _, locations, _ = c.parse_catalog(self.data); self.inventory["entries"].append(dict(self.inventory["entries"][0]))
        _, candidate = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertIsNone(candidate)

    def test_duplicate_semantic_location_suppresses_candidates(self):
        _, locations, _ = c.parse_catalog(self.data); locations[999] = replace(locations[self.offsets[0]], offset=999)
        _, candidate = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertIsNone(candidate)

    def test_wrong_provider_suppresses_candidates(self):
        _, locations, _ = c.parse_catalog(self.data); locations[self.offsets[0]] = replace(locations[self.offsets[0]], provider="other")
        _, candidate = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertIsNone(candidate)

    def test_unknown_bundle_options_suppresses_candidates(self):
        _, locations, _ = c.parse_catalog(self.data); locations[self.offsets[0]] = replace(locations[self.offsets[0]], extra_type="unknown")
        _, candidate = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertIsNone(candidate)

    def test_noncanonical_url_query_suppresses_candidates(self):
        _, locations, _ = c.parse_catalog(self.data); node = locations[self.offsets[0]]
        locations[node.offset] = replace(node, internal_id=node.internal_id + "?token=synthetic")
        _, candidate = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertIsNone(candidate)

    def test_noncanonical_inventory_path_refused(self):
        _, locations, _ = c.parse_catalog(self.data); self.inventory["entries"][0]["relativePath"] = "../__data"
        self.rejected(lambda: c.analyze_coverage(locations, self.known, self.inventory, c.Limits()), "inventory-path-invalid")

    def test_missing_new_dependency_inventory_is_reported(self):
        _, locations, _ = c.parse_catalog(self.data); self.inventory["entries"].pop()
        _, candidates = c.analyze_coverage(locations, self.known, self.inventory, c.Limits())
        self.assertEqual(candidates["candidateCount"], 0); self.assertEqual(len(candidates["missingInventory"]), 1)

    def test_stable_input_digest_mismatch(self):
        path = ARTIFACTS / "digest-input.bin"; path.write_bytes(b"fixture")
        self.rejected(lambda: c.stable_bytes(path, 100, "0" * 64), "input-sha256-mismatch")

    def test_apk_extract_reads_only_exact_three_members(self):
        path = ARTIFACTS / "synthetic-input.apk"
        content = {"catalog.bin": self.data, "catalog.hash": b"a" * 32,
                   "settings.json": json.dumps({"m_AddressablesVersion": "2.9.1", "m_buildTarget": "Android"}).encode()}
        with zipfile.ZipFile(path, "w") as archive:
            for name, data in content.items(): archive.writestr(c.MEMBERS[name], data)
            archive.writestr("account-private/not-allowed.json", b"synthetic-unused-marker")
        expected = {name: hashlib.sha256(data).hexdigest() for name, data in content.items()}
        expected["apk"] = hashlib.sha256(path.read_bytes()).hexdigest()
        output = ARTIFACTS / "allowed-extraction"; output.mkdir()
        catalog, _, identity = c.extract_metadata(path, expected, output, c.Limits())
        self.assertEqual(catalog, self.data); self.assertEqual(set(p.name for p in output.iterdir()), set(content))
        self.assertEqual(len(identity["members"]), 3)

    def test_array_cache_distinguishes_same_size_formats(self):
        reader = c.Reader(bytes(32) + struct.pack("<II", 4, 0xFFFFFFFF), c.Limits())
        self.assertEqual(reader.array(36, "<I"), ((0xFFFFFFFF,),))
        self.assertEqual(reader.array(36, "<i"), ((-1,),))

    def test_known_wrong_schema_refused(self):
        _, locations, _ = c.parse_catalog(self.data)
        self.rejected(lambda: c.analyze_coverage(locations, [], self.inventory, c.Limits()), "known-or-inventory-schema-invalid")

    def test_known_boolean_size_refused(self):
        _, locations, _ = c.parse_catalog(self.data); self.known["entries"][0]["expectedSize"] = True
        self.rejected(lambda: c.analyze_coverage(locations, self.known, self.inventory, c.Limits()), "known-entry-schema-invalid")

    def test_inventory_wrong_entry_schema_refused(self):
        _, locations, _ = c.parse_catalog(self.data); self.inventory["entries"][0] = []
        self.rejected(lambda: c.analyze_coverage(locations, self.known, self.inventory, c.Limits()), "inventory-entry-schema-invalid")

    def test_atomic_json_failure_never_publishes_final_candidate(self):
        path = ARTIFACTS / "unserializable-candidate.json"
        with self.assertRaises(TypeError): c.write_json(path, {"bad": object()})
        self.assertFalse(path.exists()); self.assertTrue(path.with_name(path.name + ".pending").exists())

    def test_atomic_json_commit_does_not_replace_existing_artifact(self):
        path = ARTIFACTS / "committed.json"; c.write_json(path, {"value": 1})
        self.rejected(lambda: c.write_json(path, {"value": 2}), "output-artifact-already-exists")
        self.assertEqual(json.loads(path.read_text()), {"value": 1})

    def test_committed_json_cleanup_failure_remains_successful(self):
        path = ARTIFACTS / "cleanup-advisory.json"
        with mock.patch.object(Path, "unlink", side_effect=OSError("synthetic cleanup error")):
            c.write_json(path, {"value": 1})
        self.assertEqual(json.loads(path.read_text()), {"value": 1})

    def run_fake_main(self, output_name, fail_name, partial=False):
        known_path = ARTIFACTS / (output_name + "-known.json")
        inventory_path = ARTIFACTS / (output_name + "-inventory.json")
        known_path.write_text(json.dumps(self.known)); inventory_path.write_text(json.dumps(self.inventory))
        output = ARTIFACTS / output_name
        argv = ["inspect", "--apk", str(ARTIFACTS / "never-read.apk"), "--known", str(known_path),
                "--inventory", str(inventory_path), "--output", str(output)]
        for name in ["apk", "catalog", "hash", "settings"]: argv.extend(["--expect-" + name + "-sha256", "0" * 64])
        for name, path in [("known", known_path), ("inventory", inventory_path)]:
            argv.extend(["--expect-" + name + "-sha256", hashlib.sha256(path.read_bytes()).hexdigest()])
        original_write = c.write_json; already_failed = False
        def writer(path, value):
            nonlocal already_failed
            if path.name == fail_name and not already_failed:
                already_failed = True
                if partial: path.with_name(path.name + ".pending").write_text("{partial")
                raise OSError("synthetic write failure")
            original_write(path, value)
        with mock.patch.object(sys, "argv", argv), mock.patch.object(c, "extract_metadata", return_value=(self.data, {}, {"members": []})), \
                mock.patch.object(c, "write_json", side_effect=writer), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(c.main(), 2)
        return output

    def test_graph_write_failure_cannot_leave_candidate(self):
        output = self.run_fake_main("graph-failure", "location-dependency-graph.json")
        self.assertFalse((output / "dependency-candidates.json").exists())
        self.assertFalse(json.loads((output / "assessment.json").read_text())["candidateOutputWritten"])

    def test_late_assessment_failure_reports_committed_candidate_accurately(self):
        output = self.run_fake_main("late-failure", "assessment.json", partial=True)
        report = json.loads((output / "failure-assessment.json").read_text())
        self.assertEqual(report["status"], "rejected")
        self.assertTrue(report["candidateOutputWritten"])
        self.assertTrue((output / "dependency-candidates.json").exists())

    def test_title_parent_has_exact_public_key_and_static_subgraph(self):
        sys.path.insert(0, str(Path(__file__).parent))
        import inspect_title_catalog_assets as title
        writer = Writer(); writer.data = bytearray(self.data)
        asset_offset = writer.write(bytes(28)); deps = writer.array([self.offsets[0]])
        primary = writer.string("UI/UITitle"); internal = writer.string("Assets/UI/Prefab/UITitle.prefab")
        provider = writer.string("UnityEngine.ResourceManagement.ResourceProviders.BundledAssetProvider")
        type_id = writer.type("UnityEngine.GameObject")
        struct.pack_into("<IIIIiII", writer.data, asset_offset, primary, internal, provider, deps, 0, c.NULL, type_id)
        data = writer.finish([("root", [self.offsets[0]]), ("dependency", [self.offsets[1]]), ("UI/UITitle", [asset_offset])])
        reader, locations, _ = c.parse_catalog(data); self.known["entries"][0]["role"] = "existing-title"
        result = title.title_asset_evidence(reader, locations, self.known, self.inventory, c.Limits())
        self.assertEqual(result["directAssetParentCount"], 1)
        self.assertEqual(result["parents"][0]["publicInternalId"], "Assets/UI/Prefab/UITitle.prefab")
        self.assertEqual(result["candidateAssetDependencySubgraphs"][0]["remoteBundleCount"], 2)
        self.assertFalse(result["allKnown51AreTitleAssetClosureProven"])
        self.assertFalse(result["resourcesApproved"])

    def test_original_package_detection_excludes_clone_package(self):
        sys.path.insert(0, str(Path(__file__).parent))
        import inspect_title_catalog_assets as title
        self.assertIsNotNone(title.ORIGINAL_PACKAGE.search("/Android/data/com.heavenburnsred/files"))
        self.assertIsNone(title.ORIGINAL_PACKAGE.search("/Android/data/com.heavenburnsred.seraph/files"))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(); parser.add_argument("--artifacts", type=Path, required=True)
    args, remaining = parser.parse_known_args()
    ARTIFACTS = args.artifacts
    if not ARTIFACTS.is_absolute() or ARTIFACTS.exists(): raise SystemExit("Use a new absolute fixture directory")
    if sys.platform == "win32" and ARTIFACTS.drive.lower() != "e:": raise SystemExit("Fixtures must use E:")
    ARTIFACTS.mkdir(parents=True)
    unittest.main(argv=[sys.argv[0]] + remaining, verbosity=2)
