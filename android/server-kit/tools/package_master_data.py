#!/usr/bin/env python3
"""Package an explicit decoded Master-table snapshot for a new phone instance."""
from __future__ import annotations

import argparse
import gzip
import hashlib
import json
from pathlib import Path
import re
import sys
import tarfile

KIT_ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(KIT_ROOT / "scripts"))
from prepare_instance import master_inputs


def file_hash(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        while chunk := source.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


def package(source: Path, output: Path, asset_version: str, expected_count: int | None = None) -> dict:
    source, output = source.resolve(strict=True), output.resolve()
    if output == source or source in output.parents or output == KIT_ROOT or KIT_ROOT in output.parents:
        raise ValueError("master payload must use a separate external directory")
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,127}", asset_version) or ".." in asset_version or (expected_count is not None and (type(expected_count) is not int or expected_count < 1)):
        raise ValueError("safe asset label and optional positive table count are required")
    files = master_inputs(source)
    if (expected_count is not None and len(files) != expected_count) or any(not re.fullmatch(r"Master[A-Za-z0-9_]+\.json", path.name) for path in files):
        raise ValueError("master table list differs from the expected snapshot")
    entries = [{"name": path.name, "bytes": path.stat().st_size, "sha256": file_hash(path)} for path in files]
    list_sha = hashlib.sha256("".join(f"{entry['name']}:{entry['sha256']}\n" for entry in entries).encode("utf-8")).hexdigest()
    identity = {"schemaVersion": 1, "kind": "seraph-android-master-materials", "assetVersion": asset_version}
    identity_path = output / "identity.json"
    if output.exists() and any(output.iterdir()):
        if not identity_path.is_file() or json.loads(identity_path.read_text()) != identity:
            raise ValueError("master output identity mismatch")
    output.mkdir(parents=True, exist_ok=True)
    identity_path.write_text(json.dumps(identity) + "\n", encoding="utf-8")
    archive_path = output / f"server-master-{asset_version}.tar.gz"
    with archive_path.open("wb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as compressed, tarfile.open(fileobj=compressed, mode="w") as archive:
        for path in files:
            info = tarfile.TarInfo("server-master/" + path.name)
            info.size, info.mode, info.mtime = path.stat().st_size, 0o644, 0
            with path.open("rb") as stream:
                archive.addfile(info, stream)
    with tarfile.open(archive_path, "r:gz") as archive:
        members = archive.getmembers()
        expected = {"server-master/" + entry["name"]: entry for entry in entries}
        if len(members) != len(expected) or {member.name for member in members} != set(expected):
            raise ValueError("archived master file list differs from the explicit snapshot")
        for member in members:
            if not member.isreg() or member.size != expected[member.name]["bytes"]:
                raise ValueError("unexpected master archive member type or size")
            digest = hashlib.sha256()
            with archive.extractfile(member) as stream:
                while chunk := stream.read(1024 * 1024):
                    digest.update(chunk)
            if digest.hexdigest() != expected[member.name]["sha256"]:
                raise ValueError("master archive member SHA-256 mismatch")
    archive_sha = file_hash(archive_path)
    (output / (archive_path.name + ".sha256")).write_text(archive_sha + "  " + archive_path.name + "\n", encoding="ascii")
    manifest = {**identity, "tableCount": len(entries), "rawBytes": sum(entry["bytes"] for entry in entries), "fileListSha256": list_sha, "archive": archive_path.name, "archiveBytes": archive_path.stat().st_size, "archiveSha256": archive_sha, "archiveContainsOnlyMasterTables": True, "includesAccounts": False, "includesPrivateConfiguration": False, "includesDecoderReports": False, "files": entries}
    (output / f"server-master-{asset_version}.files.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    return {key: value for key, value in manifest.items() if key != "files"}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--asset-version", required=True)
    parser.add_argument("--expected-count", type=int)
    args = parser.parse_args()
    try:
        print(json.dumps(package(args.source, args.output, args.asset_version, args.expected_count), indent=2))
    except (OSError, ValueError, tarfile.TarError) as error:
        parser.exit(1, f"master package preparation failed: {error}\n")
