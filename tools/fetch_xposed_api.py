#!/usr/bin/env python3
"""Fetch a pinned compile-only API to an external cache; do not bundle its classes."""
from __future__ import annotations
import argparse
import hashlib
from pathlib import Path
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
SHA256 = 'f48c635f1c7469fdec0e00ad2ea0b7a6b2f5b55065784a35b7ca3a84615e8e25'
URL = 'https://maven.aliyun.com/repository/jcenter/de/robv/android/xposed/api/82/api-82.jar'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    path = args.output.resolve()
    if path == ROOT or ROOT in path.parents:
        parser.error('Dependency output must stay outside the source repository.')
    if path.exists():
        data = path.read_bytes()
    else:
        with urllib.request.urlopen(URL, timeout=30) as response:
            data = response.read(1024 * 1024 + 1)
        if len(data) > 1024 * 1024:
            raise ValueError('Unexpected dependency size')
    if hashlib.sha256(data).hexdigest() != SHA256:
        raise ValueError('Compile-only API checksum mismatch')
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    print(f'Verified Xposed API 82: {path}')


if __name__ == '__main__':
    main()
