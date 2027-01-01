"""Decode downloaded master bundles using the matching client's dump.cs schema."""
from __future__ import annotations
import argparse
import csv
import gc
import hashlib
import json
import math
import os
from pathlib import Path
import re
import struct
import UnityPy
from vendor.gen_schema_from_dumpcs import build as build_schema
from vendor.masterbin import unpack_memorypack, unpack_payload

PRIMITIVES = {
    'long': '<q', 'ulong': '<Q', 'int': '<i', 'uint': '<I',
    'short': '<h', 'ushort': '<H', 'byte': '<B', 'sbyte': '<b',
    'float': '<f', 'double': '<d',
}

class Reader:
    def __init__(self, data: bytes, schema: dict):
        self.data, self.pos = data, 0
        self.classes, self.enums = schema['classes'], set(schema['enums'])

    def take(self, count: int) -> bytes:
        if count < 0 or self.pos + count > len(self.data):
            raise ValueError(f'truncated payload at {self.pos}, need {count} bytes')
        result = self.data[self.pos:self.pos + count]
        self.pos += count
        return result

    def scalar(self, fmt: str):
        return struct.unpack(fmt, self.take(struct.calcsize(fmt)))[0]

    def varint(self) -> int:
        tag = self.scalar('<b')
        formats = {-126: '<i', -124: '<h', -122: '<b'}
        value = self.scalar(formats[tag]) if tag in formats else tag
        if value < 0:
            raise ValueError(f'negative member size {value}')
        return value

    def default(self, typename: str):
        if typename == 'bool': return False
        if typename in PRIMITIVES or typename in self.enums: return 0
        return None

    def value(self, typename: str):
        if typename.endswith('[]'):
            count = self.scalar('<i')
            if count == -1: return None
            if count < 0 or count > 1000000:
                raise ValueError('invalid array length')
            return [self.value(typename[:-2]) for _ in range(count)]
        if typename == 'string':
            count = self.scalar('<i')
            if count == -1: return None
            if count == 0: return ''
            if count < -1:
                utf16_count = self.scalar('<i')
                result = self.take(~count).decode('utf-8')
                if len(result.encode('utf-16-le')) // 2 != utf16_count:
                    raise ValueError('UTF-8/UTF-16 string length mismatch')
                return result
            return self.take(count * 2).decode('utf-16-le')
        if typename == 'bool':
            value = self.scalar('<B')
            if value not in (0, 1): raise ValueError('invalid boolean')
            return bool(value)
        if typename in PRIMITIVES:
            value = self.scalar(PRIMITIVES[typename])
            if isinstance(value, float) and not math.isfinite(value):
                raise ValueError('non-finite numeric value')
            return value
        if typename in self.enums: return self.scalar('<i')
        if typename in self.classes: return self.object(typename)
        raise ValueError(f'unsupported field type {typename}')

    def object(self, typename: str):
        spec = self.classes[typename]
        count = self.scalar('<B')
        if count == 255: return None
        fields = spec['fields']
        if count > len(fields) and spec['gen'] == 'Object':
            raise ValueError(f'{typename}: payload has {count} fields, schema has {len(fields)}')
        if spec['gen'] == 'Object':
            return {name: self.value(kind) for name, kind in fields[:count]}
        if spec['gen'] != 'VersionTolerant':
            raise ValueError(f'unsupported layout {spec["gen"]}')
        sizes = [self.varint() for _ in range(count)]
        result = {}
        for index, size in enumerate(sizes):
            if size == 0:
                if index < len(fields):
                    name, kind = fields[index]
                    result[name] = self.default(kind)
                continue
            end = self.pos + size
            if end > len(self.data): raise ValueError('member extends beyond payload')
            if index < len(fields):
                name, kind = fields[index]
                result[name] = self.value(kind)
                if self.pos > end:
                    raise ValueError(f'{typename}.{name}: consumed {self.pos - (end - size)}, expected {size}')
            self.pos = end
        return result

def decode_memorypack(payload: bytes, typename: str, schema: dict) -> dict:
    reader = Reader(payload, schema)
    result = reader.object(typename)
    if reader.pos != len(payload): raise ValueError('unread trailing payload bytes')
    if not isinstance(result, dict) or not isinstance(result.get('items'), list):
        raise ValueError('master list must contain an items array')
    return result

def legacy_list_count(payload: bytes) -> int:
    """Validate a FlatBuffers root with one items vector, without inventing row fields."""
    def read(fmt, at):
        if at < 0 or at + struct.calcsize(fmt) > len(payload): raise ValueError('invalid FlatBuffers offset')
        return struct.unpack_from(fmt, payload, at)[0]
    root = read('<I', 0)
    vtable = root - read('<i', root)
    vtable_size = read('<H', vtable)
    object_size = read('<H', vtable + 2)
    if vtable_size != 6 or object_size < 8: raise ValueError('unknown legacy master root layout')
    member = read('<H', vtable + 4)
    if member < 4 or member + 4 > object_size: raise ValueError('invalid legacy items member')
    pointer = root + member
    vector = pointer + read('<I', pointer)
    count = read('<I', vector)
    if count > 1000000 or vector + 4 + count * 4 > len(payload): raise ValueError('invalid legacy vector length')
    return count

def atomic_json(path: Path, value):
    temporary = path.with_name(path.name + '.part')
    try:
        temporary.write_text(json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(',', ':')) + '\n', encoding='utf-8')
        os.replace(temporary, path)
    finally:
        temporary.unlink(missing_ok=True)

def write_master_types(output: Path, schema: dict, source_sha256: str, json_names):
    """Bind verified field types to the exact generated game JSON payloads."""
    if not re.fullmatch(r'[a-f0-9]{64}', source_sha256): raise ValueError('invalid master schema digest')
    names = sorted(json_names)
    if not names or len(set(names)) != len(names) or any(not re.fullmatch(r'Master[A-Za-z0-9_]+', name) for name in names):
        raise ValueError('invalid master type evidence coverage')
    files = {name + '.json': hashlib.sha256((output / (name + '.json')).read_bytes()).hexdigest() for name in names}
    proof = {'format': 'lilypad-master-types/1', 'sourceKind': 'dump-cs', 'sourceSha256': source_sha256, 'files': files, 'schema': schema}
    if len(json.dumps(proof, ensure_ascii=False, allow_nan=False, separators=(',', ':')).encode('utf-8')) + 1 > 2 * 1024 * 1024:
        raise ValueError('master type evidence exceeds size boundary')
    atomic_json(output / '.save-sync-master-types', proof)

def run(dump: Path, addresses: Path, bundles: Path, output: Path, unity_version: str):
    if not re.fullmatch(r'\d+\.\d+\.\d+[abfp]\d+', unity_version): raise ValueError('invalid Unity version')
    UnityPy.config.FALLBACK_UNITY_VERSION = unity_version
    source_sha256 = hashlib.sha256(dump.read_bytes()).hexdigest()
    schema = build_schema(str(dump))
    plan = {}
    csv.field_size_limit(16 * 1024 * 1024)
    with addresses.open(encoding='utf-8-sig', newline='') as stream:
        for row in csv.DictReader(stream, delimiter='\t'):
            if re.fullmatch(r'Master[A-Za-z0-9_]+', row['address']):
                owner = row['owner_bundles']
                if not re.fullmatch(r'[a-f0-9]{32}\.bundle', owner): raise ValueError('unsupported master bundle identity')
                plan.setdefault(owner, set()).add(row['address'])
    if not plan: raise ValueError('catalog contains no master addresses')
    output.mkdir(parents=True, exist_ok=True)
    seen, opaque, counts = set(), [], {}
    for index, (bundle, wanted) in enumerate(sorted(plan.items()), 1):
        env = UnityPy.load(str(bundles / bundle))
        for obj in env.objects:
            if obj.type.name != 'TextAsset': continue
            asset = obj.read()
            name = asset.m_Name
            if name not in wanted: continue
            if name in seen: raise ValueError(f'duplicate master table {name}')
            raw = asset.m_Script
            raw = raw.encode('utf-8', 'surrogateescape') if isinstance(raw, str) else bytes(raw)
            typename = name + 'List'
            if typename in schema['classes']:
                result = decode_memorypack(unpack_memorypack(raw), typename, schema)
                atomic_json(output / (name + '.json'), result)
                counts[name] = len(result['items'])
            else:
                payload = unpack_payload(raw)
                count = legacy_list_count(payload)
                if count == 0:
                    atomic_json(output / (name + '.json'), {'items': []})
                    counts[name] = 0
                else:
                    # Retain unresolved legacy rows exactly, and report them explicitly.
                    (output / (name + '.bin')).write_bytes(payload)
                    opaque.append({'name': name, 'rows': count, 'reason': 'legacy FlatBuffers row schema is absent from the current dump'})
            seen.add(name)
        missing = wanted - seen
        if missing: raise ValueError(f'{bundle}: missing assets {sorted(missing)}')
        del env
        if index % 50 == 0:
            gc.collect()
            print(f'decoded {index}/{len(plan)} bundles', flush=True)
    expected = set().union(*plan.values())
    if seen != expected: raise ValueError('incomplete master table coverage')
    if hashlib.sha256(dump.read_bytes()).hexdigest() != source_sha256: raise ValueError('master schema changed during decode')
    write_master_types(output, schema, source_sha256, counts)
    atomic_json(output / '_decode-report.json', {'source_dump': str(dump), 'unity_version': unity_version, 'schema_classes': len(schema['classes']), 'total_tables': len(seen), 'json_tables': len(counts), 'legacy_binary_tables': opaque, 'row_counts': counts})
    atomic_json(output / '_schema.json', schema)
    print(json.dumps({'tables': len(seen), 'json_tables': len(counts), 'legacy_binary_tables': opaque}), flush=True)

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--dump', type=Path, required=True)
    parser.add_argument('--addresses', type=Path, required=True)
    parser.add_argument('--bundles', type=Path, required=True)
    parser.add_argument('--out', type=Path, required=True)
    parser.add_argument('--unity-version', required=True)
    args = parser.parse_args()
    run(args.dump, args.addresses, args.bundles, args.out, args.unity_version)

if __name__ == '__main__': main()
