#!/usr/bin/env python3
"""Record completed offline APT installation without exposing account data."""
from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import time

from service_control import require_termux, termux_report


def verify(snapshot: Path, runtime: Path) -> dict:
    prefix = require_termux()
    manifest = json.loads((snapshot / "seraph" / "repository-manifest.json").read_text())
    if manifest.get("kind") != "seraph-termux-offline-repository" or manifest.get("architecture") != "aarch64":
        raise ValueError("offline repository identity mismatch")
    release = snapshot / "dists" / "stable" / "InRelease"
    if hashlib.sha256(release.read_bytes()).hexdigest() != manifest["inReleaseSha256"]:
        raise ValueError("installed repository metadata changed")
    keyrings = sorted((prefix / "etc" / "apt" / "trusted.gpg.d").glob("*.gpg"))
    if (prefix / "etc" / "apt" / "trusted.gpg").is_file():
        keyrings.append(prefix / "etc" / "apt" / "trusted.gpg")
    if not keyrings:
        raise ValueError("the existing Termux APT keyring is missing")
    verify_command = [str(prefix / "bin" / "gpgv"), "--status-fd", "1"]
    for keyring in keyrings:
        verify_command.extend(["--keyring", str(keyring)])
    signature = subprocess.run([*verify_command, str(release)], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, check=True)
    if "[GNUPG:] VALIDSIG " not in signature.stdout:
        raise ValueError("official InRelease signature was not validated")
    observed = {}
    for name, expected in manifest["rootVersions"].items():
        result = subprocess.run([str(prefix / "bin" / "dpkg-query"), "-W", "-f=${Version}", name], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, check=True)
        observed[name] = result.stdout.strip()
        if observed[name] != expected:
            raise ValueError(f"installed root package version mismatch: {name}")
    report = {"schemaVersion": 1, "kind": "seraph-termux-offline-installation", "completedAtUnix": int(time.time()), "archiveSha256": (snapshot / "seraph-archive-sha256").read_text().strip(), "rootVersions": observed, "officialInReleaseVerifiedByGpgv": True, "temporaryAptSourcesUsed": True, "serviceStarted": False, "environment": termux_report(prefix)}
    (runtime / "installation-report.json").write_text(json.dumps(report, indent=2) + "\n")
    return {**report, "report": str(runtime / "installation-report.json")}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--snapshot", required=True, type=Path)
    parser.add_argument("--runtime", required=True, type=Path)
    args = parser.parse_args()
    try:
        print(json.dumps(verify(args.snapshot, args.runtime), indent=2))
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        parser.exit(1, f"offline installation verification failed: {error}\n")
