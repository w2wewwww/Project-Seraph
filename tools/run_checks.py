#!/usr/bin/env python3
"""Run source-only checks. No phone deployment or live database is performed."""
from __future__ import annotations
import argparse
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
GO_MODULES = ['upstream/lilypad-lilypad-v0.2.0', 'android/server-kit', 'android/resource-bridge', 'android/repair-vault']


def run(args, cwd=ROOT, env=None):
    print('+ ' + ' '.join(map(str, args)), flush=True)
    subprocess.run(list(map(str, args)), cwd=cwd, env=env, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--python', action='store_true', help='Run pure Python packaging and service-control tests.')
    parser.add_argument('--go', action='store_true', help='Run Go unit tests and vet in each module.')
    parser.add_argument('--go-bin', default='go')
    args = parser.parse_args()
    run([sys.executable, ROOT / 'tools/check_repository.py'])
    if args.python:
        env = dict(os.environ, PYTHONDONTWRITEBYTECODE='1')
        with tempfile.TemporaryDirectory(prefix='seraph-source-checks-') as cache:
            env['SERAPH_CHECK_CACHE'] = cache
            for directory in ['android/packaging', 'android/server-kit/tests']:
                run([sys.executable, '-m', 'unittest', 'discover', '-s', '.', '-p', 'test_*.py'], ROOT / directory, env)
            run([sys.executable, ROOT / 'android/manager/tests/native_host_test.py', '--shell', '/bin/sh', '--work-root', Path(cache) / 'native-host'], ROOT, env)
    if args.go:
        for module in GO_MODULES:
            run([args.go_bin, 'vet', './...'], ROOT / module)
            run([args.go_bin, 'test', '-p', '2', './...'], ROOT / module)
    return 0


if __name__ == '__main__':
    sys.exit(main())
