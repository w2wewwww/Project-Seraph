#!/usr/bin/env python3
"""Prepare the exact reviewed ShadowHook Git source in an external cache."""
from __future__ import annotations
import argparse
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
COMMIT = '854c775c2c3676e57a0f383597ebf420b5204161'
URL = 'https://github.com/bytedance/android-inline-hook.git'


def output(args, cwd):
    return subprocess.check_output(args, cwd=cwd, text=True).strip()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    path = args.output.resolve()
    if path == ROOT or ROOT in path.parents:
        parser.error('Dependency checkout must be outside the source repository.')
    if not path.exists():
        path.mkdir(parents=True)
        subprocess.run(['git', 'init', str(path)], check=True)
        subprocess.run(['git', '-C', str(path), 'remote', 'add', 'origin', URL], check=True)
        subprocess.run(['git', '-C', str(path), 'fetch', '--depth', '1', 'origin', COMMIT], check=True)
        subprocess.run(['git', '-C', str(path), 'checkout', '--detach', 'FETCH_HEAD'], check=True)
    if output(['git', 'rev-parse', 'HEAD'], path) != COMMIT or output(['git', 'status', '--porcelain'], path):
        raise ValueError('Existing dependency is not the exact clean reviewed checkout; it was not overwritten.')
    print(f'Verified clean ShadowHook source: {COMMIT}')


if __name__ == '__main__':
    main()
