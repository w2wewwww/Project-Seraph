#!/usr/bin/env python3
"""Back up and restore this phone's isolated service using logical PostgreSQL dumps."""
from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path, PurePosixPath
import re
import subprocess
import sys
import tarfile
import time
import uuid

from prepare_instance import master_inputs, read_instance, safe_environment
from service_control import executable, guard_instance_path, initialize, pg_run, require_termux, start_postgres, verified_postgres, verified_process, verify_binaries

STATE_FILES = frozenset({"server-clock.json", "lottery-overrides.json", "exchange-overrides.json", "event-overrides.json", "pack-overrides.json", "purchase-ledger.json"})
MAX_MANIFEST_BYTES = 128 * 1024
MAX_STATE_BYTES = 16 * 1024 * 1024
MAX_DUMP_BYTES = 2 * 1024 * 1024 * 1024


def file_hash(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        while chunk := source.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


def master_fingerprints(source: Path) -> dict[str, str]:
    return {path.name: file_hash(path) for path in master_inputs(source)}


def no_game_writers(root: Path) -> None:
    for role in ("game", "admin"):
        if verified_process(root, role) is not None:
            raise ValueError("exit the test game and stop its supervisor before backup or restore")


def connection_arguments(root: Path) -> list[str]:
    marker = read_instance(root)
    return ["-h", "127.0.0.1", "-p", str(marker["ports"]["postgres"]), "-U", "seraph_android", "-d", "seraph_android_test"]


def database_environment(root: Path) -> dict:
    environment = safe_environment()
    environment["PGPASSWORD"] = (root / "private" / "db-password").read_text().strip()
    return environment


def add_file(archive: tarfile.TarFile, name: str, source: Path) -> dict:
    info = tarfile.TarInfo(name)
    info.size, info.mode, info.mtime = source.stat().st_size, 0o600, 0
    with source.open("rb") as stream:
        archive.addfile(info, stream)
    return {"bytes": info.size, "sha256": file_hash(source)}


def create_backup(root: Path, prefix: Path) -> dict:
    guard_instance_path(root, prefix)
    marker = read_instance(root)
    if marker["target"] != "android-arm64" or not marker.get("postgresPrepared") or marker.get("recoveryState", "ready") != "ready":
        raise ValueError("backup requires an initialized Android instance with completed recovery")
    verify_binaries(root)
    no_game_writers(root)
    executable(prefix, "pg_dump")
    version = subprocess.run([executable(prefix, "pg_dump"), "--version"], env=safe_environment(), stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, check=True).stdout.strip()
    major_match = re.search(r"\(PostgreSQL\) ([0-9]+)", version)
    if major_match is None:
        raise ValueError("unrecognized PostgreSQL dump version")
    backup_id = uuid.uuid4().hex
    staging = root / "backups" / f".preparing-{backup_id}"
    staging.mkdir(mode=0o700)
    (staging / "state").mkdir(mode=0o700)
    # Services are stopped before the snapshot; only these generated JSON files
    # are copied. Runtime PIDs, credentials, caches and physical pgdata are excluded.
    state_paths = []
    for name in sorted(STATE_FILES):
        source = root / "state" / name
        if not source.exists():
            continue
        if source.is_symlink() or not source.is_file() or source.stat().st_size > MAX_STATE_BYTES:
            raise ValueError("invalid owned state file")
        raw = source.read_bytes()
        if not isinstance(json.loads(raw), dict):
            raise ValueError("state files must contain JSON objects")
        destination = staging / "state" / name
        destination.write_bytes(raw)
        destination.chmod(0o600)
        state_paths.append(destination)
    started = False
    dump = staging / "database.dump"
    try:
        if verified_postgres(root, prefix) is None:
            started = start_postgres(prefix, root)
        with (root / "log" / f"backup-{backup_id}.log").open("w") as log:
            subprocess.run([executable(prefix, "pg_dump"), *connection_arguments(root), "--format=custom", "--no-owner", "--no-acl", "--file", str(dump)], env=database_environment(root), stdout=log, stderr=subprocess.STDOUT, check=True)
    finally:
        if started:
            pg_run(prefix, root, ["-m", "fast", "-w", "-t", "20", "stop"])
    if not dump.is_file() or dump.stat().st_size > MAX_DUMP_BYTES:
        raise ValueError("logical dump was not completed; staging files were preserved")
    with dump.open("rb") as stream:
        if stream.read(5) != b"PGDMP":
            raise ValueError("logical dump was not completed; staging files were preserved")
    dump.chmod(0o600)
    files = {"database.dump": {"bytes": dump.stat().st_size, "sha256": file_hash(dump)}}
    files.update({f"state/{path.name}": {"bytes": path.stat().st_size, "sha256": file_hash(path)} for path in state_paths})
    manifest = {"schemaVersion": 1, "kind": "seraph-android-logical-backup", "backupId": backup_id, "createdAtUnix": int(time.time()), "sourceInstanceId": marker["instanceId"], "target": "android-arm64", "assetVersion": marker["assetVersion"], "assetHash": marker.get("assetHash", ""), "masterSha256": master_fingerprints(root / "master"), "dumpToolVersion": version, "postgresMajor": int(major_match[1]), "databaseFormat": "pg_dump-custom", "files": files, "preservesSaveHistoryAndReceipts": True, "containsPrivatePlayerState": True, "includesServiceCredentials": False, "includesPhysicalDatabase": False}
    destination = root / "backups" / f"{backup_id}.tar.gz"
    part = destination.with_name(destination.name + ".part")
    with part.open("xb") as output, gzip.GzipFile(filename="", fileobj=output, mode="wb", mtime=0) as compressed, tarfile.open(fileobj=compressed, mode="w") as archive:
        raw_manifest = (json.dumps(manifest, indent=2) + "\n").encode()
        info = tarfile.TarInfo("manifest.json")
        info.size, info.mode, info.mtime = len(raw_manifest), 0o600, 0
        archive.addfile(info, io.BytesIO(raw_manifest))
        add_file(archive, "database.dump", dump)
        for path in state_paths:
            add_file(archive, f"state/{path.name}", path)
    part.replace(destination)
    destination.chmod(0o600)
    digest = file_hash(destination)
    checksum = destination.with_name(destination.name + ".sha256")
    checksum.write_text(f"{digest}  {destination.name}\n", encoding="ascii")
    checksum.chmod(0o600)
    # Remove only our exact, successfully archived staging files.
    for path in state_paths:
        path.unlink()
    (staging / "state").rmdir()
    dump.unlink()
    staging.rmdir()
    return {"ok": True, "archive": str(destination), "sha256": digest, "bytes": destination.stat().st_size, "servicesStarted": False, "restoreRequiresNewInstance": True}


def verify_checksum(archive: Path) -> str:
    if archive.is_symlink() or not archive.is_file():
        raise ValueError("backup archive must be an ordinary file")
    if archive.stat().st_size > MAX_DUMP_BYTES + len(STATE_FILES) * MAX_STATE_BYTES + MAX_MANIFEST_BYTES:
        raise ValueError("backup archive exceeds the supported size")
    checksum = archive.with_name(archive.name + ".sha256")
    fields = checksum.read_text(encoding="ascii").split()
    if len(fields) != 2 or not re.fullmatch(r"[0-9a-f]{64}", fields[0]) or fields[1] != archive.name:
        raise ValueError("backup checksum metadata is invalid")
    if file_hash(archive) != fields[0]:
        raise ValueError("backup archive SHA-256 mismatch")
    return fields[0]


def read_backup(archive_path: Path, staging: Path) -> dict:
    verify_checksum(archive_path)
    with tarfile.open(archive_path, "r:gz") as archive:
        members = []
        for member in archive:
            members.append(member)
            if len(members) > len(STATE_FILES) + 2:
                raise ValueError("backup has too many members")
        names = set()
        for member in members:
            path = PurePosixPath(member.name)
            allowed = member.name in {"manifest.json", "database.dump"} or len(path.parts) == 2 and path.parts[0] == "state" and path.parts[1] in STATE_FILES
            limit = MAX_DUMP_BYTES if member.name == "database.dump" else MAX_MANIFEST_BYTES if member.name == "manifest.json" else MAX_STATE_BYTES
            if not allowed or member.name != str(path) or member.name in names or not member.isreg() or not 0 < member.size <= limit:
                raise ValueError("backup contains an unexpected, linked or unsafe member")
            names.add(member.name)
        if "manifest.json" not in names or "database.dump" not in names:
            raise ValueError("backup is missing its manifest or logical dump")
        manifest = json.loads(archive.extractfile("manifest.json").read())
        if manifest.get("schemaVersion") != 1 or manifest.get("kind") != "seraph-android-logical-backup" or manifest.get("target") != "android-arm64" or manifest.get("databaseFormat") != "pg_dump-custom":
            raise ValueError("unsupported backup format")
        if not isinstance(manifest.get("backupId"), str) or not re.fullmatch(r"[0-9a-f]{32}", manifest["backupId"]) or type(manifest.get("postgresMajor")) is not int or not 10 <= manifest["postgresMajor"] <= 99 or not isinstance(manifest.get("assetVersion"), str) or not re.fullmatch(r"[0-9]+(?:\.[0-9]+){1,3}", manifest["assetVersion"]):
            raise ValueError("invalid backup identity or version metadata")
        if not isinstance(manifest.get("files"), dict) or set(manifest["files"]) != names - {"manifest.json"}:
            raise ValueError("backup file manifest does not match archive members")
        masters = manifest.get("masterSha256")
        if not isinstance(masters, dict) or not masters or any(not isinstance(name, str) or not re.fullmatch(r"Master[A-Za-z0-9_]+\.json", name) or not isinstance(digest, str) or not re.fullmatch(r"[0-9a-f]{64}", digest) for name, digest in masters.items()):
            raise ValueError("invalid backup master-data fingerprints")
        for name, metadata in manifest["files"].items():
            member = archive.getmember(name)
            if not isinstance(metadata, dict) or type(metadata.get("bytes")) is not int or metadata["bytes"] != member.size or not isinstance(metadata.get("sha256"), str) or not re.fullmatch(r"[0-9a-f]{64}", metadata["sha256"]):
                raise ValueError("invalid backup file fingerprint")
            destination = staging / name
            destination.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
            digest = hashlib.sha256()
            with archive.extractfile(member) as source, destination.open("xb") as output:
                while chunk := source.read(1024 * 1024):
                    digest.update(chunk)
                    output.write(chunk)
            destination.chmod(0o600)
            if digest.hexdigest() != metadata["sha256"]:
                raise ValueError("backup member SHA-256 mismatch")
            if name.startswith("state/") and not isinstance(json.loads(destination.read_bytes()), dict):
                raise ValueError("backup state is not a JSON object")
        with (staging / "database.dump").open("rb") as dump:
            if dump.read(5) != b"PGDMP":
                raise ValueError("backup is not a PostgreSQL custom dump")
    return manifest


def restore_backup(args, prefix: Path) -> dict:
    root = args.instance.resolve()
    guard_instance_path(root, prefix)
    if root.exists():
        raise ValueError("restore requires a new instance directory; existing data is never replaced")
    for name in ("pg_restore", "initdb", "pg_ctl", "createdb", "psql", "postgres"):
        executable(prefix, name)
    # Validation uses a new private staging directory, before initdb or any SQL.
    staging = prefix.parent / "home" / ".cache" / "seraph-termux" / f"restore-{uuid.uuid4().hex}"
    staging.mkdir(parents=True, mode=0o700)
    manifest = read_backup(args.archive.absolute(), staging)
    if master_fingerprints(args.master_source) != manifest["masterSha256"]:
        raise ValueError("restore requires the exact master data used by this backup")
    version = subprocess.run([executable(prefix, "pg_restore"), "--version"], env=safe_environment(), stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, check=True).stdout
    match = re.search(r"\(PostgreSQL\) ([0-9]+)", version)
    if match is None or int(match[1]) < manifest["postgresMajor"]:
        raise ValueError("this PostgreSQL version cannot restore the newer dump")
    init_args = argparse.Namespace(instance=root, asset_version=manifest["assetVersion"], asset_hash=manifest.get("assetHash", ""), master_source=args.master_source, bundle=args.bundle, resume_initialization=False)
    initialize(init_args, prefix)
    marker = read_instance(root)
    marker.update({"recoveryState": "restoring", "restoredFromBackup": manifest["backupId"]})
    (root / "instance.json").write_text(json.dumps(marker, indent=2) + "\n")
    started = False
    completed = False
    try:
        no_game_writers(root)
        started = start_postgres(prefix, root)
        with (root / "log" / "restore.log").open("w") as log:
            subprocess.run([executable(prefix, "pg_restore"), *connection_arguments(root), "--exit-on-error", "--single-transaction", "--no-owner", "--no-acl", str(staging / "database.dump")], env=database_environment(root), stdout=log, stderr=subprocess.STDOUT, check=True)
        for name in sorted(STATE_FILES):
            source = staging / "state" / name
            if source.exists():
                (root / "state" / name).write_bytes(source.read_bytes())
                (root / "state" / name).chmod(0o600)
        marker.update({"recoveryState": "ready", "containsImportedAccounts": True, "restoredFromOwnTestBackup": True})
        (root / "instance.json").write_text(json.dumps(marker, indent=2) + "\n")
        completed = True
    finally:
        if started:
            pg_run(prefix, root, ["-m", "fast", "-w", "-t", "20", "stop"])
        if not completed:
            marker["recoveryState"] = "failed"
            (root / "instance.json").write_text(json.dumps(marker, indent=2) + "\n")
    for name in manifest["files"]:
        (staging / name).unlink()
    if (staging / "state").exists():
        (staging / "state").rmdir()
    staging.rmdir()
    return {"ok": True, "instance": str(root), "instanceId": marker["instanceId"], "restoredFromBackup": manifest["backupId"], "servicesRunning": False, "newCredentialsGenerated": True, "clientRestartAndFreshLoginRequired": True}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("create", "restore"))
    parser.add_argument("--instance", required=True, type=Path)
    parser.add_argument("--archive", type=Path)
    parser.add_argument("--master-source", type=Path)
    parser.add_argument("--bundle", type=Path)
    args = parser.parse_args()
    try:
        prefix = require_termux()
        previous_umask = os.umask(0o077)
        try:
            if args.command == "create":
                result = create_backup(args.instance.resolve(), prefix)
            else:
                if args.archive is None or args.master_source is None or args.bundle is None:
                    raise ValueError("restore requires --archive, --master-source and --bundle")
                result = restore_backup(args, prefix)
        finally:
            os.umask(previous_umask)
        print(json.dumps(result, indent=2))
        return 0
    except (OSError, ValueError, subprocess.SubprocessError, tarfile.TarError) as error:
        print(f"phone backup action failed: {error}", file=sys.stderr)
        for note in getattr(error, "__notes__", []):
            print(note, file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
