"""Deploy or reuse only the gated Root resource broker for the coexistence UID.

Existing live instances are never replaced or signalled. A matching instance is
reused after checking its executable, argv, UID, start time and listening socket.
Failure cleanup may stop only the child started by this invocation, and preserves
files if that child's identity cannot be established. No SELinux rules or original
game files are changed. A clone-UID resource probe remains separate acceptance.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import secrets
import shlex
import stat
import subprocess
import time
from dataclasses import asdict, dataclass
from datetime import datetime, timezone
from pathlib import Path

PACKAGE = "com.heavenburnsred.seraph"
REMOTE_ROOT = "/data/adb/seraph/resources"
SOURCE_ROOT = "/storage/emulated/0/Android/data/com.heavenburnsred/files"
MANAGED_FILES = ("daemon", "config.json", "daemon.pid", "daemon.log")
PF_KTHREAD = 0x00200000


def digest(path: Path) -> str:
    value = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            value.update(block)
    return value.hexdigest()


def config_for(uid: int) -> dict:
    return {"socket_name": "@seraph.resources.v1", "allowed_uid": uid,
            "source_files_root": SOURCE_ROOT, "max_clients": 8,
            "request_timeout_ms": 3000}


def parse_package_uid(output: str) -> int:
    entries = []
    for line in output.splitlines():
        match = re.fullmatch(r"package:([^\s]+) uid:(\d+)", line.strip())
        if not match:
            raise RuntimeError("Package-manager UID output is not understood")
        entries.append((match.group(1), int(match.group(2))))
    own = [uid for name, uid in entries if name == PACKAGE]
    if len(own) != 1 or own[0] < 10000:
        raise RuntimeError("The exact coexistence package and application UID are required")
    if [name for name, uid in entries if uid == own[0]] != [PACKAGE]:
        raise RuntimeError("Refuse a coexistence UID shared with another package")
    return own[0]


@dataclass(frozen=True)
class FileInfo:
    uid: int
    gid: int
    mode: int
    links: int
    size: int
    device: int
    inode: int


@dataclass(frozen=True)
class ProcessRef:
    pid: int
    start_ticks: int
    boot_id: str


@dataclass(frozen=True)
class ProcessInfo:
    reference: ProcessRef
    executable: str
    argv: tuple[str, ...]
    uids: tuple[int, ...]
    executable_sha256: str
    state: str
    context: str


def proc_stat(text: str) -> tuple[int, str, int]:
    # comm may contain spaces and ')'; the last ')' terminates field 2.
    prefix, separator, suffix = text.strip().rpartition(") ")
    match = re.match(r"([1-9][0-9]*) \(", prefix)
    fields = suffix.split()
    if not separator or not match or len(fields) < 20 or not fields[19].isdigit():
        raise RuntimeError("Cannot verify the process start time")
    return int(match.group(1)), fields[0], int(fields[19])


def parse_daemon_scan(output: str) -> list[int]:
    """Require a completed /proc scan; an unreadable live user exe is unknown.

    Linux kernel threads and exited processes can retain an /exe symlink whose
    readlink fails. Only their actual stat state/flags justify ignoring it.
    """
    lines = output.splitlines()
    complete = re.fullmatch(r"COMPLETE ([0-9]+)", lines[-1]) if lines else None
    if not complete:
        raise RuntimeError("Cannot enumerate the complete existing daemon process list")
    seen = set()
    result = []
    for line in lines[:-1]:
        match = re.fullmatch(r"(DAEMON|NOEXE) ([1-9][0-9]*)(?: (.*))?", line)
        if not match or int(match[2]) in seen:
            raise RuntimeError("Cannot enumerate existing daemon processes")
        pid = int(match[2])
        seen.add(pid)
        if match[1] == "DAEMON":
            if match[3] is not None:
                raise RuntimeError("Unexpected daemon executable scan record")
            result.append(pid)
            continue
        observed_pid, state, _ = proc_stat(match[3] or "")
        fields = (match[3] or "").rpartition(") ")[2].split()
        if observed_pid != pid or not re.fullmatch(r"[0-9]+", fields[6]):
            raise RuntimeError("Cannot verify a process without a readable executable")
        if state not in ("Z", "X") and not (int(fields[6]) & PF_KTHREAD):
            raise RuntimeError(f"Live user process {pid} has an unknown executable; preserve it")
    if int(complete[1]) < len(seen):
        raise RuntimeError("Incomplete existing daemon process scan count")
    return result


def require_regular(info: FileInfo | None, path: str, *, uid: int = 0,
                    private: bool = True) -> FileInfo:
    if info is None or not stat.S_ISREG(info.mode) or info.uid != uid or info.links != 1:
        raise RuntimeError(f"Refuse non-regular, linked or unowned file: {path}")
    if private and (info.gid != 0 or stat.S_IMODE(info.mode) & 0o077):
        raise RuntimeError(f"Refuse a non-private Root file: {path}")
    return info


def require_directory(info: FileInfo | None, path: str, *, uid: int = 0,
                      private: bool = True) -> FileInfo:
    if info is None or not stat.S_ISDIR(info.mode) or info.uid != uid:
        raise RuntimeError(f"Refuse an aliased, non-directory or unowned directory: {path}")
    if private and (info.gid != uid or stat.S_IMODE(info.mode) != 0o700):
        raise RuntimeError(f"Refuse a non-private deployment directory: {path}")
    return info


def require_system_data(info: FileInfo | None) -> FileInfo:
    # The actual Android 16 baseline owns /data as system:system (1000:1000,
    # 0771). Only this fixed system ancestor also accepts UID/GID 1000. The
    # three /data/adb layers and all Root staging remain strictly Root/0700.
    if info is None or not stat.S_ISDIR(info.mode) or info.uid not in (0, 1000) or \
            info.gid not in (0, 1000) or stat.S_IMODE(info.mode) & 0o002:
        raise RuntimeError("Refuse an aliased, untrusted or world-writable /data system ancestor")
    return info


def same_object(first: FileInfo, second: FileInfo | None) -> bool:
    return second is not None and (first.device, first.inode, first.uid, first.gid, first.mode,
                                   first.links) == (second.device, second.inode,
                                                     second.uid, second.gid, second.mode, second.links)


def expected_process(process: ProcessInfo | None, reference: ProcessRef | None,
                     binary_hash: str, argv: tuple[str, ...]) -> bool:
    return (process is not None and process.state not in ("Z", "X") and
            (reference is None or process.reference == reference) and
            process.executable == argv[0] and process.argv == argv and
            process.uids == (0, 0, 0, 0) and process.executable_sha256 == binary_hash)


class Device:
    """Small injectable device boundary; tests replace this without invoking ADB."""

    def __init__(self, adb: Path, transport: int):
        self.adb = adb
        self.transport = transport

    def run(self, *parts: str, timeout: int = 45) -> str:
        result = subprocess.run([str(self.adb), "-t", str(self.transport), *parts],
                                capture_output=True, timeout=timeout)
        output = result.stdout.decode("utf-8", errors="replace").strip()
        error = result.stderr.decode("utf-8", errors="replace").strip()
        if result.returncode:
            raise RuntimeError(f"ADB action failed ({result.returncode}): {error or output}")
        return output

    def shell(self, command: str, *, root: bool = True) -> str:
        return self.run("shell", "su -c " + shlex.quote(command) if root else command)

    def package_uid(self) -> int:
        return parse_package_uid(self.shell("pm list packages -U --user 0", root=False))

    def file_info(self, path: str) -> FileInfo | None:
        quoted = shlex.quote(path)
        output = self.shell(f"set -eu; if test -L {quoted} || test -e {quoted}; then "
                            f"stat -c '%u %g %f %h %s %d %i' {quoted}; "
                            "else printf 'ABSENT\\n'; fi")
        if output == "ABSENT":
            return None
        fields = output.split()
        if len(fields) != 7:
            raise RuntimeError(f"Cannot inspect file without following aliases: {path}")
        return FileInfo(int(fields[0]), int(fields[1]), int(fields[2], 16),
                        *(int(value) for value in fields[3:]))

    def read_bytes(self, path: str) -> bytes:
        output = self.shell("od -An -v -tx1 " + shlex.quote(path))
        try:
            return bytes.fromhex(output)
        except ValueError as error:
            raise RuntimeError(f"Cannot decode device file: {path}") from error

    def read_text(self, path: str) -> str:
        return self.read_bytes(path).decode("utf-8", errors="strict")

    def sha256(self, path: str) -> str:
        output = self.shell("sha256sum " + shlex.quote(path))
        match = re.fullmatch(r"([0-9a-f]{64})\s+.+", output)
        if not match:
            raise RuntimeError(f"Cannot verify device SHA256: {path}")
        return match.group(1)

    def mkdir(self, path: str, *, root: bool = True) -> None:
        # mkdir is intentionally exclusive. No existing directory is chmodded.
        self.shell("set -eu; umask 077; mkdir " + shlex.quote(path), root=root)

    def push(self, source: Path, destination: str) -> None:
        self.run("push", str(source), destination)

    def copy_stage(self, public: str, public_info: FileInfo, private: str) -> None:
        # cd fixes the source directory inode; -P copies a symlink as a symlink.
        # The copied files are checked before chmod, hashing or execution.
        self.shell("set -eu; umask 077; cd " + shlex.quote(public) + "; "
                   "test \"$(pwd -P)\" = " + shlex.quote(public) + "; "
                   f"test \"$(stat -c '%d %i' .)\" = '{public_info.device} {public_info.inode}'; "
                   "cp -P daemon " + shlex.quote(private + "/daemon") + "; "
                   "cp -P config.json " + shlex.quote(private + "/config.json"))

    def private_mode(self, path: str, mode: int) -> None:
        self.shell("set -eu; chown 0:0 " + shlex.quote(path) + "; chmod " +
                   format(mode, "o") + " " + shlex.quote(path))

    def rename(self, source: str, destination: str) -> None:
        self.shell("set -eu; test ! -e " + shlex.quote(destination) + "; test ! -L " +
                   shlex.quote(destination) + "; mv " + shlex.quote(source) + " " +
                   shlex.quote(destination))

    def unlink(self, path: str) -> None:
        self.shell("rm -- " + shlex.quote(path))

    def rmdir(self, path: str, *, root: bool = True) -> None:
        self.shell("rmdir -- " + shlex.quote(path), root=root)

    def create_file(self, path: str, data: bytes = b"") -> None:
        # Only fixed numeric PID data or an empty log is written here.
        text = data.decode("ascii")
        self.shell("set -eu; umask 077; set -C; printf '%s' " + shlex.quote(text) +
                   " >" + shlex.quote(path))

    def check(self, binary: str, config: str) -> str:
        return self.shell(shlex.quote(binary) + " -config " + shlex.quote(config) + " -check")

    def process_info(self, pid: int) -> ProcessInfo | None:
        path = f"/proc/{pid}"
        if self.file_info(path + "/stat") is None:
            return None
        before = proc_stat(self.read_text(path + "/stat"))
        if before[0] != pid or before[1] in ("Z", "X"):
            return None
        boot = self.read_text("/proc/sys/kernel/random/boot_id").strip()
        status = self.read_text(path + "/status")
        match = re.search(r"^Uid:\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s*$", status, re.M)
        if not match or not re.fullmatch(r"[0-9a-f-]{36}", boot):
            raise RuntimeError("Cannot verify process UID or boot identity")
        executable = self.shell("readlink " + shlex.quote(path + "/exe"))
        command = self.read_bytes(path + "/cmdline")
        if not command.endswith(b"\0"):
            raise RuntimeError("Process argv is incomplete")
        argv = tuple(item.decode("utf-8", errors="strict") for item in command[:-1].split(b"\0"))
        binary_hash = self.sha256(path + "/exe")
        context = self.read_text(path + "/attr/current").strip().rstrip("\0")
        after = proc_stat(self.read_text(path + "/stat"))
        if before[0] != after[0] or before[2] != after[2] or after[1] in ("Z", "X"):
            raise RuntimeError("Process identity changed during inspection")
        return ProcessInfo(ProcessRef(pid, before[2], boot), executable, argv,
                           tuple(int(item) for item in match.groups()), binary_hash,
                           after[1], context)

    def daemon_processes(self, binary: str) -> list[int]:
        result = self.shell("set -eu; n=0; for d in /proc/[0-9]*; do "
                            # Android exposes auxiliary proc directories such as
                            # /proc/8350_reg.  They match the shell glob but are
                            # not numeric PIDs; skip them before inspecting exe.
                            "case \"${d##*/}\" in ''|*[!0-9]*) continue;; esac; "
                            "if ! test -d \"$d\"; then continue; fi; n=$((n + 1)); "
                            "if e=$(readlink \"$d/exe\" 2>/dev/null) && test -n \"$e\"; then "
                            "if test \"$e\" = " + shlex.quote(binary) + " || test \"$e\" = " +
                            shlex.quote(binary + " (deleted)") + "; then "
                            "printf 'DAEMON %s\\n' \"${d##*/}\"; fi; "
                            "else if ! test -d \"$d\"; then continue; fi; "
                            "if s=$(cat \"$d/stat\" 2>/dev/null); then "
                            "printf 'NOEXE %s %s\\n' \"${d##*/}\" \"$s\"; "
                            "else test ! -d \"$d\" || { "
                            "printf 'Cannot inspect live process executable\\n' >&2; exit 1; }; "
                            "fi; fi; done; "
                            "printf 'COMPLETE %s\\n' \"$n\"")
        return parse_daemon_scan(result)

    def socket_inodes(self, name: str) -> list[str]:
        result = []
        for line in self.read_text("/proc/net/unix").splitlines()[1:]:
            fields = line.split(maxsplit=7)
            if len(fields) == 8 and fields[7] == name:
                if fields[4] != "0005" or fields[3] != "00010000" or not fields[6].isdigit():
                    raise RuntimeError("Unexpected socket type or listener state")
                result.append(fields[6])
        return result

    def socket_owned(self, pid: int, name: str) -> bool:
        inodes = self.socket_inodes(name)
        if len(inodes) != 1:
            return False
        links = self.shell(f"set -eu; for f in /proc/{pid}/fd/[0-9]*; do "
                           "if test -L \"$f\"; then readlink \"$f\" || "
                           "{ test ! -e \"$f\" || exit 1; }; fi; done").splitlines()
        return "socket:[" + inodes[0] + "]" in links

    def log_tail(self, path: str) -> str:
        return self.shell("tail -n 64 " + shlex.quote(path))

    def launch(self, binary: str, config: str, log: str, marker: str) -> ProcessRef:
        self.shell("set -eu; umask 077; set -C; boot=$(cat /proc/sys/kernel/random/boot_id); "
                   "nohup " + shlex.quote(binary) + " -config " + shlex.quote(config) +
                   " >>" + shlex.quote(log) + " 2>&1 </dev/null & p=$!; "
                   "{ printf '%s\\n%s\\n' \"$p\" \"$boot\"; cat /proc/\"$p\"/stat; } >" +
                   shlex.quote(marker))
        return self.read_launch_reference(marker)

    def read_launch_reference(self, marker: str) -> ProcessRef:
        require_regular(self.file_info(marker), marker)
        lines = self.read_text(marker).splitlines()
        if len(lines) != 3 or not re.fullmatch(r"[1-9][0-9]*", lines[0]) or \
                not re.fullmatch(r"[0-9a-f-]{36}", lines[1]):
            raise RuntimeError("Child launch marker is incomplete; preserve uncertain state")
        pid, _, ticks = proc_stat(lines[2])
        if pid != int(lines[0]):
            raise RuntimeError("Child launch marker PID differs")
        return ProcessRef(pid, ticks, lines[1])

    def terminate_owned(self, reference: ProcessRef, binary_hash: str,
                        argv: tuple[str, ...]) -> None:
        process = self.process_info(reference.pid)
        if process is None:
            return
        if not expected_process(process, reference, binary_hash, argv):
            raise RuntimeError("Refuse signalling a reused PID or unknown process")
        command_hex = ("\0".join(argv) + "\0").encode().hex()
        pid = reference.pid
        # Recheck immediately before TERM in the same Root shell. This reduces
        # the numeric-PID race; it is not an atomic pidfd identity guarantee.
        self.shell("set -eu; p=" + str(pid) + "; "
                   "test \"$(cat /proc/sys/kernel/random/boot_id)\" = " + shlex.quote(reference.boot_id) + "; "
                   "test \"$(readlink /proc/$p/exe)\" = " + shlex.quote(argv[0]) + "; "
                   "test \"$(od -An -v -tx1 /proc/$p/cmdline | tr -d ' \\n')\" = " +
                   shlex.quote(command_hex) + "; "
                   "test \"$(awk '/^Uid:/ {print $2, $3, $4, $5}' /proc/$p/status)\" = '0 0 0 0'; "
                   "test \"$(sha256sum /proc/$p/exe | cut -d ' ' -f 1)\" = " + shlex.quote(binary_hash) + "; "
                   "s=$(cat /proc/$p/stat); set -- ${s##*) }; shift 19; "
                   "test \"$1\" = " + str(reference.start_ticks) + "; kill -TERM \"$p\"")
        for _ in range(20):
            remaining = self.process_info(pid)
            if remaining is None:
                return
            if remaining.reference != reference:
                # The original child exited; a reused PID must be left alone.
                return
            time.sleep(0.1)
        raise RuntimeError("Owned child did not exit after TERM; preserve its files")


class DeploymentFailure(RuntimeError):
    def __init__(self, message: str, record: dict):
        super().__init__(message)
        self.record = record


class BrokerDeployment:
    def __init__(self, device: Device, *, nonce: str | None = None, pause=time.sleep,
                 reuse_only: bool = False):
        self.device = device
        self.reuse_only = reuse_only
        self.nonce = nonce or secrets.token_hex(12)
        if not re.fullmatch(r"[0-9a-f]{24}", self.nonce):
            raise ValueError("Deployment nonce must be 24 lowercase hexadecimal characters")
        self.pause = pause

    def deploy(self, binary: Path, config_path: Path, *, prior_record: dict | None = None) -> dict:
        device = self.device
        record = dict(prior_record or {})
        for key in ("daemonPid", "processIdentity", "startedChildIdentity", "ownedChildStopped",
                    "uncertainChildPreserved", "privateStagingDirectory", "newDeploymentFiles",
                    "preservedBackups", "error"):
            record.pop(key, None)
        record.update({"schemaVersion": 2, "recordedAt": datetime.now(timezone.utc).isoformat(),
                       "package": PACKAGE, "deployed": False, "reused": False,
                       "cleanupErrors": [], "rollbackPerformed": False,
                       "cloneUidResourceAccessTested": False, "originalGameResourceIoTested": False})
        public = "/data/local/tmp/seraph-resource-stage-" + self.nonce
        private = REMOTE_ROOT + "/.deploy-" + self.nonce
        new_directories: dict[str, FileInfo] = {}
        public_files: dict[str, FileInfo] = {}
        private_files: dict[str, FileInfo] = {}
        installed: dict[str, FileInfo] = {}
        backups: dict[str, FileInfo] = {}
        private_info = None
        public_info = None
        launch_attempted = False
        reference = None
        binary_hash = digest(binary)
        argv = (REMOTE_ROOT + "/daemon", "-config", REMOTE_ROOT + "/config.json")

        def remove_checked(path: str, info: FileInfo) -> None:
            actual = device.file_info(path)
            if actual is None:
                return
            if not same_object(info, actual):
                raise RuntimeError("Preserve an object changed since this invocation: " + path)
            device.unlink(path)

        def clean_stage() -> None:
            if private_info is not None:
                require_directory(device.file_info(private), private)
                if not same_object(private_info, device.file_info(private)):
                    raise RuntimeError("Private staging directory identity changed")
                for name in ("daemon", "config.json", "launched.snapshot", *["old-" + n for n in MANAGED_FILES]):
                    path = private + "/" + name
                    info = device.file_info(path)
                    if info is not None:
                        expected = private_files.get(name)
                        if expected is None:
                            raise RuntimeError("Preserve an unrecorded staging object: " + path)
                        remove_checked(path, expected)
                device.rmdir(private)
            if public_info is not None:
                if not same_object(public_info, device.file_info(public)):
                    raise RuntimeError("Public staging directory identity changed")
                for path, info in public_files.items():
                    remove_checked(path, info)
                device.rmdir(public, root=False)

        try:
            uid = device.package_uid()
            if device.shell("id -u") != "0":
                raise RuntimeError("Root broker deployment requires verified UID 0")
            shell_uid = int(device.shell("id -u", root=False))
            if shell_uid <= 0:
                raise RuntimeError("Public upload staging requires a non-Root ADB shell UID")
            config = config_for(uid)
            config_bytes = (json.dumps(config, indent=2) + "\n").encode("utf-8")
            config_path.write_bytes(config_bytes)  # Deterministic LF, including on Windows.
            config_hash = hashlib.sha256(config_bytes).hexdigest()
            record.update({"allowedUid": uid, "daemonSha256": binary_hash,
                           "configSha256": config_hash, "socketName": config["socket_name"],
                           "deviceSelinux": device.shell("getenforce", root=False)})

            require_system_data(device.file_info("/data"))
            require_directory(device.file_info("/data/adb"), "/data/adb")
            for path in ("/data/adb/seraph", REMOTE_ROOT):
                info = device.file_info(path)
                if info is None:
                    if self.reuse_only:
                        raise RuntimeError("Reuse-only verification requires existing deployment directories")
                    device.mkdir(path)
                    info = device.file_info(path)
                    new_directories[path] = require_directory(info, path)
                else:
                    require_directory(info, path)
            existing = {}
            for name in MANAGED_FILES:
                path = REMOTE_ROOT + "/" + name
                info = device.file_info(path)
                if info is not None:
                    existing[name] = require_regular(info, path)
            pid = None
            if "daemon.pid" in existing:
                pid_text = device.read_text(REMOTE_ROOT + "/daemon.pid").strip()
                if not re.fullmatch(r"[1-9][0-9]*", pid_text):
                    raise RuntimeError("Existing resource broker PID file is invalid")
                pid = int(pid_text)
            process = device.process_info(pid) if pid is not None else None
            if process is not None:
                if set(existing) != set(MANAGED_FILES) or \
                        device.sha256(argv[0]) != binary_hash or \
                        json.loads(device.read_text(argv[2])) != config or \
                        not expected_process(process, None, binary_hash, argv):
                    raise RuntimeError("Preserve the existing live broker; its identity or configuration differs")
                log = device.log_tail(REMOTE_ROOT + "/daemon.log")
                if not device.socket_owned(process.reference.pid, config["socket_name"]) or \
                        f"socket={config['socket_name']} allowed_uid={uid}" not in log or \
                        not expected_process(device.process_info(pid), process.reference, binary_hash, argv):
                    raise RuntimeError("Existing broker health is not established; no replacement or signal")
                record.update({"deployed": True, "reused": True, "daemonPid": pid,
                               "processIdentity": asdict(process), "bootId": process.reference.boot_id,
                               "configSha256": device.sha256(argv[2]), "configSemanticMatch": True,
                               "processAndFileStatus": asdict(process), "log": log,
                               "checkOutput": record.get("checkOutput", "Reused verified live broker")})
                return record
            if self.reuse_only:
                raise RuntimeError("Reuse-only verification requires an identified healthy live broker")
            if device.daemon_processes(argv[0]) or device.socket_inodes(config["socket_name"]):
                raise RuntimeError("An unrecorded daemon or socket exists; preserve it without replacement")

            device.mkdir(public, root=False)
            public_info = require_directory(device.file_info(public), public, uid=shell_uid)
            device.push(binary, public + "/daemon")
            public_files[public + "/daemon"] = require_regular(
                device.file_info(public + "/daemon"), public + "/daemon", uid=shell_uid, private=False)
            device.push(config_path, public + "/config.json")
            public_files[public + "/config.json"] = require_regular(
                device.file_info(public + "/config.json"), public + "/config.json", uid=shell_uid, private=False)
            device.mkdir(private)
            private_info = require_directory(device.file_info(private), private)
            record["privateStagingDirectory"] = private
            device.copy_stage(public, public_info, private)
            for name in ("daemon", "config.json"):
                info = device.file_info(private + "/" + name)
                if info is not None:
                    private_files[name] = info
            for name, mode in (("daemon", 0o700), ("config.json", 0o600)):
                path = private + "/" + name
                require_regular(device.file_info(path), path, private=False)
                device.private_mode(path, mode)
                private_files[name] = require_regular(device.file_info(path), path)
            if device.sha256(private + "/daemon") != binary_hash or \
                    device.sha256(private + "/config.json") != config_hash:
                raise RuntimeError("Uploaded binary or configuration SHA256 differs")
            if json.loads(device.read_text(private + "/config.json")) != config:
                raise RuntimeError("Uploaded broker configuration differs")
            record["checkOutput"] = device.check(private + "/daemon", private + "/config.json")
            # Uploaded inputs are no longer needed after the private copies have
            # passed hash and -check. Clean them before any child can be started.
            for path, info in public_files.items():
                remove_checked(path, info)
            device.rmdir(public, root=False)
            public_info = None
            # Repeat the no-live-instance check immediately before moving files.
            if (pid is not None and device.process_info(pid) is not None) or \
                    device.daemon_processes(argv[0]) or device.socket_inodes(config["socket_name"]):
                raise RuntimeError("A daemon appeared during staging; preserve the existing instance")
            for name, info in existing.items():
                source = REMOTE_ROOT + "/" + name
                if not same_object(info, device.file_info(source)):
                    raise RuntimeError("Existing deployment file changed during staging: " + source)
            for name, info in existing.items():
                device.rename(REMOTE_ROOT + "/" + name, private + "/old-" + name)
                backups[name] = info
                private_files["old-" + name] = info
            for name in ("daemon", "config.json"):
                device.rename(private + "/" + name, REMOTE_ROOT + "/" + name)
                installed[name] = require_regular(device.file_info(REMOTE_ROOT + "/" + name), name)
            device.create_file(REMOTE_ROOT + "/daemon.log")
            installed["daemon.log"] = require_regular(device.file_info(REMOTE_ROOT + "/daemon.log"), "daemon.log")
            launch_attempted = True
            reference = device.launch(argv[0], argv[2], REMOTE_ROOT + "/daemon.log", private + "/launched.snapshot")
            private_files["launched.snapshot"] = require_regular(
                device.file_info(private + "/launched.snapshot"), private + "/launched.snapshot")
            record["startedChildIdentity"] = asdict(reference)
            device.create_file(REMOTE_ROOT + "/daemon.pid", (str(reference.pid) + "\n").encode("ascii"))
            installed["daemon.pid"] = require_regular(device.file_info(REMOTE_ROOT + "/daemon.pid"), "daemon.pid")
            self.pause(1)
            process = device.process_info(reference.pid)
            log = device.log_tail(REMOTE_ROOT + "/daemon.log")
            if not expected_process(process, reference, binary_hash, argv) or \
                    not device.socket_owned(reference.pid, config["socket_name"]) or \
                    f"socket={config['socket_name']} allowed_uid={uid}" not in log or \
                    not expected_process(device.process_info(reference.pid), reference, binary_hash, argv):
                raise RuntimeError("New broker identity or listening socket verification failed")
            record.update({"deployed": True, "daemonPid": reference.pid,
                           "processIdentity": asdict(process), "bootId": reference.boot_id,
                           "configSemanticMatch": True, "processAndFileStatus": asdict(process), "log": log})
            try:
                clean_stage()
                record["privateStagingDirectory"] = None
            except Exception as cleanup_error:
                # A healthy deployment is retained if staging cleanup alone fails.
                record["cleanupErrors"].append(str(cleanup_error))
            return record
        except Exception as error:
            record["error"] = str(error)
            record["newDeploymentFiles"] = {name: asdict(info) for name, info in installed.items()}
            record["preservedBackups"] = {private + "/old-" + name: asdict(info)
                                          for name, info in backups.items()}
            safe_to_restore = not launch_attempted
            if launch_attempted:
                try:
                    if reference is None:
                        reference = device.read_launch_reference(private + "/launched.snapshot")
                    private_files["launched.snapshot"] = require_regular(
                        device.file_info(private + "/launched.snapshot"), private + "/launched.snapshot")
                    record["startedChildIdentity"] = asdict(reference)
                    process = device.process_info(reference.pid)
                    if process is not None:
                        if not expected_process(process, reference, binary_hash, argv):
                            raise RuntimeError("Preserve a reused PID or unknown process; no signal was sent")
                        device.terminate_owned(reference, binary_hash, argv)
                        record["ownedChildStopped"] = True
                    safe_to_restore = True
                except Exception as stop_error:
                    record["cleanupErrors"].append(str(stop_error))
                    record["uncertainChildPreserved"] = True
            if safe_to_restore:
                try:
                    # Validate all objects before deleting any new deployed file.
                    for name, info in installed.items():
                        actual = device.file_info(REMOTE_ROOT + "/" + name)
                        if actual is not None and not same_object(info, actual):
                            raise RuntimeError("Preserve a changed installed file: " + name)
                    for name, info in backups.items():
                        if not same_object(info, device.file_info(private + "/old-" + name)):
                            raise RuntimeError("Preserve a changed backup file: " + name)
                    for name, info in reversed(list(installed.items())):
                        remove_checked(REMOTE_ROOT + "/" + name, info)
                    for name in backups:
                        device.rename(private + "/old-" + name, REMOTE_ROOT + "/" + name)
                    record["rollbackPerformed"] = bool(installed or backups)
                    clean_stage()
                    record["privateStagingDirectory"] = None
                    for path, info in reversed(list(new_directories.items())):
                        if same_object(info, device.file_info(path)):
                            device.rmdir(path)
                except Exception as cleanup_error:
                    record["cleanupErrors"].append(str(cleanup_error))
            raise DeploymentFailure(str(error), record) from error


def write_record(path: Path, record: dict) -> None:
    temporary = path.with_name(path.name + ".tmp-" + secrets.token_hex(6))
    temporary.write_bytes((json.dumps(record, indent=2) + "\n").encode("utf-8"))
    temporary.replace(path)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--adb", required=True, type=Path)
    parser.add_argument("--transport", required=True, type=int)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--reuse-only", action="store_true",
                        help="Verify/reuse an existing healthy instance; refuse any device mutation")
    args = parser.parse_args()
    if args.transport < 1:
        raise ValueError("Use an actual positive transport ID")
    args.output.mkdir(parents=True, exist_ok=True)
    record_path = args.output / "broker-deployment.json"
    prior = json.loads(record_path.read_text(encoding="utf-8")) if record_path.exists() else None
    deployment = BrokerDeployment(Device(args.adb, args.transport), reuse_only=args.reuse_only)
    try:
        record = deployment.deploy(args.binary, args.output / "resource-config.json", prior_record=prior)
    except DeploymentFailure as error:
        write_record(record_path, error.record)
        print(json.dumps(error.record, indent=2))
        raise SystemExit(1) from error
    write_record(record_path, record)
    print(json.dumps({"deployed": record["deployed"], "reused": record["reused"],
                      "allowedUid": record["allowedUid"], "daemonPid": record["daemonPid"],
                      "selinux": record["deviceSelinux"], "cleanupErrors": record["cleanupErrors"],
                      "cloneUidProbePending": True}, indent=2))


if __name__ == "__main__":
    main()
