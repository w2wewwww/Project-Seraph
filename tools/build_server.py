#!/usr/bin/env python3
"""Build local server components into an external directory; never install them."""
from __future__ import annotations
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
TARGETS = {'linux-amd64': ('linux', 'amd64'), 'windows-amd64': ('windows', 'amd64'), 'android-arm64': ('android', 'arm64')}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--target', choices=TARGETS, default='linux-amd64')
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--go', default='go')
    args = parser.parse_args()
    output = args.output.expanduser().resolve()
    if output == ROOT or ROOT in output.parents:
        parser.error('Build output must be outside the source repository.')
    output.mkdir(parents=True, exist_ok=True)
    goos, arch = TARGETS[args.target]
    env = dict(os.environ, GOOS=goos, GOARCH=arch, CGO_ENABLED='0', GOTOOLCHAIN='local')
    flags = '-s -w' + (' -R=16384' if goos == 'android' else '')
    suffix = '.exe' if goos == 'windows' else ''
    builds = [('lilypad', 'upstream/lilypad-lilypad-v0.2.0', './cmd/lilypad'), ('seraph-admin', 'android/server-kit', './cmd/seraph-admin'), ('seraph-supervisor', 'android/server-kit', './cmd/seraph-supervisor'), ('seraph-master', 'android/server-kit', './cmd/seraph-master'), ('seraph-repair-vault', 'android/repair-vault', '.')]
    # The checkpoint helper uses Linux/Android filesystem primitives; it is
    # not part of the Windows game/admin server binary set.
    if goos == 'windows':
        builds = [item for item in builds if item[0] != 'seraph-repair-vault']
    records = []
    for name, module, package in builds:
        path = output / f'{name}-{args.target}{suffix}'
        command = [args.go, 'build', '-mod=readonly', '-p', '2', '-trimpath', '-buildvcs=false', '-ldflags=' + flags, '-o', str(path), package]
        subprocess.run(command, cwd=ROOT / module, env=env, check=True)
        records.append({'name': path.name, 'bytes': path.stat().st_size, 'sha256': hashlib.file_digest(path.open('rb'), 'sha256').hexdigest()})
    (output / 'build-manifest.json').write_text(json.dumps({'project': 'Project Seraph', 'target': args.target, 'artifacts': records, 'deploymentPerformed': False}, indent=2) + '\n')
    print(f'Built {len(records)} components in {output}; no server or phone was modified.')


if __name__ == '__main__':
    main()
