"""Publish verified public supplements into the coexistence app's own files.

A new, bounded staging directory is verified completely before promotion.
Publishing a new resource directory is independent of the app's lifecycle;
existing final resources are preserved, including during automatic relaunch.
No original-game, account, SDK-key, UnityCache index or service writes occur.
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import io
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tarfile
import uuid

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'resource-bridge' / 'tools'))
import prepare_supplemental_bundle_profile as profile

PACKAGE = 'com.heavenburnsred.seraph'
CLONE_ROOT = '/storage/emulated/0/Android/data/' + PACKAGE + '/files'
HEX32 = re.compile(r'[0-9a-f]{32}\Z')


def require(value, code):
    if not value:
        raise ValueError(code)


def checksum_manifest(rows):
    result = []
    for row in rows:
        require(isinstance(row.get('version'), str) and HEX32.fullmatch(row['version']) and
                isinstance(row.get('observedSha256'), str) and profile.HEX64.fullmatch(row['observedSha256']),
                'supplemental-deploy-file-identity-invalid')
        result.append(row['observedSha256'] + '  ' + row['version'] + '.bundle\n')
    require(len(result) == len(set(result)) and
            len({row['version'] for row in rows}) == len(rows), 'supplemental-deploy-duplicate-version')
    return ''.join(result).encode('ascii')


def bounded_stage(canonical_root, stage_id, resource_version):
    suffix = '/Android/data/' + PACKAGE + '/files'
    require(canonical_root.startswith('/') and canonical_root.endswith(suffix) and
            '\n' not in canonical_root and '\r' not in canonical_root and
            len(canonical_root) <= 1024 and all(part not in ('.', '..') for part in canonical_root.split('/')),
            'supplemental-deploy-clone-root-invalid')
    require(HEX32.fullmatch(stage_id), 'supplemental-deploy-stage-id-invalid')
    version = profile.supplements.resource_version(resource_version)
    return canonical_root + '/SeraphResources/Android/.staging-' + version + '-' + stage_id


class Device:
    def __init__(self, adb, serial):
        require(adb.is_absolute() and adb.is_file() and not adb.is_symlink(), 'supplemental-deploy-adb-invalid')
        require(re.fullmatch('[a-zA-Z0-9_-]{1,64}', serial), 'supplemental-deploy-device-invalid')
        self.base = [str(adb), '-s', serial]

    def run(self, *arguments, timeout=40):
        result = subprocess.run(self.base + list(arguments), capture_output=True, timeout=timeout,
            creationflags=subprocess.CREATE_NO_WINDOW if os.name == 'nt' else 0)
        require(result.returncode == 0, 'supplemental-deploy-device-operation-failed')
        return result.stdout.decode('utf-8', errors='strict')

    def root(self, command, timeout=40):
        return self.run('exec-out', 'su -c ' + shlex.quote('set -eu\n' + command), timeout=timeout)

    def identity(self):
        values = self.run('shell', 'pm', 'list', 'packages', '-U', PACKAGE).splitlines()
        matches = [re.fullmatch('package:' + re.escape(PACKAGE) + r' uid:(\d+)', line) for line in values]
        matches = [match for match in matches if match]
        require(len(matches) == 1 and int(matches[0][1]) >= 10000, 'supplemental-deploy-clone-uid-invalid')
        uid = int(matches[0][1])
        root = self.root('readlink -f ' + shlex.quote(CLONE_ROOT)).strip()
        bounded_stage(root, '0'*32, 'identity')
        metadata = self.root('stat -c %u:%g ' + shlex.quote(root)).strip()
        require(re.fullmatch(r'\d+:\d+', metadata), 'supplemental-deploy-root-owner-invalid')
        owner, group = map(int, metadata.split(':'))
        require(owner == uid, 'supplemental-deploy-root-owner-invalid')
        return uid, group, root

    def is_running(self):
        state = subprocess.run(self.base + ['shell', 'pidof', PACKAGE], capture_output=True, timeout=20,
            creationflags=subprocess.CREATE_NO_WINDOW if os.name == 'nt' else 0)
        require(state.returncode in (0, 1), 'supplemental-deploy-clone-state-unknown')
        return bool(state.stdout.strip())


def prepare(args):
    output = args.output
    require(output.is_absolute() and output.parent.is_dir() and not output.exists() and not output.is_symlink() and
            (os.name != 'nt' or output.drive.lower() == 'e:'), 'supplemental-deploy-new-output-required')
    record = profile.document(args.supplemental_root / 'manifest.json', args.expect_manifest_sha256)
    version = profile.supplements.resource_version(args.resource_version)
    require(record.get('resourceVersion', version) == version, 'supplemental-deploy-resource-description-mismatch')
    # The completed manifest is SHA-pinned above. Full file SHA-256 and exact
    # receipts prove these are the same bytes whose decoded CRC was accepted;
    # avoid decompressing them again for transfer. Device hashes are also
    # checked after extraction, and the original Unity provider retains its CRC.
    rows_by_version = profile.supplemental_rows(args.supplemental_root, record, recheck_crc=False)
    rows = [rows_by_version[key] for key in sorted(rows_by_version)]
    checksums = checksum_manifest(rows)
    device = Device(args.adb, args.device)
    uid, group, root = device.identity()
    stage = bounded_stage(root, uuid.uuid4().hex, version)
    final = root + '/SeraphResources/Android/' + version
    final_q, stage_q = shlex.quote(final), shlex.quote(stage)
    resource_root = root + '/SeraphResources'
    android_root = resource_root + '/Android'
    # Reject existing resources before creating the stage. A running app cannot
    # see any partial file: its new final directory appears only after all hashes
    # pass, and the runtime independently hashes each selected file again.
    device.root('test ! -e ' + final_q + '\ntest ! -L ' + final_q + '\n' +
                'test ! -e ' + stage_q + '\ntest ! -L ' + stage_q)
    free_line = device.root('df -k ' + shlex.quote(root)).splitlines()[-1].split()
    require(len(free_line) >= 4 and free_line[3].isdecimal() and
            int(free_line[3]) * 1024 >= record['declaredBytes'] + 512 * 1024**2,
            'supplemental-deploy-device-space-insufficient')
    clone_was_running = device.is_running()
    for path in (resource_root, android_root):
        quoted = shlex.quote(path)
        device.root('test ! -L ' + quoted + '\n' +
            'if [ ! -e ' + quoted + ' ]; then mkdir ' + quoted + '; chown ' + str(uid) + ':' + str(group) + ' ' + quoted + '; fi\n' +
            'test -d ' + quoted + '\ntest "$(stat -c %u ' + quoted + ')" = ' + str(uid))
    require(device.identity() == (uid, group, root), 'supplemental-deploy-identity-changed')
    device.root('mkdir -m 700 ' + stage_q + '\nchown ' + str(uid) + ':' + str(group) + ' ' + stage_q)
    output.mkdir()
    (output / 'expected.sha256').write_bytes(checksums)
    tar_command = 'su -c ' + shlex.quote('set -eu\ntest -d ' + stage_q + '\ntest ! -L ' + stage_q +
        '\ntar -xf - -C ' + stage_q)
    print(json.dumps(dict(phase='copying', resources=len(rows), bytes=record['declaredBytes'],
                         cloneUid=uid, stage=stage)), flush=True)
    with (output / 'transfer.stdout.log').open('wb') as stdout, (output / 'transfer.stderr.log').open('wb') as stderr:
        process = subprocess.Popen(device.base + ['exec-in', tar_command], stdin=subprocess.PIPE,
            stdout=stdout, stderr=stderr, creationflags=subprocess.CREATE_NO_WINDOW if os.name == 'nt' else 0)
        try:
            with tarfile.open(fileobj=process.stdin, mode='w|') as archive:
                for index, row in enumerate(rows, 1):
                    name = row['version'] + '.bundle'
                    info = tarfile.TarInfo(name)
                    info.size = row['observedBytes']; info.mode = 0o600; info.uid = uid; info.gid = group
                    path = args.supplemental_root / 'payloads' / name
                    with path.open('rb') as stream:
                        archive.addfile(info, stream)
                    if index % 100 == 0:
                        print(json.dumps(dict(phase='copying', copied=index, total=len(rows))), flush=True)
                info = tarfile.TarInfo('expected.sha256'); info.size = len(checksums)
                info.mode = 0o600; info.uid = uid; info.gid = group
                archive.addfile(info, io.BytesIO(checksums))
            process.stdin.close()
            require(process.wait(timeout=40) == 0, 'supplemental-deploy-transfer-failed')
        except BaseException:
            if process.poll() is None:
                process.terminate()
            raise
    require(device.identity() == (uid, group, root), 'supplemental-deploy-identity-changed')
    print(json.dumps(dict(phase='verifying-device', resources=len(rows))), flush=True)
    command = ('test -d ' + stage_q + '\ntest ! -L ' + stage_q + '\ncd ' + stage_q + '\n' +
        'test "$(find . -mindepth 1 ! -type f -print | wc -l)" = 0\n' +
        'test "$(find . -type f | wc -l)" = ' + str(len(rows) + 1) + '\n' +
        'chown -R ' + str(uid) + ':' + str(group) + ' ' + stage_q + '\n' +
        'sha256sum -c expected.sha256')
    verified = device.root(command, timeout=600)
    (output / 'device-checksums.log').write_text(verified, encoding='utf-8')
    require(verified.splitlines() == [row['version'] + '.bundle: OK' for row in rows],
            'supplemental-deploy-device-checksums-incomplete')
    require(device.identity() == (uid, group, root), 'supplemental-deploy-identity-changed')
    device.root('test ! -e ' + final_q + '\ntest ! -L ' + final_q + '\n' +
                'test -d ' + stage_q + '\ntest ! -L ' + stage_q + '\nmv ' + stage_q + ' ' + final_q)
    acceptance = dict(schemaVersion=1, recordedAtUtc=datetime.now(timezone.utc).isoformat(),
        package=PACKAGE, cloneUid=uid, resourceRoot=final, resourceVersion=version, manifestSha256=args.expect_manifest_sha256,
        resources=len(rows), bytes=record['declaredBytes'], allDeviceFileHashesMatched=True,
        originalAppOperated=False, originalFilesWritten=False, accountOrSdkFilesWritten=False,
        unityCacheIndexWritten=False, existingFilesReplaced=False,
        cloneStopRequested=False, cloneWasRunningBeforeCopy=clone_was_running,
        toolSha256=profile.supplements.sha(Path(__file__)),
        runtimeGameLoadVerified=False)
    (output / 'acceptance.json').write_text(json.dumps(acceptance, indent=2) + '\n', encoding='utf-8')
    print(json.dumps(acceptance), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--adb', type=Path, required=True)
    parser.add_argument('--device', required=True)
    parser.add_argument('--supplemental-root', type=Path, required=True)
    parser.add_argument('--expect-manifest-sha256', required=True)
    parser.add_argument('--resource-version', required=True)
    parser.add_argument('--output', type=Path, required=True)
    prepare(parser.parse_args())


if __name__ == '__main__':
    main()
