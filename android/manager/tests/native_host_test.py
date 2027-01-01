"""Run the actual native-host shell functions against disposable /proc fixtures.

All process, UID, signal and nc operations are substituted inside the copied test
script. Grace-period arguments are shortened for Windows fixture speed; the
production polling function and timeout/retained-identity branches still run.
Nothing invokes ADB, Android services, a real kill or production data.
Pass an external work directory (normally the build cache on E:) and POSIX sh.
"""
from __future__ import annotations

import argparse
import json
import os
import hashlib
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

BOOT = "11111111-2222-3333-4444-555555555555"
PACKAGE = "/data/app/old-install/org.seraph.manager-old/lib/arm64"
ROLE_EXE = {
    "supervisor": f"{PACKAGE}/seraph-supervisor-android-arm64",
    "game": f"{PACKAGE}/lilypad-android-arm64",
    "admin": f"{PACKAGE}/seraph-admin-android-arm64",
    "postgres": f"{PACKAGE}/postgres",
    "broker": "./state/runtime/seraph-resource-daemon-android-arm64",
}
HOST = Path(__file__).resolve().parents[1] / "ksu-host" / "host.sh"
FUNCTIONS = HOST.read_text(encoding="utf-8").split("# DAEMON ENTRY", 1)[0]
FUNCTIONS = FUNCTIONS.replace("/proc/", "$FIXTURE/proc/").replace("/system/bin/nc", "fixture_nc")
FUNCTIONS = FUNCTIONS.replace("wait_group() {", "fixture_wait_group() {")
FUNCTIONS = FUNCTIONS.replace("monotonic_ticks() {", "fixture_monotonic_parse() {")
FIXTURE_HELPERS = r'''
FIXTURE=.
STATE=./state
RECORDS=$STATE/processes
MODDIR=./module
RUNTIME=$STATE/runtime
SERVER=./server
FILES=./files
DATA=$SERVER/pg/data
LOGDIR=$SERVER/instance/log
CONFIG=$SERVER/instance/lilypad/config.android-test.yaml
STATUS=$SERVER/run/supervisor.json
mkdir -p "$RECORDS" "$RUNTIME" "$LOGDIR"
chown() { :; }
chmod() { :; }
stat() {
    if [ "$1" = -L ] && [ "$2" = -c ] && [ "$3" = '%d:%i' ]; then cat "$4.inode"; return; fi
    case "$1:$2" in
        -c:%u:%g:%a) if [ -f "$3.mode" ]; then cat "$3.mode"; elif [ "$3" = "$RECORDS" ]; then printf '0:0:700\n'; else printf '0:0:600\n'; fi;;
        -c:%u) if [ "$3" = "$FILES" ]; then if [ -f ./files.uid ]; then cat ./files.uid; else printf '10001\n'; fi; else command stat "$@"; fi;;
        *) command stat "$@";;
    esac
}
readlink() {
    if [ -f "$1.target" ]; then cat "$1.target"; else command readlink "$@"; fi
}
monotonic_ticks() { cat ./ticks; }
sleep() { tick=$(cat ./ticks); printf '%s\n' "$((tick+1))" > ./ticks; }
wait_group() { fixture_wait_group "$1" 1; }
flock() { printf '%s\n' lock >> ./lock-attempts; [ ! -f ./control-blocked ]; }
sha256sum() { printf '%s  %s\n' "$(cat "$1.sha256")" "$1"; }
fixture_nc() { cat >/dev/null; cat "./http-$8"; }
kill() {
    printf '%s %s\n' "$1" "$2" >> ./signals
    sig=${1#-}; pid=$2
    [ ! -f "./proc/$pid/ignore-$sig" ] || return 0
    for inode in $(cat "./proc/$pid/inodes" 2>/dev/null); do
        awk -v inode="$inode" '$7!=inode' ./proc/net/unix > ./proc/net/unix.new
        mv ./proc/net/unix.new ./proc/net/unix
        for network in tcp tcp6; do
            awk -v inode="$inode" '$10!=inode' "./proc/net/$network" > "./proc/net/$network.new"
            mv "./proc/net/$network.new" "./proc/net/$network"
        done
    done
    rm -f "./proc/$pid/exe"
}
assert_result() {
    actual=$1; expected=$2; message=$3
    [ "$actual" = "$expected" ] || { printf '%s expected=%s actual=%s\n' "$message" "$expected" "$actual"; exit 1; }
}
'''


class NativeHostFixtures(unittest.TestCase):
    shell: Path
    work_root: Path

    def setUp(self):
        self.work = Path(tempfile.mkdtemp(prefix="native-host-fixture-", dir=self.work_root)).resolve()
        self.assertTrue(self.work.is_relative_to(self.work_root))
        for directory in ("state/processes", "state/runtime", "files", "module", "proc/net", "proc/sys/kernel/random", "server/run", "server/instance/log"):
            (self.work / directory).mkdir(parents=True, exist_ok=True)
        self.write("proc/sys/kernel/random/boot_id", BOOT + "\n")
        self.write("ticks", "100\n")
        for network in ("tcp", "tcp6", "unix"):
            self.write(f"proc/net/{network}", "")
        for port in (18443, 18767):
            self.write(f"http-{port}", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
        self.write("functions.sh", "FIXTURE=.\n" + FUNCTIONS + FIXTURE_HELPERS)

    def tearDown(self):
        # Only the verified disposable child of the explicit external work root.
        self.assertTrue(self.work.is_relative_to(self.work_root))
        shutil.rmtree(self.work)

    def write(self, name, content):
        path = self.work / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8", newline="")
        if name == "module/host.sh":
            # Windows treats this fixture file as executable; POSIX CI needs
            # the same explicit mode for the production bootstrap -x guard.
            path.chmod(0o700)
            path.with_name(path.name + ".sha256").write_text(hashlib.sha256(content.encode()).hexdigest() + "\n", encoding="utf-8")

    def append(self, name, content):
        with (self.work / name).open("a", encoding="utf-8", newline="") as output:
            output.write(content)

    def proc(self, role, pid, *, ticks=100, uid=None, exe=None, isolated=True):
        uid = (10001 if role == "postgres" else 0) if uid is None else uid
        self.write(f"proc/{pid}/exe", "fixture inode\n")
        self.write(f"proc/{pid}/exe.target", exe or ROLE_EXE[role])
        self.write(f"proc/{pid}/exe.inode", f"100:{pid + 1000}\n")
        self.write(f"proc/{pid}/status", f"Uid:\t{uid}\t{uid}\t{uid}\t{uid}\n")
        fields = ["S"] + ["0"] * 18 + [str(ticks)] + ["0"] * 3
        self.write(f"proc/{pid}/stat", f"{pid} (comm with ) parentheses) " + " ".join(fields) + "\n")
        self.write(f"proc/{pid}/cgroup", "0::/\n")
        args = [exe or ROLE_EXE[role]]
        if isolated:
            if role == "postgres":
                args += ["-D", "./server/pg/data"]
            elif role == "broker":
                args += ["-config", "./state/resource-broker.json"]
            else:
                args += ["-config", "./server/instance/lilypad/config.android-test.yaml"]
                if role == "supervisor":
                    args += ["-status", "./server/run/supervisor.json"]
        self.write(f"proc/{pid}/cmdline", "\0".join(args) + "\0")

    def listeners(self, role, pid):
        inode = pid + 1000
        self.write(f"proc/{pid}/fd/3", "fixture fd\n")
        self.write(f"proc/{pid}/fd/3.target", f"socket:[{inode}]\n")
        self.write(f"proc/{pid}/inodes", str(inode) + "\n")
        if role in ("broker", "postgres"):
            name = "@seraph.resources.v1" if role == "broker" else "./server/run/.s.PGSQL.15432"
            self.append("proc/net/unix", f"0000: 2 0 00010000 0001 01 {inode} {name}\n")
        elif role in ("game", "admin"):
            port = "480B" if role == "game" else "494F"
            self.append("proc/net/tcp", f"0: 0100007F:{port} 00000000:0000 0A 0 0 0 0 0 {inode}\n")

    def stack(self):
        for pid, role in enumerate(("supervisor", "game", "admin", "postgres", "broker"), 20):
            self.proc(role, pid)
            if role != "supervisor":
                self.listeners(role, pid)
        self.write("server/run/supervisor.json", '{"state":"ready","pid":20}\n')

    def run_shell(self, body, expected=0):
        script = ". ./functions.sh\n" + body + "\n"
        self.write("run.sh", script)
        env = dict(os.environ)
        env["PATH"] = str(self.shell.parent) + os.pathsep + env.get("PATH", "")
        command = [str(self.shell)] + (["sh"] if "busybox" in self.shell.name.lower() else []) + ["run.sh"]
        result = subprocess.run(command, cwd=self.work, env=env, text=True, capture_output=True, timeout=120)
        self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
        return result.stdout

    def test_healthy_start_is_idempotent_before_copy_or_prepare(self):
        self.stack()
        self.run_shell('discover_processes || exit 1\ncopy_runtime() { echo unexpected_copy; return 1; }\nprepare_environment() { echo unexpected_prepare; return 1; }\nstart_server || exit 1\nservice_status; assert_result "$?" 0 healthy_status')
        self.assertFalse((self.work / "signals").exists())

    def test_stop_after_upgrade_uses_saved_identity_without_apk(self):
        self.stack()
        self.run_shell('discover_processes || exit 1')
        for pid, role in enumerate(("supervisor", "game", "admin", "postgres", "broker"), 20):
            if role != "broker":
                self.write(f"proc/{pid}/exe.target", ROLE_EXE[role] + " (deleted)\n")
        self.run_shell('prepare_environment() { echo must_not_prepare; return 1; }\nstop_server || exit 1\nservice_status; assert_result "$?" 1 stopped_status')
        self.assertEqual(len((self.work / "signals").read_text().splitlines()), 5)
        self.assertEqual(list((self.work / "state/processes").glob("*.identity")), [])

    def test_pid_reuse_does_not_signal_unrelated_process(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1')
        self.proc("game", 21, ticks=999, isolated=False)
        self.run_shell('stop_server || exit 1')
        self.assertTrue((self.work / "proc/21/exe").exists())
        self.assertFalse((self.work / "signals").exists())

    def test_orphan_http_children_are_recovered_and_stopped(self):
        for pid, role in ((21, "game"), (22, "admin")):
            self.proc(role, pid)
            self.listeners(role, pid)
        self.run_shell('stop_server || exit 1')
        self.assertFalse((self.work / "proc/21/exe").exists())
        self.assertFalse((self.work / "proc/22/exe").exists())

    def test_duplicate_owned_processes_are_not_ready_and_all_stop(self):
        self.stack()
        self.proc("game", 31)
        self.run_shell('service_status; assert_result "$?" 2 duplicate_status\nstop_server || exit 1')
        self.assertFalse((self.work / "proc/31/exe").exists())

    def test_ignored_term_escalates_only_verified_http_process(self):
        self.proc("game", 21)
        self.write("proc/21/ignore-TERM", "yes\n")
        self.run_shell('stop_server || exit 1')
        self.assertEqual((self.work / "signals").read_text().splitlines(), ["-TERM 21", "-KILL 21"])

    def test_refusing_all_signals_reports_failure_preserves_identity(self):
        self.stack()
        self.write("proc/21/ignore-TERM", "yes\n")
        self.write("proc/21/ignore-KILL", "yes\n")
        self.run_shell('stop_server; assert_result "$?" 1 incomplete_stop')
        self.assertTrue((self.work / "state/processes/game-21.identity").is_file())
        self.assertTrue((self.work / "proc/23/exe").exists(), "database stopped before failed HTTP cleanup")
        self.assertTrue((self.work / "proc/24/exe").exists(), "broker stopped before failed HTTP cleanup")

    def test_postgres_fast_stop_timeout_never_kills_database(self):
        self.proc("postgres", 23)
        self.listeners("postgres", 23)
        self.write("proc/23/ignore-INT", "yes\n")
        self.run_shell('stop_server; assert_result "$?" 1 postgres_timeout')
        self.assertEqual((self.work / "signals").read_text().splitlines(), ["-INT 23"])
        self.assertTrue((self.work / "state/processes/postgres-23.identity").is_file())

    def test_identity_uid_change_fails_closed_without_signalling(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1')
        self.proc("game", 21, uid=999)
        self.run_shell('stop_server; assert_result "$?" 1 uid_changed')
        self.assertFalse((self.work / "signals").exists())
        self.assertTrue((self.work / "state/processes/game-21.identity").is_file())

    def test_corrupt_identity_fails_closed(self):
        self.proc("game", 21)
        self.write("state/processes/game-21.identity", "not a record\n")
        self.run_shell('stop_server; assert_result "$?" 1 corrupt_record')
        self.assertFalse((self.work / "signals").exists())

    def test_http_non_200_and_stale_ready_record_are_not_ready(self):
        self.stack()
        for status in ("503 Unavailable", "404 Missing", "401 Unauthorized", "302 Found"):
            with self.subTest(status=status):
                self.write("http-18443", f"HTTP/1.1 {status}\r\n\r\n")
                self.run_shell('service_status; assert_result "$?" 2 failed_health')
        self.write("http-18443", "HTTP/1.1 200 OK\r\n\r\n")
        self.write("server/run/supervisor.json", '{"state":"ready","pid":999}\n')
        self.run_shell('service_status; assert_result "$?" 2 stale_pid')

    def test_old_broker_log_cannot_replace_owned_listening_socket(self):
        self.stack()
        self.write("state/broker.log", "socket=@seraph.resources.v1\n")
        self.write("proc/24/fd/3.target", "socket:[99999]\n")
        self.run_shell('service_status; assert_result "$?" 2 unowned_socket')

    def test_missing_proc_network_proof_is_not_stopped(self):
        (self.work / "proc/net/tcp").unlink()
        self.run_shell('service_status; assert_result "$?" 2 missing_network_proof\nstop_server; assert_result "$?" 1 incomplete_network_proof')

    def test_unknown_listener_is_preserved_and_not_reported_stopped(self):
        self.append("proc/net/tcp6", "0: 00000000000000000000000000000000:480B 0:0 0A 0 0 0 0 0 999\n")
        self.run_shell('service_status; assert_result "$?" 2 foreign_listener\nstop_server; assert_result "$?" 1 foreign_listener_stop')
        self.assertFalse((self.work / "signals").exists())

    def test_runtime_copy_replaces_inode_and_preserves_previous_executable(self):
        self.write("server/resource/seraph-resource-daemon-android-arm64", "new-broker\n")
        self.write("state/runtime/seraph-resource-daemon-android-arm64", "old-broker\n")
        import os
        os.link(self.work / "state/runtime/seraph-resource-daemon-android-arm64", self.work / "old-inode")
        self.run_shell('copy_runtime || exit 1')
        self.assertEqual((self.work / "old-inode").read_text(), "old-broker\n")
        self.assertEqual((self.work / "state/runtime/seraph-resource-daemon-android-arm64").read_text(), "new-broker\n")

    def test_host_boot_identity_hash_and_cgroup_are_required(self):
        self.write("module/host.sh", "synthetic-host\n")
        self.proc("game", 77, exe="/system/bin/sh", isolated=False)
        self.write("proc/77/cmdline", "sh\0./module/host.sh\0./module\0./state\0")
        self.write("state/host.pid", "77\n")
        self.write("state/host.process", f"77|{BOOT}|100|0|/system/bin/sh\n")
        self.run_shell('hash=$(sha256sum ./module/host.sh | cut -d " " -f 1)\nwrite_private ./state/host.identity "77|$hash" || exit 1\ncheck_host || exit 1')
        self.write("proc/77/cgroup", "0::/apps/uid_10001\n")
        self.run_shell('check_host; assert_result "$?" 1 freezer_host')
        self.write("proc/77/cgroup", "0::/\n")
        self.write("module/host.sh", "upgraded-host\n")
        self.run_shell('check_host; assert_result "$?" 1 upgraded_loaded_script')

    def test_ready_rejects_app_freezer_cgroup_but_stop_recovers_it(self):
        self.stack()
        self.write("proc/21/cgroup", "0::/apps/uid_10001\n")
        self.run_shell('service_status; assert_result "$?" 2 freezer_child\nstop_server || exit 1')

    def test_duplicate_and_override_config_flags_are_not_adopted(self):
        self.proc("game", 21)
        base = ROLE_EXE["game"] + "\0-config\0./server/instance/lilypad/config.android-test.yaml\0"
        for extra in ("-config\0other\0", "--config\0other\0", "-config=other\0", "--config=other\0"):
            with self.subTest(extra=extra):
                self.write("proc/21/cmdline", base + extra)
                self.run_shell('owned_process game 21; assert_result "$?" 1 overridden_config\nstop_server || exit 1')
        self.assertFalse((self.work / "signals").exists())

    def test_unrecorded_postgres_requires_manager_uid(self):
        self.proc("postgres", 23, uid=10099)
        self.write("files.uid", "10001\n")
        self.run_shell('owned_process postgres 23; assert_result "$?" 1 wrong_manager_uid\nstop_server || exit 1')
        self.assertFalse((self.work / "signals").exists())

    def test_verify_stopped_reads_without_modifying_host_or_stale_records(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1')
        (self.work / "proc/21/exe").unlink()
        for name in ("host.pid", "host.identity", "host.process", "response"):
            self.write("state/" + name, "synthetic existing control state\n")
        before = {str(path.relative_to(self.work)): path.read_bytes() for path in (self.work / "state").rglob("*") if path.is_file()}
        self.run_shell('verify_stopped || exit 1')
        after = {str(path.relative_to(self.work)): path.read_bytes() for path in (self.work / "state").rglob("*") if path.is_file()}
        self.assertEqual(before, after)

    def test_waiter_obeys_bound_and_retains_live_identity(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1\nsleep() { printf loop\\n >> ./waits; tick=$(cat ./ticks); printf "%s\\n" "$((tick+1))" > ./ticks; }\nfixture_wait_group game 2; assert_result "$?" 1 bounded_wait')
        self.assertEqual((self.work / "waits").read_text().count("loop"), 2)
        self.assertTrue((self.work / "state/processes/game-21.identity").is_file())
    def test_monotonic_clock_parses_uptime_and_invalid_clock_retains_identity(self):
        self.write("proc/uptime", "123.456 999.001\n")
        self.proc("game", 21)
        self.run_shell('assert_result "$(fixture_monotonic_parse)" 1234 uptime_deciseconds\nrecord_process game 21 || exit 1\nprintf corrupt > ./ticks\nfixture_wait_group game 2; assert_result "$?" 2 invalid_clock')
        self.assertTrue((self.work / "state/processes/game-21.identity").is_file())

    def test_bootstrap_refuses_second_worker_when_host_pid_file_was_lost(self):
        self.write("module/host.sh", "#!/bin/sh\nexit 7\n")
        self.proc("game", 77, exe="/system/bin/sh", isolated=False)
        self.write("proc/77/cmdline", "sh\0./module/host.sh\0./module\0./state\0")
        service = HOST.with_name("service.sh").read_text(encoding="utf-8")
        service = service.replace("MODDIR=${0%/*}", "MODDIR=./module").replace("STATE=/data/adb/seraph/native-host", "STATE=./state").replace("/proc/", "$FIXTURE/proc/")
        self.write("service-under-test.sh", service)
        self.run_shell('id() { printf "0\\n"; }\nnohup() { printf launch >> ./worker-launches; return 1; }\n. ./service-under-test.sh', expected=1)
        self.assertFalse((self.work / "worker-launches").exists())
        self.assertIn("unrecorded native host exists", (self.work / "state/host.log").read_text())
    def test_bootstrap_waits_for_control_flock_before_any_worker(self):
        self.write("module/host.sh", "#!/bin/sh\nexit 7\n")
        self.write("control-blocked", "locked by controller\n")
        service = HOST.with_name("service.sh").read_text(encoding="utf-8")
        service = service.replace("MODDIR=${0%/*}", "MODDIR=./module").replace("STATE=/data/adb/seraph/native-host", "STATE=./state").replace("/proc/", "$FIXTURE/proc/")
        self.write("service-under-test.sh", service)
        self.run_shell('id() { printf "0\\n"; }\n. ./service-under-test.sh', expected=1)
        self.assertFalse((self.work / "state/host.pid").exists())
        self.assertEqual(len((self.work / "lock-attempts").read_text().splitlines()), 60)
        self.assertIn("control lock timeout", (self.work / "state/host.log").read_text())

    def test_bootstrap_daemon_closes_inherited_controller_lock_descriptor(self):
        self.write("module/host.sh", "#!/bin/sh\nexit 7\n")
        service = HOST.with_name("service.sh").read_text(encoding="utf-8")
        service = service.replace("MODDIR=${0%/*}", "MODDIR=./module").replace("STATE=/data/adb/seraph/native-host", "STATE=./state").replace("/proc/", "$FIXTURE/proc/").replace("exec nohup", "fixture_child")
        self.write("service-under-test.sh", service)
        self.run_shell('id() { printf "0\\n"; }\nfixture_child() { if ( : >&9 ) 2>/dev/null; then printf inherited > ./child-lock; else printf closed > ./child-lock; fi; }\n. ./service-under-test.sh', expected=1)
        self.assertEqual((self.work / "child-lock").read_text(), "closed")
        self.assertTrue((self.work / "state/host.pid").is_file())
        self.assertTrue((self.work / "state/control.lockfile").is_file())

    def test_pending_start_request_prevents_stopped_proof_without_writes(self):
        self.write("state/request", "123456|start\n")
        before = (self.work / "state/request").read_bytes()
        self.run_shell('verify_stopped; assert_result "$?" 1 pending_start')
        self.assertEqual((self.work / "state/request").read_bytes(), before)
        self.assertFalse((self.work / "signals").exists())
    def deleted_parent(self, role, pid):
        self.write(f"proc/{pid}/exe.target", f"/data/app/outer==deleted==/inner==deleted==/lib/arm64/{ROLE_EXE[role].rsplit('/', 1)[1]} (deleted)\n")

    def legacy_record(self, role, pid):
        path = self.work / f"state/processes/{role}-{pid}.identity"
        path.write_text("|".join(path.read_text().strip().split("|")[:5]) + "\n", encoding="utf-8")

    def test_deleted_parent_unrecorded_process_adopts_original_argv0_and_inode(self):
        self.proc("game", 21)
        self.deleted_parent("game", 21)
        self.run_shell('discover_processes || exit 1\nrecord_state ./state/processes/game-21.identity game; assert_result "$?" 0 deleted_adopted')
        fields = (self.work / "state/processes/game-21.identity").read_text().strip().split("|")
        self.assertEqual(len(fields), 6)
        self.assertEqual(fields[4:], [ROLE_EXE["game"], "100:1021"])
        self.run_shell('stop_server || exit 1')
        self.assertFalse((self.work / "proc/21/exe").exists())

    def test_deleted_parent_same_inode_remains_owned_but_changed_inode_fails_closed(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1')
        path = self.work / "state/processes/game-21.identity"
        fields = path.read_text().strip().split("|")
        self.assertEqual(len(fields), 6)
        self.assertEqual(fields[4:], [ROLE_EXE["game"], "100:1021"])
        self.deleted_parent("game", 21)
        self.run_shell('record_state ./state/processes/game-21.identity game; assert_result "$?" 0 same_inode_rename')
        self.write("proc/21/exe.inode", "100:999999\n")
        before = path.read_bytes()
        self.run_shell('record_state ./state/processes/game-21.identity game; assert_result "$?" 2 changed_inode\nstop_server; assert_result "$?" 1 changed_inode_stop')
        self.assertEqual(path.read_bytes(), before)
        self.assertFalse((self.work / "signals").exists())

    def test_legacy_normal_record_upgrades_to_inode_identity(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1')
        self.legacy_record("game", 21)
        self.run_shell('discover_processes || exit 1')
        fields = (self.work / "state/processes/game-21.identity").read_text().strip().split("|")
        self.assertEqual(len(fields), 6)
        self.assertEqual(fields[5], "100:1021")

    def test_legacy_deleted_parent_upgrade_is_separate_from_readonly_state(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1')
        self.legacy_record("game", 21)
        path = self.work / "state/processes/game-21.identity"
        before = path.read_bytes()
        self.deleted_parent("game", 21)
        self.run_shell('record_state ./state/processes/game-21.identity game; assert_result "$?" 2 legacy_rename_unconfirmed')
        self.assertEqual(path.read_bytes(), before)
        self.run_shell('discover_processes || exit 1\nrecord_state ./state/processes/game-21.identity game; assert_result "$?" 0 legacy_upgraded')
        self.assertEqual(path.read_text().strip().split("|")[4:], [ROLE_EXE["game"], "100:1021"])

    def test_legacy_deleted_parent_changed_argv0_cannot_upgrade(self):
        self.proc("game", 21)
        self.run_shell('record_process game 21 || exit 1')
        self.legacy_record("game", 21)
        self.deleted_parent("game", 21)
        args = f"/data/app/another-install/org.seraph.manager-other/lib/arm64/lilypad-android-arm64\0-config\0./server/instance/lilypad/config.android-test.yaml\0"
        self.write("proc/21/cmdline", args)
        before = (self.work / "state/processes/game-21.identity").read_bytes()
        self.run_shell('discover_processes; assert_result "$?" 1 mismatched_legacy_argv0')
        self.assertEqual((self.work / "state/processes/game-21.identity").read_bytes(), before)
        self.assertFalse((self.work / "signals").exists())

    def test_deleted_parent_rejects_unrelated_package_basename_or_directory(self):
        self.proc("game", 21)
        self.deleted_parent("game", 21)
        original_args = (self.work / "proc/21/cmdline").read_bytes()
        wrong_args = original_args.replace(ROLE_EXE["game"].encode(), b"/data/app/test/another.package-other/lib/arm64/lilypad-android-arm64")
        (self.work / "proc/21/cmdline").write_bytes(wrong_args)
        self.run_shell('owned_process game 21; assert_result "$?" 1 unrelated_package')
        (self.work / "proc/21/cmdline").write_bytes(original_args)
        self.write("proc/21/exe.target", "/data/app/outer==deleted==/inner==deleted==/lib/arm64/postgres (deleted)\n")
        self.run_shell('owned_process game 21; assert_result "$?" 1 wrong_role_basename')
        self.write("proc/21/exe.target", "/data/app/arbitrary/folder/lib/arm64/lilypad-android-arm64 (deleted)\n")
        self.run_shell('owned_process game 21; assert_result "$?" 1 arbitrary_directory')
        self.assertFalse((self.work / "signals").exists())
    def test_request_response_remains_three_fields(self):
        self.run_shell('REQUEST_ID=1234567890123456\nwrite_response failed "service health or identity check failed" || exit 1')
        self.assertEqual((self.work / "state/response").read_text().strip().split("|"), ["1234567890123456", "failed", "service health or identity check failed"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--shell", required=True, type=Path)
    parser.add_argument("--filter", help="Comma-separated test-name fragments for a targeted rerun")
    parser.add_argument("--work-root", required=True, type=Path)
    args = parser.parse_args()
    NativeHostFixtures.shell = args.shell.resolve()
    NativeHostFixtures.work_root = args.work_root.resolve()
    NativeHostFixtures.work_root.mkdir(parents=True, exist_ok=True)
    suite = unittest.defaultTestLoader.loadTestsFromTestCase(NativeHostFixtures)
    if args.filter:
        names = args.filter.split(",")
        suite = unittest.TestSuite(case for case in suite if any(name in case.id() for name in names))
        if not suite.countTestCases():
            parser.error("No tests matched --filter")
    result = unittest.TextTestRunner(verbosity=2).run(suite)
    print(json.dumps({"tests": result.testsRun, "failures": len(result.failures), "errors": len(result.errors), "skipped": len(result.skipped)}))
    raise SystemExit(not result.wasSuccessful())


if __name__ == "__main__":
    main()
