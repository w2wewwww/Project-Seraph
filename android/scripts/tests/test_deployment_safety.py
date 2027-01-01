"""Synthetic ownership, failure and atomic-rule tests. Never execute ADB.

Temporary files are confined to the explicit E: test directory. The fake backends
model file/process ownership and the transaction commit boundary independently of
the deployment orchestration; subprocess.run is blocked during every test.
"""
from __future__ import annotations

import copy
import hashlib
import importlib.util
import json
import os
import shlex
import stat
import subprocess
import sys
import tempfile
import unittest
from dataclasses import replace
from pathlib import Path
from unittest import mock

SOURCE_ROOT = Path(__file__).resolve().parents[1]
TEST_ROOT = Path(r"E:\seraph-build-cache\android-deployment-tests")
UID = 10572
PID = 17317
BOOT = "12345678-1234-1234-1234-123456789abc"
CHAIN = "SERAPH_UID_10572"
BINARY = b"\x7fELFsynthetic-resource-broker"
BINARY_HASH = hashlib.sha256(BINARY).hexdigest()


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, SOURCE_ROOT / filename)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


broker = load("seraph_broker_deploy_under_test", "deploy-resource-broker.py")
network = load("seraph_network_boundary_under_test", "network-boundary.py")


def stat_line(pid, ticks, state="S", flags=0):
    fields = [state] + ["0"] * 18 + [str(ticks)] + ["0"] * 5
    fields[6] = str(flags)
    return f"{pid} (daemon) " + " ".join(fields)


class FakeBroker:
    def __init__(self):
        self.files = {}
        self.next_inode = 10
        self.processes = {}
        self.mutations = []
        self.signals = []
        self.socket_pid = None
        self.copy_symlink_name = None
        self.tamper_config = False
        self.check_error = False
        self.pid_write_error = False
        self.launch_error = None
        self.health = True
        self.new_pid = 18000
        self.check_callback = None
        for path, mode in (("/data", 0o771), ("/data/adb", 0o700),
                           ("/data/adb/seraph", 0o700), (broker.REMOTE_ROOT, 0o700)):
            self.put(path, b"", mode=stat.S_IFDIR | mode)
        # Real read-only Android 16 stat supplied by root: directory|771|
        # 1000|1000|78|65101|3|/data. It must not weaken the Root private layers.
        self.files["/data"] = (broker.FileInfo(1000, 1000, stat.S_IFDIR | 0o771,
                                               78, 0, 65101, 3), b"")
        self.put("/data/adb/fixture-victim", b"keep-victim")
        self.source_before = self.files["/data/adb/fixture-victim"]

    def put(self, path, data, *, uid=0, mode=stat.S_IFREG | 0o600, links=1, inode=None):
        self.next_inode += 1
        info = broker.FileInfo(uid, 0 if uid == 0 else uid, mode, links,
                               len(data), 1, inode or self.next_inode)
        self.files[path] = (info, data)
        return info

    def package_uid(self):
        return UID

    def shell(self, command, *, root=True):
        if command == "id -u":
            return "0" if root else "2000"
        if command == "getenforce":
            return "Enforcing"
        raise AssertionError("Unexpected shell operation in synthetic backend: " + command)

    def file_info(self, path):
        return self.files.get(path, (None, None))[0]

    def read_text(self, path):
        return self.files[path][1].decode()

    def sha256(self, path):
        return hashlib.sha256(self.files[path][1]).hexdigest()

    def mkdir(self, path, *, root=True):
        self.mutations.append(("mkdir", path))
        if path in self.files:
            raise RuntimeError("Exclusive fixture directory already exists")
        self.put(path, b"", uid=0 if root else 2000, mode=stat.S_IFDIR | 0o700)

    def push(self, source, destination):
        self.mutations.append(("push", destination))
        self.put(destination, source.read_bytes(), uid=2000,
                 mode=stat.S_IFREG | (0o755 if destination.endswith("/daemon") else 0o644))

    def copy_stage(self, public, public_info, private):
        self.mutations.append(("copy", private))
        if not broker.same_object(public_info, self.file_info(public)):
            raise RuntimeError("Fixture public directory changed")
        for name in ("daemon", "config.json"):
            _, data = self.files[public + "/" + name]
            if name == self.copy_symlink_name:
                self.put(private + "/" + name, b"/data/adb/fixture-victim",
                         mode=stat.S_IFLNK | 0o777)
            else:
                if name == "config.json" and self.tamper_config:
                    data = json.dumps({**broker.config_for(UID), "allowed_uid": 10000}).encode()
                self.put(private + "/" + name, data,
                         mode=stat.S_IFREG | (0o755 if name == "daemon" else 0o644))

    def private_mode(self, path, mode):
        self.mutations.append(("private_mode", path))
        info, data = self.files[path]
        if not stat.S_ISREG(info.mode):
            raise AssertionError("chmod must not follow a copied symlink")
        self.files[path] = (replace(info, uid=0, gid=0, mode=stat.S_IFREG | mode), data)

    def rename(self, source, destination):
        self.mutations.append(("rename", source, destination))
        if destination in self.files:
            raise RuntimeError("Fixture rename would overwrite another object")
        self.files[destination] = self.files.pop(source)

    def unlink(self, path):
        self.mutations.append(("unlink", path))
        del self.files[path]

    def rmdir(self, path, *, root=True):
        self.mutations.append(("rmdir", path))
        if any(item.startswith(path + "/") for item in self.files):
            raise RuntimeError("Fixture directory is not empty")
        del self.files[path]

    def create_file(self, path, data=b""):
        if path.endswith("/daemon.pid") and self.pid_write_error:
            raise RuntimeError("Fixture PID write failed after child launch")
        self.mutations.append(("create", path))
        if path in self.files:
            raise RuntimeError("Fixture noclobber refused an existing file")
        self.put(path, data)

    def check(self, binary, config):
        self.mutations.append(("check", binary))
        if self.check_callback:
            self.check_callback()
        if self.check_error:
            raise RuntimeError("Fixture candidate -check failed")
        return "config and immutable source roots ready; no listener started"

    def process_info(self, pid):
        return self.processes.get(pid)

    def daemon_processes(self, binary):
        return [pid for pid, item in self.processes.items()
                if item.executable in (binary, binary + " (deleted)")]

    def socket_inodes(self, name):
        return ["123"] if self.socket_pid is not None else []

    def socket_owned(self, pid, name):
        return self.socket_pid == pid and self.health

    def log_tail(self, path):
        return self.read_text(path)

    def launch(self, binary, config, log, marker):
        self.mutations.append(("launch", binary))
        reference = broker.ProcessRef(self.new_pid, 101, BOOT)
        argv = (binary, "-config", config)
        self.processes[self.new_pid] = broker.ProcessInfo(
            reference, binary, argv, (0, 0, 0, 0), BINARY_HASH, "S", "u:r:ksu:s0")
        self.socket_pid = self.new_pid
        info, _ = self.files[log]
        data = f"resource bridge: socket=@seraph.resources.v1 allowed_uid={UID}\n".encode()
        self.files[log] = (replace(info, size=len(data)), data)
        self.put(marker, (f"{self.new_pid}\n{BOOT}\n" + stat_line(self.new_pid, 101) + "\n").encode())
        if self.launch_error is not None:
            if self.launch_error == "incomplete":
                self.put(marker, f"{self.new_pid}\n{BOOT}\n".encode())
            raise RuntimeError("Fixture launch acknowledgement missing")
        return reference

    def read_launch_reference(self, marker):
        lines = self.read_text(marker).splitlines()
        if len(lines) != 3:
            raise RuntimeError("Fixture launch marker is incomplete")
        return broker.ProcessRef(int(lines[0]), broker.proc_stat(lines[2])[2], lines[1])

    def terminate_owned(self, reference, binary_hash, argv):
        item = self.process_info(reference.pid)
        if item is None:
            return
        if not broker.expected_process(item, reference, binary_hash, argv):
            raise RuntimeError("Fixture refused an unknown or reused PID")
        self.signals.append(reference)
        del self.processes[reference.pid]
        if self.socket_pid == reference.pid:
            self.socket_pid = None

    def existing(self, *, live=True, crlf=False):
        config = (json.dumps(broker.config_for(UID), indent=2) + "\n").encode()
        if crlf:
            config = config.replace(b"\n", b"\r\n")
        root = broker.REMOTE_ROOT
        self.put(root + "/daemon", BINARY, mode=stat.S_IFREG | 0o700)
        self.put(root + "/config.json", config)
        self.put(root + "/daemon.pid", f"{PID}\n".encode())
        self.put(root + "/daemon.log", f"socket=@seraph.resources.v1 allowed_uid={UID}\n".encode())
        if live:
            self.processes[PID] = broker.ProcessInfo(
                broker.ProcessRef(PID, 88, BOOT), root + "/daemon",
                (root + "/daemon", "-config", root + "/config.json"),
                (0, 0, 0, 0), BINARY_HASH, "S", "u:r:ksu:s0")
            self.socket_pid = PID
        return {root + "/" + name: self.files[root + "/" + name] for name in broker.MANAGED_FILES}


def fixture_rules(family):
    return network.expected_rules(family, CHAIN)


class FakeNetwork:
    def __init__(self):
        self.models = {}
        self.restores = []
        self.stop_checks = 0
        self.running = False
        self.fail_family = None
        self.fail_command_index = None
        self.fail_after_commit_family = None
        self.table_fail_family = None
        self.fail_read_after_restore_family = None
        self.fail_read_once = set()
        self.foreign_on_restore_family = None
        self.models = {family: {"chains": {"OTHER"}, "rules": {
            "INPUT": [], "FORWARD": [],
            "OUTPUT": [("-A", "OUTPUT", "-m", "owner", "--uid-owner", "10494", "-j", "ACCEPT")],
            "OTHER": []}} for family in network.FAMILIES}

    def shell(self, command, *, root=True):
        if command == "id -u":
            return "0"
        if command == "cat /proc/sys/kernel/random/boot_id":
            return BOOT
        raise AssertionError("Unexpected fixture device shell command")

    def package_uid(self):
        return UID

    def table(self, family):
        if family == self.table_fail_family:
            raise RuntimeError("Fixture xtables lock/tool failure")
        if family in self.fail_read_once:
            self.fail_read_once.remove(family)
            raise RuntimeError("Fixture verification read failed")
        model = self.models[family]
        lines = ["-P INPUT ACCEPT", "-P FORWARD ACCEPT", "-P OUTPUT ACCEPT"]
        lines += ["-N " + chain for chain in sorted(model["chains"])]
        for chain in ("INPUT", "FORWARD", "OUTPUT", *sorted(model["chains"])):
            lines += [shlex.join(rule) for rule in model["rules"][chain]]
        return "\n".join(lines)

    def ensure_stopped(self, uid):
        self.stop_checks += 1
        if self.running:
            raise RuntimeError("Fixture coexistence UID has a secondary live process")

    def add_chain(self, family, jumps=1):
        model = self.models[family]
        model["chains"].add(CHAIN)
        model["rules"][CHAIN] = [tuple(shlex.split(line)) for line in fixture_rules(family)]
        own = tuple(shlex.split(f"-A OUTPUT -m owner --uid-owner {UID} -j {CHAIN}"))
        for index in range(jumps):
            model["rules"]["OUTPUT"].insert(index * 2, own)
        return self.table(family)

    def add_foreign(self, family, *, goto=False):
        self.models[family]["rules"]["OTHER"].append(
            ("-A", "OTHER", "-g" if goto else "-j", CHAIN))

    def restore(self, family, commands):
        self.restores.append((family, list(commands)))
        if family == self.foreign_on_restore_family:
            self.add_foreign(family, goto=True)
            self.foreign_on_restore_family = None
        original = self.models[family]
        candidate = copy.deepcopy(original)
        for index, command in enumerate(commands):
            tokens = shlex.split(command)
            operation, chain = tokens[:2]
            if operation == "-F":
                raise AssertionError("Flushing a live protection chain is forbidden")
            if family == self.fail_family and (self.fail_command_index is None or index == self.fail_command_index):
                raise RuntimeError("Fixture transaction failed before COMMIT")
            if operation == "-N":
                if chain in candidate["rules"]:
                    raise RuntimeError("Chain already exists")
                candidate["chains"].add(chain)
                candidate["rules"][chain] = []
            elif operation in ("-A", "-I"):
                if chain not in candidate["rules"]:
                    raise RuntimeError("Chain does not exist")
                position = 0
                rest = tokens[2:]
                if operation == "-I" and rest and rest[0].isdigit():
                    position = int(rest.pop(0)) - 1
                canonical = tuple(["-A", chain, *rest])
                if operation == "-A":
                    candidate["rules"][chain].append(canonical)
                else:
                    candidate["rules"][chain].insert(position, canonical)
            elif operation == "-D":
                candidate["rules"][chain].remove(tuple(["-A", chain, *tokens[2:]]))
            elif operation == "-X":
                if candidate["rules"][chain]:
                    raise RuntimeError("Cannot delete a nonempty chain")
                for rules in candidate["rules"].values():
                    for rule in rules:
                        if any(rule[i] in ("-j", "-g") and rule[i + 1] == chain
                               for i in range(len(rule) - 1)):
                            raise RuntimeError("Cannot delete a referenced chain")
                candidate["chains"].remove(chain)
                del candidate["rules"][chain]
            else:
                raise AssertionError("Unexpected mutation: " + command)
        self.models[family] = candidate
        if family == self.fail_after_commit_family:
            raise RuntimeError("Fixture ADB acknowledgement lost after COMMIT")
        if family == self.fail_read_after_restore_family:
            self.fail_read_once.add(family)
            self.fail_read_after_restore_family = None


class TempCase(unittest.TestCase):
    def setUp(self):
        TEST_ROOT.mkdir(parents=True, exist_ok=True)
        self.temporary = tempfile.TemporaryDirectory(prefix="case-", dir=TEST_ROOT)
        self.directory = Path(self.temporary.name).resolve()
        self.assertTrue(self.directory.is_relative_to(TEST_ROOT.resolve()))
        self.binary = self.directory / "broker"
        self.binary.write_bytes(BINARY)
        self.config = self.directory / "config.json"
        self.no_adb = mock.patch.object(subprocess, "run", side_effect=AssertionError("Real ADB is forbidden in these tests"))
        self.no_adb.start()
        self.addCleanup(self.no_adb.stop)

    def tearDown(self):
        # Validate the resolved target before TemporaryDirectory recursively removes it.
        self.assertTrue(self.directory.is_relative_to(TEST_ROOT.resolve()))
        self.temporary.cleanup()

    def deploy(self, device, *, pause=lambda _: None, prior=None, reuse_only=False):
        return broker.BrokerDeployment(device, nonce="a" * 24, pause=pause, reuse_only=reuse_only).deploy(
            self.binary, self.config, prior_record=prior)

    def failed_deploy(self, device, **kwargs):
        with self.assertRaises(broker.DeploymentFailure) as result:
            self.deploy(device, **kwargs)
        self.assertFalse(result.exception.record["deployed"])
        return result.exception.record

    def failed_boundary(self, device, action="install"):
        with self.assertRaises(network.BoundaryFailure) as result:
            network.NetworkBoundary(device).manage(action, profile_hash="a" * 64)
        self.assertFalse(result.exception.record["complete"])
        return result.exception.record


class BrokerTests(TempCase):
    def test_live_legacy_crlf_instance_reuses_without_any_mutation(self):
        device = FakeBroker()
        before = device.existing(crlf=True)
        record = self.deploy(device, prior={"schemaVersion": 1, "legacyNote": "keep",
                                           "error": "old failure", "uncertainChildPreserved": True},
                             reuse_only=True)
        self.assertTrue(record["reused"])
        self.assertEqual(record["daemonPid"], PID)
        self.assertEqual(record["processIdentity"]["reference"]["start_ticks"], 88)
        self.assertEqual(record["legacyNote"], "keep")
        self.assertNotIn("error", record)
        self.assertNotIn("uncertainChildPreserved", record)
        self.assertEqual(record["configSha256"], hashlib.sha256(before[broker.REMOTE_ROOT + "/config.json"][1]).hexdigest())
        self.assertEqual(device.mutations, [])
        self.assertEqual(device.signals, [])
        self.assertEqual({path: device.files[path] for path in before}, before)
        self.assertNotIn(b"\r\n", self.config.read_bytes())

    def test_reuse_only_without_live_broker_refuses_start_or_file_changes(self):
        device = FakeBroker()
        before = device.existing(live=False)
        self.failed_deploy(device, reuse_only=True)
        self.assertEqual({path: device.files[path] for path in before}, before)
        self.assertEqual(device.mutations, [])

    def test_reuse_only_without_managed_directory_refuses_mkdir(self):
        device = FakeBroker()
        del device.files[broker.REMOTE_ROOT]
        self.failed_deploy(device, reuse_only=True)
        self.assertEqual(device.mutations, [])

    def test_actual_system_data_baseline_reuses_without_chmod_or_other_mutation(self):
        device = FakeBroker()
        device.existing()
        ancestor = device.files["/data"]
        self.assertEqual((ancestor[0].uid, ancestor[0].gid, stat.S_IMODE(ancestor[0].mode)),
                         (1000, 1000, 0o771))
        record = self.deploy(device, reuse_only=True)
        self.assertTrue(record["reused"])
        self.assertEqual(device.files["/data"], ancestor)
        self.assertEqual(device.mutations, [])

    def test_root_owned_data_variant_is_still_accepted(self):
        device = FakeBroker()
        device.existing()
        info, data = device.files["/data"]
        device.files["/data"] = (replace(info, uid=0, gid=0), data)
        self.assertTrue(self.deploy(device, reuse_only=True)["reused"])
        self.assertEqual(device.mutations, [])

    def test_data_rejects_other_uids_aliases_and_world_write(self):
        for uid, gid, mode in ((1001, 1000, stat.S_IFDIR | 0o771),
                               (2000, 2000, stat.S_IFDIR | 0o771),
                               (UID, UID, stat.S_IFDIR | 0o771),
                               (1000, 1000, stat.S_IFLNK | 0o777),
                               (1000, 1000, stat.S_IFDIR | 0o777),
                               (1000, 2000, stat.S_IFDIR | 0o771)):
            with self.subTest(uid=uid, gid=gid, mode=mode):
                device = FakeBroker()
                device.existing()
                info, data = device.files["/data"]
                device.files["/data"] = (replace(info, uid=uid, gid=gid, mode=mode), data)
                self.failed_deploy(device, reuse_only=True)
                self.assertEqual(device.mutations, [])

    def test_system_uid_never_owns_any_of_three_root_private_layers(self):
        for path in ("/data/adb", "/data/adb/seraph", broker.REMOTE_ROOT):
            with self.subTest(path=path):
                device = FakeBroker()
                device.existing()
                info, data = device.files[path]
                device.files[path] = (replace(info, uid=1000, gid=1000), data)
                self.failed_deploy(device, reuse_only=True)
                self.assertEqual(device.mutations, [])

    def test_live_different_config_is_preserved_without_copy_or_signal(self):
        device = FakeBroker()
        before = device.existing()
        path = broker.REMOTE_ROOT + "/config.json"
        info, data = device.files[path]
        device.files[path] = (info, data.replace(b"10572", b"10573"))
        updated = device.files[path]
        record = self.failed_deploy(device)
        self.assertIn("differs", record["error"])
        self.assertEqual(device.files[path], updated)
        self.assertEqual(device.mutations, [])
        self.assertEqual(device.signals, [])

    def test_live_different_binary_is_preserved(self):
        device = FakeBroker()
        device.existing()
        path = broker.REMOTE_ROOT + "/daemon"
        info, _ = device.files[path]
        device.files[path] = (info, b"\x7fELFother")
        self.failed_deploy(device)
        self.assertEqual(device.mutations, [])
        self.assertEqual(device.signals, [])

    def test_log_symlink_is_rejected_without_following_or_truncating_victim(self):
        device = FakeBroker()
        device.existing()
        device.put(broker.REMOTE_ROOT + "/daemon.log", b"/data/adb/fixture-victim",
                   mode=stat.S_IFLNK | 0o777)
        self.failed_deploy(device)
        self.assertEqual(device.files["/data/adb/fixture-victim"], device.source_before)
        self.assertEqual(device.mutations, [])
        self.assertEqual(device.signals, [])

    def test_managed_directory_alias_or_wrong_owner_is_rejected(self):
        for mode, uid in ((stat.S_IFLNK | 0o777, 0), (stat.S_IFDIR | 0o700, 2000),
                          (stat.S_IFDIR | 0o777, 0)):
            with self.subTest(mode=mode, uid=uid):
                device = FakeBroker()
                device.put(broker.REMOTE_ROOT, b"", mode=mode, uid=uid)
                self.failed_deploy(device)
                self.assertEqual(device.mutations, [])

    def test_managed_file_nonregular_wrong_owner_or_hardlink_is_rejected(self):
        for mode, uid, links in ((stat.S_IFDIR | 0o700, 0, 2),
                                 (stat.S_IFREG | 0o600, 2000, 1),
                                 (stat.S_IFREG | 0o600, 0, 2),
                                 (stat.S_IFREG | 0o666, 0, 1)):
            with self.subTest(mode=mode, uid=uid, links=links):
                device = FakeBroker()
                device.put(broker.REMOTE_ROOT + "/config.json", b"{}", mode=mode, uid=uid, links=links)
                self.failed_deploy(device)
                self.assertEqual(device.mutations, [])

    def test_unrecorded_live_daemon_is_not_replaced_or_signalled(self):
        device = FakeBroker()
        device.existing()
        del device.files[broker.REMOTE_ROOT + "/daemon.pid"]
        self.failed_deploy(device)
        self.assertEqual(device.mutations, [])
        self.assertEqual(device.signals, [])

    def test_unrecorded_socket_blocks_startup(self):
        device = FakeBroker()
        device.socket_pid = 999
        self.failed_deploy(device)
        self.assertEqual(device.mutations, [])

    def test_live_unknown_argv_uid_or_executable_is_never_signalled(self):
        for change in ({"argv": ("/unknown",)}, {"uids": (0, 2000, 0, 0)},
                       {"executable": "/unknown"}, {"executable_sha256": "0" * 64}):
            with self.subTest(change=change):
                device = FakeBroker()
                device.existing()
                device.processes[PID] = replace(device.processes[PID], **change)
                self.failed_deploy(device)
                self.assertEqual(device.mutations, [])
                self.assertEqual(device.signals, [])

    def test_copied_source_symlink_rejected_before_chmod_hash_or_execution(self):
        for name in ("daemon", "config.json"):
            with self.subTest(name=name):
                device = FakeBroker()
                before = device.existing(live=False)
                device.copy_symlink_name = name
                self.failed_deploy(device)
                self.assertEqual({path: device.files[path] for path in before}, before)
                self.assertEqual(device.files["/data/adb/fixture-victim"], device.source_before)
                self.assertFalse(any(item[0] in ("launch", "check") for item in device.mutations))
                self.assertFalse(any(item[0] == "private_mode" and item[1].endswith("/" + name)
                                     for item in device.mutations))

    def test_tampered_uploaded_config_is_rejected_before_candidate_execution(self):
        device = FakeBroker()
        before = device.existing(live=False)
        device.tamper_config = True
        record = self.failed_deploy(device)
        self.assertIn("SHA256", record["error"])
        self.assertEqual({path: device.files[path] for path in before}, before)
        self.assertFalse(any(item[0] in ("launch", "check") for item in device.mutations))
        self.assertFalse(any(".deploy-" in path for path in device.files))

    def test_candidate_check_failure_preserves_old_deployment_and_cleans_new_stage(self):
        device = FakeBroker()
        before = device.existing(live=False)
        device.check_error = True
        self.failed_deploy(device)
        self.assertEqual({path: device.files[path] for path in before}, before)
        self.assertFalse(any(item[0] == "launch" for item in device.mutations))
        self.assertFalse(any(".deploy-" in path or "resource-stage-" in path for path in device.files))

    def test_existing_object_changed_during_staging_is_preserved(self):
        device = FakeBroker()
        device.existing(live=False)
        path = broker.REMOTE_ROOT + "/config.json"
        changed = {}
        def update():
            device.put(path, b"new-external-config")
            changed["file"] = device.files[path]
        device.check_callback = update
        self.failed_deploy(device)
        self.assertEqual(device.files[path], changed["file"])
        self.assertFalse(any(item[0] == "launch" for item in device.mutations))

    def test_failed_new_child_health_stops_only_that_child_and_restores_original_files(self):
        device = FakeBroker()
        before = device.existing(live=False)
        device.health = False
        record = self.failed_deploy(device)
        self.assertTrue(record["ownedChildStopped"])
        self.assertTrue(record["rollbackPerformed"])
        self.assertEqual([item.pid for item in device.signals], [device.new_pid])
        self.assertEqual({path: device.files[path] for path in before}, before)
        self.assertFalse(any(".deploy-" in path or "resource-stage-" in path for path in device.files))

    def test_pid_write_failure_after_launch_rolls_back_only_owned_new_child(self):
        device = FakeBroker()
        before = device.existing(live=False)
        device.pid_write_error = True
        record = self.failed_deploy(device)
        self.assertTrue(record["ownedChildStopped"])
        self.assertEqual([item.pid for item in device.signals], [device.new_pid])
        self.assertEqual({path: device.files[path] for path in before}, before)

    def test_lost_launch_ack_with_complete_marker_stops_only_owned_child(self):
        device = FakeBroker()
        before = device.existing(live=False)
        device.launch_error = "complete"
        record = self.failed_deploy(device)
        self.assertTrue(record["ownedChildStopped"])
        self.assertTrue(record["rollbackPerformed"])
        self.assertEqual([item.pid for item in device.signals], [device.new_pid])
        self.assertEqual({path: device.files[path] for path in before}, before)

    def test_incomplete_launch_marker_preserves_uncertain_child_and_new_files(self):
        device = FakeBroker()
        device.existing(live=False)
        device.launch_error = "incomplete"
        record = self.failed_deploy(device)
        self.assertTrue(record["uncertainChildPreserved"])
        self.assertFalse(record["rollbackPerformed"])
        self.assertEqual(device.signals, [])
        self.assertIn(device.new_pid, device.processes)
        self.assertTrue(any("/old-config.json" in path for path in device.files))
        self.assertFalse(any("resource-stage-" in path for path in device.files))

    def test_reused_pid_or_changed_boot_is_preserved_without_signal_or_file_rollback(self):
        for ref in (broker.ProcessRef(18000, 102, BOOT),
                    broker.ProcessRef(18000, 101, "abcdefab-1234-1234-1234-123456789abc")):
            with self.subTest(reference=ref):
                device = FakeBroker()
                device.existing(live=False)
                def reuse(_):
                    device.processes[18000] = replace(device.processes[18000], reference=ref)
                record = self.failed_deploy(device, pause=reuse)
                self.assertTrue(record["uncertainChildPreserved"])
                self.assertFalse(record["rollbackPerformed"])
                self.assertEqual(device.signals, [])
                self.assertIn(broker.REMOTE_ROOT + "/daemon", device.files)
                self.assertTrue(any("/old-config.json" in path for path in device.files))
                self.assertFalse(any("resource-stage-" in path for path in device.files))

    def test_changed_new_file_is_preserved_during_failure_cleanup(self):
        device = FakeBroker()
        device.existing(live=False)
        device.health = False
        path = broker.REMOTE_ROOT + "/config.json"
        changed = {}
        def update(_):
            device.put(path, b"new-external-object")
            changed["file"] = device.files[path]
        record = self.failed_deploy(device, pause=update)
        self.assertEqual(device.files[path], changed["file"])
        self.assertTrue(record["ownedChildStopped"])
        self.assertFalse(record["rollbackPerformed"])
        self.assertTrue(record["cleanupErrors"])

    def test_replaced_private_backup_is_preserved_instead_of_deleted_after_success(self):
        device = FakeBroker()
        device.existing(live=False)
        backup = broker.REMOTE_ROOT + "/.deploy-" + "a" * 24 + "/old-config.json"
        changed = {}
        def update(_):
            device.put(backup, b"external-replacement-backup")
            changed["file"] = device.files[backup]
        record = self.deploy(device, pause=update)
        self.assertTrue(record["deployed"])
        self.assertEqual(device.files[backup], changed["file"])
        self.assertTrue(record["cleanupErrors"])
        self.assertEqual(device.signals, [])
        self.assertFalse(any("resource-stage-" in path for path in device.files))

    def test_successful_new_deployment_keeps_source_and_removes_only_new_stages(self):
        device = FakeBroker()
        record = self.deploy(device)
        self.assertTrue(record["deployed"])
        self.assertFalse(record["reused"])
        self.assertEqual(record["daemonPid"], device.new_pid)
        self.assertEqual(device.files["/data/adb/fixture-victim"], device.source_before)
        self.assertEqual(device.signals, [])
        self.assertFalse(any(".deploy-" in path or "resource-stage-" in path for path in device.files))
        self.assertFalse(record["cloneUidResourceAccessTested"])

    def test_actual_device_signal_guard_refuses_unknown_identity_without_shell(self):
        device = broker.Device(Path("not-an-adb"), 1)
        reference = broker.ProcessRef(18000, 101, BOOT)
        argv = (broker.REMOTE_ROOT + "/daemon", "-config", broker.REMOTE_ROOT + "/config.json")
        process = broker.ProcessInfo(reference, argv[0], argv, (0, 0, 0, 0), BINARY_HASH, "S", "context")
        for update in ({"reference": replace(reference, start_ticks=102)},
                       {"reference": replace(reference, boot_id="0" * 36)},
                       {"executable": "/unknown"}, {"argv": ("/unknown",)},
                       {"uids": (2000, 2000, 2000, 2000)}, {"executable_sha256": "0" * 64}):
            with self.subTest(update=update), \
                    mock.patch.object(device, "process_info", return_value=replace(process, **update)), \
                    mock.patch.object(device, "shell") as shell:
                with self.assertRaisesRegex(RuntimeError, "Refuse signalling"):
                    device.terminate_owned(reference, BINARY_HASH, argv)
                shell.assert_not_called()


class NetworkTests(TempCase):
    def test_online_resources_follow_system_network_policy(self):
        cdn_ips = ["23.220.68.146", "23.220.68.169", "2.16.62.193"]
        rules = network.expected_rules("iptables", CHAIN, cdn_ips)
        self.assertEqual(len(rules), 2)
        self.assertFalse(any("--dport 443" in line for line in rules))
        self.assertTrue(network.known_rule_set("iptables", CHAIN, cdn_ips, rules))

        # Online mode leaves every external destination to the system network
        # stack. The owned chain contains only the two local service returns.
        self.assertEqual(network.expected_rules("iptables", CHAIN, cdn_ips), [
            f"-A {CHAIN} -d 127.0.0.1/32 -p tcp -m tcp --dport 18443 -j RETURN",
            f"-A {CHAIN} -d 127.0.0.1/32 -p tcp -m tcp --dport 18767 -j RETURN",
        ])
        self.assertEqual(network.expected_rules("ip6tables", CHAIN, cdn_ips), [])

        # A legacy restricted chain is recognized so installation can remove
        # its external returns and terminal reject in one transaction.
        legacy = [
            f"-A {CHAIN} -d 127.0.0.1/32 -p tcp -m tcp --dport 18443 -j RETURN",
            f"-A {CHAIN} -d 127.0.0.1/32 -p tcp -m tcp --dport 18767 -j RETURN",
            f"-A {CHAIN} -d 2.16.62.226/32 -p tcp -m tcp --dport 443 -j RETURN",
            f"-A {CHAIN} -j REJECT --reject-with icmp-port-unreachable",
        ]
        self.assertTrue(network.known_rule_set("iptables", CHAIN, cdn_ips, legacy))
        unrelated = list(legacy)
        unrelated[2] = unrelated[2].replace("2.16.62.226/32", "198.51.100.7/32")
        self.assertTrue(network.known_rule_set("iptables", CHAIN, cdn_ips, unrelated))
        unrelated_network = list(rules)
        self.assertEqual(unrelated_network, rules)

    def test_exact_two_family_boundary_reuses_without_mutation_or_process_stop(self):
        device = FakeNetwork()
        before = {family: device.add_chain(family) for family in network.FAMILIES}
        device.running = True
        record = network.NetworkBoundary(device).manage("install", profile_hash="a" * 64, reuse_only=True)
        self.assertTrue(record["reused"])
        self.assertTrue(record["boundaryActive"])
        self.assertEqual(device.restores, [])
        self.assertEqual(device.stop_checks, 0)
        self.assertEqual({family: device.table(family) for family in network.FAMILIES}, before)

    def test_reuse_only_with_missing_family_refuses_to_create_any_rules(self):
        device = FakeNetwork()
        device.add_chain("iptables")
        before = copy.deepcopy(device.models)
        with self.assertRaises(network.BoundaryFailure):
            network.NetworkBoundary(device).manage("install", profile_hash="a" * 64, reuse_only=True)
        self.assertEqual(device.models, before)
        self.assertEqual(device.restores, [])
        self.assertEqual(device.stop_checks, 0)

    def test_full_table_tool_failure_is_unknown_and_never_absence(self):
        device = FakeNetwork()
        device.table_fail_family = "ip6tables"
        record = self.failed_boundary(device)
        self.assertEqual(device.restores, [])
        item = next(item for item in record["families"] if item["family"] == "ip6tables")
        self.assertIsNone(item["present"])
        self.assertTrue(item["stateUnknown"])

    def test_both_family_preflight_rejects_foreign_jump_or_goto_before_any_mutation(self):
        for goto in (False, True):
            with self.subTest(goto=goto):
                device = FakeNetwork()
                device.add_chain("ip6tables")
                device.add_foreign("ip6tables", goto=goto)
                before = copy.deepcopy(device.models)
                record = self.failed_boundary(device)
                self.assertEqual(device.models, before)
                self.assertEqual(device.restores, [])
                self.assertTrue(record["families"][1]["foreignReferences"])

    def test_unexpected_chain_contents_rejected_before_any_mutation(self):
        device = FakeNetwork()
        device.add_chain("ip6tables")
        device.models["ip6tables"]["rules"][CHAIN] = [
            ("-A", CHAIN, "-j", "DROP")]
        before = copy.deepcopy(device.models)
        self.failed_boundary(device)
        self.assertEqual(device.models, before)
        self.assertEqual(device.restores, [])

    def test_duplicate_owned_jumps_reuse_and_remove_all_atomically(self):
        device = FakeNetwork()
        for family in network.FAMILIES:
            device.add_chain(family, jumps=3)
        record = network.NetworkBoundary(device).manage("install", profile_hash="a" * 64)
        self.assertTrue(record["reused"])
        self.assertEqual([item["ownedJumpCount"] for item in record["families"]], [3, 3])
        record = network.NetworkBoundary(device).manage("remove")
        self.assertTrue(record["complete"])
        for family, commands in device.restores:
            self.assertEqual(sum(command.startswith("-D OUTPUT ") for command in commands), 3)
            self.assertFalse(any(command.startswith("-F") for command in commands))
            self.assertNotIn(CHAIN, device.models[family]["rules"])
            self.assertEqual(len(device.models[family]["rules"]["OUTPUT"]), 1)

    def test_ipv6_failure_rolls_back_only_ipv4_created_by_this_invocation(self):
        device = FakeNetwork()
        before = copy.deepcopy(device.models)
        device.fail_family = "ip6tables"
        device.fail_command_index = 1
        record = self.failed_boundary(device)
        self.assertEqual(device.models, before)
        self.assertEqual([family for family, _ in device.restores], ["iptables", "ip6tables", "iptables"])
        self.assertTrue(any(item.get("restoredBaseline") for item in record["rollback"]))
        self.assertFalse(any(command.startswith("-F") for _, commands in device.restores for command in commands))

    def test_ipv6_failure_preserves_preexisting_ipv4_protection(self):
        device = FakeNetwork()
        device.add_chain("iptables")
        before = copy.deepcopy(device.models)
        device.fail_family = "ip6tables"
        device.fail_command_index = 1
        self.failed_boundary(device)
        self.assertEqual(device.models, before)
        self.assertEqual([family for family, _ in device.restores], ["ip6tables"])

    def test_failure_adding_ipv6_preserves_unattached_preexisting_ipv4_chain(self):
        device = FakeNetwork()
        device.add_chain("iptables", jumps=0)
        before = copy.deepcopy(device.models)
        device.fail_family = "ip6tables"
        record = self.failed_boundary(device)
        self.assertEqual(device.models, before)
        rollback_commands = device.restores[-1][1]
        self.assertEqual(rollback_commands, [f"-D OUTPUT -m owner --uid-owner {UID} -j {CHAIN}"])
        self.assertTrue(record["rollbackOnlyNewObjects"])

    def test_mid_transaction_failure_commits_no_partial_chain_or_jump(self):
        for index in range(4):
            with self.subTest(index=index):
                device = FakeNetwork()
                before = copy.deepcopy(device.models)
                device.fail_family = "iptables"
                device.fail_command_index = index
                self.failed_boundary(device)
                self.assertEqual(device.models, before)

    def test_acknowledgement_loss_preserves_unproven_objects_and_reports_actual_state(self):
        device = FakeNetwork()
        device.fail_after_commit_family = "iptables"
        record = self.failed_boundary(device)
        self.assertIn(CHAIN, device.models["iptables"]["rules"])
        self.assertEqual(len(device.restores), 1)
        self.assertTrue(record["rollback"][0]["outcomeUnknown"])
        self.assertTrue(record["rollback"][0]["preserved"])
        self.assertTrue(record["families"][0]["present"])
        self.assertTrue(record["families"][0]["attached"])

    def test_verification_failure_after_confirmed_commit_rolls_back_owned_additions(self):
        device = FakeNetwork()
        before = copy.deepcopy(device.models)
        device.fail_read_after_restore_family = "iptables"
        record = self.failed_boundary(device)
        self.assertEqual(device.models, before)
        self.assertTrue(record["rollback"][0]["restoredBaseline"])

    def test_foreign_reference_added_during_removal_keeps_old_protection_atomic(self):
        device = FakeNetwork()
        for family in network.FAMILIES:
            device.add_chain(family, jumps=2)
        rules_before = copy.deepcopy(device.models["iptables"]["rules"][CHAIN])
        output_before = copy.deepcopy(device.models["iptables"]["rules"]["OUTPUT"])
        device.foreign_on_restore_family = "iptables"
        record = self.failed_boundary(device, "remove")
        self.assertEqual(device.models["iptables"]["rules"][CHAIN], rules_before)
        self.assertEqual(device.models["iptables"]["rules"]["OUTPUT"], output_before)
        self.assertTrue(record["families"][0]["foreignReferences"])
        self.assertEqual(len(device.restores), 1)

    def test_remove_failure_in_second_family_restores_first_family_positions_and_rules(self):
        device = FakeNetwork()
        for family in network.FAMILIES:
            device.add_chain(family, jumps=2)
        before = copy.deepcopy(device.models)
        device.fail_family = "ip6tables"
        self.failed_boundary(device, "remove")
        self.assertEqual(device.models, before)
        self.assertEqual([family for family, _ in device.restores], ["iptables", "ip6tables", "iptables"])
        self.assertTrue(any(command.startswith("-I OUTPUT 3 ") for command in device.restores[-1][1]))

    def test_secondary_uid_process_blocks_new_mutations(self):
        device = FakeNetwork()
        device.running = True
        before = copy.deepcopy(device.models)
        record = self.failed_boundary(device)
        self.assertEqual(device.restores, [])
        self.assertEqual(device.models, before)
        self.assertEqual(record["rollback"], [])

    def test_previous_uid_record_never_causes_old_uid_chain_to_be_removed(self):
        device = FakeNetwork()
        old = "SERAPH_UID_10571"
        for family in network.FAMILIES:
            device.models[family]["chains"].add(old)
            device.models[family]["rules"][old] = [("-A", old, "-j", "REJECT")]
        old_before = {family: copy.deepcopy(device.models[family]["rules"][old]) for family in network.FAMILIES}
        record = network.NetworkBoundary(device).manage(
            "install", profile_hash="a" * 64, prior_record={"uid": 10571})
        self.assertTrue(record["previousUidRulesPreserved"])
        self.assertEqual(record["previousRecordedUid"], 10571)
        self.assertEqual({family: device.models[family]["rules"][old] for family in network.FAMILIES}, old_before)
        self.assertFalse(any(old in command for _, commands in device.restores for command in commands))

    def test_status_reports_foreign_references_without_mutating(self):
        device = FakeNetwork()
        for family in network.FAMILIES:
            device.add_chain(family)
        device.add_foreign("iptables")
        record = network.NetworkBoundary(device).manage("status")
        self.assertTrue(record["complete"])
        self.assertFalse(record["boundaryActive"])
        self.assertEqual(device.restores, [])


class ParsingAndRecordsTests(TempCase):
    def test_daemon_scan_skips_verified_kernel_threads_and_exited_processes_but_reads_to_end(self):
        # Actual failure flags: erofs_worker and kworker, neither has a readable exe.
        observations = [(100, "I", 69238848), (10013, "I", 69238880),
                        (101, "Z", 0), (102, "X", 0)]
        output = "\n".join("NOEXE " + str(pid) + " " + stat_line(pid, 123456, state, flags)
                           for pid, state, flags in observations)
        output += "\nDAEMON 18000\nDAEMON 18001\nCOMPLETE 12"
        device = broker.Device(Path("not-an-adb"), 1)
        with mock.patch.object(device, "shell", return_value=output) as shell:
            self.assertEqual(device.daemon_processes(broker.REMOTE_ROOT + "/daemon"), [18000, 18001])
        shell.assert_called_once()

    def test_daemon_scan_rejects_unknown_exe_for_live_user_even_with_a_later_daemon(self):
        for state, flags in (("S", 0), ("R", 69238848 & ~0x00200000), ("D", 0x00100000)):
            with self.subTest(state=state, flags=flags):
                output = "NOEXE 200 " + stat_line(200, 123456, state, flags)
                output += "\nDAEMON 18000\nCOMPLETE 12"
                device = broker.Device(Path("not-an-adb"), 1)
                with mock.patch.object(device, "shell", return_value=output):
                    with self.assertRaisesRegex(RuntimeError, "Live user process 200.*unknown executable"):
                        device.daemon_processes(broker.REMOTE_ROOT + "/daemon")

    def test_daemon_scan_requires_valid_matching_stat_before_skipping_an_empty_exe(self):
        valid = stat_line(100, 123456, "I", 69238848).replace("(daemon)", "(worker ) with spaces)")
        self.assertEqual(broker.parse_daemon_scan("NOEXE 100 " + valid + "\nCOMPLETE 1"), [])
        invalid = [stat_line(101, 123456, "I", 69238848),
                   stat_line(100, 123456, "I", "unreadable"),
                   "100 (worker) I 0", ""]
        for value in invalid:
            with self.subTest(value=value), self.assertRaises(RuntimeError):
                broker.parse_daemon_scan("NOEXE 100 " + value + "\nCOMPLETE 1")

    def test_daemon_scan_rejects_partial_or_ambiguous_full_list(self):
        for output in ("", "DAEMON 18000", "DAEMON 18000\nCOMPLETE 0",
                       "DAEMON 18000\nDAEMON 18000\nCOMPLETE 2",
                       "COMPLETE 1\nDAEMON 18000", "DAEMON 18000 extra\nCOMPLETE 1",
                       "COMPLETE 1\nCOMPLETE 2"):
            with self.subTest(output=output), self.assertRaises(RuntimeError):
                broker.parse_daemon_scan(output)
        self.assertEqual(broker.parse_daemon_scan("COMPLETE 12"), [])

    def test_daemon_scan_tool_failure_does_not_become_absence(self):
        device = broker.Device(Path("not-an-adb"), 1)
        with mock.patch.object(device, "shell", side_effect=RuntimeError("fixture stat read failed")):
            with self.assertRaisesRegex(RuntimeError, "stat read failed"):
                device.daemon_processes(broker.REMOTE_ROOT + "/daemon")

    def test_package_uid_rejects_missing_duplicate_privileged_or_shared_uid(self):
        for parser in (broker.parse_package_uid, network.package_uid):
            for output in ("package:com.heavenburnsred uid:10494",
                           f"package:{broker.PACKAGE} uid:9999",
                           f"package:{broker.PACKAGE} uid:{UID}\npackage:{broker.PACKAGE} uid:{UID}",
                           f"package:{broker.PACKAGE} uid:{UID}\npackage:another.app uid:{UID}",
                           f"package:{broker.PACKAGE}.suffix uid:{UID}", "tool failed"):
                with self.subTest(parser=parser.__module__, output=output), self.assertRaises(RuntimeError):
                    parser(output)
            self.assertEqual(parser(f"package:another.app uid:10101\npackage:{broker.PACKAGE} uid:{UID}"), UID)

    def test_proc_stat_handles_spaces_and_parentheses_without_guessing_start_field(self):
        value = stat_line(18000, 123456).replace("(daemon)", "(name ) with spaces)")
        self.assertEqual(broker.proc_stat(value), (18000, "S", 123456))
        for value in ("18000 (name) S 1", "bad", "18000 (name) S " + "x " * 20):
            with self.subTest(value=value), self.assertRaises(RuntimeError):
                broker.proc_stat(value)

    def test_restore_shell_body_is_noflush_and_contains_no_existing_chain_declaration(self):
        device = network.Device(Path("not-an-adb"), 1)
        commands = [f"-D OUTPUT -m owner --uid-owner {UID} -j {CHAIN}",
                    *[line.replace("-A ", "-D ", 1) for line in fixture_rules("iptables")],
                    "-X " + CHAIN]
        with mock.patch.object(device, "shell") as shell:
            device.restore("iptables", commands)
        command = shell.call_args.args[0]
        self.assertIn("--noflush", command)
        self.assertNotIn(" -F ", command)
        self.assertNotIn("\n:" + CHAIN, command)
        body = shlex.split(command)[4]
        self.assertEqual(body, "*filter\n" + "\n".join(commands) + "\nCOMMIT\n")

    def test_failed_actual_table_command_raises_instead_of_reporting_absent(self):
        device = network.Device(Path("not-an-adb"), 1)
        result = subprocess.CompletedProcess([], 4, b"", b"xtables lock unavailable")
        with mock.patch.object(subprocess, "run", return_value=result):
            with self.assertRaisesRegex(RuntimeError, "xtables lock"):
                device.table("iptables")

    def test_partial_records_write_atomic_lf_json_and_replace_old_record(self):
        for writer in (broker.write_record, network.write_record):
            path = self.directory / (writer.__module__ + ".json")
            path.write_bytes(b'{"old":true}\r\n')
            writer(path, {"complete": False, "partial": True, "error": "fixture failure"})
            self.assertEqual(json.loads(path.read_bytes()), {
                "complete": False, "partial": True, "error": "fixture failure"})
            self.assertNotIn(b"\r\n", path.read_bytes())
            self.assertEqual(list(self.directory.glob(path.name + ".tmp-*")), [])


if __name__ == "__main__":
    unittest.main(verbosity=2)
