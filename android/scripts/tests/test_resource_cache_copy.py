"""Isolation and verification boundaries for the device cache copier."""
import importlib.util
import pathlib
import unittest

SPEC = importlib.util.spec_from_file_location("cache_copy", pathlib.Path(__file__).parents[1] / "copy-resource-cache.py")
COPY = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(COPY)
UNITY = "UnityCache/Shared/" + "a" * 32 + "/" + "b" * 32 + "/__data"


class CacheCopyBoundaries(unittest.TestCase):
    def test_only_resource_paths_are_accepted(self):
        for value in (UNITY, UNITY[:-4] + "info", "UnityCache/Shared/__info",
                      "Sound/" + "A" * 32, "com.unity.addressables/catalog_ad2d5.bin"):
            self.assertEqual(COPY.resource_path(value), value)

    def test_account_traversal_and_shell_input_are_rejected(self):
        for value in ("_bcdb0_/account", "shared_prefs/login.xml", "Sound/../account",
                      "Sound/" + "a" * 32, "UnityCache/Shared/__data", "/" + UNITY,
                      UNITY + "\nSound/" + "A" * 32, "Sound/$(id)"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                COPY.resource_path(value)

    def test_nonregular_duplicate_and_negative_entries_fail(self):
        good = ("81a0|10|123|" + UNITY + "\n").encode()
        self.assertEqual(COPY.parse_inventory(good)[UNITY], {"size": 10, "mtimeUnix": 123})
        for value in (good + good, good.replace(b"81a0", b"a1ff"), good.replace(b"|10|", b"|-1|")):
            with self.assertRaises(ValueError):
                COPY.parse_inventory(value)

    def test_absolute_inventory_paths_must_stay_in_the_declared_root(self):
        source = COPY.SOURCE_ROOT + "/" + UNITY
        good = ("81b0|10|123|" + source + "\n").encode()
        entries = COPY.parse_inventory(good, COPY.SOURCE_ROOT)
        self.assertEqual(entries[UNITY], {"size": 10, "mtimeUnix": 123})
        self.assertEqual(COPY.parse_inventory(COPY.canonical_inventory(entries)), entries)
        escaped = good.replace(COPY.SOURCE_PACKAGE.encode(), COPY.CLONE_PACKAGE.encode())
        with self.assertRaises(ValueError):
            COPY.parse_inventory(escaped, COPY.SOURCE_ROOT)

    def test_checksums_require_exact_unique_paths(self):
        record = ("0" * 64 + "  " + UNITY + "\n").encode()
        self.assertEqual(COPY.parse_hashes(record)[UNITY], "0" * 64)
        for value in (record + record, record.replace(b"  Unity", b" *Unity"),
                      ("0" * 64 + "  _bcdb0_/account\n").encode()):
            with self.assertRaises(ValueError):
                COPY.parse_hashes(value)

    def test_commit_cannot_move_source_or_another_clone_directory(self):
        root = COPY.CLONE_ROOT
        stage = root + "/.seraph-resource-stage-20261130T120000123456Z"
        backup = root + "/.seraph-resource-backup-20261130T120000123456Z"
        self.assertIn("trap rollback EXIT", COPY.commit_script(stage, backup))
        for bad in (stage.replace(COPY.CLONE_PACKAGE, COPY.SOURCE_PACKAGE),
                    stage + "/../account", stage.replace(".seraph-resource-stage-", "other-")):
            with self.assertRaises(ValueError):
                COPY.commit_script(bad, backup)


if __name__ == "__main__":
    unittest.main()
