"""Discover clone SDK edits from DEX declarations and instruction references."""
import hashlib
import struct
import zlib
from dex_methods import DexMethods

class MissingSdkGenerator(ValueError):
    """A valid DEX does not contain the SDK generator definition."""

def sdk_dex(archive) -> tuple[str, bytes]:
    import re
    found = []
    names = set()
    for entry in archive.infolist():
        if not re.fullmatch(r'classes(?:[1-9][0-9]*)?\.dex', entry.filename): continue
        if entry.filename in names or not 112 <= entry.file_size <= 64 * 1024 * 1024:
            raise ValueError('Duplicate or oversized SDK DEX input')
        names.add(entry.filename)
        source = archive.read(entry)
        try: key_generator(source)
        except MissingSdkGenerator: continue
        found.append((entry.filename, source))
    if len(found) != 1: raise ValueError('SDK generator DEX missing or ambiguous')
    return found[0]

def integrity(data: bytes) -> DexMethods:
    dex = DexMethods(data)
    if data[12:32] != hashlib.sha1(data[32:]).digest() or dex.u32(8) != zlib.adler32(data[12:]) & 0xffffffff:
        raise ValueError("DEX integrity mismatch")
    return dex

def repair(data: bytearray) -> bytes:
    data[12:32] = hashlib.sha1(data[32:]).digest()
    struct.pack_into('<I', data, 8, zlib.adler32(data[12:]) & 0xffffffff)
    return bytes(data)

def key_generator(source: bytes) -> tuple[dict, int, int]:
    dex = integrity(source); found = []
    for method in dex.definitions('Lnet/gree/gamelib/core/'):
        if not method['method'].endswith('()V') or method['accessFlags'] & 8: continue
        try: instructions = dex.semantic_instructions(method)
        except ValueError: continue
        offset = method['codeOffset'] + 16
        for i, (words, ref) in enumerate(instructions):
            if ref == ('Ljava/security/KeyPairGenerator;', 'initialize(ILjava/security/SecureRandom;)V') and i > 0:
                prior = instructions[i-1][0]
                if (words[0] & 255 != 0x6e or words[0] >> 12 != 3 or len(prior) != 2 or
                    prior[0] & 255 != 0x13 or words[2] >> 4 & 15 != prior[0] >> 8 or prior[1] not in (512, 1024, 2048, 4096)):
                    continue
                refs = [item[1] for item in instructions]
                if 'RSA' not in refs or ('Ljava/security/KeyPairGenerator;', 'generateKeyPair()Ljava/security/KeyPair;') not in refs: continue
                found.append((method, offset - len(prior) * 2, prior[1]))
            offset += len(words) * 2
    if not found: raise MissingSdkGenerator('SDK RSA generator declaration/instruction pattern missing')
    if len(found) != 1: raise ValueError('SDK RSA generator declaration/instruction pattern ambiguous')
    return found[0]

def product_branch(source: bytes) -> tuple[dict, int]:
    dex = integrity(source); found = []
    get = ('Lnet/gree/gamelib/payment/shop/ProductList;', 'getProducts()[Lnet/gree/gamelib/payment/shop/Product;')
    callback = ('Lnet/gree/gamelib/core/CallbackListener;', 'onSuccess(Ljava/lang/Object;)V')
    for method in dex.definitions('Lnet/gree/gamelib/payment/', 'onSuccess(Ljava/lang/Object;)V'):
        try: instructions = dex.semantic_instructions(method)
        except ValueError: continue
        offset = method['codeOffset'] + 16
        for i, (words, ref) in enumerate(instructions):
            if i >= 3 and words[0] & 255 == 0x39 and len(words) == 2 and instructions[i-1][0][0] & 255 == 0x21:
                length = instructions[i-1][0][0]; move = instructions[i-2][0][0]
                if (instructions[i-3][1] != get or move & 255 != 0x0c or length >> 12 != move >> 8 or
                    words[0] >> 8 != length >> 8 & 15 or words[1] < 3): continue
                cursor = 0; targets = {}
                for j, (other, _) in enumerate(instructions): targets[cursor] = j; cursor += len(other) * 2
                destination = targets.get(offset - method['codeOffset'] - 16 + words[1] * 2)
                if destination is None or not any(item[1] == callback for item in instructions[i+1:destination]): continue
                if not any(item[1] == 'Ljava/util/HashSet;' for item in instructions[destination:]): continue
                found.append((method, offset))
            offset += len(words) * 2
    if len(found) != 1: raise ValueError('SDK post-parse store branch declaration/instruction pattern missing or ambiguous')
    return found[0]
