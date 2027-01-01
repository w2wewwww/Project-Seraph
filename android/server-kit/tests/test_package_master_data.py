import json
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "tools"))
sys.path.insert(0, str(ROOT / "scripts"))
import package_master_data as pack
from prepare_instance import REQUIRED_MASTER


class MasterPackageIsolationTests(unittest.TestCase):
    def fixture(self, parent):
        source = Path(parent) / "master-input"
        source.mkdir()
        for name in REQUIRED_MASTER:
            (source / f"{name}.json").write_text('{"items":[]}')
        (source / "_decode-report.json").write_text('{"diagnostic":true}')
        (source / "account.db").write_text("must remain outside archive")
        (source / "config.yaml").write_text("must remain outside archive")
        return source

    def test_payload_contains_only_explicit_valid_master_tables(self):
        with tempfile.TemporaryDirectory() as parent:
            source = self.fixture(parent)
            output = Path(parent) / "output"
            result = pack.package(source, output, "6.13.0", len(REQUIRED_MASTER))
            with tarfile.open(output / result["archive"], "r:gz") as archive:
                self.assertEqual({member.name for member in archive.getmembers()}, {f"server-master/{name}.json" for name in REQUIRED_MASTER})
            self.assertTrue((source / "account.db").exists())
            manifest = json.loads((output / "server-master-6.13.0.files.json").read_text())
            self.assertEqual(manifest["tableCount"], len(REQUIRED_MASTER))

    def test_count_and_invalid_table_fail_before_output_creation(self):
        with tempfile.TemporaryDirectory() as parent:
            source = self.fixture(parent)
            output = Path(parent) / "output"
            with self.assertRaises(ValueError):
                pack.package(source, output, "6.13.0", 356)
            self.assertFalse(output.exists())
            (source / "MasterUnexpected.json").write_text('{"accountState":true}')
            with self.assertRaises(ValueError):
                pack.package(source, output, "6.13.0", len(REQUIRED_MASTER) + 1)
            self.assertFalse(output.exists())

    def test_optional_count_uses_actual_snapshot_and_safe_label(self):
        with tempfile.TemporaryDirectory() as parent:
            source = self.fixture(parent)
            output = Path(parent) / "output"
            result = pack.package(source, output, "release_8")
            self.assertEqual(result["tableCount"], len(REQUIRED_MASTER))
            for label in ("../release", "release/8", "x..y"):
                with self.assertRaises(ValueError):
                    pack.package(source, Path(parent) / "bad-output", label)


if __name__ == "__main__":
    unittest.main()
