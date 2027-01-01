"""Profile isolation and complete-receipt checks using disposable public fixtures."""
import hashlib
import json
from pathlib import Path
import tempfile
import unittest

import prepare_supplemental_bundle_profile as profile
import prepare_supplemental_bundles as supplements
from test_prepare_supplemental_bundles import sample


class ProfileTests(unittest.TestCase):
    def rejected(self, callback, code):
        with self.assertRaisesRegex(ValueError, '^' + code + '$'):
            callback()

    def cache(self):
        return dict(schemaVersion=1, kind='seraph-clone-bundle-cache-profile',
            package='com.heavenburnsred.seraph', versionName='6.13.0', versionCode=4696,
            resourceVersion='2027.assets+2', catalogSha256='a'*64, graphSha256='b'*64,
            copyManifestSha256='c'*64, profileEntries=1, copiedBytesInProfile=8,
            rows=[dict(version='c'*32, cacheKey='d'*32, observedBytes=8,
                       observedSha256='e'*64, declaredDownloadBytes=8)])

    def test_original_package_and_malformed_description_rejected(self):
        record = self.cache()
        for key, value in [('package', 'com.heavenburnsred'), ('resourceVersion', '../resources'),
                           ('catalogSha256', '0'*63), ('copyManifestSha256', 'X'*64)]:
            self.rejected(lambda: profile.cache_rows(dict(record, **{key: value})),
                          'cache-profile-identity-invalid')

    def test_program_and_catalog_descriptions_do_not_need_a_release_entry(self):
        expected = profile.cache_rows(self.cache())
        self.assertEqual(profile.cache_rows(dict(self.cache(), versionName='2027.client+1', versionCode=9001,
            catalogSha256='0'*64, graphSha256='1'*64, copyManifestSha256='2'*64)), expected)

    def test_duplicate_traversal_hash_and_total_rejected(self):
        record = self.cache()
        duplicate = dict(record, rows=record['rows'] * 2, profileEntries=2)
        self.rejected(lambda: profile.cache_rows(duplicate), 'cache-profile-duplicate-version')
        for key, value in [('version', '../a'), ('cacheKey', 'A'*32),
                           ('observedSha256', 'x'*64), ('observedBytes', True)]:
            changed = dict(record, rows=[dict(record['rows'][0], **{key: value})])
            self.rejected(lambda: profile.cache_rows(changed), 'cache-profile-row-invalid')
        self.rejected(lambda: profile.cache_rows(dict(record, copiedBytesInProfile=9)),
                      'cache-profile-total-invalid')

    def test_complete_receipt_required_and_payload_rechecked(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'payloads').mkdir(); (root / 'receipts').mkdir()
            data, row = sample()
            payload = root / 'payloads' / ('a'*32 + '.bundle')
            receipt = root / 'receipts' / ('a'*32 + '.json')
            supplements.publish(payload, data)
            verified = supplements.checked_payload(data, row)
            record = dict(schemaVersion=1, resourceVersion='2027.assets+2', catalogSha256='a'*64,
                graphSha256='b'*64, allCatalogCrcsMatched=True,
                resourceCount=1, declaredBytes=len(data), rows=[verified])
            self.rejected(lambda: profile.supplemental_rows(root, record),
                          'supplemental-profile-receipt-required')
            self.assertFalse(receipt.exists())
            supplements.publish_json(receipt, verified)
            added = profile.supplemental_rows(root, record)
            self.assertEqual(added['a'*32]['sourceStorage'], 'Supplemental')
            self.assertEqual(added['a'*32]['observedSha256'], hashlib.sha256(data).hexdigest())
            self.assertEqual(profile.supplemental_rows(root, record, recheck_crc=False), added)
            self.rejected(lambda: profile.supplemental_rows(root, dict(record, allCatalogCrcsMatched=False)),
                          'supplemental-profile-identity-invalid')
            changed = bytearray(data); changed[-1] ^= 1; payload.write_bytes(changed)
            self.rejected(lambda: profile.supplemental_rows(root, record), 'input-sha256-mismatch')
            self.rejected(lambda: profile.supplemental_rows(root, record, recheck_crc=False),
                          'input-sha256-mismatch')

    def test_sorted_distinct_storage_in_header(self):
        cached = profile.cache_rows(self.cache())['c'*32]
        added = dict(version='a'*32, cacheKey='b'*32, observedBytes=32,
                     observedSha256='f'*64, sourceStorage='Supplemental')
        text = profile.render([cached, added])
        self.assertLess(text.index('a'*32), text.index('c'*32))
        self.assertIn('bundle_cache::Storage::Supplemental', text)
        self.assertIn('bundle_cache::Storage::UnityCache', text)

    def test_hash_bound_input_rejects_modified_manifest(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'manifest.json'
            data = json.dumps(self.cache()).encode()
            path.write_bytes(data)
            digest = hashlib.sha256(data).hexdigest()
            self.assertEqual(profile.document(path, digest), self.cache())
            path.write_bytes(data + b' ')
            self.rejected(lambda: profile.document(path, digest), 'input-sha256-mismatch')


if __name__ == '__main__':
    unittest.main()
