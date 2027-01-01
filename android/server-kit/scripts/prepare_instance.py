#!/usr/bin/env python3
"""Prepare an empty, isolated instance without starting a service or database."""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import tempfile
import uuid

KIT_ROOT = Path(__file__).resolve().parents[1]
REQUIRED_MASTER = {"MasterReward", "MasterItem", "MasterMission", "MasterLottery", "MasterLoginBonus", "MasterLoginBonusContent"}
INHERITED_GAME_ENV = {"LILYPAD_LISTEN", "LILYPAD_DB_DSN", "LILYPAD_DATA_DIR", "LILYPAD_FIXTURES", "LILYPAD_SIGNING_PRIVATE_KEY_PEM"}
INHERITED_PG_ENV = {"PGHOST", "PGHOSTADDR", "PGPORT", "PGDATABASE", "PGUSER", "PGPASSWORD", "PGSERVICE", "PGSERVICEFILE", "PGPASSFILE", "PGOPTIONS", "PGSSLMODE", "PGSSLROOTCERT", "PGSSLKEY", "PGSSLCERT", "PGDATA"}


def safe_environment() -> dict[str, str]:
    return {key: value for key, value in os.environ.items() if key not in INHERITED_GAME_ENV | INHERITED_PG_ENV}


def read_instance(root: Path) -> dict:
    root = root.resolve()
    marker = json.loads((root / "instance.json").read_text(encoding="utf-8"))
    if marker.get("schemaVersion") != 1 or marker.get("kind") != "seraph-android-test" or marker.get("state") != "prepared":
        raise ValueError("not a prepared Seraph Android test instance")
    signing_mode = marker.get("signingMode", "noop")
    if signing_mode not in {"noop", "rsa"}:
        raise ValueError("invalid isolated test signing mode")
    if signing_mode == "rsa":
        public_key = root / "client-config" / "game-server-public-key.pem"
        expected_public_hash = marker.get("clientPublicKeySha256")
        if (marker.get("target") != "windows-amd64" or public_key.is_symlink() or
                not public_key.is_file() or not isinstance(expected_public_hash, str) or
                not re.fullmatch(r"[0-9a-f]{64}", expected_public_hash) or
                hashlib.sha256(public_key.read_bytes()).hexdigest() != expected_public_hash):
            raise ValueError("isolated RSA client public key is missing or changed")
    ports = marker.get("ports", {})
    if set(ports) != {"game", "postgres", "admin"} or any(type(value) is not int or not 1024 <= value <= 65535 for value in ports.values()) or len(set(ports.values())) != 3:
        raise ValueError("invalid isolated instance ports")
    return marker


def master_inputs(source: Path | None) -> list[Path]:
    if source is None:
        return []
    source = source.resolve(strict=True)
    # Decoder reports and other local metadata are not game master tables.
    files = sorted(path for path in source.glob("Master*.json") if path.is_file() and not path.is_symlink())
    if not REQUIRED_MASTER.issubset({path.stem for path in files}):
        raise ValueError("master source is missing required server tables")
    for path in files:
        document = json.loads(path.read_text(encoding="utf-8-sig"))
        if not isinstance(document, dict) or not isinstance(document.get("items"), list):
            raise ValueError(f"invalid master input: {path.name}")
    return files


def binary_names(target: str) -> tuple[str, str]:
    suffix = ".exe" if target.startswith("windows-") else ""
    return f"lilypad-{target}{suffix}", f"seraph-admin-{target}{suffix}"


def prepare(root: Path, asset_version: str, *, master_source: Path | None = None, bundle: Path | None = None, target: str = "android-arm64", game_port: int = 18443, db_port: int = 15432, admin_port: int = 18767, asset_hash: str = "", signing_mode: str = "noop") -> dict:
    root = root.resolve()
    if root.exists():
        raise ValueError("instance path already exists; existing data will not be replaced")
    if "com.heavenburnsred" in root.parts:
        raise ValueError("official application directories cannot host a test instance")
    if not re.fullmatch(r"(?!.*\.\.)[A-Za-z0-9][A-Za-z0-9._+-]{0,63}", asset_version):
        raise ValueError("asset version must be a bounded safe label")
    if asset_hash and not re.fullmatch(r"[0-9A-Fa-f]{8,128}", asset_hash):
        raise ValueError("asset hash must be hexadecimal")
    if target not in {"android-arm64", "linux-arm64", "windows-amd64"}:
        raise ValueError("unsupported test target")
    if signing_mode not in {"noop", "rsa"}:
        raise ValueError("test signing mode must be noop or rsa")
    if signing_mode == "rsa" and (target != "windows-amd64" or bundle is None):
        raise ValueError("RSA test signing requires a fingerprinted Windows test bundle")
    ports = {"game": game_port, "postgres": db_port, "admin": admin_port}
    if any(type(port) is not int or not 1024 <= port <= 65535 for port in ports.values()) or len(set(ports.values())) != 3:
        raise ValueError("test ports must be distinct unprivileged ports")
    masters = master_inputs(master_source)
    binaries = []
    keygen = None
    if bundle is not None:
        bundle = bundle.resolve(strict=True)
        manifest = json.loads((bundle / "manifest.json").read_text(encoding="utf-8-sig"))
        if manifest.get("kind") != "seraph-android-server-kit" or manifest.get("target") != target:
            raise ValueError("bundle target or identity does not match")
        for name in binary_names(target):
            path = bundle / "bin" / name
            expected = manifest.get("artifacts", {}).get(name, {}).get("sha256")
            if path.is_symlink() or not expected or hashlib.sha256(path.read_bytes()).hexdigest() != expected:
                raise ValueError("bundle binary fingerprint mismatch")
            binaries.append(path)
        if signing_mode == "rsa":
            keygen_name = "lilypad-keygen-windows-amd64.exe"
            keygen = bundle / "bin" / keygen_name
            expected = manifest.get("artifacts", {}).get(keygen_name, {}).get("sha256")
            if keygen.is_symlink() or not expected or hashlib.sha256(keygen.read_bytes()).hexdigest() != expected:
                raise ValueError("RSA test keygen binary fingerprint mismatch")
    replacements = {
        "@SERVICE_PORT@": str(game_port), "@DB_PORT@": str(db_port),
        "@ASSET_VERSION@": asset_version, "@ASSET_HASH@": asset_hash,
        "@ADMIN_TOKEN@": secrets.token_hex(32), "@DB_PASSWORD@": secrets.token_hex(32),
        "@SIGNING_MODE@": signing_mode,
        "@SIGNING_PRIVATE_KEY_PEM@": "../private/signing/lilypad_signing_private.pem" if signing_mode == "rsa" else "",
    }
    config = (KIT_ROOT / "config" / "config.android-test.yaml.in").read_text(encoding="utf-8")
    for name, value in replacements.items():
        config = config.replace(name, value)
    if re.search(r"@[A-Z_]+@", config):
        raise ValueError("unresolved configuration placeholder")
    generated_private_key = None
    generated_public_key = None
    if signing_mode == "rsa":
        with tempfile.TemporaryDirectory(prefix="seraph-rsa-test-") as temporary:
            signing_dir = Path(temporary) / "signing"
            command = [str(keygen), "-bits", "1024", "-out", str(signing_dir)]
            try:
                generated = subprocess.run(command, cwd=str(bundle), stdin=subprocess.DEVNULL,
                                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                           timeout=60, check=False)
            except (OSError, subprocess.SubprocessError) as error:
                raise ValueError("isolated RSA test key generation failed") from error
            if generated.returncode != 0:
                raise ValueError("isolated RSA test key generation failed")
            private_key = signing_dir / "lilypad_signing_private.pem"
            public_key = signing_dir / "lilypad_signing_public.pem"
            if any(path.is_symlink() or not path.is_file() for path in (private_key, public_key)):
                raise ValueError("RSA test keygen did not create regular key files")
            generated_private_key = private_key.read_bytes()
            generated_public_key = public_key.read_bytes()
    previous_umask = os.umask(0o077)
    try:
        root.mkdir(parents=True, mode=0o700)
        for name in ("lilypad", "master", "state", "backups", "private", "bin", "log", "run", "services", "client-config"):
            (root / name).mkdir(mode=0o700)
        public_key_sha256 = None
        if signing_mode == "rsa":
            signing_dir = root / "private" / "signing"
            signing_dir.mkdir(mode=0o700)
            private_key = signing_dir / "lilypad_signing_private.pem"
            public_key = signing_dir / "lilypad_signing_public.pem"
            private_key.write_bytes(generated_private_key)
            public_key.write_bytes(generated_public_key)
            client_public_key = root / "client-config" / "game-server-public-key.pem"
            shutil.copyfile(public_key, client_public_key)
            private_key.chmod(0o600)
            public_key.chmod(0o600)
            client_public_key.chmod(0o644)
            public_key_sha256 = hashlib.sha256(client_public_key.read_bytes()).hexdigest()
        (root / "lilypad" / "config.android-test.yaml").write_text(config, encoding="utf-8", newline="\n")
        (root / "private" / "admin-token").write_text(replacements["@ADMIN_TOKEN@"] + "\n", encoding="ascii")
        (root / "private" / "db-password").write_text(replacements["@DB_PASSWORD@"] + "\n", encoding="ascii")
        (root / "state" / "server-clock.json").write_text(json.dumps({"schemaVersion": 1, "offsetSeconds": 0, "revision": 0, "updatedAt": 0}) + "\n", encoding="utf-8")
        for path in masters:
            shutil.copyfile(path, root / "master" / path.name)
        hashes = {}
        for path in binaries:
            destination = root / "bin" / path.name
            shutil.copyfile(path, destination)
            destination.chmod(0o700)
            hashes[path.name] = hashlib.sha256(destination.read_bytes()).hexdigest()
        marker = {"schemaVersion": 1, "kind": "seraph-android-test", "state": "prepared", "instanceId": uuid.uuid4().hex, "target": target, "ports": ports, "assetVersion": asset_version, "assetHash": asset_hash, "masterFiles": len(masters), "binarySha256": hashes, "readyForStart": bool(masters and binaries), "containsImportedAccounts": False, "signingMode": signing_mode, "clientPublicKeySha256": public_key_sha256}
        (root / "instance.json").write_text(json.dumps(marker, indent=2) + "\n", encoding="utf-8")
        for path in (root / "lilypad" / "config.android-test.yaml", root / "private" / "admin-token", root / "private" / "db-password"):
            path.chmod(0o600)
    finally:
        os.umask(previous_umask)
    result = {"ok": True, "instance": str(root), "instanceId": marker["instanceId"], "masterFiles": len(masters), "readyForStart": marker["readyForStart"], "databaseStarted": False, "accountsImported": False, "signingMode": signing_mode}
    if public_key_sha256 is not None:
        result["clientPublicKey"] = str(root / "client-config" / "game-server-public-key.pem")
        result["clientPublicKeySha256"] = public_key_sha256
    return result


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", required=True, type=Path)
    parser.add_argument("--asset-version", required=True)
    parser.add_argument("--asset-hash", default="")
    parser.add_argument("--master-source", type=Path)
    parser.add_argument("--bundle", type=Path)
    parser.add_argument("--target", default="android-arm64", choices=("android-arm64", "linux-arm64", "windows-amd64"))
    parser.add_argument("--game-port", type=int, default=18443)
    parser.add_argument("--db-port", type=int, default=15432)
    parser.add_argument("--admin-port", type=int, default=18767)
    parser.add_argument("--signing-mode", choices=("noop", "rsa"), default="noop")
    args = parser.parse_args()
    try:
        result = prepare(args.root, args.asset_version, master_source=args.master_source, bundle=args.bundle, target=args.target, game_port=args.game_port, db_port=args.db_port, admin_port=args.admin_port, asset_hash=args.asset_hash, signing_mode=args.signing_mode)
    except (OSError, ValueError, json.JSONDecodeError) as error:
        parser.exit(1, f"prepare failed: {error}\n")
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
