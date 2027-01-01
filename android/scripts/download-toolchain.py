"""Download verified, pinned tools into an explicit external cache; never install globally."""
from __future__ import annotations

import argparse
import hashlib
import json
import shutil
import stat
import time
import re
import subprocess
import urllib.request
import zipfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path, PurePosixPath


def within(root: Path, path: Path) -> Path:
    resolved = path.resolve()
    if not resolved.is_relative_to(root.resolve()) or resolved == root.resolve():
        raise ValueError(f"Path must stay inside the configured cache: {path}")
    return resolved


def digest(path: Path, algorithm: str) -> str:
    value = hashlib.new(algorithm)
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            value.update(block)
    return value.hexdigest()


def curl_range(component: dict, archive: Path, partial: Path, offset: int, end: int) -> int:
    """Use Windows Schannel where the OpenSSL download path is unreliable."""
    executable = shutil.which("curl.exe") or shutil.which("curl")
    if not executable:
        raise ValueError("curl transport requested but curl was not found")
    chunk = archive.with_name(archive.name + ".range")
    headers = archive.with_name(archive.name + ".headers")
    response = subprocess.run([executable, "--silent", "--show-error", "--fail", "--location",
                               "--retry", "2", "--retry-delay", "1", "--max-time", "120",
                               "--header", "Accept-Encoding: identity", "--range", f"{offset}-{end}",
                               "--dump-header", str(headers), "--output", str(chunk), component["url"]],
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    header_text = headers.read_text(encoding="iso-8859-1") if headers.exists() else ""
    ranges = re.findall(r"(?im)^Content-Range:\s*bytes (\d+)-(\d+)/(\d+)\s*$", header_text)
    if not ranges:
        raise OSError(f"curl range download failed ({response.returncode}) for {component['name']}")
    actual = tuple(map(int, ranges[-1]))
    if actual != (offset, end, component["bytes"]):
        raise ValueError(f"Unexpected curl Content-Range for {component['name']}: {actual}")
    size = chunk.stat().st_size if chunk.exists() else 0
    if size > end - offset + 1:
        raise ValueError("Range response exceeded the requested byte interval")
    if size:
        with chunk.open("rb") as incoming, partial.open("ab") as outgoing:
            shutil.copyfileobj(incoming, outgoing, 1024 * 1024)
    # These exact generated files have already been checked to remain in the cache.
    if chunk.exists():
        chunk.unlink()
    if response.returncode or size != end - offset + 1:
        raise OSError(f"Short curl response for {component['name']}; partial data retained")
    return offset + size


def download(component: dict, archive: Path, transport: str) -> None:
    """Resume short responses with bounded ranges; the pinned digest gates promotion."""
    expected = component["bytes"]
    partial = archive.with_name(archive.name + ".partial")
    if archive.exists():
        if archive.stat().st_size == expected:
            return
        if archive.stat().st_size > expected or partial.exists():
            raise ValueError(f"Conflicting or oversized cached download: {archive}")
        archive.rename(partial)
    offset = partial.stat().st_size if partial.exists() else 0
    if offset > expected:
        raise ValueError(f"Oversized partial download: {partial}")
    failures, last_progress = 0, offset
    print(f"Downloading: {component['name']} ({offset / 1048576:.1f}/{expected / 1048576:.1f} MiB)", flush=True)
    while offset < expected:
        end = min(expected - 1, offset + 4 * 1024 * 1024 - 1)
        request = urllib.request.Request(component["url"], headers={
            "User-Agent": "Seraph-Android-Build/0.1", "Accept-Encoding": "identity",
            "Range": f"bytes={offset}-{end}"})
        before = offset
        try:
            if transport == "curl":
                offset = curl_range(component, archive, partial, offset, end)
                failures = 0
                if offset - last_progress >= 64 * 1024 * 1024:
                    print(f"Downloaded: {component['name']} {offset / 1048576:.1f}/{expected / 1048576:.1f} MiB", flush=True)
                    last_progress = offset
                continue
            with urllib.request.urlopen(request, timeout=120) as incoming:
                content_range = incoming.headers.get("Content-Range", "")
                match = re.fullmatch(r"bytes (\d+)-(\d+)/(\d+)", content_range)
                if incoming.status != 206 or not match or tuple(map(int, match.groups())) != (offset, end, expected):
                    raise ValueError(f"Unexpected range response for {component['name']}: {incoming.status} {content_range}")
                with partial.open("ab") as outgoing:
                    remaining = end - offset + 1
                    while remaining:
                        block = incoming.read(min(1024 * 1024, remaining))
                        if not block:
                            break
                        outgoing.write(block)
                        offset += len(block)
                        remaining -= len(block)
                if remaining:
                    raise OSError("Short range response; resume from verified byte position")
            failures = 0
        except OSError as error:
            offset = partial.stat().st_size if partial.exists() else before
            failures += 1
            if failures >= 5:
                raise OSError(f"Repeated tool download interruption for {component['name']}") from error
            print(f"Resuming: {component['name']} at {offset / 1048576:.1f} MiB", flush=True)
            time.sleep(1)
        if offset - last_progress >= 64 * 1024 * 1024:
            print(f"Downloaded: {component['name']} {offset / 1048576:.1f}/{expected / 1048576:.1f} MiB", flush=True)
            last_progress = offset
    partial.rename(archive)


def extract(archive: Path, destination: Path, strip_root: bool) -> None:
    destination.mkdir(parents=True, exist_ok=False)
    with zipfile.ZipFile(archive) as source:
        members = source.infolist()
        first_parts = {PurePosixPath(member.filename).parts[0] for member in members if member.filename}
        prefix = next(iter(first_parts)) if strip_root and len(first_parts) == 1 else None
        for member in members:
            path = PurePosixPath(member.filename)
            if path.is_absolute() or ".." in path.parts or "\\" in member.filename:
                raise ValueError(f"Unsafe tool archive entry: {member.filename}")
            mode = member.external_attr >> 16
            if stat.S_ISLNK(mode):
                raise ValueError(f"Symbolic link in Windows tool archive: {member.filename}")
            parts = path.parts[1:] if prefix else path.parts
            if not parts:
                continue
            output = within(destination, destination.joinpath(*parts))
            if member.is_dir():
                output.mkdir(parents=True, exist_ok=True)
                continue
            output.parent.mkdir(parents=True, exist_ok=True)
            with source.open(member) as incoming, output.open("xb") as outgoing:
                shutil.copyfileobj(incoming, outgoing, 1024 * 1024)


def promote(staging: Path, destination: Path) -> None:
    # Windows scanners may briefly hold a newly extracted executable/directory.
    # Retain the verified stage and retry, without replacing an installed tool.
    for attempt in range(20):
        if destination.exists():
            raise ValueError(f"Tool destination appeared during promotion: {destination}")
        try:
            staging.rename(destination)
            return
        except PermissionError:
            if attempt == 19:
                raise
            time.sleep(0.5)


def prepare(component: dict, cache_root: Path, transport: str) -> dict:
    destination = within(cache_root, cache_root / component["destination"])
    marker = destination / ".seraph-tool.json"
    if marker.is_file():
        previous = json.loads(marker.read_text(encoding="utf-8"))
        if previous.get("sourceHash") == component["hash"]:
            print(f"Ready: {component['name']} {component['version']}", flush=True)
            return previous
        raise ValueError(f"Existing tool marker differs: {destination}")
    downloads = within(cache_root, cache_root / "downloads")
    downloads.mkdir(parents=True, exist_ok=True)
    archive = within(cache_root, downloads / component["filename"])
    download(component, archive, transport)
    if archive.stat().st_size != component["bytes"]:
        raise ValueError(f"Tool download length mismatch: {archive}")
    actual = digest(archive, component["hashAlgorithm"])
    if actual.lower() != component["hash"].lower():
        raise ValueError(f"Tool download digest mismatch: {archive}")
    destination.parent.mkdir(parents=True, exist_ok=True)
    if destination.exists():
        raise ValueError(f"Unverified destination already exists: {destination}")
    staging_root = within(cache_root, cache_root / "staging")
    staging_root.mkdir(parents=True, exist_ok=True)
    staging = within(cache_root, staging_root / component["name"])
    if staging.exists():
        staged_marker = staging / ".seraph-tool.json"
        if not staged_marker.is_file():
            raise ValueError(f"Incomplete extraction retained for inspection: {staging}")
        staged_result = json.loads(staged_marker.read_text(encoding="utf-8"))
        if staged_result.get("sourceHash") != component["hash"] or staged_result.get("archiveSha256") != digest(archive, "sha256"):
            raise ValueError(f"Staged tool identity differs: {staging}")
        promote(staging, destination)
        print(f"Recovered: {component['name']} {component['version']}", flush=True)
        return staged_result
    if component["format"] == "zip":
        extract(archive, staging, component["stripSingleRoot"])
    else:
        staging.mkdir(parents=True, exist_ok=False)
        shutil.copy2(archive, staging / component["filename"])
    result = {"name": component["name"], "version": component["version"],
              "sourceHash": component["hash"], "archiveSha256": digest(archive, "sha256"),
              "sourceUrl": component["url"], "path": str(destination)}
    (staging / ".seraph-tool.json").write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
    promote(staging, destination)
    print(f"Prepared: {component['name']} {component['version']}", flush=True)
    return result


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--lock", type=Path, required=True)
    parser.add_argument("--cache-root", type=Path, required=True)
    parser.add_argument("--only", help="Comma-separated component names")
    parser.add_argument("--transport", choices=("urllib", "curl"), default="urllib")
    parser.add_argument("--google-cdn", action="store_true", help="Use Google's official redirector CDN with the same pinned hashes")
    args = parser.parse_args()
    lock = json.loads(args.lock.read_text(encoding="utf-8"))
    args.cache_root.mkdir(parents=True, exist_ok=True)
    wanted = set(args.only.split(",")) if args.only else None
    components = [item for item in lock["components"] if wanted is None or item["name"] in wanted]
    if args.google_cdn:
        components = [dict(item, url=item["url"].replace("https://dl.google.com/android/repository/",
                       "https://redirector.gvt1.com/edgedl/android/repository/")) for item in components]
    if wanted and wanted != {item["name"] for item in components}:
        raise ValueError("Unknown requested tool component")
    with ThreadPoolExecutor(max_workers=3) as executor:
        results = list(executor.map(lambda component: prepare(component, args.cache_root, args.transport), components))
    print(json.dumps({"prepared": results}, indent=2), flush=True)


if __name__ == "__main__":
    main()
