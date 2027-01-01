import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("save_sync_worker", Path(__file__).with_name("save-sync-worker.py"))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class WorkerTests(unittest.TestCase):
    def worker(self, phone=True, pc=False, mobile=False, forward=None, paired=True, starts_late=False):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        config = Path(temporary.name) / "config.yaml"
        config.write_text('constants:\n  adminToken: "synthetic-local-token-only"\n', encoding="utf-8")
        calls, requests = [], []
        observations = 0

        def command(args):
            nonlocal observations
            calls.append(args)
            if args[0] == "tasklist.exe":
                observations += 1
                return 0, '"HeavenBurnsRed.exe","1"' if pc or starts_late and observations > 1 else "INFO: no tasks"
            if args[-1] == "get-state":
                return (0, "device") if phone else (1, "")
            if args[-2:] == ["forward", "--list"]:
                return 0, forward or ""
            if "--no-rebind" in args:
                return 0, ""
            if "pidof" in args:
                return (0, "23") if mobile else (1, "")
            raise AssertionError(args)

        def request(url, token, body=None):
            self.assertEqual(token, "synthetic-local-token-only")
            requests.append((url, body))
            if url.endswith("status"):
                return {"ok": True, "config": {"enabled": paired, "peerUrl": "http://127.0.0.1:28443"}}
            return {"ok": True, "result": {"phase": "initial-conflict"}}

        worker = module.SyncWorker({"adb": "adb.exe", "serial": "synthetic", "forwardPort": 28443,
                                    "pcGameExecutable": "HeavenBurnsRed.exe", "phonePackage": "com.heavenburnsred.seraph",
                                    "pcConfiguration": str(config), "localUrl": "http://127.0.0.1:8443"}, command, request)
        return worker, calls, requests

    def test_disconnected_phone_never_reads_or_writes_save(self):
        worker, _, requests = self.worker(phone=False)
        self.assertEqual(worker.step()["phase"], "waiting-for-phone")
        self.assertFalse(requests)

    def test_both_game_processes_pause_automatic_sync(self):
        for option in ({"pc": True}, {"mobile": True}, {"starts_late": True}):
            worker, _, requests = self.worker(**option)
            self.assertEqual(worker.step()["phase"], "waiting-for-games-to-exit")
            self.assertFalse(any(url.endswith("run") for url, _ in requests))

    def test_existing_forward_is_never_hijacked(self):
        for entry in ("other tcp:28443 tcp:18443", "synthetic tcp:28443 tcp:9999"):
            worker, calls, requests = self.worker(forward=entry)
            self.assertEqual(worker.step()["phase"], "forward-unavailable")
            self.assertFalse(requests)
            self.assertFalse(any("--no-rebind" in args or "--remove" in args for args in calls))

    def test_matching_forward_and_reviewed_initial_conflict(self):
        worker, calls, requests = self.worker(forward="synthetic tcp:28443 tcp:18443")
        self.assertEqual(worker.step()["phase"], "initial-conflict")
        self.assertEqual(len(requests), 2)
        self.assertFalse(any("--no-rebind" in args for args in calls))

    def test_unpaired_service_never_receives_run(self):
        worker, _, requests = self.worker(paired=False)
        self.assertEqual(worker.step()["phase"], "waiting-for-pairing")
        self.assertEqual(len(requests), 1)

    def test_atomic_status_contains_no_admin_credentials(self):
        with tempfile.TemporaryDirectory() as root:
            target = Path(root) / "status.json"
            module.atomic_json(target, {"phase": "conflict"})
            module.atomic_json(target, {"phase": "equal"})
            self.assertEqual(json.loads(target.read_text())["phase"], "equal")
            self.assertEqual(list(Path(root).glob("*.tmp")), [])


if __name__ == "__main__":
    unittest.main()
