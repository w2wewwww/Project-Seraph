#!/usr/bin/env python3
"""Create clone-owned SDK test configuration without starting any services."""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import secrets
import tempfile

from prepare_instance import read_instance

def validate_fingerprint(value: dict) -> dict:
    fields = {"versionName", "versionCode", "metadataVersion", "il2cppBuildId", "il2cppSha256", "metadataSha256"}
    if (not isinstance(value, dict) or set(value) != fields or
        not isinstance(value['versionName'], str) or not re.fullmatch(r'(?!.*\.\.)[A-Za-z0-9][A-Za-z0-9._+-]{0,63}', value['versionName']) or
        type(value['versionCode']) is not int or not 1 <= value['versionCode'] <= 0x7fffffffffffffff or
        type(value['metadataVersion']) is not int or not 1 <= value['metadataVersion'] <= 1024 or
        not isinstance(value['il2cppBuildId'], str) or not re.fullmatch(r'[a-f0-9]{8,128}', value['il2cppBuildId']) or len(value['il2cppBuildId']) % 2 or
        any(not isinstance(value[k], str) or not re.fullmatch(r'[a-f0-9]{64}', value[k]) for k in ('il2cppSha256', 'metadataSha256'))):
        raise ValueError('Complete actual client fingerprint required')
    return dict(value)

def program_fingerprint(program_id: str | None = None) -> dict:
    source = Path(__file__).resolve().parents[2] / "client-profiles/programs.json"
    registry = source if source.is_file() else Path(__file__).resolve().parents[1] / "client-programs.json"
    value = json.loads(registry.read_text(encoding="utf-8-sig"))
    if value.get("schemaVersion") != 1 or value.get("package") != "com.heavenburnsred.seraph":
        raise ValueError("verified client program registry required")
    rows = [row for row in value["programs"] if row["id"] == (program_id or value["defaultProgramId"])]
    if len(rows) != 1: raise ValueError("Client description missing; supply the actual client fingerprint")
    return validate_fingerprint({field: rows[0][field] for field in ("versionName", "versionCode", "metadataVersion", "il2cppBuildId", "il2cppSha256", "metadataSha256")})

def no_symlinks(path: Path) -> Path:
    absolute = path.absolute()
    for part in (absolute, *absolute.parents):
        if part.is_symlink():
            raise ValueError("SDK instance paths cannot use symlinks")
    return absolute


def write_private_once(path: Path, document: dict) -> None:
    # Exclusive creation preserves existing and concurrently created configs.
    data = (json.dumps(document, indent=2, ensure_ascii=True) + "\n").encode("ascii")
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "wb") as stream:
        stream.write(data)
        stream.flush()
        os.fsync(stream.fileno())


def prepare(root: Path, consumer_key: str, *, enable_gateway: bool = False, enable_migration: bool = False,
            program_id: str | None = None, client_fingerprint: dict | None = None) -> dict:
    root = no_symlinks(root)
    if not root.is_dir() or "com.heavenburnsred" in root.parts:
        raise ValueError("SDK configuration requires an independent test instance")
    marker = read_instance(root)
    fingerprint = client_fingerprint if client_fingerprint is not None else program_fingerprint(program_id)
    fingerprint = validate_fingerprint(fingerprint)
    if marker.get("containsImportedAccounts") is not False or not re.fullmatch(r"[0-9a-f]{32}", marker.get("instanceId", "")):
        raise ValueError("SDK prototype requires an empty independent instance")
    if not re.fullmatch(r'[\x21-\x7e]{1,128}', consumer_key) or any(c in consumer_key for c in '\\",'):
        raise ValueError("the final SDK consumer/app ID must be supplied explicitly")
    if enable_migration and not enable_gateway:
        raise ValueError("migration also requires explicit gateway enablement")
    private = no_symlinks(root / "private")
    game_config = no_symlinks(root / "lilypad" / "config.android-test.yaml")
    if not private.is_dir() or not game_config.is_file():
        raise ValueError("missing isolated private directory or game configuration")
    if os.name != "nt":
        for path in (root, private):
            st = path.stat()
            if st.st_uid != os.geteuid() or st.st_mode & 0o077:
                raise ValueError("SDK private directories must be owner-only")
    gateway_path = private / "sdk-gateway.json"
    client_path = private / "sdk-client.json"
    if gateway_path.exists() or gateway_path.is_symlink() or client_path.exists() or client_path.is_symlink():
        raise ValueError("preserve existing SDK configuration; explicit reset is separate")
    server_url = f'http://127.0.0.1:{marker["ports"]["admin"]}'
    game_url = f'http://127.0.0.1:{marker["ports"]["game"]}'
    secret = secrets.token_hex(32)
    common = {"schemaVersion": 1, "instanceId": marker["instanceId"], "packageName": "com.heavenburnsred.seraph",
              "clientFingerprint": fingerprint, "serverUrl": server_url, "consumerKey": consumer_key, "consumerSecret": secret}
    gateway = dict(common, kind="seraph-android-sdk-gateway", enabled=enable_gateway, lilypadOrigin=game_url,
                   enableMigration=enable_migration, config={})
    client = dict(common, kind="seraph-android-sdk-client", enabled=False)
    old_umask = os.umask(0o077)
    try:
        write_private_once(gateway_path, gateway)
        # If this second exclusive write fails, preserve the first file for
        # inspection. No process is launched or networking enabled by preparation.
        write_private_once(client_path, client)
        marker["clientFingerprint"] = fingerprint
        with tempfile.NamedTemporaryFile(mode="wb", prefix=".client-program-", suffix=".tmp", dir=root, delete=False) as stream:
            temporary = Path(stream.name)
            stream.write((json.dumps(marker, indent=2) + "\n").encode("ascii")); stream.flush(); os.fsync(stream.fileno())
        os.replace(temporary, root / "instance.json")
    finally:
        os.umask(old_umask)
    return {"ok": True, "instanceId": marker["instanceId"], "gatewayConfig": str(gateway_path),
            "clientConfig": str(client_path), "gatewayEnabled": enable_gateway, "migrationEnabled": enable_migration,
            "clientNetworkingEnabled": False, "servicesStarted": False, "accountsImported": False}


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", required=True, type=Path)
    parser.add_argument("--consumer-key", required=True, help="explicit final SDK app ID; never the original SDK secret")
    parser.add_argument("--enable-gateway", action="store_true")
    parser.add_argument("--enable-migration", action="store_true")
    parser.add_argument("--program-id", help="Optional stored client description; independent of server master data")
    parser.add_argument("--client-fingerprint", type=Path, help="Actual APK fingerprint JSON; no program registry entry required")
    args = parser.parse_args()
    try:
        result = prepare(args.root, args.consumer_key, enable_gateway=args.enable_gateway, enable_migration=args.enable_migration, program_id=args.program_id, client_fingerprint=json.loads(args.client_fingerprint.read_text(encoding="utf-8")) if args.client_fingerprint else None)
    except (OSError, ValueError, json.JSONDecodeError) as error:
        parser.exit(1, f"SDK preparation failed: {error}\n")
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
