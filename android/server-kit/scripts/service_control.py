#!/usr/bin/env python3
"""Manage only a fingerprinted Termux test instance; never the PC service."""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import signal
import subprocess
import sys
import time

from prepare_instance import KIT_ROOT, binary_names, prepare, read_instance, safe_environment
from check_health import check


def validate_termux_context(context: str) -> str:
    context = context.rstrip("\0\n")
    if not re.fullmatch(r"u:r:untrusted_app(?:_[0-9]+)?:s0(?::c[0-9]+(?:,c[0-9]+)*)?", context):
        raise ValueError("run from the Termux app terminal; root, shell and runas_app domains are refused")
    return context


def require_termux() -> Path:
    prefix = Path(os.environ.get("PREFIX", ""))
    if os.name != "posix" or not str(prefix).endswith("/com.termux/files/usr") or os.getuid() < 10000:
        raise ValueError("run inside the ordinary Termux app UID, with its PREFIX")
    if prefix.stat().st_uid != os.getuid() or platform.machine() not in {"aarch64", "arm64"}:
        raise ValueError("the ARM64 Termux prefix must belong to the current app UID")
    validate_termux_context(Path("/proc/self/attr/current").read_text())
    return prefix


def termux_report(prefix: Path) -> dict:
    return {"prefix": str(prefix), "uid": os.getuid(), "architecture": platform.machine(), "pageSize": os.sysconf("SC_PAGE_SIZE"), "selinuxContext": validate_termux_context(Path("/proc/self/attr/current").read_text()), "ordinaryAppDomain": True}


def guard_instance_path(root: Path, prefix: Path) -> None:
    private_home = (prefix.parent / "home").resolve()
    if root == private_home or not root.is_relative_to(private_home):
        raise ValueError("Termux instances must stay inside this app's private home directory")
    if root.exists():
        for relative in ("instance.json", "lilypad", "lilypad/config.android-test.yaml", "private", "private/db-password", "private/admin-token", "pgdata", "pgdata/postgresql.conf", "pgdata/postgresql.auto.conf", "pgdata/pg_hba.conf", "pgdata/pg_ident.conf", "pgdata/PG_VERSION", "pgdata/global", "pgdata/global/pg_control", "pgdata/postmaster.pid", "run", "state"):
            path = root / relative
            if path.is_symlink():
                raise ValueError("instance configuration, state and database paths cannot be symbolic links")
            if path.exists() and path.stat().st_uid != os.getuid():
                raise ValueError("instance files must belong to the current Termux UID")


def executable(prefix: Path, name: str) -> str:
    path = prefix / "bin" / name
    if not path.is_file():
        raise ValueError(f"Termux dependency missing: {name}")
    return str(path)


def pg_run(prefix: Path, root: Path, arguments: list[str], *, check_result=True, environment=None):
    guard_instance_path(root, prefix)
    verified_postgres(root, prefix)
    return subprocess.run([executable(prefix, "pg_ctl"), "-D", str(root / "pgdata"), *arguments], env=environment or safe_environment(), stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, check=check_result)


def start_postgres(prefix: Path, root: Path) -> bool:
    if verified_postgres(root, prefix) is not None:
        return False
    try:
        pg_run(prefix, root, ["-l", str(root / "log" / "postgresql.log"), "-w", "-t", "20", "start"])
        return True
    except (OSError, ValueError, subprocess.SubprocessError) as original:
        try:
            # pg_ctl may time out after postmaster has already started. Signal
            # only the owned command/data/port/UID verified after that attempt.
            if verified_postgres(root, prefix) is not None:
                pg_run(prefix, root, ["-m", "fast", "-w", "-t", "20", "stop"])
        except (OSError, ValueError, subprocess.SubprocessError) as cleanup:
            original.add_note(f"owned PostgreSQL startup cleanup also failed: {cleanup}")
        raise


def expected_commands(root: Path, *, enable_android_sdk: bool = False) -> dict[str, list[str]]:
    marker = read_instance(root)
    if marker["target"] != "android-arm64":
        raise ValueError("Termux requires the Android ARM64 bundle")
    game, admin = binary_names(marker["target"])
    config = str(root / "lilypad" / "config.android-test.yaml")
    admin_command = [str(root / "bin" / admin), "-config", config, "-listen", f"127.0.0.1:{marker['ports']['admin']}"]
    if enable_android_sdk:
        admin_command.extend(["-enable-android-sdk", "-sdk-config", str(root / "private" / "sdk-gateway.json")])
    return {"game": [str(root / "bin" / game), "-config", config], "admin": admin_command}


def validate_sdk_gateway(root: Path) -> None:
    config = root / "private" / "sdk-gateway.json"
    if config.is_symlink() or not config.is_file():
        raise ValueError("Android SDK gateway configuration is missing or unsafe")
    command = expected_commands(root, enable_android_sdk=True)["admin"] + ["-validate-only"]
    try:
        result = subprocess.run(command, cwd=root / "lilypad", env=safe_environment(),
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                timeout=10, check=False)
    except (OSError, subprocess.SubprocessError):
        raise ValueError("Android SDK gateway configuration validation failed") from None
    if result.returncode != 0:
        raise ValueError("Android SDK gateway configuration validation failed")


def verified_process(root: Path, role: str, *, proc_root: Path = Path("/proc")) -> int | None:
    pid_file = root / "run" / f"{role}.pid.json"
    if not pid_file.exists():
        return None
    if pid_file.is_symlink():
        raise ValueError("service PID records cannot be symbolic links")
    data = json.loads(pid_file.read_text(encoding="utf-8"))
    if data.get("instanceId") != read_instance(root)["instanceId"]:
        raise ValueError("PID record belongs to a different test instance")
    pid = data.get("pid")
    if type(pid) is not int or pid <= 1:
        raise ValueError("invalid owned-process PID")
    process = proc_root / str(pid)
    if not process.exists():
        return None
    try:
        status = process.joinpath("status").read_text().splitlines()
        if any(line.startswith("State:") and line.split()[1] == "Z" for line in status):
            return None
        command = process.joinpath("cmdline").read_bytes().rstrip(b"\0").decode().split("\0")
    except FileNotFoundError:
        return None
    sdk_gateway_enabled = False
    if role == "admin":
        recorded_mode = data.get("sdkGatewayEnabled", False)
        if type(recorded_mode) is not bool:
            raise ValueError("admin PID record has an invalid SDK mode")
        sdk_gateway_enabled = recorded_mode
    if command != expected_commands(root, enable_android_sdk=sdk_gateway_enabled)[role]:
        raise ValueError("PID no longer belongs to this test service; refusing to signal it")
    uid_line = next(line for line in status if line.startswith("Uid:"))
    if any(int(value) != os.getuid() for value in uid_line.split()[1:]):
        raise ValueError("test process belongs to a different UID")
    return pid


def verified_postgres(root: Path, prefix: Path, *, proc_root: Path = Path("/proc")) -> int | None:
    pid_file = root / "pgdata" / "postmaster.pid"
    if not pid_file.exists():
        return None
    if pid_file.is_symlink():
        raise ValueError("PostgreSQL PID record cannot be a symbolic link")
    fields = pid_file.read_text().splitlines()
    if len(fields) < 4 or not fields[0].isdigit() or int(fields[0]) <= 1 or Path(fields[1]).resolve() != (root / "pgdata").resolve() or fields[3] != str(read_instance(root)["ports"]["postgres"]):
        raise ValueError("PostgreSQL PID record belongs to another instance")
    pid = int(fields[0])
    process = proc_root / str(pid)
    if not process.exists():
        return None
    try:
        status = process.joinpath("status").read_text().splitlines()
        if any(line.startswith("State:") and line.split()[1] == "Z" for line in status):
            return None
        command = process.joinpath("cmdline").read_bytes().rstrip(b"\0").decode().split("\0")
    except FileNotFoundError:
        return None
    expected = [str(prefix / "bin" / "postgres"), "-D", str(root / "pgdata")]
    if command != expected:
        raise ValueError("PostgreSQL PID no longer belongs to this instance; refusing to signal it")
    uid_line = next(line for line in status if line.startswith("Uid:"))
    if any(int(value) != os.getuid() for value in uid_line.split()[1:]):
        raise ValueError("test PostgreSQL process belongs to a different UID")
    return pid


def verify_binaries(root: Path) -> None:
    marker = read_instance(root)
    for name in binary_names("android-arm64"):
        path = root / "bin" / name
        if path.is_symlink() or hashlib.sha256(path.read_bytes()).hexdigest() != marker["binarySha256"].get(name):
            raise ValueError("installed test binary fingerprint changed")


def initialize(args, prefix: Path) -> dict:
    root = args.instance.resolve()
    guard_instance_path(root, prefix)
    for name in ("initdb", "pg_ctl", "createdb", "psql", "postgres"):
        executable(prefix, name)
    if not root.exists():
        prepare(root, args.asset_version, master_source=args.master_source, bundle=args.bundle or KIT_ROOT, asset_hash=args.asset_hash)
    elif not getattr(args, "resume_initialization", False):
        raise ValueError("instance already exists; use --resume-initialization only for this prepared test instance")
    marker = read_instance(root)
    verify_binaries(root)
    if marker["target"] != "android-arm64" or marker["assetVersion"] != args.asset_version or not marker.get("readyForStart"):
        raise ValueError("initialization requires the matching complete Android test instance")
    if marker.get("postgresPrepared"):
        return {"ok": True, "instance": str(root), "databasePrepared": True, "alreadyInitialized": True, "environment": termux_report(prefix)}
    if not (root / "pgdata").exists():
        with (root / "log" / "database-init.log").open("w", encoding="utf-8") as log:
            subprocess.run([executable(prefix, "initdb"), "-D", str(root / "pgdata"), "-U", "seraph_android", "--pwfile", str(root / "private" / "db-password"), "--auth-host=scram-sha-256", "--auth-local=scram-sha-256", "--encoding=UTF8", "--locale=C"], env=safe_environment(), stdout=log, stderr=subprocess.STDOUT, check=True)
    elif not (root / "pgdata" / "PG_VERSION").is_file() or not (root / "pgdata" / "global" / "pg_control").is_file():
        raise ValueError("incomplete initdb files were preserved; use a new instance path and inspect database-init.log")
    if verified_postgres(root, prefix) is not None:
        raise ValueError("stop this test database before resuming initialization")
    marker = read_instance(root)
    guard_instance_path(root, prefix)
    socket_dir = str(root / "run").replace("\\", "\\\\").replace("'", "''")
    config_path = root / "pgdata" / "postgresql.conf"
    if "# Isolated phone test instance" not in config_path.read_text():
        with config_path.open("a", encoding="utf-8") as config:
            config.write(f"\n# Isolated phone test instance\nlisten_addresses = '127.0.0.1'\nport = {marker['ports']['postgres']}\nunix_socket_directories = '{socket_dir}'\nmax_connections = 12\nshared_buffers = '32MB'\nwork_mem = '2MB'\nmaintenance_work_mem = '32MB'\n")
    started = False
    try:
        started = start_postgres(prefix, root)
        environment = safe_environment()
        environment["PGPASSWORD"] = (root / "private" / "db-password").read_text().strip()
        database_check = subprocess.run([executable(prefix, "psql"), "-h", "127.0.0.1", "-p", str(marker["ports"]["postgres"]), "-U", "seraph_android", "-d", "postgres", "-At", "-c", "SELECT 1 FROM pg_database WHERE datname = 'seraph_android_test'"], env=environment, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, check=True)
        if database_check.stdout.strip() != "1":
            subprocess.run([executable(prefix, "createdb"), "-h", "127.0.0.1", "-p", str(marker["ports"]["postgres"]), "-U", "seraph_android", "seraph_android_test"], env=environment, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=True)
    finally:
        if started:
            pg_run(prefix, root, ["-m", "fast", "-w", "-t", "20", "stop"])
    marker["postgresPrepared"] = True
    (root / "instance.json").write_text(json.dumps(marker, indent=2) + "\n", encoding="utf-8")
    return {"ok": True, "instance": str(root), "databasePrepared": True, "servicesRunning": False, "accountsImported": False, "environment": termux_report(prefix)}


def stop(root: Path, prefix: Path) -> dict:
    read_instance(root)
    for role in ("admin", "game"):
        pid = verified_process(root, role)
        if pid is not None:
            os.kill(pid, signal.SIGTERM)
            deadline = time.monotonic() + 12
            while verified_process(root, role) is not None:
                if time.monotonic() >= deadline:
                    raise ValueError(f"{role} did not stop gracefully; no forced kill was issued")
                time.sleep(0.2)
        (root / "run" / f"{role}.pid.json").unlink(missing_ok=True)
    if pg_run(prefix, root, ["status"], check_result=False).returncode == 0:
        pg_run(prefix, root, ["-m", "fast", "-w", "-t", "20", "stop"])
    return {"ok": True, "servicesRunning": False}


def start(root: Path, prefix: Path, *, enable_android_sdk: bool = False) -> int:
    marker = read_instance(root)
    if not marker.get("readyForStart") or not marker.get("postgresPrepared") or marker.get("recoveryState", "ready") != "ready":
        raise ValueError("run init.sh with complete master data and the verified bundle first")
    verify_binaries(root)
    for role in ("admin", "game"):
        if verified_process(root, role) is not None:
            raise ValueError("test services already running")
    if enable_android_sdk:
        validate_sdk_gateway(root)
    commands = expected_commands(root, enable_android_sdk=enable_android_sdk)
    children = []
    logs = []
    try:
        if pg_run(prefix, root, ["status"], check_result=False).returncode != 0:
            start_postgres(prefix, root)
        environment = safe_environment()
        environment["GOMEMLIMIT"] = os.environ.get("SERAPH_GO_MEMORY_LIMIT", "768MiB")
        for role, command in commands.items():
            log = (root / "log" / f"{role}.log").open("a", encoding="utf-8")
            logs.append(log)
            child = subprocess.Popen(command, cwd=root / "lilypad", env=environment, stdout=log, stderr=subprocess.STDOUT)
            children.append(child)
            pid_record = {"pid": child.pid, "instanceId": marker["instanceId"]}
            if role == "admin":
                pid_record["sdkGatewayEnabled"] = enable_android_sdk
            (root / "run" / f"{role}.pid.json").write_text(json.dumps(pid_record) + "\n", encoding="utf-8")
        deadline = time.monotonic() + 45
        while not check(root)["ok"]:
            if time.monotonic() >= deadline or any(child.poll() is not None for child in children):
                raise ValueError("test startup failed; inspect the instance log directory")
            time.sleep(1)
        print(json.dumps({"ok": True, "adminURL": f"http://127.0.0.1:{marker['ports']['admin']}/", "foregroundSupervisor": True, "androidSdkGatewayEnabled": enable_android_sdk, "gameplayVerified": False, "environment": termux_report(prefix)}), flush=True)
        while all(child.poll() is None for child in children):
            time.sleep(1)
        raise ValueError("a test service exited; inspect instance logs")
    finally:
        for child in children:
            if child.poll() is None:
                child.terminate()
        for child in children:
            try:
                child.wait(timeout=12)
            except subprocess.TimeoutExpired:
                pass
        stop(root, prefix)
        for log in logs:
            log.close()


def parse_arguments(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("init", "start", "stop", "status"))
    parser.add_argument("--instance", required=True, type=Path)
    parser.add_argument("--asset-version", default="6.13.0")
    parser.add_argument("--asset-hash", default="")
    parser.add_argument("--master-source", type=Path)
    parser.add_argument("--bundle", type=Path)
    parser.add_argument("--resume-initialization", action="store_true")
    parser.add_argument("--enable-android-sdk", action="store_true",
                        help="explicitly enable this instance's validated Android SDK gateway at start")
    args = parser.parse_args(argv)
    if args.enable_android_sdk and args.command != "start":
        parser.error("--enable-android-sdk is valid only with start")
    return args


def main(argv=None) -> int:
    def shutdown_signal(_signal, _frame):
        raise KeyboardInterrupt
    if hasattr(signal, "SIGTERM"):
        signal.signal(signal.SIGTERM, shutdown_signal)
    args = parse_arguments(argv)
    try:
        prefix = require_termux()
        root = args.instance.resolve()
        guard_instance_path(root, prefix)
        if args.command == "init":
            if args.master_source is None and not args.resume_initialization:
                raise ValueError("init requires explicit complete server master data")
            result = initialize(args, prefix)
        elif args.command == "start":
            return start(root, prefix, enable_android_sdk=args.enable_android_sdk)
        elif args.command == "stop":
            result = stop(root, prefix)
        else:
            result = {"ok": True, "gameRunning": verified_process(root, "game") is not None, "adminRunning": verified_process(root, "admin") is not None, "postgresRunning": verified_postgres(root, prefix) is not None and pg_run(prefix, root, ["status"], check_result=False).returncode == 0, "health": check(root), "environment": termux_report(prefix)}
        print(json.dumps(result, ensure_ascii=False, indent=2))
        return 0
    except KeyboardInterrupt:
        return 0
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(f"test service action failed: {error}", file=sys.stderr)
        for note in getattr(error, "__notes__", []):
            print(note, file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
