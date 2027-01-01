"""Fetch only SHA-bound pinned Android catalog entries into an external cache.

No device, SDK, account, original-app or production-service IO is supported.
Payloads retain exact CDN bytes; full SHA-256 and decoded catalog CRC are recorded.
"""
from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import sys
import time
import urllib.error
import urllib.request
import uuid

sys.dont_write_bytecode = True
import inspect_addressables_catalog as catalog
import inspect_title_catalog_assets as title
import unityfs_crc

HEX32 = re.compile(r'[0-9a-f]{32}\Z')
HEX64 = re.compile(r'[0-9a-f]{64}\Z')
VERSION = re.compile(r'(?!.*\.\.)[A-Za-z0-9][A-Za-z0-9._+-]{0,63}\Z')


def require(value, code):
    if not value: raise ValueError(code)


def resource_version(value):
    require(isinstance(value, str) and VERSION.fullmatch(value), 'resource-version-invalid')
    return value


def resource_prefix(value):
    return 'https://heaven-burns-red-assets.akamaized.net/prod/assets/' + resource_version(value) + '/Android/'


def sha(path):
    with path.open('rb') as stream: return hashlib.file_digest(stream, 'sha256').hexdigest()


def publish(path, data):
    require(path.is_absolute() and path.parent.is_dir() and not path.exists(), 'publish-requires-new-file')
    pending = path.with_name('.pending-' + path.name + '-' + uuid.uuid4().hex)
    with pending.open('xb') as stream:
        stream.write(data); stream.flush(); os.fsync(stream.fileno())
    os.link(pending, path)  # No replacement of an existing file on either platform.
    pending.unlink()


def publish_json(path, document):
    publish(path, (json.dumps(document, indent=2) + '\n').encode('utf-8'))


def validate_row(row):
    require(isinstance(row, dict) and isinstance(row.get('version'), str) and
            isinstance(row.get('cacheKey'), str) and HEX32.fullmatch(row['version']) and
            HEX32.fullmatch(row['cacheKey']), 'catalog-resource-identity-invalid')
    require(type(row.get('declaredBytes')) is int and 32 <= row['declaredBytes'] <= 64 * 1024**2,
            'catalog-resource-size-invalid')
    require(type(row.get('catalogCrc32')) is int and 0 < row['catalogCrc32'] <= 0xFFFFFFFF,
            'catalog-resource-crc-required')


def verified_rows(required, expected_sha, parser_root, *, version, catalog_sha, graph_sha):
    label = resource_version(version)
    require(all(isinstance(value, str) and HEX64.fullmatch(value) for value in
                (expected_sha, catalog_sha, graph_sha)), 'resource-input-sha-required')
    limits = catalog.Limits(json_bytes=64 * 1024**2)
    raw, _ = catalog.stable_bytes(required, 4 * 1024**2, expected_sha)
    requested = json.loads(raw)
    require(requested.get('allVersionsInPinnedCatalog') is True and requested.get('versionMapTruncated') is False,
            'resource-request-evidence-incomplete')
    rows = requested.get('rows')
    require(isinstance(rows, list) and 0 < len(rows) <= 5000, 'resource-request-count-invalid')
    for row in rows: validate_row(row)
    selected = {row['version']: row for row in rows}
    total = sum(row['declaredBytes'] for row in rows)
    require(len(selected) == len(rows) and total <= 3 * 1024**3 and
            requested.get('declaredMissingBytes') == total, 'resource-request-total-invalid')
    binary, _ = catalog.stable_bytes(parser_root / 'catalog.bin', limits.catalog_bytes, catalog_sha)
    graph, _ = catalog.stable_bytes(parser_root / 'location-dependency-graph.json', limits.json_bytes, graph_sha)
    reader = catalog.Reader(binary, limits)
    nodes = title.graph_from_json(json.loads(graph), reader, limits)
    verified = set()
    for node in nodes.values():
        if node.resource_type != catalog.BUNDLE_TYPE or node.provider != catalog.BUNDLE_PROVIDER: continue
        actual = title.read_location_metadata(reader, node)
        canonical = catalog.canonical_bundle(actual, label)
        if not canonical or canonical[0] != 'remote-public-bundle' or canonical[1] not in selected: continue
        version = canonical[1]
        fields = reader.value(node.offset, '<IIIIiII')
        typed = reader.typed_object(fields[5])
        require(typed and typed[0][1] == catalog.BUNDLE_OPTIONS, 'catalog-resource-options-invalid')
        hash_id, name_id, crc, size, common_id = reader.value(typed[1], '<5I')
        row = dict(version=version, cacheKey=reader.string(name_id, '_'), declaredBytes=size,
                   catalogCrc32=crc, commonOptions=list(reader.value(common_id, '<hBBi')))
        require(bytes(reader.span(hash_id, 16)).hex() == version and row == selected[version],
                'catalog-resource-declaration-mismatch')
        verified.add(version)
    require(verified == selected.keys(), 'catalog-resource-declaration-missing')
    return [selected[key] for key in sorted(selected)]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs): return None


def checked_payload(data, row):
    validate_row(row)
    require(len(data) == row['declaredBytes'], 'resource-byte-size-mismatch')
    assessment = unityfs_crc.inspect_unityfs(data, stripped_catalog_crc=row['catalogCrc32'])
    require(assessment['computedCrc32'] == row['catalogCrc32'], 'resource-catalog-crc-mismatch')
    require(all(item.get('declaredTargetIsAndroid') is not False for item in assessment['serializedMetadata']),
            'resource-declared-platform-mismatch')
    return dict(row, observedBytes=len(data), sha256=hashlib.sha256(data).hexdigest(),
        catalogCrcMatches=True, sourceStorage='supplemental',
        strippedHeaderAlignmentResolvedByCatalogCrc=assessment['strippedHeaderAlignmentResolvedByCatalogCrc'],
        serializedHeaderAssessmentComplete=assessment['serializedHeaderAssessmentComplete'],
        runtimeBundleDecodeVerified=False)


def fetch(row, version):
    validate_row(row)
    url = resource_prefix(version) + row['version'] + '.bundle'
    opener = urllib.request.build_opener(NoRedirect())
    with opener.open(urllib.request.Request(url, headers={'Accept-Encoding':'identity'}), timeout=30) as response:
        require(response.status == 200 and response.geturl() == url, 'resource-response-or-url-invalid')
        require(response.headers.get('Content-Encoding', 'identity') == 'identity', 'resource-content-encoding-invalid')
        require(response.headers.get('Content-Length', '').isdecimal() and
                int(response.headers['Content-Length']) == row['declaredBytes'], 'resource-content-length-invalid')
        data = response.read(row['declaredBytes'] + 1)
    return data, checked_payload(data, row)


def retained(root, row):
    path = root / 'payloads' / (row['version'] + '.bundle')
    receipt = root / 'receipts' / (row['version'] + '.json')
    require(path.exists() or not receipt.exists(), 'resource-receipt-without-payload')
    if not path.exists(): return None
    require(not path.is_symlink() and not receipt.is_symlink() and path.resolve() == path.absolute(),
            'resource-retained-path-invalid')
    metadata = path.stat()
    require(stat.S_ISREG(metadata.st_mode) and metadata.st_nlink == 1 and
            metadata.st_size == row['declaredBytes'], 'resource-retained-file-invalid')
    if receipt.exists():
        record = json.loads(receipt.read_text())
        data = unityfs_crc.stable_input(path, record['sha256'], row['declaredBytes'], unityfs_crc.Limits())
        require(record == checked_payload(data, row), 'resource-retained-receipt-mismatch')
    else:
        # An interrupted no-replace publication can leave its complete payload
        # without the receipt. Recheck all bytes and the pinned CRC before
        # publishing the missing receipt; never overwrite that payload.
        data = unityfs_crc.stable_input(path, sha(path), row['declaredBytes'], unityfs_crc.Limits())
        record = checked_payload(data, row)
        publish_json(receipt, record)
    return record


class Lease:
    def __init__(self, path): self.path = path
    def __enter__(self):
        self.stream = self.path.open('a+b')
        if self.stream.tell() == 0: self.stream.write(b'0'); self.stream.flush()
        self.stream.seek(0)
        try:
            if os.name == 'nt':
                import msvcrt
                msvcrt.locking(self.stream.fileno(), msvcrt.LK_NBLCK, 1)
            else:
                import fcntl
                fcntl.flock(self.stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError:
            self.stream.close(); raise ValueError('resource-download-job-already-live') from None
        return self
    def __exit__(self, *_): self.stream.close()


def prepare(args):
    root = args.output
    require(root.is_absolute() and root.parent.is_dir() and not root.is_symlink() and
            (os.name != 'nt' or root.drive.lower() == 'e:'), 'resource-output-path-invalid')
    require(1 <= args.workers <= 8, 'resource-worker-count-invalid')
    version = resource_version(args.resource_version)
    rows = verified_rows(args.required, args.expect_required_sha256, args.parser_root,
                         version=version, catalog_sha=args.expect_catalog_sha256, graph_sha=args.expect_graph_sha256)
    plan = dict(schemaVersion=1, resourceVersion=version, requiredSha256=args.expect_required_sha256,
        catalogSha256=args.expect_catalog_sha256, graphSha256=args.expect_graph_sha256,
        resourceCount=len(rows), declaredBytes=sum(row['declaredBytes'] for row in rows),
        toolSha256=sha(Path(__file__)), crcToolSha256=sha(Path(unityfs_crc.__file__)))
    require(not root.exists() or args.resume, 'resource-output-exists-use-explicit-resume')
    require(not args.resume or root.is_dir(), 'resource-resume-output-missing')
    root.mkdir(exist_ok=args.resume)
    with Lease(root / '.lease'):
        if args.resume:
            require((root / 'plan.json').is_file() and json.loads((root / 'plan.json').read_text()) == plan,
                    'resource-resume-plan-mismatch')
        else:
            (root / 'payloads').mkdir(); (root / 'receipts').mkdir()
            publish_json(root / 'plan.json', plan)
        require(not (root / 'manifest.json').exists(), 'resource-download-already-complete')
        results, errors, missing = {}, [], []
        for row in rows:
            record = retained(root, row)
            if record: results[row['version']] = record
            else: missing.append(row)
        print(json.dumps(dict(phase='validated', retained=len(results), missing=len(missing), plan=plan)), flush=True)
        begin = time.monotonic(); last_update = begin
        def obtain(row):
            data, record = fetch(row, version)
            publish(root / 'payloads' / (row['version'] + '.bundle'), data)
            publish_json(root / 'receipts' / (row['version'] + '.json'), record)
            return record
        with ThreadPoolExecutor(max_workers=args.workers) as pool:
            futures = {pool.submit(obtain,row):row for row in missing}
            for future in as_completed(futures):
                row = futures[future]
                try: results[row['version']] = future.result()
                except (ValueError, unityfs_crc.FormatError) as error:
                    code = str(error)
                    errors.append(dict(version=row['version'], errorCode=code if re.fullmatch('[a-z0-9-]{1,96}',code) else 'resource-validation-failed'))
                except urllib.error.HTTPError as error:
                    errors.append(dict(version=row['version'], errorCode='resource-http-' + str(error.code)))
                except Exception as error:
                    errors.append(dict(version=row['version'], errorCode='resource-transfer-' + type(error).__name__))
                if time.monotonic()-last_update >= 10:
                    print(json.dumps(dict(phase='fetching', verified=len(results), total=len(rows), failed=len(errors),
                        verifiedBytes=sum(item['observedBytes'] for item in results.values()), elapsedSeconds=round(time.monotonic()-begin,1))), flush=True)
                    last_update = time.monotonic()
        run_result = dict(schemaVersion=1, recordedAtUtc=datetime.now(timezone.utc).isoformat(),
            passed=len(results)==len(rows) and not errors, verified=len(results), expected=len(rows), errors=errors)
        publish_json(root / ('run-' + uuid.uuid4().hex + '.json'), run_result)
        require(run_result['passed'], 'resource-download-incomplete-resume-supported')
        record = dict(plan, completedAtUtc=datetime.now(timezone.utc).isoformat(),
            rows=[results[row['version']] for row in rows], allCatalogCrcsMatched=True,
            originalPackageRead=False, originalPackageWritten=False, phoneFilesWritten=False,
            accountOrSdkDataAccessed=False, runtimeGameLoadVerified=False)
        publish_json(root / 'manifest.json', record)
        print(json.dumps(dict(passed=True, manifest=str(root/'manifest.json'), manifestSha256=sha(root/'manifest.json'),
            verified=len(rows), bytes=plan['declaredBytes'])), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--required', required=True, type=Path)
    parser.add_argument('--expect-required-sha256', required=True)
    parser.add_argument('--parser-root', required=True, type=Path)
    parser.add_argument('--resource-version', required=True)
    parser.add_argument('--expect-catalog-sha256', required=True)
    parser.add_argument('--expect-graph-sha256', required=True)
    parser.add_argument('--output', required=True, type=Path)
    parser.add_argument('--workers', type=int, default=6)
    parser.add_argument('--resume', action='store_true')
    prepare(parser.parse_args())


if __name__ == '__main__': main()
