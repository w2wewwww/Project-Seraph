"""Synthetic upgrade failure/recovery tests. Never connects to a real device."""
import contextlib
import copy
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch
import uuid
import zipfile

spec = importlib.util.spec_from_file_location("phone_upgrade", Path(__file__).with_name("android-server-upgrade.py"))
upgrade = importlib.util.module_from_spec(spec)
spec.loader.exec_module(upgrade)
FINGERPRINT = "a" * 64


class FakeDevice:
    def __init__(self, root):
        self.private = root / "private"
        self.private.mkdir()
        self.serial = "synthetic-phone"
        self.info = {"versionCode": 62, "versionName": "0.2.29"}
        self.current = "old"
        self.calls = []
        self.stop_verified = True
        self.fail_install = False
        self.fail_start = False
        self.reboot_needed = False
        self.change_during_backup = None
        self.wallet = "before-wallet"
        self.keys = {"private/admin-token": "before-secret-digest"}

    def pull_apk(self, path):
        Path(path).write_bytes(self.current.encode())
        return upgrade.file_hash(path)

    def ready(self, details):
        self.calls.append("ready:" + self.current)
        if self.current == "new" and self.fail_start:
            raise upgrade.UpgradeError("synthetic-new-service-failure")
        return {"ready": True}

    def lifecycle(self, action):
        self.calls.append(action + ":" + self.current)
        return "reboot-required" if self.current == "new" and action == "start" and self.reboot_needed else ("ready" if action == "start" else "stopped")

    def stopped(self, expected):
        self.calls.append("verify-stopped")
        upgrade.require(self.stop_verified, "synthetic-business-worker-still-running")

    def snapshot(self):
        return {"accounts": ["synthetic-account"], "counts": {"gems": 1},
                "digests": {"gems": self.wallet}, "ordinaryTriggersEnabled": True}

    def critical_files(self):
        return copy.deepcopy(self.keys)

    def export_save(self, path):
        Path(path).write_text('{"format":"lilypad-export/1"}')
        return {"bytes": Path(path).stat().st_size}

    def cold_backup(self, path, expected):
        self.calls.append("cold-backup")
        Path(path).write_bytes(b"synthetic-cold-database-backup")
        if self.change_during_backup:
            self.change_during_backup()
        return {"sha256": upgrade.file_hash(path), "createdWithPostgresStopped": True}

    def install(self, path, downgrade=False):
        content = Path(path).read_bytes()
        self.calls.append("install:" + content.decode())
        if content == b"new" and self.fail_install:
            raise upgrade.UpgradeError("synthetic-install-failure")
        self.current = content.decode()
        self.info = {"versionCode": 63 if self.current == "new" else 62,
                     "versionName": "0.2.30" if self.current == "new" else "0.2.29", "apkPath": "installed.apk"}

    def reboot_and_start(self):
        self.calls.append("reboot")
        self.reboot_needed = False
        return "ready"

    def text(self, command):
        if command.startswith("sha256sum "):
            return hashlib.sha256(self.current.encode()).hexdigest() + "  installed.apk"
        raise AssertionError("Unexpected synthetic root command")


class UpgradeTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="seraph-phone-test-")
        self.root = Path(self.temp.name)
        self.device = FakeDevice(self.root)
        previous = self.device.private / "previous-manager.apk"
        previous.write_bytes(b"old")
        (self.device.private / "inspection.json").write_text(json.dumps({
            "previousApkSha256": upgrade.file_hash(previous), "previousHostHash": "host"}))
        self.candidate = self.root / "new.apk"
        self.candidate.write_bytes(b"new")
        self.request = {"runDirectory": str(self.root), "desired": {"inputs": {"backend": FINGERPRINT}},
                        "candidate": {"apk": str(self.candidate), "sha256": upgrade.file_hash(self.candidate), "versionCode": 63},
                        "rebootIfRequired": False}
        details = {"backend": {"sharedBackend": {"fingerprint": FINGERPRINT}}, "hostHash": "host"}
        self.mock_apk = patch.object(upgrade, "apk_details", return_value=details)
        self.mock_apk.start()
        self.output = io.StringIO()
        self.redirect = contextlib.redirect_stdout(self.output)
        self.redirect.__enter__()

    def tearDown(self):
        self.redirect.__exit__(None, None, None)
        self.mock_apk.stop()
        self.temp.cleanup()

    def operation(self):
        return upgrade.Upgrade(self.device, self.request)

    def test_success_backs_up_before_install_and_verifies_after_start(self):
        result = self.operation().run()
        self.assertEqual(result["status"], "complete")
        self.assertLess(self.device.calls.index("cold-backup"), self.device.calls.index("install:new"))
        self.assertLess(self.device.calls.index("install:new"), self.device.calls.index("start:new"))
        self.assertTrue(result["configurationAndKeysPreserved"])
        self.assertFalse(result["databaseBackupRestored"])

    def test_candidate_corruption_is_rejected_before_service_actions(self):
        self.candidate.write_bytes(b"changed")
        with self.assertRaisesRegex(upgrade.UpgradeError, "changed-after-verification"):
            self.operation().run()
        self.assertEqual(self.device.calls, [])

    def test_stale_source_is_rejected_before_service_actions(self):
        self.request["desired"]["inputs"]["backend"] = "b" * 64
        with self.assertRaisesRegex(upgrade.UpgradeError, "current-source"):
            self.operation().run()
        self.assertEqual(self.device.calls, [])

    def test_version_code_cannot_downgrade_or_repeat(self):
        self.request["candidate"]["versionCode"] = 62
        with self.assertRaisesRegex(upgrade.UpgradeError, "version-code"):
            self.operation().run()
        self.assertEqual(self.device.calls, [])

    def test_acknowledgement_without_kernel_stop_proof_never_installs(self):
        self.device.stop_verified = False
        with self.assertRaises(upgrade.UpgradeError):
            self.operation().run()
        self.assertFalse(any(c.startswith("install:") for c in self.device.calls))
        self.assertIn("start:old", self.device.calls)

    def test_apk_changed_during_backup_is_rejected_before_install(self):
        self.device.change_during_backup = lambda: self.candidate.write_bytes(b"tampered")
        with self.assertRaisesRegex(upgrade.UpgradeError, "changed-before-install"):
            self.operation().run()
        self.assertFalse(any(c.startswith("install:") for c in self.device.calls))
        self.assertIn("start:old", self.device.calls)

    def test_install_failure_recovers_old_service_and_keeps_database(self):
        self.device.fail_install = True
        with self.assertRaisesRegex(upgrade.UpgradeError, "install-failure"):
            self.operation().run()
        state = json.loads((self.root / "receipt.json").read_text())
        self.assertEqual(self.device.current, "old")
        self.assertTrue(state["recovery"]["oldServiceReady"])
        self.assertFalse(state["recovery"]["databaseBackupRestored"])

    def test_new_service_failure_rolls_back_package_without_resetting_wallet(self):
        self.device.fail_start = True
        self.device.wallet = "latest-gameplay-wallet"
        with self.assertRaisesRegex(upgrade.UpgradeError, "service-failure"):
            self.operation().run()
        self.assertIn("install:old", self.device.calls)
        self.assertEqual(self.device.wallet, "latest-gameplay-wallet")
        self.assertTrue((self.device.private / "phone-state.tar").exists())

    def test_legitimate_gameplay_delta_is_reported_without_restoring_database(self):
        original_install = self.device.install
        def install(path, downgrade=False):
            original_install(path, downgrade)
            if self.device.current == "new":
                self.device.wallet = "after-real-draw"
        self.device.install = install
        result = self.operation().run()
        self.assertEqual(result["status"], "complete")
        self.assertFalse(result["dataComparison"]["allStorageDigestsExactlyMatch"])
        self.assertEqual(self.device.wallet, "after-real-draw")

    def test_changed_private_keys_fail_acceptance_and_recover_package(self):
        original_install = self.device.install
        def install(path, downgrade=False):
            original_install(path, downgrade)
            if self.device.current == "new":
                self.device.keys["private/admin-token"] = "changed-key-digest"
        self.device.install = install
        with self.assertRaisesRegex(upgrade.UpgradeError, "configuration-or-keys"):
            self.operation().run()
        self.assertEqual(self.device.current, "old")

    def test_host_change_records_pending_reboot_without_implicit_reboot(self):
        self.device.reboot_needed = True
        result = self.operation().run()
        self.assertEqual(result["status"], "reboot-required")
        self.assertNotIn("reboot", self.device.calls)
        self.assertEqual(self.device.current, "new")

    def test_explicit_reboot_option_finishes_upgrade(self):
        self.device.reboot_needed = True
        self.request["rebootIfRequired"] = True
        result = self.operation().run()
        self.assertIn("reboot", self.device.calls)
        self.assertEqual(result["status"], "complete")

    def test_resume_requires_same_source_and_installed_candidate(self):
        self.device.reboot_needed = True
        self.operation().run()
        self.request["desired"]["inputs"]["backend"] = "b" * 64
        with self.assertRaisesRegex(upgrade.UpgradeError, "source-is-outdated"):
            self.operation().resume()

    def test_pending_reboot_resumes_existing_install_without_repackaging(self):
        self.device.reboot_needed = True
        self.operation().run()
        self.device.reboot_needed = False
        installs_before = len([c for c in self.device.calls if c.startswith("install:")])
        result = self.operation().resume()
        self.assertEqual(result["status"], "complete")
        self.assertEqual(len([c for c in self.device.calls if c.startswith("install:")]), installs_before)

    def test_resume_rejects_changed_installed_package(self):
        self.device.reboot_needed = True
        self.operation().run()
        self.device.current = "some-other-package"
        with self.assertRaisesRegex(upgrade.UpgradeError, "manager-package-changed"):
            self.operation().resume()

    def test_failed_upgrade_can_resume_if_candidate_remained_installed(self):
        self.device.reboot_needed = True
        self.operation().run()
        state = json.loads((self.root / "receipt.json").read_text())
        state["status"] = "failed"
        (self.root / "receipt.json").write_text(json.dumps(state))
        self.device.reboot_needed = False
        self.assertEqual(self.operation().resume()["status"], "complete")

    def test_progress_output_contains_no_private_tokens_or_save_payload(self):
        self.operation().run()
        self.assertNotIn("before-secret-digest", self.output.getvalue())
        self.assertNotIn("synthetic-account", self.output.getvalue())


class BoundaryTests(unittest.TestCase):
    def test_manager_uid_requires_exact_package_with_test_package_installed(self):
        device = object.__new__(upgrade.Device)
        packages = "package:org.seraph.manager.updatetests uid:20001\npackage:org.seraph.manager uid:10001\n"
        def run(*args, **kwargs):
            if args == ("shell", "pm", "path", upgrade.PACKAGE):
                return b"package:/data/app/fixture/seraph/base.apk\n"
            if args == ("shell", "dumpsys", "package", upgrade.PACKAGE):
                return b"versionCode=72\nversionName=0.5.0\n"
            if args == ("shell", "pm", "list", "packages", "-U", upgrade.PACKAGE):
                return packages.encode()
            raise AssertionError(args)
        device.run = run
        self.assertEqual(device.package_info()["uid"], 10001)
        packages = "package:org.seraph.manager.updatetests uid:20001\n"
        with self.assertRaises(upgrade.UpgradeError):
            device.package_info()

    def test_data_comparison_rejects_disappeared_existing_account(self):
        before = {"accounts": ["one"], "counts": {}, "digests": {}}
        after = {"accounts": [], "counts": {}, "digests": {}, "ordinaryTriggersEnabled": True}
        with self.assertRaisesRegex(upgrade.UpgradeError, "account-missing"):
            upgrade.compare_snapshots(before, after)

    def test_asset_revision_requires_every_fingerprint(self):
        good = "0.2.30-63-" + "-".join(["a" * 64] * 6)
        self.assertEqual(upgrade.asset_inputs(good)["versionCode"], "63")
        with self.assertRaises(upgrade.UpgradeError):
            upgrade.asset_inputs(good.rsplit("-", 1)[0])

    def test_current_asset_revision_maps_all_eleven_input_hashes(self):
        hashes = [hashlib.sha256(str(index).encode()).hexdigest() for index in range(11)]
        good = "0.5.0-71-" + "-".join(hashes)
        values = upgrade.asset_inputs(good)
        self.assertEqual(values["backend"], hashes[5])
        self.assertEqual(values["master"], hashes[9])
        self.assertEqual(values["clientTemplate"], hashes[10])
        for altered in (good.rsplit("-", 1)[0], good + "-" + hashes[0], good.replace(hashes[3], "a" * 63)):
            with self.assertRaises(upgrade.UpgradeError):
                upgrade.asset_inputs(altered)

    def test_reused_pid_and_wrong_uid_cannot_satisfy_six_field_record(self):
        fields = ["42", "boot", "100", "0", "/trusted/exe", "1:2"]
        meta = {"pid": 42, "ticks": "100", "exe": "/trusted/exe", "inode": "1:2", "uids": [0] * 4, "cgroup": "/"}
        self.assertTrue(upgrade.record_identity_matches(fields, meta, "boot", 0))
        for key, value in (("ticks", "101"), ("uids", [10000] * 4), ("cgroup", "/apps/uid_10000")):
            changed = dict(meta, **{key: value})
            self.assertFalse(upgrade.record_identity_matches(fields, changed, "boot", 0))

    def test_forward_cleanup_removes_only_its_own_mapping_after_error(self):
        device = object.__new__(upgrade.Device)
        calls = []
        def run(*args, **kwargs):
            calls.append(args)
            return b"45678" if args == ("forward", "tcp:0", "tcp:18443") else b""
        device.run = run
        with self.assertRaisesRegex(RuntimeError, "probe-failure"):
            with device.forward(18443):
                raise RuntimeError("probe-failure")
        self.assertEqual(calls[-1], ("forward", "--remove", "tcp:45678"))
        self.assertFalse(any("--remove-all" in call for call in calls))

    def test_stale_manager_command_acknowledgement_is_ignored(self):
        device = object.__new__(upgrade.Device)
        command = str(uuid.UUID(int=1))
        sequence = iter(["stale", command, command])
        states = iter(["stopped", "stopping", "stopped"])
        device.run = lambda *args, **kwargs: b""
        device.text = lambda script: "org.seraph.manager:native_service" if script.startswith("if ") else "Starting service"
        device.read = lambda path: json.dumps({"schemaVersion": 2, "commandId": next(sequence), "action": "stop",
                                              "state": next(states), "error": "", "controllerPid": 42})
        with patch.object(upgrade.uuid, "uuid4", return_value=uuid.UUID(int=1)), patch.object(upgrade.time, "sleep"), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(device.lifecycle("stop"), "stopped")

    def test_dead_controller_is_retried_with_a_fresh_command(self):
        device = object.__new__(upgrade.Device)
        ids = [uuid.UUID(int=1), uuid.UUID(int=2)]
        device.run = lambda *args, **kwargs: b""
        active = {"id": ""}
        def text(script):
            if script.startswith("am "):
                active["id"] = script.rsplit(" ", 1)[1]
                return "Starting service"
            return ""
        device.text = text
        device.read = lambda path: json.dumps({"schemaVersion": 2, "commandId": active["id"], "action": "stop",
            "state": "stopped" if active["id"] == str(ids[1]) else "stopping", "error": "", "controllerPid": 42})
        with patch.object(upgrade.uuid, "uuid4", side_effect=ids), patch.object(upgrade.time, "sleep"), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(device.lifecycle("stop"), "stopped")
        self.assertEqual(active["id"], str(ids[1]))

    def test_cold_backup_rejects_path_traversal_and_missing_database_control(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "state.tar"
            with tarfile.open(path, "w") as archive:
                info = tarfile.TarInfo("../outside"); info.size = 1
                archive.addfile(info, io.BytesIO(b"x"))
            with self.assertRaisesRegex(upgrade.UpgradeError, "unsafe-backup-member"):
                upgrade.validate_tar(path)
            with tarfile.open(path, "w") as archive:
                archive.addfile(tarfile.TarInfo("pg/data/PG_VERSION"), io.BytesIO())
            with self.assertRaisesRegex(upgrade.UpgradeError, "incomplete-postgres"):
                upgrade.validate_tar(path)

    def test_apk_members_are_bound_to_declared_backend_hashes(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "manager.apk"
            backend = {"kind": "seraph-manager-backend", "sdkAdapter": "android", "sharedBackend": {"fingerprint": FINGERPRINT}, "artifacts": {}}
            for role in ("game", "admin", "supervisor"):
                backend["artifacts"][upgrade.ROLES[role]] = {"sha256": hashlib.sha256(b"good").hexdigest()}
            with zipfile.ZipFile(path, "w") as archive:
                archive.writestr("assets/backend-build.json", json.dumps(backend))
                archive.writestr("lib/arm64-v8a/lilypad-android-arm64", b"tampered")
            with self.assertRaisesRegex(upgrade.UpgradeError, "backend-member-hash"):
                upgrade.apk_details(path)


if __name__ == "__main__":
    unittest.main(verbosity=2)
