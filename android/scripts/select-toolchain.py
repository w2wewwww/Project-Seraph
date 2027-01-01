"""Select and lock official Windows Android build tools from repository metadata."""
from __future__ import annotations

import argparse
import json
import re
import xml.etree.ElementTree as ET
from pathlib import Path


def children(element: ET.Element) -> dict[str, ET.Element]:
    return {child.tag.split("}")[-1]: child for child in element}


def version_key(value: str) -> tuple[int, ...]:
    return tuple(int(part) for part in value.split(";", 1)[-1].split("."))


def select_google_packages(repository: Path) -> list[dict]:
    candidates: dict[str, list[dict]] = {key: [] for key in ("ndk", "cmake", "build-tools", "platform")}
    for package in ET.parse(repository).getroot():
        if package.tag.split("}")[-1] != "remotePackage":
            continue
        path = package.attrib.get("path", "")
        values = children(package)
        channel = values.get("channelRef")
        if channel is not None and channel.attrib.get("ref") != "channel-0":
            continue
        if values.get("obsolete") is not None:
            continue
        kind = ("ndk" if path.startswith("ndk;") else "cmake" if path.startswith("cmake;")
                else "build-tools" if path == "build-tools;36.0.0"
                else "platform" if path == "platforms;android-36" else None)
        if kind is None:
            continue
        for archive in package.iter():
            if archive.tag.split("}")[-1] != "archive":
                continue
            archive_values = children(archive)
            host = archive_values.get("host-os")
            if host is not None and host.text != "windows":
                continue
            complete = archive_values.get("complete")
            if complete is None:
                continue
            data = children(complete)
            filename = data["url"].text or ""
            if any(marker in filename for marker in ("-beta", "-rc", "preview")):
                continue
            if kind == "platform" and "-ext" in filename:
                continue
            if not re.fullmatch(r"[A-Za-z0-9_.-]+\.zip", filename):
                raise ValueError(f"Unexpected Google archive name: {filename}")
            checksum = data["checksum"]
            version = path.split(";", 1)[1].removeprefix("android-")
            destination = (f"sdk/ndk/{version}" if kind == "ndk" else
                           f"sdk/cmake/{version}" if kind == "cmake" else
                           f"sdk/build-tools/{version}" if kind == "build-tools" else
                           "sdk/platforms/android-36")
            candidates[kind].append({"name": kind, "package": path, "version": version,
                                     "url": "https://dl.google.com/android/repository/" + filename,
                                     "filename": filename, "bytes": int(data["size"].text or "0"),
                                     "hashAlgorithm": checksum.attrib.get("type", "sha1"),
                                     "hash": checksum.text, "destination": destination,
                                     "format": "zip", "stripSingleRoot": True})
    result = []
    for kind, entries in candidates.items():
        if not entries:
            raise ValueError(f"Missing stable Windows package: {kind}")
        result.append(max(entries, key=lambda value: version_key(value["version"])))
    return result


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--metadata-dir", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    jdk = json.loads((args.metadata_dir / "jdk-source.json").read_text(encoding="utf-8-sig"))
    apktool = json.loads((args.metadata_dir / "apktool-source.json").read_text(encoding="utf-8-sig"))
    components = select_google_packages(args.metadata_dir / "repository2-1.xml")
    components.append({"name": "jdk", "version": jdk["version"], "url": jdk["url"],
                       "filename": jdk["name"], "bytes": jdk["bytes"],
                       "hashAlgorithm": "sha256", "hash": jdk["sha256"],
                       "destination": "jdk", "format": "zip", "stripSingleRoot": True})
    digest = apktool.get("digest") or ""
    if not digest.startswith("sha256:"):
        raise ValueError("Apktool upstream asset did not provide a SHA-256 digest")
    components.append({"name": "apktool", "version": apktool["tag"].removeprefix("v"),
                       "url": apktool["url"], "filename": apktool["name"],
                       "bytes": apktool["bytes"], "hashAlgorithm": "sha256",
                       "hash": digest.split(":", 1)[1], "destination": "apktool",
                       "format": "file", "stripSingleRoot": False})
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps({"schemaVersion": 1, "host": "windows-x64", "androidApi": 36,
                                      "components": components}, indent=2) + "\n", encoding="utf-8")
    print(json.dumps({"locked": [{"name": item["name"], "version": item["version"],
                                  "bytes": item["bytes"], "destination": item["destination"]}
                                 for item in components]}, indent=2))


if __name__ == "__main__":
    main()
