"""Copy only public game caches into the coexistence app, with full verification.

The source app must be stopped. A dedicated clone-owned staging directory keeps
an interrupted copy separate from usable resources. Existing clone caches are
retained in a backup directory when the verified staged trees are committed.
Account databases, preferences, and the source app's private files are excluded.
"""
import argparse
import datetime
import hashlib
import json
import os
import pathlib
import re
import shlex
import stat
import subprocess
import time

SOURCE_PACKAGE = "com.heavenburnsred"
CLONE_PACKAGE = "com.heavenburnsred.seraph"
SOURCE_ROOT = "/storage/emulated/0/Android/data/" + SOURCE_PACKAGE + "/files"
CLONE_ROOT = "/storage/emulated/0/Android/data/" + CLONE_PACKAGE + "/files"
GROUPS = ("UnityCache", "Sound", "com.unity.addressables")
RESOURCE_PATH = re.compile(
    r"(?:UnityCache/Shared/(?:__info|[a-f0-9]{32}/[a-f0-9]{32}/__(?:data|info))"
    r"|Sound/[A-F0-9]{32}"
    r"|com\.unity\.addressables/catalog_[a-z0-9_]+\.(?:bin|hash))\Z"
)


def resource_path(value):
    if not RESOURCE_PATH.fullmatch(value):
        raise ValueError("Path is outside the public resource allowlist: " + value)
    return value


def parse_inventory(raw, root=None):
    entries = {}
    for line in raw.decode("utf-8", errors="strict").splitlines():
        fields = line.split("|", 3)
        if len(fields) == 3:
            name, size, modified = fields
            mode = "81a4"
        else:
            mode, size, modified, name = fields
        if root is not None:
            prefix = root.rstrip("/") + "/"
            if not name.startswith(prefix):
                raise ValueError("Inventory path escaped the checked resource root")
            name = name[len(prefix):]
        name = resource_path(name)
        if name in entries or not stat.S_ISREG(int(mode, 16)) or int(size) < 0:
            raise ValueError("Invalid, duplicate, or nonregular resource entry")
        entries[name] = {"size": int(size), "mtimeUnix": int(modified)}
    return entries


def canonical_inventory(entries):
    return "".join(
        f"{name}|{value['size']}|{value['mtimeUnix']}\n"
        for name, value in sorted(entries.items())
    ).encode("utf-8")


def parse_hashes(raw):
    entries = {}
    for line in raw.decode("utf-8", errors="strict").splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  (.+)", line)
        if not match:
            raise ValueError("Invalid checksum record")
        name = resource_path(match[2])
        if name in entries:
            raise ValueError("Duplicate checksum path")
        entries[name] = match[1]
    return entries


def save_json(path, value):
    path.write_text(json.dumps(value, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


def host_adb_alive(pid):
    if not isinstance(pid, int) or pid <= 0:
        return False
    try:
        result = subprocess.run(["tasklist", "/FI", f"PID eq {pid}", "/FO", "CSV", "/NH"],
                                capture_output=True, timeout=8)
        if result.returncode:
            return False
        rows = [line.strip('"').split('","') for line in result.stdout.decode(errors="replace").splitlines()]
        return any(len(row) >= 2 and row[0].lower() == "adb.exe" and row[1] == str(pid) for row in rows)
    except (OSError, subprocess.TimeoutExpired):
        return False


class Device:
    def __init__(self, adb, serial):
        self.base = [str(adb), "-s", serial]

    def call(self, *arguments, timeout=45, data=None):
        if data is not None and arguments and arguments[0] == "exec-out":
            arguments = ("exec-in", *arguments[1:])
        result = subprocess.run(self.base + list(arguments), input=data,
                                capture_output=True, timeout=timeout)
        if result.returncode:
            raise RuntimeError("ADB command failed: " + result.stderr.decode(errors="replace")[:1500])
        return result.stdout

    def root(self, command, **kwargs):
        return self.call("exec-out", "su -c " + shlex.quote(command), **kwargs)

    def start_copy(self, stage):
        command = "sh " + shlex.quote(stage + "/job.sh")
        process = subprocess.Popen(
            self.base + ["exec-out", "su -c " + shlex.quote(command)],
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            creationflags=subprocess.CREATE_NO_WINDOW if os.name == "nt" else 0,
        )
        return process

    def read_copy_status(self, stage):
        status = shlex.quote(stage + "/job.status")
        return self.root("if [ -f " + status + " ]; then cat " + status + "; else echo missing; fi").decode().strip()

    def copy_script_running(self, stage):
        marker = stage + "/job.sh"
        result = self.root("ps -A -o PID,ARGS | grep -F " + shlex.quote(marker) + " || true").decode()
        for line in result.splitlines():
            if "sh -c" in line or "grep -F" in line or "grep -v" in line:
                continue
            if re.search(r"\bsh\s+" + re.escape(marker) + r"\s*$", line):
                return True
        return False

    def stopped(self):
        source = subprocess.run(self.base + ["shell", "pidof", SOURCE_PACKAGE],
                                capture_output=True, timeout=15)
        if source.stdout.strip() or source.returncode not in (0, 1):
            raise RuntimeError("The source app is running or its state is unknown; it was not stopped")
        self.call("shell", "am", "force-stop", CLONE_PACKAGE, timeout=20)

    def inventory(self, root, output):
        command = "set -eu; cd " + shlex.quote(root) + "; "
        present = self.root(command + "for group in UnityCache Sound com.unity.addressables; do "
                            "if [ -e \"$group\" ]; then echo \"$group\"; fi; done").decode().splitlines()
        if any(group not in GROUPS for group in present):
            raise ValueError("Unexpected resource group")
        if not present:
            output.write_bytes(b"")
            return {}
        groups = " ".join(shlex.quote(group) for group in present)
        rejected = self.root(command + "find " + groups + " ! -type d ! -type f -print")
        if rejected.strip():
            raise ValueError("Resource tree contains symlinks or special files")
        paths = self.root(command + "find " + groups + " -type f -print", timeout=180)
        names = paths.decode("utf-8", errors="strict").splitlines()
        if len(names) != len(set(names)):
            raise ValueError("Duplicate inventory paths")
        for name in names:
            resource_path(name)
        if not names:
            raise ValueError("A resource inventory is empty")
        raw = self.root(command + "find " + groups + " -type f -print | xargs -n 200 stat -c " +
                        shlex.quote("%f|%s|%Y|%n"), timeout=300)
        entries = parse_inventory(raw)
        if set(entries) != set(names):
            raise ValueError("The device did not stat every resource file")
        output.write_bytes(canonical_inventory(entries))
        return entries

    def hashes(self, root, output):
        command = "set -eu; cd " + shlex.quote(root) + "; find UnityCache Sound com.unity.addressables "
        raw = self.root(command + "-type f -print | xargs -n 128 sha256sum", timeout=2400)
        entries = parse_hashes(raw)
        output.write_bytes("".join(f"{digest}  {name}\n" for name, digest in sorted(entries.items())).encode())
        return entries


def package_identity(device, package):
    raw = device.call("shell", "cmd", "package", "list", "packages", "-U", package).decode()
    match = re.search(r"^package:" + re.escape(package) + r" uid:(\d+)\s*$", raw, re.M)
    if not match:
        raise ValueError("Missing exact installed package identity")
    uid = int(match[1])
    if uid < 10000:
        raise ValueError("Expected an ordinary application UID")
    return uid


def stage_script(stage, uid):
    lines = ["#!/system/bin/sh", "set -eu", "umask 077",
             "stage=" + shlex.quote(stage), "source=" + shlex.quote(SOURCE_ROOT),
             "trap 'echo failed > \"$stage/job.status\"' EXIT", "echo copying > \"$stage/job.status\""]
    for group in GROUPS:
        lines.append("cp -R -P --preserve=timestamps \"$source/" + group + "\" \"$stage/\"")
    for group in GROUPS:
        lines.append("chown -R " + str(uid) + ":" + str(uid) + " \"$stage/" + group + "\"")
        lines.append("chmod -R u+rwX,go-rwx \"$stage/" + group + "\"")
    lines += ["sync", "echo ready > \"$stage/job.status\"", "trap - EXIT"]
    return "\n".join(lines) + "\n"


def commit_script(stage, backup):
    # All moves use these fixed clone-owned absolute roots and fixed group names.
    for value in (stage, backup):
        if not re.fullmatch(re.escape(CLONE_ROOT) + r"/\.seraph-resource-(?:stage|backup)-\d{8}T\d{12}Z", value):
            raise ValueError("Commit path escaped the exact clone root")
    lines = ["set -eu", "stage=" + shlex.quote(stage), "backup=" + shlex.quote(backup),
             "target=" + shlex.quote(CLONE_ROOT), "mkdir \"$backup\"",
             "rollback() {",
             " for group in UnityCache Sound com.unity.addressables; do",
             "  if [ -f \"$backup/$group.new\" ] && [ -e \"$target/$group\" ]; then mv \"$target/$group\" \"$stage/$group\"; fi",
             "  if [ -d \"$backup/$group\" ]; then mv \"$backup/$group\" \"$target/$group\"; fi",
             " done", "}", "trap rollback EXIT",
             "for group in UnityCache Sound com.unity.addressables; do",
             " test -d \"$stage/$group\" && test ! -L \"$stage/$group\"",
             " if [ -e \"$target/$group\" ]; then",
             "  test -d \"$target/$group\" && test ! -L \"$target/$group\"",
             "  mv \"$target/$group\" \"$backup/$group\"",
             " fi",
             " touch \"$backup/$group.new\"",
             " mv \"$stage/$group\" \"$target/$group\"",
             "done", "sync", "trap - EXIT"]
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--adb", required=True, type=pathlib.Path)
    parser.add_argument("--serial", required=True)
    parser.add_argument("--output", required=True, type=pathlib.Path)
    parser.add_argument("--resume", action="store_true")
    args = parser.parse_args()
    if not args.output.is_absolute() or not args.adb.is_file():
        raise ValueError("Use explicit absolute output and existing ADB paths")
    device = Device(args.adb, args.serial)
    device.stopped()
    source_uid = package_identity(device, SOURCE_PACKAGE)
    clone_uid = package_identity(device, CLONE_PACKAGE)
    if source_uid == clone_uid:
        raise ValueError("Source and clone share a UID")
    for root in (SOURCE_ROOT, CLONE_ROOT):
        observed = device.root("readlink -f " + shlex.quote(root)).decode().strip()
        if observed != root:
            raise ValueError("Unexpected storage root resolution")
    if args.resume:
        state = json.loads((args.output / "copy-state.json").read_text(encoding="utf-8"))
        if state["sourceUid"] != source_uid or state["cloneUid"] != clone_uid or state["serial"] != args.serial:
            raise ValueError("Resume identity changed")
        expected_stage = re.escape(CLONE_ROOT) + r"/\.seraph-resource-stage-\d{8}T\d{12}Z"
        expected_backup = re.escape(CLONE_ROOT) + r"/\.seraph-resource-backup-\d{8}T\d{12}Z"
        if not re.fullmatch(expected_stage, state["stage"]) or not re.fullmatch(expected_backup, state["backup"]):
            raise ValueError("Resume paths escaped the exact clone-owned resource directories")
        if state["phase"] == "committed":
            print(json.dumps(state), flush=True)
            return
        source_before = parse_inventory((args.output / "source-before.tsv").read_bytes())
        clone_before = parse_inventory((args.output / "clone-before.tsv").read_bytes())
        if state["phase"] == "preparing":
            stage = shlex.quote(state["stage"])
            script = stage_script(state["stage"], clone_uid).encode()
            (args.output / "device-copy.sh").write_bytes(script)
            device.root("cat > " + stage + "/job.sh", data=script)
            if device.root("cat " + stage + "/job.sh") != script:
                raise ValueError("Device copy script upload did not match its verified local bytes")
            state.update({"phase": "copying"})
            save_json(args.output / "copy-state.json", state)
        elif state["phase"] not in ("copying", "verifying"):
            raise ValueError("This copy phase cannot be resumed safely")
    else:
        args.output.mkdir(parents=True, exist_ok=False)
        stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")
        state = {"schemaVersion": 1, "kind": "seraph-clone-public-resource-copy", "serial": args.serial,
                 "sourceUid": source_uid, "cloneUid": clone_uid, "sourceRoot": SOURCE_ROOT,
                 "cloneRoot": CLONE_ROOT, "stage": CLONE_ROOT + "/.seraph-resource-stage-" + stamp,
                 "backup": CLONE_ROOT + "/.seraph-resource-backup-" + stamp, "phase": "preparing"}
        source_before = device.inventory(SOURCE_ROOT, args.output / "source-before.tsv")
        clone_before = device.inventory(CLONE_ROOT, args.output / "clone-before.tsv")
        if not source_before or not any(name.startswith("Sound/") for name in source_before):
            raise ValueError("Missing complete source resource trees")
        total = sum(entry["size"] for entry in source_before.values())
        available, block_size = map(int, device.root("stat -f -c '%a %S' " + shlex.quote(CLONE_ROOT)).split())
        if available * block_size < total + 2 * 1024 ** 3:
            raise ValueError("Insufficient storage for staged resources and margin")
        state.update({"resourceFiles": len(source_before), "resourceBytes": total,
                      "availableBytesBefore": available * block_size})
        save_json(args.output / "copy-state.json", state)
        stage = shlex.quote(state["stage"])
        device.root("umask 077; mkdir " + stage)
        script = stage_script(state["stage"], clone_uid).encode()
        (args.output / "device-copy.sh").write_bytes(script)
        device.root("cat > " + stage + "/job.sh", data=script)
        if device.root("cat " + stage + "/job.sh") != script:
            raise ValueError("Device copy script upload did not match its verified local bytes")
        state.update({"phase": "copying"})
        save_json(args.output / "copy-state.json", state)
    print(json.dumps({"phase": state["phase"], "resourceFiles": len(source_before),
                      "resourceBytes": state["resourceBytes"], "stage": state["stage"]}), flush=True)
    status = device.read_copy_status(state["stage"])
    copy_process = None
    remote_copy_running = status == "copying" and device.copy_script_running(state["stage"])
    if status in ("missing", "failed") or (status == "copying" and not remote_copy_running and
        copy_process is None and not host_adb_alive(state.get("jobHostPid"))):
        copy_process = device.start_copy(state["stage"])
        state.update({"jobHostPid": copy_process.pid, "copyStartedAtUtc": datetime.datetime.now(datetime.timezone.utc).isoformat()})
        save_json(args.output / "copy-state.json", state)
    while True:
        status = device.read_copy_status(state["stage"])
        if status == "ready":
            break
        if status == "failed":
            error = device.root("tail -n 12 " + shlex.quote(state["stage"] + "/job.log")).decode(errors="replace")
            raise RuntimeError("Device staging failed; existing resources are preserved: " + error)
        if status in ("missing", "") and (
            (copy_process is not None and copy_process.poll() is None) or
            host_adb_alive(state.get("jobHostPid")) or
            device.copy_script_running(state["stage"])
        ):
            time.sleep(2)
            continue
        if status != "copying":
            raise ValueError("Unexpected device copy status")
        if copy_process is None and not device.copy_script_running(state["stage"]) and not host_adb_alive(state.get("jobHostPid")):
            copy_process = device.start_copy(state["stage"])
            state.update({"jobHostPid": copy_process.pid,
                          "copyStartedAtUtc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
                          "copyResumeCount": state.get("copyResumeCount", 0) + 1})
            save_json(args.output / "copy-state.json", state)
        if copy_process is not None and copy_process.poll() is not None:
            state["lastCopyHostExitCode"] = copy_process.returncode
            save_json(args.output / "copy-state.json", state)
            copy_process = None
            if not device.copy_script_running(state["stage"]):
                raise RuntimeError("ADB copy stream exited before the device completed staging")
        stage = shlex.quote(state["stage"])
        progress = device.root("du -sk " + stage + "/UnityCache " + stage +
                               "/Sound " + stage + "/com.unity.addressables 2>/dev/null || true").decode()
        copied_kib = sum(int(match[1]) for match in re.finditer(r"(?m)^(\d+)\s", progress))
        print(json.dumps({"phase": "copying", "allocatedBytes": copied_kib * 1024}), flush=True)
        time.sleep(25)
    if copy_process is not None:
        if copy_process.wait(timeout=30) != 0:
            raise RuntimeError("ADB copy stream did not finish cleanly after staging")
    state["phase"] = "verifying"
    save_json(args.output / "copy-state.json", state)
    staged = device.inventory(state["stage"], args.output / "staged.tsv")
    if staged != source_before:
        raise ValueError("Staged file names, sizes, or modification times differ")
    print("Verifying every source resource SHA-256", flush=True)
    source_hashes = device.hashes(SOURCE_ROOT, args.output / "source.sha256")
    print("Verifying every staged resource SHA-256", flush=True)
    staged_hashes = device.hashes(state["stage"], args.output / "staged.sha256")
    source_after = device.inventory(SOURCE_ROOT, args.output / "source-after.tsv")
    if source_after != source_before or source_hashes.keys() != source_before.keys() or staged_hashes != source_hashes:
        raise ValueError("Source changed or staged content verification failed")
    device.stopped()
    current_clone = device.inventory(CLONE_ROOT, args.output / "clone-precommit.tsv")
    if current_clone != clone_before:
        raise ValueError("Clone resources changed during preparation; verified stage is preserved")
    script = commit_script(state["stage"], state["backup"])
    (args.output / "device-commit.sh").write_text(script, encoding="utf-8", newline="\n")
    state["phase"] = "committing"
    save_json(args.output / "copy-state.json", state)
    device.root(script, timeout=120)
    committed = device.inventory(CLONE_ROOT, args.output / "committed.tsv")
    if committed != source_before:
        raise ValueError("Committed resource inventory differs")
    state.update({"phase": "committed", "allResourceHashesMatch": True, "sourceMetadataUnchanged": True,
                  "accountDataCopied": False, "sourceAppOperated": False, "gameplayVerified": False,
                  "completedAtUtc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
                  "manifestSha256": hashlib.sha256((args.output / "source.sha256").read_bytes()).hexdigest()})
    save_json(args.output / "copy-state.json", state)
    save_json(args.output / "copy-acceptance.json", state)
    print(json.dumps(state, indent=2), flush=True)


if __name__ == "__main__":
    main()
