#!/usr/bin/env python3
"""Validate a source-only publication without reading runtime/account data."""
from __future__ import annotations
import argparse
import json
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
FORBIDDEN_SUFFIXES = {'.apk', '.apks', '.aab', '.dex', '.dll', '.so', '.a', '.o', '.class', '.jar', '.exe', '.p12', '.pfx', '.jks', '.keystore', '.pem', '.key', '.pcap', '.pcapng', '.db', '.sqlite', '.sqlite3', '.7z', '.zip', '.tar', '.gz', '.log'}
FORBIDDEN_PARTS = {'runtime', 'captures', 'diagnostics', 'backups', 'node_modules', '__pycache__', '.git'}
PRIVATE_MARKER = re.compile(r'-----BEGIN (?:RSA |EC |OPENSSH )?' + r'PRIVATE KEY-----')
TOKEN_PATTERN = re.compile(r'\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16})\b')


def source_files(root: Path):
    if (root / '.git').exists():
        result = subprocess.run(['git', '-C', str(root), 'ls-files', '-z'], capture_output=True, check=True)
        names = [n.decode('utf-8') for n in result.stdout.split(b'\0') if n]
        return [root / n for n in names]
    return [p for p in root.rglob('*') if p.is_file() and '.git' not in p.relative_to(root).parts and '__pycache__' not in p.relative_to(root).parts]


def check(root: Path):
    failures = []
    files = source_files(root)
    for required in ['README.md', 'LICENSE', 'SECURITY.md', 'CONTRIBUTING.md', 'THIRD_PARTY_NOTICES.md', '.gitignore', 'project-version.json']:
        if not (root / required).is_file():
            failures.append({'path': required, 'reason': 'required publication file missing'})
    for path in files:
        relative = path.relative_to(root)
        if path.is_symlink():
            failures.append({'path': str(relative), 'reason': 'source symlink is not permitted'})
            continue
        if path.suffix.lower() in FORBIDDEN_SUFFIXES or any(part in FORBIDDEN_PARTS for part in relative.parts):
            failures.append({'path': str(relative), 'reason': 'generated/private artifact'})
        if path.name == 'global-metadata.dat' or path.name.startswith('_bcdb'):
            failures.append({'path': str(relative), 'reason': 'original game metadata/save state'})
        data = path.read_bytes()
        if len(data) > 10 * 1024 * 1024:
            failures.append({'path': str(relative), 'reason': 'unexpected large source file'})
        if data.startswith((b'\x7fELF', b'MZ', b'dex\n', b'PK\x03\x04', b'\x1f\x8b')):
            failures.append({'path': str(relative), 'reason': 'compiled/archive payload'})
        if path.suffix.lower() == '.png':
            continue
        try:
            text = data.decode('utf-8-sig')
        except UnicodeDecodeError:
            failures.append({'path': str(relative), 'reason': 'non-UTF8 source text'})
            continue
        for number, line in enumerate(text.splitlines(), 1):
            if PRIVATE_MARKER.search(line) or TOKEN_PATTERN.search(line):
                failures.append({'path': str(relative), 'line': number, 'reason': 'private credential material'})
    for module, package in [('offlinehelper-lsposed', 'org.seraph.offlinehelper'), ('shopfix-lsposed', 'org.seraph.shopfix')]:
        for name, expected in [('xposed_init', package + '.ModuleEntry'), ('native_init', 'libseraph_' + package.rsplit('.', 1)[-1] + '.so')]:
            path = root / 'android' / module / 'assets' / name
            if not path.is_file() or path.read_text(encoding='utf-8').strip() != expected:
                failures.append({'path': str(path.relative_to(root)), 'reason': 'required LSPosed module entry missing or mismatched'})
    readme = (root / 'README.md').read_text(encoding='utf-8')
    if not readme.startswith('# Project Seraph\n'):
        failures.append({'path': 'README.md', 'reason': 'project title mismatch'})
    if re.search(r'[\u3400-\u9fff]', readme):
        failures.append({'path': 'README.md', 'reason': 'root README must be English'})
    result = {'ok': not failures, 'filesChecked': len(files), 'sourceBytes': sum(p.stat().st_size for p in files), 'failures': failures}
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=ROOT)
    parser.add_argument('--json', action='store_true')
    args = parser.parse_args()
    result = check(args.root.resolve())
    print(json.dumps(result, indent=2) if args.json else f"Source publication check: {'PASS' if result['ok'] else 'FAIL'} ({result['filesChecked']} files)")
    if not args.json:
        for item in result['failures']:
            print(f"{item['path']}: {item['reason']}")
    return 0 if result['ok'] else 1


if __name__ == '__main__':
    sys.exit(main())
