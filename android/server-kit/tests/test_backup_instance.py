import argparse
import gzip
import hashlib
import io
import json
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest
from unittest import mock

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
import backup_instance as backup


def backup_fixture(parent, *, extra=None, linked=False, bad_member_digest=False):
    archive_path = Path(parent) / "test-backup.tar.gz"
    files = {"database.dump": b"PGDMPsynthetic-test-dump", "state/server-clock.json": b'{"schemaVersion":1,"offsetSeconds":90,"revision":8,"updatedAt":1700000000}'}
    manifest = {"schemaVersion": 1, "kind": "seraph-android-logical-backup", "backupId": "a" * 32, "target": "android-arm64", "assetVersion": "6.13.0", "assetHash": "", "postgresMajor": 18, "databaseFormat": "pg_dump-custom", "masterSha256": {"MasterReward.json": "b" * 64}, "files": {name: {"bytes": len(raw), "sha256": hashlib.sha256(raw).hexdigest()} for name, raw in files.items()}}
    if bad_member_digest:
        manifest["files"]["database.dump"]["sha256"] = "0" * 64
    with tarfile.open(archive_path, "w:gz") as archive:
        for name, raw in {"manifest.json": json.dumps(manifest).encode(), **files}.items():
            info = tarfile.TarInfo(name)
            info.size = len(raw)
            archive.addfile(info, io.BytesIO(raw))
        if extra is not None:
            info = tarfile.TarInfo(extra)
            if linked:
                info.type = tarfile.SYMTYPE
                info.linkname = "/outside/private/file"
                archive.addfile(info)
            else:
                info.size = 1
                archive.addfile(info, io.BytesIO(b"x"))
    digest = hashlib.sha256(archive_path.read_bytes()).hexdigest()
    archive_path.with_name(archive_path.name + ".sha256").write_text(f"{digest}  {archive_path.name}\n")
    return archive_path, files


class BackupBoundaryTests(unittest.TestCase):
    def test_verified_backup_preserves_state_timestamps_and_only_expected_files(self):
        with tempfile.TemporaryDirectory() as parent:
            path, files = backup_fixture(parent)
            staging = Path(parent) / "staging"
            staging.mkdir()
            manifest = backup.read_backup(path, staging)
            self.assertEqual(manifest["postgresMajor"], 18)
            self.assertEqual({p.relative_to(staging).as_posix() for p in staging.rglob("*") if p.is_file()}, set(files))
            for name, content in files.items():
                self.assertEqual((staging / name).read_bytes(), content)

    def test_traversal_credentials_links_and_duplicate_members_are_refused(self):
        for name, linked in (("../private/db-password", False), ("private/db-password", False), ("state/server-clock.json", True), ("database.dump", False), ("state/unknown-account.json", False)):
            with self.subTest(name=name), tempfile.TemporaryDirectory() as parent:
                path, _ = backup_fixture(parent, extra=name, linked=linked)
                staging = Path(parent) / "staging"
                staging.mkdir()
                with self.assertRaises(ValueError):
                    backup.read_backup(path, staging)
                self.assertEqual(list(staging.iterdir()), [])

    def test_archive_digest_mismatch_is_refused(self):
        with tempfile.TemporaryDirectory() as parent:
            path, _ = backup_fixture(parent)
            path.write_bytes(path.read_bytes() + b"changed")
            staging = Path(parent) / "staging"
            staging.mkdir()
            with self.assertRaisesRegex(ValueError, "SHA-256 mismatch"):
                backup.read_backup(path, staging)
            self.assertEqual(list(staging.iterdir()), [])

    def test_invalid_dump_hash_fails_before_initdb_or_sql(self):
        with tempfile.TemporaryDirectory() as parent:
            path, _ = backup_fixture(parent, bad_member_digest=True)
            prefix = Path(parent) / "com.termux" / "files" / "usr"
            root = prefix.parent / "home" / "new-instance"
            args = argparse.Namespace(instance=root, archive=path, master_source=Path(parent) / "master", bundle=Path(parent) / "bundle")
            with mock.patch.object(backup, "executable", side_effect=lambda _prefix, name: name), mock.patch.object(backup, "initialize") as initialize, mock.patch.object(backup.subprocess, "run") as native:
                with self.assertRaisesRegex(ValueError, "member SHA-256 mismatch"):
                    backup.restore_backup(args, prefix)
                initialize.assert_not_called()
                native.assert_not_called()
            self.assertFalse(root.exists())

    def test_existing_instance_is_preserved_without_database_actions(self):
        with tempfile.TemporaryDirectory() as parent:
            prefix = Path(parent) / "com.termux" / "files" / "usr"
            root = prefix.parent / "home" / "existing-instance"
            root.mkdir(parents=True)
            sentinel = root / "preserve.txt"
            sentinel.write_text("existing player state")
            args = argparse.Namespace(instance=root)
            with mock.patch.object(backup, "initialize") as initialize, mock.patch.object(backup.subprocess, "run") as native:
                with self.assertRaisesRegex(ValueError, "new instance directory"):
                    backup.restore_backup(args, prefix)
                initialize.assert_not_called()
                native.assert_not_called()
            self.assertEqual(sentinel.read_text(), "existing player state")


if __name__ == "__main__":
    unittest.main()
