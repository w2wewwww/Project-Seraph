import json
from pathlib import Path
import shutil
import contextlib
import io
import sys
import tempfile
import subprocess
import unittest
from types import SimpleNamespace
from unittest import mock

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
import prepare_instance
import prepare_sdk_gateway
import service_control


class ProcessBoundaryTests(unittest.TestCase):
    def fixture(self, parent):
        root = Path(parent) / "instance"
        prepare_instance.prepare(root, "6.13.0")
        marker = prepare_instance.read_instance(root)
        (root / "run" / "game.pid.json").write_text(json.dumps({"pid": 4242, "instanceId": marker["instanceId"]}))
        proc_root = Path(parent) / "proc-fixture"
        process = proc_root / "4242"
        process.mkdir(parents=True)
        command = service_control.expected_commands(root)["game"]
        (process / "cmdline").write_bytes(b"\0".join(argument.encode() for argument in command) + b"\0")
        (process / "status").write_text("State:\tS (sleeping)\nUid:\t1234\t1234\t1234\t1234\n")
        return root, proc_root, process

    def sdk_admin_fixture(self, parent):
        root = Path(parent) / "sdk-instance"
        prepare_instance.prepare(root, "6.13.0")
        prepare_sdk_gateway.prepare(root, "synthetic-public-app-id", enable_gateway=True)
        marker = prepare_instance.read_instance(root)
        (root / "run" / "admin.pid.json").write_text(json.dumps({
            "pid": 4242, "instanceId": marker["instanceId"], "sdkGatewayEnabled": True,
        }))
        proc_root = Path(parent) / "sdk-proc-fixture"
        process = proc_root / "4242"
        process.mkdir(parents=True)
        command = service_control.expected_commands(root, enable_android_sdk=True)["admin"]
        (process / "cmdline").write_bytes(b"\0".join(argument.encode() for argument in command) + b"\0")
        (process / "status").write_text("State:\tS (sleeping)\nUid:\t1234\t1234\t1234\t1234\n")
        return root, proc_root, process, command

    def test_sdk_gateway_is_default_off_and_only_a_start_opt_in(self):
        with tempfile.TemporaryDirectory() as parent:
            root = Path(parent) / "instance"
            prepare_instance.prepare(root, "6.13.0")
            disabled = service_control.expected_commands(root)["admin"]
            enabled = service_control.expected_commands(root, enable_android_sdk=True)["admin"]
            self.assertNotIn("-enable-android-sdk", disabled)
            self.assertEqual(enabled[-3:], ["-enable-android-sdk", "-sdk-config", str(root / "private" / "sdk-gateway.json")])
            default_args = service_control.parse_arguments(["start", "--instance", str(root)])
            enabled_args = service_control.parse_arguments(["start", "--instance", str(root), "--enable-android-sdk"])
            self.assertFalse(default_args.enable_android_sdk)
            self.assertTrue(enabled_args.enable_android_sdk)
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                service_control.parse_arguments(["stop", "--instance", str(root), "--enable-android-sdk"])

    def test_sdk_validation_requires_private_file_and_suppresses_invalid_output(self):
        with tempfile.TemporaryDirectory() as parent:
            root = Path(parent) / "instance"
            prepare_instance.prepare(root, "6.13.0")
            config = root / "private" / "sdk-gateway.json"
            with mock.patch.object(service_control.subprocess, "run") as run:
                with self.assertRaisesRegex(ValueError, "missing or unsafe"):
                    service_control.validate_sdk_gateway(root)
                run.assert_not_called()
            secret = "synthetic-secret-must-not-escape"
            config.write_text(json.dumps({"consumerSecret": secret}), encoding="ascii")
            with mock.patch.object(service_control.subprocess, "run", return_value=SimpleNamespace(returncode=1)) as run:
                with self.assertRaisesRegex(ValueError, "configuration validation failed") as raised:
                    service_control.validate_sdk_gateway(root)
            self.assertNotIn(secret, str(raised.exception))
            self.assertEqual(run.call_args.args[0], service_control.expected_commands(root, enable_android_sdk=True)["admin"] + ["-validate-only"])
            self.assertIs(run.call_args.kwargs["stdout"], subprocess.DEVNULL)
            self.assertIs(run.call_args.kwargs["stderr"], subprocess.DEVNULL)

    def test_valid_sdk_config_uses_the_admin_go_validation_mode(self):
        with tempfile.TemporaryDirectory() as parent:
            root = Path(parent) / "instance"
            prepare_instance.prepare(root, "6.13.0")
            result = prepare_sdk_gateway.prepare(root, "synthetic-public-app-id", enable_gateway=True)
            with mock.patch.object(service_control.subprocess, "run", return_value=SimpleNamespace(returncode=0)) as run:
                self.assertIsNone(service_control.validate_sdk_gateway(root))
            self.assertTrue(result["gatewayEnabled"])
            self.assertEqual(run.call_args.args[0], service_control.expected_commands(root, enable_android_sdk=True)["admin"] + ["-validate-only"])
            self.assertNotIn(json.loads(Path(result["gatewayConfig"]).read_text())["consumerSecret"], str(run.call_args))

    def test_sdk_argv_state_is_checked_before_stop(self):
        with tempfile.TemporaryDirectory() as parent, mock.patch.object(service_control.os, "getuid", return_value=1234, create=True):
            root, proc_root, process, command = self.sdk_admin_fixture(parent)
            self.assertEqual(service_control.verified_process(root, "admin", proc_root=proc_root), 4242)
            pid_path = root / "run" / "admin.pid.json"
            pid_record = json.loads(pid_path.read_text())
            pid_record["sdkGatewayEnabled"] = False
            pid_path.write_text(json.dumps(pid_record))
            with self.assertRaisesRegex(ValueError, "no longer belongs"):
                service_control.verified_process(root, "admin", proc_root=proc_root)
            pid_record["sdkGatewayEnabled"] = True
            pid_path.write_text(json.dumps(pid_record))
            disabled_command = service_control.expected_commands(root)["admin"]
            (process / "cmdline").write_bytes(b"\0".join(argument.encode() for argument in disabled_command) + b"\0")
            kill = mock.Mock()
            original_verified_process = service_control.verified_process
            verify_fixture = lambda fixture_root, role, **kwargs: original_verified_process(fixture_root, role, proc_root=proc_root)
            with mock.patch.object(service_control.os, "kill", kill), mock.patch.object(service_control, "pg_run", return_value=SimpleNamespace(returncode=1)), mock.patch.object(service_control, "verified_process", side_effect=verify_fixture):
                with self.assertRaisesRegex(ValueError, "no longer belongs"):
                    service_control.stop(root, Path(parent) / "termux-prefix")
            kill.assert_not_called()
            self.assertTrue(pid_path.is_file())
            (process / "cmdline").write_bytes(b"\0".join(argument.encode() for argument in command) + b"\0")

            def exit_owned_process(pid, sig):
                self.assertEqual((pid, sig), (4242, service_control.signal.SIGTERM))
                shutil.rmtree(process)

            with mock.patch.object(service_control.os, "kill", side_effect=exit_owned_process) as kill, mock.patch.object(service_control, "pg_run", return_value=SimpleNamespace(returncode=1)), mock.patch.object(service_control, "verified_process", side_effect=verify_fixture):
                self.assertEqual(service_control.stop(root, Path(parent) / "termux-prefix"), {"ok": True, "servicesRunning": False})
            kill.assert_called_once()
            self.assertFalse(pid_path.exists())

    def test_owned_command_and_uid_are_both_required(self):
        with tempfile.TemporaryDirectory() as parent, mock.patch.object(service_control.os, "getuid", return_value=1234, create=True):
            root, proc_root, process = self.fixture(parent)
            self.assertEqual(service_control.verified_process(root, "game", proc_root=proc_root), 4242)
            (process / "cmdline").write_bytes(b"unrelated-production-service\0")
            with self.assertRaises(ValueError):
                service_control.verified_process(root, "game", proc_root=proc_root)

    def test_different_uid_is_refused(self):
        with tempfile.TemporaryDirectory() as parent, mock.patch.object(service_control.os, "getuid", return_value=9999, create=True):
            root, proc_root, _ = self.fixture(parent)
            with self.assertRaises(ValueError):
                service_control.verified_process(root, "game", proc_root=proc_root)

    def test_dead_or_zombie_process_is_not_signalled(self):
        with tempfile.TemporaryDirectory() as parent:
            root, proc_root, process = self.fixture(parent)
            (process / "status").write_text("State:\tZ (zombie)\nUid:\t1234\n")
            self.assertIsNone(service_control.verified_process(root, "game", proc_root=proc_root))

    def test_instance_id_mismatch_is_refused(self):
        with tempfile.TemporaryDirectory() as parent:
            root, proc_root, _ = self.fixture(parent)
            (root / "run" / "game.pid.json").write_text('{"pid":4242,"instanceId":"other-instance"}')
            with self.assertRaises(ValueError):
                service_control.verified_process(root, "game", proc_root=proc_root)

    def test_wrong_environment_does_not_run_native_tools(self):
        with mock.patch.dict(service_control.os.environ, {"PREFIX": ""}), mock.patch.object(service_control.subprocess, "run") as run:
            with self.assertRaises(ValueError):
                service_control.require_termux()
            run.assert_not_called()

    def test_runas_and_shell_domains_are_not_ordinary_termux_execution(self):
        for context in ("u:r:runas_app:s0:c1,c2", "u:r:shell:s0", "u:r:su:s0", "u:r:untrusted_app_bad:s0", "u:r:untrusted_app_27:s0\nextra"):
            with self.subTest(context=context), self.assertRaises(ValueError):
                service_control.validate_termux_context(context)
        self.assertEqual(service_control.validate_termux_context("u:r:untrusted_app_27:s0:c1,c2\0"), "u:r:untrusted_app_27:s0:c1,c2")

    def test_postgres_shutdown_requires_the_owned_data_path_port_command_and_uid(self):
        with tempfile.TemporaryDirectory() as parent, mock.patch.object(service_control.os, "getuid", return_value=1234, create=True):
            root, proc_root, process = self.fixture(parent)
            prefix = Path(parent) / "termux-prefix"
            (root / "pgdata").mkdir()
            pid_file = root / "pgdata" / "postmaster.pid"
            pid_file.write_text(f"4242\n{root / 'pgdata'}\n1700000000\n15432\n")
            command = [str(prefix / "bin" / "postgres"), "-D", str(root / "pgdata")]
            (process / "cmdline").write_bytes(b"\0".join(value.encode() for value in command) + b"\0")
            self.assertEqual(service_control.verified_postgres(root, prefix, proc_root=proc_root), 4242)
            (process / "cmdline").write_bytes(b"unrelated-postgres\0-D\0/other/database\0")
            with self.assertRaises(ValueError):
                service_control.verified_postgres(root, prefix, proc_root=proc_root)
            (process / "cmdline").write_bytes(b"\0".join(value.encode() for value in command) + b"\0")
            pid_file.write_text(f"4242\n{root / 'pgdata'}\n1700000000\n5432\n")
            with self.assertRaises(ValueError):
                service_control.verified_postgres(root, prefix, proc_root=proc_root)

    def test_external_instance_paths_are_refused_before_execution(self):
        with tempfile.TemporaryDirectory() as parent:
            prefix = Path(parent) / "com.termux" / "files" / "usr"
            service_control.guard_instance_path(prefix.parent / "home" / "test-instance", prefix)
            with self.assertRaises(ValueError):
                service_control.guard_instance_path(Path(parent) / "other-app" / "instance", prefix)

    def test_timed_out_start_cleans_only_a_verified_new_postmaster(self):
        original = subprocess.CalledProcessError(1, "synthetic-pg-start")
        with mock.patch.object(service_control, "verified_postgres", side_effect=[None, 4242]), mock.patch.object(service_control, "pg_run", side_effect=[original, None]) as run:
            with self.assertRaises(subprocess.CalledProcessError) as raised:
                service_control.start_postgres(Path("prefix"), Path("instance"))
            self.assertIs(raised.exception, original)
            self.assertEqual(run.call_args_list[-1].args[2], ["-m", "fast", "-w", "-t", "20", "stop"])
        with mock.patch.object(service_control, "verified_postgres", side_effect=[None, None]), mock.patch.object(service_control, "pg_run", side_effect=original) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                service_control.start_postgres(Path("prefix"), Path("instance"))
            self.assertEqual(run.call_count, 1)

    def test_foreign_postmaster_after_failed_start_preserves_original_error(self):
        original = subprocess.CalledProcessError(1, "synthetic-pg-start")
        with mock.patch.object(service_control, "verified_postgres", side_effect=[None, ValueError("foreign process")]), mock.patch.object(service_control, "pg_run", side_effect=original) as run:
            with self.assertRaises(subprocess.CalledProcessError) as raised:
                service_control.start_postgres(Path("prefix"), Path("instance"))
            self.assertIs(raised.exception, original)
            self.assertIn("foreign process", original.__notes__[0])
            self.assertEqual(run.call_count, 1)

    def test_resume_cannot_follow_a_postgresql_configuration_symlink(self):
        with tempfile.TemporaryDirectory() as parent:
            prefix = Path(parent) / "com.termux" / "files" / "usr"
            root = prefix.parent / "home" / "instance"
            root.mkdir(parents=True)
            uid = root.stat().st_uid
            with mock.patch.object(service_control.os, "getuid", return_value=uid, create=True), mock.patch.object(Path, "is_symlink", autospec=True, side_effect=lambda path: path.name == "postgresql.conf"):
                with self.assertRaisesRegex(ValueError, "symbolic links"):
                    service_control.guard_instance_path(root, prefix)


if __name__ == "__main__":
    unittest.main()
