"""Semantic SDK synchronization checks using explicit external APK inputs."""
from __future__ import annotations
import argparse
import hashlib
from pathlib import Path
import struct
import unittest
import zipfile

from dex_methods import DexMethods
from sdk_device_key import upgrade_device_key_dex, verify_device_key_dex
from sdk_local_products import local_product_catalog_dex, verify_local_product_catalog_dex
from sdk_semantic import sdk_dex, key_generator, product_branch, integrity


class LocalClientSyncTests(unittest.TestCase):
    old: Path
    new: Path

    @classmethod
    def setUpClass(cls):
        if not hasattr(cls, 'old') or not hasattr(cls, 'new'):
            raise unittest.SkipTest('Original APK inputs are external; supply --old and --new to enable semantic SDK checks')
        cls.readers = []
        cls.payloads = []
        for root in (cls.old, cls.new):
            with zipfile.ZipFile(root / 'base.apk') as archive:
                entry, data = sdk_dex(archive)
            cls.payloads.append(data)
            cls.readers.append(DexMethods(data))
        cls.source = cls.payloads[1]

    def test_generator_is_discovered_from_declarations_not_version_allowlists(self):
        for data in self.payloads:
            method, offset, bits = key_generator(data)
            self.assertTrue(method['owner'].startswith('Lnet/gree/gamelib/core/'))
            self.assertIn(bits, (512, 1024, 2048, 4096))
            self.assertLess(offset + 4, len(data))

    def test_key_patch_changes_only_selected_immediate_and_integrity_fields(self):
        target, record = upgrade_device_key_dex(self.source)
        offset = record['constInstructionOffset']
        self.assertEqual(struct.unpack_from('<H', target, offset + 2)[0], max(2048, record['sourceRsaBits']))
        changed = {i for i, pair in enumerate(zip(self.source[32:], target[32:]), 32) if pair[0] != pair[1]}
        self.assertTrue(changed <= {offset + 2, offset + 3})
        self.assertFalse(record['signatureImplementationChanged'])
        self.assertEqual(verify_device_key_dex(self.source, target)['upgradedDexSha256'], hashlib.sha256(target).hexdigest())
        integrity(target)

    def test_product_patch_is_the_exact_composition(self):
        key, _ = upgrade_device_key_dex(self.source)
        target, record = local_product_catalog_dex(self.source)
        _, offset = product_branch(self.source)
        changed = {i for i, pair in enumerate(zip(key[32:], target[32:]), 32) if pair[0] != pair[1]}
        self.assertTrue(changed <= set(range(offset, offset + 4)))
        self.assertEqual(target[offset:offset + 4], bytes(4))
        self.assertFalse(record['httpSignatureImplementationChanged'])
        self.assertFalse(record['productParserChanged'])
        self.assertFalse(record['purchaseOrReceiptCallbacksChanged'])
        self.assertEqual(verify_local_product_catalog_dex(self.source, target)['localCatalogDexSha256'], hashlib.sha256(target).hexdigest())
        integrity(target)

    def test_truncated_or_tampered_inputs_fail_closed(self):
        for data in (b'', self.source[:112], self.source[:-1]):
            with self.assertRaises(ValueError):
                upgrade_device_key_dex(data)
        changed = bytearray(self.source)
        changed[-1] ^= 1
        with self.assertRaises(ValueError):
            local_product_catalog_dex(bytes(changed))

    def test_modified_outputs_are_rejected(self):
        target, _ = upgrade_device_key_dex(self.source)
        changed = bytearray(target)
        changed[-1] ^= 1
        with self.assertRaises(ValueError):
            verify_device_key_dex(self.source, bytes(changed))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--old', type=Path, required=True)
    parser.add_argument('--new', type=Path, required=True)
    args, remaining = parser.parse_known_args()
    LocalClientSyncTests.old = args.old
    LocalClientSyncTests.new = args.new
    unittest.main(argv=[__file__, *remaining])
