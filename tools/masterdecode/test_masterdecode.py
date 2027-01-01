import struct
import hashlib
import json
import pytest
from masterdecode import decode_memorypack, legacy_list_count, write_master_types
from vendor.gen_schema_from_dumpcs import build

def schema(fields):
    return {'classes': {'Row': {'gen': 'VersionTolerant', 'fields': fields}, 'RowList': {'gen': 'Object', 'fields': [['items', 'Row[]']]}}, 'enums': []}

def list_payload(member_sizes, values):
    return b'\x01' + struct.pack('<i', 1) + bytes([len(member_sizes)]) + bytes(member_sizes) + values

def test_current_schema_preserves_added_field():
    payload = list_payload([8, 4], struct.pack('<qi', 123, 4))
    assert decode_memorypack(payload, 'RowList', schema([['id','long'],['index','int']])) == {'items':[{'id':123,'index':4}]}
    assert decode_memorypack(payload, 'RowList', schema([['id','long']])) == {'items':[{'id':123}]}

def test_version_tolerant_members_keep_declared_boundaries():
    payload = list_payload([5, 2], struct.pack('<i', 123) + b'\xaa\xbb\xcc')
    assert decode_memorypack(payload, 'RowList', schema([['id','int']])) == {'items':[{'id':123}]}

def test_memorypack_order_attributes_define_wire_order(tmp_path):
    dump = tmp_path / 'dump.cs'
    dump.write_text('''// Namespace: FlatbufferNative
[MemoryPackable(1, 1)]
public class Row {
    [MemoryPackOrder(1)]
    [JsonProperty("label")]
    public readonly string Label;
    [MemoryPackOrder(0)]
    [JsonProperty("id")]
    public readonly int Id;
}
''', encoding='utf-8')
    generated = build(str(dump))
    assert generated['classes']['Row']['fields'] == [['id', 'int'], ['label', 'string']]

def test_unicode_strings_are_checked():
    text = '交流'
    value = struct.pack('<ii', ~len(text.encode('utf-8')), 2) + text.encode('utf-8')
    payload = list_payload([len(value)], value)
    assert decode_memorypack(payload, 'RowList', schema([['label','string']]))['items'][0]['label'] == text

def test_truncated_payload_is_rejected():
    with pytest.raises(ValueError, match='beyond payload'):
        decode_memorypack(list_payload([8], b'\0'*7), 'RowList', schema([['id','long']]))

def test_incorrect_member_size_is_rejected():
    with pytest.raises(ValueError, match='expected'):
        decode_memorypack(list_payload([3], b'\0'*4), 'RowList', schema([['index','int']]))

def test_unknown_types_and_trailing_bytes_are_rejected():
    with pytest.raises(ValueError, match='unsupported field'):
        decode_memorypack(list_payload([4], b'\0'*4), 'RowList', schema([['value','Unknown']]))
    with pytest.raises(ValueError, match='trailing'):
        decode_memorypack(b'\x01'+struct.pack('<i',0)+b'\0', 'RowList', schema([]))

def test_empty_legacy_vector_is_verified():
    payload = bytes.fromhex('0c0000000000060008000400060000000400000000000000')
    assert legacy_list_count(payload) == 0
    with pytest.raises(ValueError, match='offset'):
        legacy_list_count(b'\xff'*24)

def test_type_evidence_binds_verified_schema_and_exact_json(tmp_path):
    raw = b'{"items":[{"id":9007199254740993,"rate":0.05000000074505806}]}\n'
    (tmp_path / 'MasterSynthetic.json').write_bytes(raw)
    declared = schema([['id','long'],['rate','float']])
    source = hashlib.sha256(b'verified synthetic dump').hexdigest()
    write_master_types(tmp_path, declared, source, ['MasterSynthetic'])
    proof = json.loads((tmp_path / '.save-sync-master-types').read_bytes())
    assert proof['sourceSha256'] == source and proof['schema'] == declared
    assert proof['files'] == {'MasterSynthetic.json': hashlib.sha256(raw).hexdigest()}
    assert (tmp_path / 'MasterSynthetic.json').read_bytes() == raw
    with pytest.raises(ValueError, match='coverage'):
        write_master_types(tmp_path, declared, source, ['MasterSynthetic', 'MasterSynthetic'])
