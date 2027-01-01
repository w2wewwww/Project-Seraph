#!/usr/bin/env python3
"""Download a pinned, signed Termux repository snapshot without device access."""
from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
import gzip
import hashlib
import io
import json
from pathlib import Path, PurePosixPath
import re
import tarfile
import time
import urllib.error
import urllib.parse
import urllib.request

REPOSITORY = "https://packages.termux.dev/apt/termux-main/"
ROOT_PACKAGES = ("postgresql", "python", "curl", "apt", "termux-tools")


def parse_packages(raw: bytes) -> dict[str, dict[str, str]]:
    packages = {}
    for paragraph in raw.decode("utf-8").split("\n\n"):
        fields = {}
        key = None
        for line in paragraph.splitlines():
            if line.startswith((" ", "\t")) and key is not None:
                fields[key] += " " + line.strip()
            elif ": " in line:
                key, value = line.split(": ", 1)
                fields[key] = value
        if fields.get("Architecture") in ("aarch64", "all") and "Package" in fields:
            packages[fields["Package"]] = fields
    return packages


def dependency_name(value: str) -> str:
    return re.split(r"[\s(:\[]", value.strip(), maxsplit=1)[0]


def dependency_closure(packages: dict, roots=ROOT_PACKAGES) -> list[dict]:
    providers = {}
    for name, package in packages.items():
        for value in package.get("Provides", "").split(","):
            virtual = dependency_name(value)
            if virtual:
                providers.setdefault(virtual, []).append(name)
    selected = {}

    def visit(name):
        if name in selected:
            return
        if name not in packages:
            choices = providers.get(name, [])
            if not choices:
                raise ValueError(f"repository dependency missing: {name}")
            name = sorted(choices)[0]
        if name in selected:
            return
        package = packages[name]
        selected[name] = package
        for key in ("Pre-Depends", "Depends"):
            for expression in package.get(key, "").split(","):
                alternatives = [dependency_name(value) for value in expression.split("|")]
                alternatives = [value for value in alternatives if value]
                if not alternatives:
                    continue
                available = next((value for value in alternatives if value in packages or value in providers), None)
                if available is None:
                    raise ValueError(f"unresolved dependency of {name}: {expression}")
                visit(available)
    for root in roots:
        visit(root)
    return [selected[name] for name in sorted(selected)]


def safe_pool_path(value: str) -> str:
    path = PurePosixPath(value)
    if path.is_absolute() or ".." in path.parts or str(path) != value or not re.fullmatch(r"pool/[A-Za-z0-9_+.:~/-]+\.deb", value):
        raise ValueError("unsafe repository filename")
    return str(path)


def release_entries(release: bytes) -> dict[str, tuple[str, int]]:
    text = release.decode("utf-8")
    if not text.startswith("-----BEGIN PGP SIGNED MESSAGE-----") or "-----BEGIN PGP SIGNATURE-----" not in text:
        raise ValueError("official signed InRelease metadata missing")
    entries = {}
    in_sha256 = False
    for line in text.splitlines():
        if line == "SHA256:":
            in_sha256 = True
            continue
        if not line.startswith(" "):
            in_sha256 = False
        if not in_sha256:
            continue
        fields = line.split()
        if len(fields) == 3 and re.fullmatch(r"[0-9a-f]{64}", fields[0]):
            if fields[2] in entries or not fields[1].isdigit():
                raise ValueError("invalid or duplicate Release checksum")
            entries[fields[2]] = (fields[0], int(fields[1]))
    return entries


def verified_index(release: bytes, compressed: bytes) -> tuple[bytes, str]:
    entries = release_entries(release)
    key = "main/binary-aarch64/Packages.gz"
    if key not in entries:
        raise ValueError("aarch64 package index missing from Release")
    expected_sha, expected_size = entries[key]
    if len(compressed) != expected_size or hashlib.sha256(compressed).hexdigest() != expected_sha:
        raise ValueError("package index differs from signed Release checksums")
    raw = gzip.decompress(compressed)
    raw_key = "main/binary-aarch64/Packages"
    if raw_key not in entries or entries[raw_key] != (hashlib.sha256(raw).hexdigest(), len(raw)):
        raise ValueError("uncompressed package index differs from Release checksums")
    return raw, expected_sha


def file_sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        while chunk := source.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


def fetch(url: str, destination: Path, expected_sha=None, expected_size=None) -> Path:
    destination.parent.mkdir(parents=True, exist_ok=True)
    part = destination.with_name(destination.name + ".part")
    if destination.is_symlink() or part.is_symlink():
        raise ValueError("download cache files cannot be symbolic links")
    if destination.exists() and expected_sha and (expected_size is None or destination.stat().st_size == expected_size) and file_sha256(destination) == expected_sha:
        return destination
    for attempt in range(4):
        try:
            offset = part.stat().st_size if part.exists() else 0
            if expected_size is not None and offset >= expected_size:
                # A complete damaged download must not loop on HTTP Range 416.
                if offset == expected_size and expected_sha and file_sha256(part) == expected_sha:
                    part.replace(destination)
                    return destination
                part.unlink()
                offset = 0
            headers = {"User-Agent": "Seraph-Android-ServerKit"}
            if offset:
                headers["Range"] = f"bytes={offset}-"
            request = urllib.request.Request(url, headers=headers)
            with urllib.request.urlopen(request, timeout=35) as response:
                append = offset and response.status == 206
                if append:
                    content_range = response.headers.get("Content-Range", "")
                    if not re.match(rf"bytes {offset}-[0-9]+/(?:[0-9]+|\*)$", content_range):
                        part.unlink(missing_ok=True)
                        raise ValueError("invalid resume Content-Range")
                with part.open("ab" if append else "wb") as output:
                    while chunk := response.read(1024 * 1024):
                        output.write(chunk)
            if expected_size is not None and part.stat().st_size != expected_size:
                if part.stat().st_size > expected_size:
                    part.unlink()
                raise ValueError("package size mismatch")
            if expected_sha and file_sha256(part) != expected_sha:
                part.unlink()
                raise ValueError("package SHA-256 mismatch")
            part.replace(destination)
            return destination
        except (OSError, ValueError, urllib.error.URLError) as error:
            if isinstance(error, urllib.error.HTTPError) and error.code == 416:
                part.unlink(missing_ok=True)
            if attempt == 3:
                raise
            time.sleep(min(2 ** attempt, 8))
    raise AssertionError("unreachable")


def add_tar_bytes(archive, name: str, content: bytes, mode=0o644):
    path = PurePosixPath(name)
    if path.is_absolute() or ".." in path.parts:
        raise ValueError("unsafe archive member")
    info = tarfile.TarInfo(str(path))
    info.size, info.mode, info.mtime = len(content), mode, 0
    archive.addfile(info, io.BytesIO(content))


def prepare(output: Path, metadata: Path | None = None) -> dict:
    output = output.resolve()
    source = Path(__file__).resolve().parents[1]
    if output == source or source in output.parents:
        raise ValueError("offline materials must stay outside source")
    identity_path = output / "materials-identity.json"
    if output.exists() and any(output.iterdir()):
        if not identity_path.is_file() or json.loads(identity_path.read_text(encoding="utf-8")) != {"schemaVersion": 1, "kind": "seraph-termux-offline-materials"}:
            raise ValueError("output directory does not belong to this offline downloader")
    output.mkdir(parents=True, exist_ok=True)
    identity_path.write_text(json.dumps({"schemaVersion": 1, "kind": "seraph-termux-offline-materials"}) + "\n", encoding="utf-8")
    if metadata:
        release = (metadata / "InRelease").read_bytes()
        compressed = (metadata / "Packages.gz").read_bytes()
    else:
        release = fetch(REPOSITORY + "dists/stable/InRelease", output / "InRelease").read_bytes()
        compressed = fetch(REPOSITORY + "dists/stable/main/binary-aarch64/Packages.gz", output / "Packages.gz").read_bytes()
    raw, expected_sha = verified_index(release, compressed)
    packages = dependency_closure(parse_packages(raw))
    selected = {package["Package"]: package for package in packages}
    root_versions = {name: selected[name]["Version"] for name in ROOT_PACKAGES}
    install_roots = "".join(f"{name}={version}\n" for name, version in root_versions.items()).encode("ascii")
    downloads = []
    with ThreadPoolExecutor(max_workers=4) as executor:
        futures = {}
        for package in packages:
            pool = safe_pool_path(package["Filename"])
            digest = package["SHA256"]
            if not re.fullmatch(r"[0-9a-f]{64}", digest):
                raise ValueError("invalid repository package digest")
            # Epoch ':' filenames cannot be created on NTFS. Keep flat digest
            # cache files here and preserve the original POSIX path inside tar.
            local = output / "package-cache" / (digest + ".deb")
            future = executor.submit(fetch, REPOSITORY + urllib.parse.quote(pool, safe="/"), local, digest, int(package["Size"]))
            futures[future] = (package, local, pool)
        for future in as_completed(futures):
            future.result()
            package, local, pool = futures[future]
            downloads.append({"package": package["Package"], "version": package["Version"], "architecture": package["Architecture"], "poolPath": pool, "cacheFile": local.relative_to(output).as_posix(), "sha256": package["SHA256"], "bytes": int(package["Size"]), "installedKiB": int(package.get("Installed-Size", 0)), "depends": package.get("Depends", ""), "preDepends": package.get("Pre-Depends", "")})
            print(json.dumps({"downloaded": package["Package"], "version": package["Version"]}), flush=True)
    downloads.sort(key=lambda item: item["package"])
    snapshot = {"schemaVersion": 1, "kind": "seraph-termux-offline-repository", "repository": REPOSITORY, "architecture": "aarch64", "roots": list(ROOT_PACKAGES), "rootVersions": root_versions, "packages": downloads, "packageCount": len(downloads), "installedKiB": sum(item["installedKiB"] for item in downloads), "downloadBytes": sum(item["bytes"] for item in downloads), "inReleaseSha256": hashlib.sha256(release).hexdigest(), "indexSha256": expected_sha, "indexMatchesRelease": True, "releaseSignatureVerifiedOnHost": False, "aptSignatureVerificationRequired": True, "packageSource": "https://github.com/termux/termux-packages", "licensesIncludedInPackages": True}
    archive_path = output / "offline-repo.tar.gz"
    with archive_path.open("wb") as stream, gzip.GzipFile(filename="", fileobj=stream, mode="wb", mtime=0) as compressed_stream, tarfile.open(fileobj=compressed_stream, mode="w") as archive:
        add_tar_bytes(archive, "dists/stable/InRelease", release)
        add_tar_bytes(archive, "dists/stable/main/binary-aarch64/Packages.gz", compressed)
        add_tar_bytes(archive, "dists/stable/main/binary-aarch64/Packages", raw)
        add_tar_bytes(archive, "seraph/install-roots.txt", install_roots)
        add_tar_bytes(archive, "seraph/repository-manifest.json", (json.dumps(snapshot, indent=2) + "\n").encode("utf-8"))
        for item in downloads:
            add_tar_bytes(archive, item["poolPath"], (output / item["cacheFile"]).read_bytes())
    archive_sha = file_sha256(archive_path)
    # Windows text mode translates LF into CRLF. This is a portable sha256sum
    # sidecar consumed by the phone's POSIX tools, so write explicit ASCII bytes.
    (output / "offline-repo.sha256").write_bytes((archive_sha + "  offline-repo.tar.gz\n").encode("ascii"))
    manifest = {**snapshot, "archiveSha256": archive_sha, "archiveBytes": archive_path.stat().st_size, "deviceInstallExecuted": False}
    (output / "offline-manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    return {key: value for key, value in manifest.items() if key != "packages"}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--metadata", type=Path)
    arguments = parser.parse_args()
    print(json.dumps(prepare(arguments.output, arguments.metadata), indent=2))
