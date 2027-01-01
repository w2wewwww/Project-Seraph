#!/usr/bin/env python3
"""Build source-only ARM64 LSPosed modules. No original game APK is required."""
from __future__ import annotations
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import struct
import subprocess
import sys
import zipfile

ROOT = Path(__file__).resolve().parents[1]
API_SHA256 = 'f48c635f1c7469fdec0e00ad2ea0b7a6b2f5b55065784a35b7ca3a84615e8e25'


def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def run(arguments, env=None):
    subprocess.run(list(map(str, arguments)), env=env, check=True)


def external(path, label):
    path = path.expanduser().resolve()
    if path == ROOT or ROOT in path.parents:
        raise ValueError(f'{label} must stay outside the source repository')
    return path


def tool(directory, name):
    candidates = [directory / name, directory / (name + '.exe')]
    for candidate in candidates:
        if candidate.is_file():
            return candidate
    raise FileNotFoundError(f'Missing {name} in {directory}')


def aligned_apk(raw, output, dex_files, library, assets, native_name):
    replacements = {p.name: p.read_bytes() for p in dex_files}
    replacements[native_name] = library.read_bytes()
    replacements.update(assets)
    with zipfile.ZipFile(raw) as source, zipfile.ZipFile(output, 'w') as target:
        names = source.namelist()
        for name in names + sorted(set(replacements) - set(names)):
            info = source.getinfo(name) if name in names else zipfile.ZipInfo(name)
            content = replacements[name] if name in replacements else source.read(name)
            native = name.startswith('lib/') and not name.endswith('/')
            info.compress_type = zipfile.ZIP_STORED if native else zipfile.ZIP_DEFLATED
            info.extra = b''
            info.flag_bits = 0
            alignment = 16384 if native else 4
            needed = (-(target.fp.tell() + 30 + len(name.encode('utf-8')))) % alignment
            if needed:
                total = needed if needed >= 4 else needed + alignment
                info.extra = struct.pack('<HH', 0xD935, total - 4) + bytes(total - 4)
            target.writestr(info, content)


def verify_native_offset(apk, name):
    with zipfile.ZipFile(apk) as archive, apk.open('rb') as stream:
        info = archive.getinfo(name)
        stream.seek(info.header_offset)
        header = stream.read(30)
        size_name, size_extra = struct.unpack_from('<HH', header, 26)
        offset = info.header_offset + 30 + size_name + size_extra
        if info.compress_type != zipfile.ZIP_STORED or offset % 16384:
            raise ValueError('Native ZIP data is not uncompressed and 16 KiB-aligned')
        return offset


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--sdk', type=Path, required=True)
    parser.add_argument('--ndk', type=Path, required=True)
    parser.add_argument('--xposed-api', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--build-tools', help='SDK build-tools version; defaults to the newest installed version')
    parser.add_argument('--platform', help='SDK platform directory name; defaults to the newest installed Android platform')
    parser.add_argument('--cmake', default='cmake')
    parser.add_argument('--ninja', default='ninja')
    parser.add_argument('--java', default='java')
    parser.add_argument('--javac', default='javac')
    parser.add_argument('--keystore', type=Path)
    parser.add_argument('--password-file', type=Path)
    parser.add_argument('--alias', default='seraph-android')
    parser.add_argument('--unsigned', action='store_true', help='Produce noninstallable verification artifacts without accessing a key')
    args = parser.parse_args()
    output = external(args.output, 'Build output')
    if output.exists() and any(output.iterdir()):
        parser.error('Use a new or empty external output directory')
    if not args.unsigned and (args.keystore is None or args.password_file is None):
        parser.error('Supply a keystore/password-file, or explicitly use --unsigned')
    sdk, ndk = args.sdk.resolve(), args.ndk.resolve()
    api = external(args.xposed_api, 'Compile-only dependency')
    if digest(api) != API_SHA256:
        raise ValueError('Compile-only Xposed API checksum mismatch')
    build_tools = sdk / 'build-tools' / args.build_tools if args.build_tools else sorted((sdk / 'build-tools').iterdir())[-1]
    platform = sdk / 'platforms' / args.platform if args.platform else sorted((sdk / 'platforms').glob('android-*'), key=lambda p: tuple(int(n) for n in re.findall(r'\d+', p.name)))[-1]
    android_jar = platform / 'android.jar'
    aapt = tool(build_tools, 'aapt2')
    d8 = build_tools / 'lib/d8.jar'
    signer = build_tools / 'lib/apksigner.jar'
    for path in [android_jar, d8, signer, ndk / 'build/cmake/android.toolchain.cmake']:
        if not path.is_file():
            raise FileNotFoundError(path)
    output.mkdir(parents=True, exist_ok=True)
    version = json.loads((ROOT / 'project-version.json').read_text())
    records = []
    for entry in version['modules']:
        package = entry['package']
        module = package.rsplit('.', 1)[-1]
        source = ROOT / 'android' / (module + '-lsposed')
        metadata = runpy.run_path(str(source / 'build.py'), run_name='build_metadata')
        metadata['validate_source_metadata']()
        fingerprint, sources = metadata['source_identity']()
        stage = output / module
        stage.mkdir()
        native = stage / 'native'
        run([args.cmake, '-S', source / 'native', '-B', native, '-G', 'Ninja', '-DCMAKE_MAKE_PROGRAM=' + args.ninja, '-DCMAKE_TOOLCHAIN_FILE=' + str(ndk / 'build/cmake/android.toolchain.cmake'), '-DANDROID_ABI=arm64-v8a', '-DANDROID_PLATFORM=android-28', '-DANDROID_STL=c++_static', '-DCMAKE_BUILD_TYPE=Release', '-DHELPER_VERSION=' + entry['versionName'], '-DHELPER_SOURCE=' + fingerprint])
        run([args.cmake, '--build', native, '--parallel', '2'])
        library = native / ('libseraph_' + module + '.so')
        elf = metadata['elf_check'](library)
        classes = stage / 'classes'
        classes.mkdir()
        java_sources = sorted((source / 'src').rglob('*.java'))
        run([args.javac, '--release', '8', '-Xlint:-options', '-encoding', 'UTF-8', '-classpath', str(android_jar) + os.pathsep + str(api), '-d', classes, *java_sources])
        class_jar = stage / 'module-classes.jar'
        with zipfile.ZipFile(class_jar, 'w', zipfile.ZIP_DEFLATED) as archive:
            for path in classes.rglob('*.class'):
                relative = path.relative_to(classes).as_posix()
                if not relative.startswith(package.replace('.', '/') + '/'):
                    raise ValueError('A compile-only/nonmodule class would be packaged')
                archive.write(path, relative)
        dex = stage / 'dex'
        dex.mkdir()
        run([args.java, '-Xmx512m', '-cp', d8, 'com.android.tools.r8.D8', '--release', '--min-api', '28', '--lib', android_jar, '--classpath', api, '--output', dex, class_jar])
        dex_files = sorted(dex.glob('classes*.dex'))
        for path in dex_files:
            metadata['dex_classes'](path.read_bytes())
        resource_zip = stage / 'resources.zip'
        run([aapt, 'compile', '--dir', source / 'res', '-o', resource_zip])
        asset_dir = stage / 'assets'
        shutil.copytree(source / 'assets', asset_dir)
        notices = asset_dir / 'licenses'
        notices.mkdir(exist_ok=True)
        for name in ['NOTICE', 'NOTICE.toolchain']:
            path = ndk / name
            if not path.is_file():
                raise FileNotFoundError(f'NDK attribution input is required: {path}')
            shutil.copy2(path, notices / ('Android-NDK-' + name + '.txt'))
        raw = stage / 'resources.apk'
        run([aapt, 'link', '-o', raw, '--manifest', source / 'AndroidManifest.xml', '-I', android_jar, '-A', asset_dir, '--min-sdk-version', '28', '--target-sdk-version', '36', '--version-code', entry['versionCode'], '--version-name', entry['versionName'], resource_zip])
        native_name = 'lib/arm64-v8a/' + library.name
        report = {'package': package, 'versionName': entry['versionName'], 'versionCode': entry['versionCode'], 'sourceFingerprint': fingerprint, 'nativeSha256': digest(library), 'elf': elf, 'signed': not args.unsigned, 'gamePayloadIncluded': False}
        unsigned = stage / 'module-unsigned.apk'
        aligned_apk(raw, unsigned, dex_files, library, {'assets/build-info.json': (json.dumps(report, indent=2) + '\n').encode()}, native_name)
        apk = output / (module + '-' + entry['versionName'] + ('-unsigned.apk' if args.unsigned else '.apk'))
        if args.unsigned:
            shutil.copy2(unsigned, apk)
        else:
            key = external(args.keystore, 'Signing keystore')
            password = external(args.password_file, 'Signing password file')
            run([args.java, '-jar', signer, 'sign', '--ks', key, '--ks-key-alias', args.alias, '--ks-pass', 'file:' + str(password), '--v1-signing-enabled', 'false', '--v2-signing-enabled', 'true', '--v3-signing-enabled', 'true', '--v4-signing-enabled', 'false', '--alignment-preserved', 'true', '--out', apk, unsigned])
            result = subprocess.check_output([args.java, '-jar', str(signer), 'verify', '--min-sdk-version', '24', '--verbose', '--print-certs', str(apk)], text=True)
            if 'Verified using v2 scheme (APK Signature Scheme v2): true' not in result or 'Verified using v3 scheme (APK Signature Scheme v3): true' not in result:
                raise ValueError('APK v2/v3 verification failed')
            (stage / 'signature-verification.txt').write_text(result)
        report.update({'apk': apk.name, 'apkSha256': digest(apk), 'apkBytes': apk.stat().st_size, 'nativeZipOffset': verify_native_offset(apk, native_name)})
        (stage / 'source-manifest.json').write_text(json.dumps(sources, indent=2) + '\n')
        records.append(report)
    (output / 'build-report.json').write_text(json.dumps(records, indent=2) + '\n')
    print(f'Built {len(records)} source-only modules in {output}; no installation or key import was performed.')


if __name__ == '__main__':
    main()
