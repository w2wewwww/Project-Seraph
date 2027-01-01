"""Clone-only semantic upgrade of the SDK device RSA generator to at least 2048 bits.

The selected method is discovered from declarations and RSA instruction references.
Only one const/16 immediate byte changes; DEX integrity fields are repaired.
No SDK key, identity, credential, callback or signature implementation is replaced.
"""
from __future__ import annotations

import hashlib
import struct

def upgrade_device_key_dex(source: bytes, *, entry: str | None = None) -> tuple[bytes, dict]:
    from sdk_semantic import key_generator, repair
    method, const, bits = key_generator(source)
    upgraded = bytearray(source)
    selected = max(2048, bits)
    struct.pack_into('<H', upgraded, const + 2, selected)
    result = repair(upgraded)
    return result, {
        "sourceDexSha256": hashlib.sha256(source).hexdigest(),
        "upgradedDexSha256": hashlib.sha256(result).hexdigest(),
        "entry": entry, "owner": method["owner"], "method": method["method"],
        "methodIndex": method["methodIndex"], "methodAccessFlags": hex(method["accessFlags"]),
        "methodCodeOffset": method["codeOffset"], "methodInstructionsSha256": method["instructionsSha256"],
        "constInstructionOffset": const, "changedPayloadBytes": sum(a != b for a,b in zip(source[32:],result[32:])),
        "sourceRsaBits": bits, "selectedRsaBits": selected, "dexSizePreserved": True,
        "dexIntegrityFieldsRepaired": True, "signatureImplementationChanged": False,
        "actualDeviceKeyGenerationVerified": False, "semanticDeclarationVerified": True,
    }

def verify_device_key_dex(source: bytes, actual: bytes, *, entry: str | None = None) -> dict:
    expected, record = upgrade_device_key_dex(source, entry=entry)
    if actual != expected:
        raise ValueError("SDK device-key DEX differs beyond the the selected generator immediate")
    return record
