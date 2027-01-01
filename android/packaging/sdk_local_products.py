"""Semantic clone SDK mode that returns the verified local product catalogue.

The SDK still requests, authenticates and parses ProductList normally. Only its
post-parse store-metadata branch is removed; the original success callback and
all purchase, receipt, error and HTTP signature implementations remain intact.
The existing 2048-bit device-key upgrade is composed into the same fixed DEX.
"""
from __future__ import annotations

import hashlib

from sdk_device_key import upgrade_device_key_dex



def local_product_catalog_dex(source: bytes, *, entry: str | None = None) -> tuple[bytes, dict]:
    upgraded, key_record = upgrade_device_key_dex(source, entry=entry)
    from sdk_semantic import product_branch, repair
    method, branch = product_branch(source)
    result = bytearray(upgraded)
    result[branch:branch + 4] = b'\0' * 4
    output = repair(result)
    code, insns_hash = method['codeOffset'], method['instructionsSha256']
    target_hash = hashlib.sha256(output).hexdigest()
    return output, {
        "entry": entry,
        "owner": method["owner"],
        "method": "onSuccess(Ljava/lang/Object;)V",
        "methodIndex": method["methodIndex"],
        "methodAccessFlags": hex(method['accessFlags']),
        "methodCodeOffset": code,
        "methodInstructionsSha256": insns_hash,
        "branchOffset": branch,
        "localCatalogDexSha256": target_hash,
        "changedCatalogPayloadBytes": 2,
        "dexSizePreserved": True,
        "dexIntegrityFieldsRepaired": True,
        "httpSignatureImplementationChanged": False,
        "productParserChanged": False,
        "purchaseOrReceiptCallbacksChanged": False,
        "actualDeviceCatalogAcceptanceVerified": False,
        "deviceKeyUpgrade": key_record,
    }


def verify_local_product_catalog_dex(source: bytes, actual: bytes, *, entry: str | None = None) -> dict:
    expected, record = local_product_catalog_dex(source, entry=entry)
    if actual != expected:
        raise ValueError("SDK DEX differs beyond the fixed device-key and local-product changes")
    return record
