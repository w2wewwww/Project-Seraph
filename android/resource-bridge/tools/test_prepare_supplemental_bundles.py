"""Synthetic closed-URL, file publication and supplemental integrity boundaries."""
import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import zlib

import prepare_supplemental_bundles as p
from test_unityfs_crc import fixture

RESOURCE_VERSION = '2027.1-beta+2'


def sample(target=13):
    data, plain, _ = fixture(padding=True, engine=b'0.0.0', format_version=8, target=target)
    return data, dict(version='a'*32, cacheKey='b'*32, declaredBytes=len(data),
        catalogCrc32=zlib.crc32(plain), commonOptions=[0,0,0,0])


class Reply:
    def __init__(self, data, row, *, status=200, url=None, length=None, encoding='identity'):
        self.data, self.status = data,status
        self.url = url or p.resource_prefix(RESOURCE_VERSION) + row['version'] + '.bundle'
        self.headers = {'Content-Length':str(len(data) if length is None else length), 'Content-Encoding':encoding}
    def __enter__(self): return self
    def __exit__(self, *_): pass
    def geturl(self): return self.url
    def read(self, size): return self.data[:size]


class Opener:
    def __init__(self, response): self.response = response; self.request = None
    def open(self, request, timeout): self.request = request; return self.response


class SupplementalTests(unittest.TestCase):
    def rejected(self, callback, code):
        with self.assertRaisesRegex(ValueError, '^'+code+'$'): callback()

    def test_closed_version_and_cache_key(self):
        _, row = sample()
        for field in ('version','cacheKey'):
            for invalid in ('../x','A'*32,'a'*32+'?key=x','a'*31,None,1):
                with self.subTest(field=field,value=invalid):
                    self.rejected(lambda:p.validate_row(dict(row,**{field:invalid})), 'catalog-resource-identity-invalid')

    def test_byte_and_crc_limits(self):
        _,row = sample()
        for invalid in (0,31,64*1024**2+1,True,'32'):
            self.rejected(lambda:p.validate_row(dict(row,declaredBytes=invalid)), 'catalog-resource-size-invalid')
        for invalid in (0,-1,0x100000000,True,'123'):
            self.rejected(lambda:p.validate_row(dict(row,catalogCrc32=invalid)), 'catalog-resource-crc-required')

    def test_payload_full_crc_and_size(self):
        data,row = sample()
        result = p.checked_payload(data,row)
        self.assertEqual(result['sha256'],hashlib.sha256(data).hexdigest())
        self.assertTrue(result['catalogCrcMatches'])
        self.assertTrue(result['strippedHeaderAlignmentResolvedByCatalogCrc'])
        self.assertFalse(result['runtimeBundleDecodeVerified'])
        self.rejected(lambda:p.checked_payload(data[:-1],row), 'resource-byte-size-mismatch')
        self.rejected(lambda:p.checked_payload(data,dict(row,catalogCrc32=row['catalogCrc32']^1)), 'stripped-header-catalog-crc-mismatch')

    def test_other_declared_platform_is_rejected(self):
        data,row = sample(target=19)
        self.rejected(lambda:p.checked_payload(data,row), 'resource-declared-platform-mismatch')

    def test_fixed_https_url_and_valid_response(self):
        data,row = sample()
        opener = Opener(Reply(data,row))
        with patch.object(p.urllib.request,'build_opener',return_value=opener):
            actual,result = p.fetch(row, RESOURCE_VERSION)
        self.assertEqual(actual,data)
        self.assertEqual(opener.request.full_url,p.resource_prefix(RESOURCE_VERSION)+'a'*32+'.bundle')
        self.assertTrue(result['catalogCrcMatches'])

    def test_status_redirect_encoding_and_length_rejected(self):
        data,row = sample()
        cases = [({'status':404},'resource-response-or-url-invalid'),
                 ({'url':'https://example.invalid/a.bundle'},'resource-response-or-url-invalid'),
                 ({'encoding':'gzip'},'resource-content-encoding-invalid'),
                 ({'length':len(data)+1},'resource-content-length-invalid')]
        for options,code in cases:
            with self.subTest(options=options):
                opener=Opener(Reply(data,row,**options))
                with patch.object(p.urllib.request,'build_opener',return_value=opener):
                    self.rejected(lambda:p.fetch(row, RESOURCE_VERSION),code)
        self.assertIsNone(p.NoRedirect().redirect_request(None,None,302,None,None,'https://example.invalid'))

    def test_resource_labels_are_independent_and_cannot_escape_the_official_url(self):
        for version in ('6.12.0', RESOURCE_VERSION, 'old.catalog+1'):
            self.assertEqual(p.resource_prefix(version),
                'https://heaven-burns-red-assets.akamaized.net/prod/assets/' + version + '/Android/')
        for version in ('../x', '6.13.0?key=x', '6.13.0/Android', 'a'*65, None):
            self.rejected(lambda:p.resource_prefix(version), 'resource-version-invalid')

    def test_no_replace_publication(self):
        with tempfile.TemporaryDirectory() as directory:
            path=Path(directory)/'artifact'
            p.publish(path,b'first')
            self.rejected(lambda:p.publish(path,b'second'),'publish-requires-new-file')
            self.assertEqual(path.read_bytes(),b'first')
            self.assertEqual(path.stat().st_nlink,1)

    def test_resume_receipt_and_mutated_payload(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory); (root/'payloads').mkdir(); (root/'receipts').mkdir()
            data,row=sample(); result=p.checked_payload(data,row)
            path=root/'payloads'/('a'*32+'.bundle'); p.publish(path,data)
            p.publish_json(root/'receipts'/('a'*32+'.json'),result)
            self.assertEqual(p.retained(root,row),result)
            changed=bytearray(data); changed[-1]^=1; path.write_bytes(changed)
            self.rejected(lambda:p.retained(root,row),'input-sha256-mismatch')

    def test_resume_interrupted_receipt_publication(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory); (root/'payloads').mkdir(); (root/'receipts').mkdir()
            data,row=sample(); path=root/'payloads'/('a'*32+'.bundle'); p.publish(path,data)
            result=p.retained(root,row)
            self.assertEqual(path.read_bytes(),data)
            self.assertEqual(json.loads((root/'receipts'/('a'*32+'.json')).read_text()),result)

    def test_receipt_without_payload_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory); (root/'payloads').mkdir(); (root/'receipts').mkdir()
            _,row=sample(); p.publish_json(root/'receipts'/('a'*32+'.json'),{})
            self.rejected(lambda:p.retained(root,row),'resource-receipt-without-payload')

    def test_concurrent_lease_is_rejected_and_reusable_after_close(self):
        with tempfile.TemporaryDirectory() as directory:
            path=Path(directory)/'.lease'
            with p.Lease(path):
                self.rejected(lambda:p.Lease(path).__enter__(),'resource-download-job-already-live')
            with p.Lease(path): pass


if __name__=='__main__': unittest.main()
