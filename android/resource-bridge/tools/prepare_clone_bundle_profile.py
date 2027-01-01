"""Bind pinned catalog bundle names to the accepted clone resource copy.

This reads catalog and copy evidence on the host, never an original app tree.
Generated headers belong in the build cache. Runtime must still hash every
selected clone file before its first use; this tool does not prove runtime use.
"""
from pathlib import Path
import argparse
import hashlib
import json
import re

import inspect_addressables_catalog as catalog
import inspect_title_catalog_assets as title

from prepare_supplemental_bundles import HEX64, resource_version
HEX32 = re.compile(r'[a-f0-9]{32}')


def prepare(parser_root: Path, copy_root: Path, output: Path, *, version: str,
            catalog_sha: str, graph_sha: str, copy_sha: str) -> dict:
    label = resource_version(version)
    if not all(isinstance(value, str) and HEX64.fullmatch(value) for value in (catalog_sha, graph_sha, copy_sha)):
        raise ValueError('profile-input-sha-required')
    if output.exists():
        raise ValueError('preserve-existing-profile-output')
    limits = catalog.Limits(json_bytes=64 * 1024 * 1024)
    binary, _ = catalog.stable_bytes(parser_root / 'catalog.bin', limits.catalog_bytes, catalog_sha)
    graph, _ = catalog.stable_bytes(parser_root / 'location-dependency-graph.json', limits.json_bytes, graph_sha)
    manifest, _ = catalog.stable_bytes(copy_root / 'source.sha256', limits.json_bytes, copy_sha)
    hashes = {}
    for line in manifest.decode('utf-8').splitlines():
        match = re.fullmatch(r'([a-f0-9]{64})\s+(UnityCache/Shared/[a-f0-9]{32}/[a-f0-9]{32}/__data)', line)
        if match:
            if match[2] in hashes:
                raise ValueError('duplicate-cache-manifest-path')
            hashes[match[2]] = match[1]
    sizes = {}
    for line in (copy_root / 'source-before.tsv').read_text(encoding='utf-8').splitlines():
        fields = line.split('|')
        if len(fields) == 3 and fields[0] in hashes:
            if fields[0] in sizes or not fields[1].isdecimal():
                raise ValueError('cache-observation-size-invalid')
            sizes[fields[0]] = int(fields[1])
    if sizes.keys() != hashes.keys():
        raise ValueError('cache-observation-paths-differ')
    reader = catalog.Reader(binary, limits)
    nodes = title.graph_from_json(json.loads(graph), reader, limits)
    entries, missing, remote = {}, [], 0
    for node in nodes.values():
        if node.resource_type != catalog.BUNDLE_TYPE or node.provider != catalog.BUNDLE_PROVIDER:
            continue
        actual = title.read_location_metadata(reader, node)
        canonical = catalog.canonical_bundle(actual, label)
        if not canonical or canonical[0] != 'remote-public-bundle':
            continue
        remote += 1
        version = canonical[1]
        fields = reader.value(node.offset, '<IIIIiII')
        typed = reader.typed_object(fields[5])
        if not typed or typed[0][1] != catalog.BUNDLE_OPTIONS:
            raise ValueError('pinned-bundle-options-invalid')
        hash_id, name_id, _crc, declared_size, _common = reader.value(typed[1], '<5I')
        key = reader.string(name_id, '_')
        if not HEX32.fullmatch(key) or not HEX32.fullmatch(version) or bytes(reader.span(hash_id, 16)).hex() != version:
            raise ValueError('catalog-cache-key-or-version-mismatch')
        relative = f'UnityCache/Shared/{key}/{version}/__data'
        if relative not in hashes:
            missing.append(version)
            continue
        size = sizes[relative]
        if not 8 <= size <= 512 * 1024 * 1024:
            raise ValueError('cache-bundle-size-out-of-bound')
        entry = dict(cacheKey=key, version=version, observedBytes=size,
                     observedSha256=hashes[relative], declaredDownloadBytes=declared_size)
        if version in entries and entries[version] != entry:
            raise ValueError('ambiguous-catalog-version')
        entries[version] = entry
    if not entries or len(entries) > 20000:
        raise ValueError('bundle-profile-entry-count-invalid')
    rows = [entries[key] for key in sorted(entries)]
    text = '#pragma once\nnamespace seraph::bundle_cache_profile {\n'
    text += 'inline constexpr bundle_cache::Entry kEntries[] = {\n'
    for row in rows:
        text += ('    {"%s", "%s", %dULL, "%s"},\n' %
                 (row['version'], row['cacheKey'], row['observedBytes'], row['observedSha256']))
    text += '};\ninline constexpr std::size_t kEntryCount = sizeof(kEntries) / sizeof(kEntries[0]);\n}\n'
    output.mkdir(parents=False)
    header = output / 'bundle-cache-profile.inc'
    header.write_text(text, encoding='utf-8')
    record = dict(schemaVersion=1, kind='seraph-clone-bundle-cache-profile', package='com.heavenburnsred.seraph',
                  resourceVersion=label, catalogSha256=catalog_sha, graphSha256=graph_sha,
                  copyManifestSha256=copy_sha, headerSha256=hashlib.sha256(header.read_bytes()).hexdigest(),
                  remoteCatalogBundles=remote, profileEntries=len(rows), missingCopiedBundles=len(missing),
                  copiedBytesInProfile=sum(row['observedBytes'] for row in rows),
                  cacheRecompressionSizeDifferences=sum(row['observedBytes'] != row['declaredDownloadBytes'] for row in rows),
                  currentCloneFilesVerified=False, originalPackageRead=False, originalPackageWritten=False,
                  accountDataRead=False, rows=rows)
    (output / 'manifest.json').write_text(json.dumps(record, indent=2) + '\n', encoding='utf-8')
    return {key: value for key, value in record.items() if key != 'rows'}


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--parser-root', type=Path, required=True)
    parser.add_argument('--copy-root', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--resource-version', required=True)
    parser.add_argument('--expect-catalog-sha256', required=True)
    parser.add_argument('--expect-graph-sha256', required=True)
    parser.add_argument('--expect-copy-manifest-sha256', required=True)
    args = parser.parse_args()
    print(json.dumps(prepare(args.parser_root, args.copy_root, args.output, version=args.resource_version,
        catalog_sha=args.expect_catalog_sha256, graph_sha=args.expect_graph_sha256,
        copy_sha=args.expect_copy_manifest_sha256)), flush=True)
