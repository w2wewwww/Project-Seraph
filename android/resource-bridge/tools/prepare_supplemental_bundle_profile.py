"""Merge a SHA-bound clone cache profile with completely verified supplements.

All input and output files are host artifacts. Each supplemental payload and
receipt is rechecked before generating the runtime's fixed, sorted allowlist.
No device, original package, account, SDK or cache-index operations are used.
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re

import inspect_addressables_catalog as catalog
import prepare_supplemental_bundles as supplements

HEX64 = re.compile(r'[0-9a-f]{64}\Z')


def require(value, code):
    if not value:
        raise ValueError(code)


def document(path, expected_sha, maximum=8 * 1024**2):
    require(HEX64.fullmatch(expected_sha) is not None, 'profile-input-sha-required')
    raw, _ = catalog.stable_bytes(path, maximum, expected_sha)
    value = json.loads(raw)
    require(isinstance(value, dict), 'profile-input-document-invalid')
    return value


def cache_rows(record):
    require(record.get('schemaVersion') == 1 and
            record.get('kind') == 'seraph-clone-bundle-cache-profile' and
            record.get('package') == 'com.heavenburnsred.seraph' and
            all(isinstance(record.get(key), str) and HEX64.fullmatch(record[key]) for key in
                ('catalogSha256', 'graphSha256', 'copyManifestSha256')) and
            ('resourceVersion' not in record or isinstance(record['resourceVersion'], str) and
                supplements.VERSION.fullmatch(record['resourceVersion'])), 'cache-profile-identity-invalid')
    rows = record.get('rows')
    require(isinstance(rows, list) and 0 < len(rows) <= 20000 and
            record.get('profileEntries') == len(rows), 'cache-profile-count-invalid')
    result = {}
    for row in rows:
        require(isinstance(row, dict) and isinstance(row.get('version'), str) and
                isinstance(row.get('cacheKey'), str) and
                supplements.HEX32.fullmatch(row['version']) and
                supplements.HEX32.fullmatch(row['cacheKey']) and
                isinstance(row.get('observedSha256'), str) and HEX64.fullmatch(row['observedSha256']) and
                type(row.get('observedBytes')) is int and 8 <= row['observedBytes'] <= 512 * 1024**2,
                'cache-profile-row-invalid')
        require(row['version'] not in result, 'cache-profile-duplicate-version')
        result[row['version']] = dict(row, sourceStorage='UnityCache')
    require(sum(row['observedBytes'] for row in result.values()) == record.get('copiedBytesInProfile'),
            'cache-profile-total-invalid')
    return result


def supplemental_rows(root, record, *, recheck_crc=True):
    require(record.get('schemaVersion') == 1 and
            all(isinstance(record.get(key), str) and HEX64.fullmatch(record[key]) for key in
                ('catalogSha256', 'graphSha256')) and
            ('resourceVersion' not in record or isinstance(record['resourceVersion'], str) and
                supplements.VERSION.fullmatch(record['resourceVersion'])) and
            record.get('allCatalogCrcsMatched') is True,
            'supplemental-profile-identity-invalid')
    rows = record.get('rows')
    require(isinstance(rows, list) and 0 < len(rows) <= 5000 and
            record.get('resourceCount') == len(rows), 'supplemental-profile-count-invalid')
    result = {}
    for row in rows:
        supplements.validate_row(row)
        require(row['version'] not in result, 'supplemental-profile-duplicate-version')
        require(row.get('catalogCrcMatches') is True and row.get('sourceStorage') == 'supplemental' and
                row.get('observedBytes') == row['declaredBytes'] and
                isinstance(row.get('sha256'), str) and HEX64.fullmatch(row['sha256']),
                'supplemental-profile-row-invalid')
        declaration = {key: row[key] for key in
                       ('version', 'cacheKey', 'declaredBytes', 'catalogCrc32', 'commonOptions')}
        receipt = root / 'receipts' / (row['version'] + '.json')
        require(receipt.is_file() and not receipt.is_symlink(), 'supplemental-profile-receipt-required')
        receipt_record = document(receipt, supplements.sha(receipt), 8192)
        require(receipt_record == row, 'supplemental-profile-receipt-invalid')
        path = root / 'payloads' / (row['version'] + '.bundle')
        data = supplements.unityfs_crc.stable_input(path, row['sha256'], row['declaredBytes'],
                                                    supplements.unityfs_crc.Limits())
        if recheck_crc:
            require(supplements.checked_payload(data, declaration) == row,
                    'supplemental-profile-payload-invalid')
        # A deployer that pins the completed manifest may use the exact SHA-
        # verified bytes already covered by its CRC receipt. Profile generation
        # still decodes and recomputes every CRC by default. Neither path writes
        # an interrupted or missing receipt back into the input directory.
        result[row['version']] = dict(version=row['version'], cacheKey=row['cacheKey'],
            observedBytes=row['observedBytes'], observedSha256=row['sha256'],
            declaredDownloadBytes=row['declaredBytes'], catalogCrc32=row['catalogCrc32'],
            sourceStorage='Supplemental')
    total = sum(row['observedBytes'] for row in result.values())
    require(total == record.get('declaredBytes') and total <= 3 * 1024**3,
            'supplemental-profile-total-invalid')
    return result


def render(rows):
    text = '#pragma once\nnamespace seraph::bundle_cache_profile {\n'
    text += 'inline constexpr bundle_cache::Entry kEntries[] = {\n'
    for row in sorted(rows, key=lambda value: value['version']):
        text += ('    {"%s", "%s", %dULL, "%s", bundle_cache::Storage::%s},\n' %
                 (row['version'], row['cacheKey'], row['observedBytes'], row['observedSha256'], row['sourceStorage']))
    return text + '};\ninline constexpr std::size_t kEntryCount = sizeof(kEntries) / sizeof(kEntries[0]);\n}\n'


def prepare(args):
    root = args.supplemental_root
    output = args.output
    require(root.is_absolute() and root.is_dir() and not root.is_symlink() and
            root.resolve() == root.absolute(), 'supplemental-profile-root-invalid')
    require(output.is_absolute() and output.parent.is_dir() and not output.exists() and
            not output.is_symlink() and (os.name != 'nt' or output.drive.lower() == 'e:'),
            'supplemental-profile-new-output-required')
    original = document(args.cache_profile, args.expect_cache_profile_sha256)
    supplemental = document(root / 'manifest.json', args.expect_supplemental_manifest_sha256)
    version = supplements.resource_version(args.resource_version)
    cached = cache_rows(original)
    added = supplemental_rows(root, supplemental)
    require(all(original[key] == supplemental[key] for key in ('catalogSha256', 'graphSha256')) and
            all(record.get('resourceVersion', version) == version for record in (original, supplemental)),
            'supplemental-profile-catalog-description-mismatch')
    require(not cached.keys() & added.keys(), 'supplemental-profile-overlaps-cache')
    rows = list(cached.values()) + list(added.values())
    require(len(rows) <= 25000, 'merged-profile-count-invalid')
    header = render(rows).encode('utf-8')
    output.mkdir()
    supplements.publish(output / 'bundle-cache-profile.inc', header)
    record = dict(schemaVersion=1, kind='seraph-clone-bundle-cache-profile',
        package='com.heavenburnsred.seraph', resourceVersion=version,
        recordedAtUtc=datetime.now(timezone.utc).isoformat(),
        catalogSha256=original['catalogSha256'], graphSha256=original['graphSha256'],
        copyManifestSha256=original['copyManifestSha256'], cacheProfileSha256=args.expect_cache_profile_sha256,
        supplementalManifestSha256=args.expect_supplemental_manifest_sha256,
        headerSha256=hashlib.sha256(header).hexdigest(), profileEntries=len(rows),
        cacheEntries=len(cached), supplementalEntries=len(added),
        copiedBytesInProfile=sum(row['observedBytes'] for row in cached.values()),
        supplementalBytes=sum(row['observedBytes'] for row in added.values()),
        supplementalHostFilesVerified=True, currentCloneFilesVerified=False,
        originalPackageRead=False, originalPackageWritten=False, accountDataRead=False,
        runtimeGameLoadVerified=False, rows=sorted(rows, key=lambda value: value['version']))
    supplements.publish_json(output / 'manifest.json', record)
    print(json.dumps({key: value for key, value in record.items() if key != 'rows'}), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--cache-profile', type=Path, required=True)
    parser.add_argument('--expect-cache-profile-sha256', required=True)
    parser.add_argument('--supplemental-root', type=Path, required=True)
    parser.add_argument('--expect-supplemental-manifest-sha256', required=True)
    parser.add_argument('--resource-version', required=True)
    parser.add_argument('--output', type=Path, required=True)
    prepare(parser.parse_args())


if __name__ == '__main__':
    main()
