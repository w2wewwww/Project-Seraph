"""Self-described programs and full feature-split isolation using public APK/catalog copies."""
import argparse
import json
from pathlib import Path
import tempfile
import unittest
import zipfile

from axml import Manifest
from client_profiles import fingerprint, header, program, validate_client_profile
from create_update_bundle import CACHE_PATH, resource_selection

class ProgramTests(unittest.TestCase):
    def test_self_described_program_does_not_need_registry_entry(self):
        with self.assertRaises(ValueError): program("hbr-unknown")
        profile = json.loads((Path(__file__).with_name("profile.example.json")).read_text(encoding="utf-8"))
        profile["programProfileId"] = "hbr-unregistered-client"
        profile["gameVersion"] = "2027.1-beta+2"
        profile["gameVersionCode"] = 9001
        validate_client_profile(profile)
        with self.assertRaises(ValueError): validate_client_profile(dict(profile,programProfileId='../client'))
        self.assertNotEqual(program("hbr-6.13.5-4712")["il2cppBuildId"], program("hbr-6.13.0-4696")["il2cppBuildId"])

    def test_generated_description_uses_actual_fingerprint_without_static_entry_gate(self):
        current = program("hbr-6.13.0-4696")
        self.assertIn(current["il2cppBuildId"], header(current))
        changed = dict(current, nativeEntryProfileId="pending")
        self.assertIn(current['il2cppBuildId'],header(changed))
        changed = dict(current, il2cppBuildId="0" * 40)
        self.assertIn('0'*40,header(changed))
        with self.assertRaises(ValueError): header(dict(current,il2cppBuildId='invalid'))
        newer = program("hbr-6.13.5-4712")
        self.assertIn(newer["il2cppBuildId"], header(newer))
        self.assertNotIn(current["il2cppBuildId"], header(newer))

    def test_resource_version_is_independent_of_program(self):
        profile = json.loads(Path(__file__).with_name("profile.example.json").read_text(encoding="utf-8"))
        profile["resourceVersion"] = "6.13.10"
        validate_client_profile(profile)
        self.assertEqual(profile["gameVersion"], "6.13.0")
        for value in ["6.13", "6.013.10", "2027.1-beta+2"]: validate_client_profile(dict(profile,resourceVersion=value))
        for value in ["6.13.10/../", "../client", ".client", "", True]:
            with self.subTest(value=value), self.assertRaises(ValueError): validate_client_profile(dict(profile, resourceVersion=value))

    def test_cache_paths_exclude_state_and_global_indexes(self):
        valid = ["UnityCache/Shared/" + "a" * 32 + "/" + "b" * 32 + "/__data", "Sound/" + "A" * 32]
        for value in valid: self.assertIsNotNone(CACHE_PATH.fullmatch(value))
        for value in ["DeltaComm/data.db", "UnityCache/Shared/__info", "UnityCache/Shared/../../save", "Sound/" + "a" * 32, "Sound/../" + "A" * 32]:
            self.assertIsNone(CACHE_PATH.fullmatch(value))

class EvidenceTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if not hasattr(cls, 'official'): raise unittest.SkipTest('Pass --evidence for actual APK/catalog checks')
    def test_five_split_provider_identity_is_rewritten_and_classes_preserved(self):
        paths = sorted(self.official.glob("*.apk")); self.assertEqual(len(paths), 5)
        provider_count = 0
        for path in paths:
            with zipfile.ZipFile(path) as apk: original = Manifest(apk.read("AndroidManifest.xml"))
            changed = Manifest(original.encode()); changed.coexistence("com.heavenburnsred.seraph", "Seraph", True, path.name == "base.apk")
            rewritten = Manifest(changed.encode()); self.assertEqual(rewritten.identity()["versionCode"], 4712)
            self.assertEqual(rewritten.identity()["package"], "com.heavenburnsred.seraph")
            def providers(manifest):
                result = []
                for chunk in manifest.chunks:
                    if chunk.kind != 0x102: continue
                    _, tag, attrs, _ = manifest.start(chunk)
                    if manifest.strings[tag] == "provider": result.append({manifest.strings[a.name]: manifest.text(a) for a in attrs})
                return result
            before, after = providers(original), providers(rewritten); self.assertEqual(len(before), len(after))
            for a, b in zip(before, after):
                self.assertEqual(a.get("name"), b.get("name"))
                self.assertTrue(all(value.startswith("com.heavenburnsred.seraph.") for value in b["authorities"].split(";")))
                provider_count += 1
        self.assertEqual(provider_count, 5)

    def test_resource_catalog_checksum_and_version_binding(self):
        selected = program("hbr-6.13.0-4696")
        result = resource_selection(self.catalog, self.catalog_hash, "6.13.10", "d06df18baa6956fa7e660e1919aa7813fefb1239", selected)
        self.assertEqual(result["programFingerprint"], fingerprint(selected)); self.assertEqual(result["resourceVersion"], "6.13.10")
        with tempfile.TemporaryDirectory() as directory:
            wrong = Path(directory) / "catalog.hash"; wrong.write_text("0" * 32, encoding="ascii")
            with self.assertRaises(ValueError): resource_selection(self.catalog, wrong, "6.13.10", "d" * 40, selected)
        with self.assertRaises(ValueError): resource_selection(self.catalog, self.catalog_hash, "6.13.0", "d" * 40, selected)

if __name__ == "__main__":
    parser = argparse.ArgumentParser(); parser.add_argument("--evidence", type=Path, required=True); args, remaining = parser.parse_known_args()
    EvidenceTests.official = args.evidence / "apks/com.heavenburnsred"
    EvidenceTests.catalog = args.evidence / "public-catalogs/com.heavenburnsred/catalog_d06df18baa6956fa7e660e1919aa7813fefb1239.bin"
    EvidenceTests.catalog_hash = EvidenceTests.catalog.with_suffix(".hash")
    unittest.main(argv=[__file__, *remaining])
