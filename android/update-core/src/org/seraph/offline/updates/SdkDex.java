package org.seraph.offline.updates;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.zip.Adler32;

/** Locates SDK edits by declaration and bytecode meaning; no version, hash or offset allowlist. */
public final class SdkDex {
    public static final class Result {
        public final byte[] bytes; public final int keyBits, keyOffset, productOffset;
        Result(byte[] bytes, int bits, int key, int products) { this.bytes = bytes; keyBits = bits; keyOffset = key; productOffset = products; }
    }
    private final byte[] bytes; private final ByteBuffer data;
    private final int strings, stringCount, types, typeCount, protos, protoCount, methods, methodCount, classes, classCount;
    private final String[] stringCache, typeCache, methodCache;
    private static final class Method { String owner, name; int flags, code, units; }
    private static final class Instruction { int offset; int[] words; String reference; int opcode() { return words[0] & 255; } }
    private SdkDex(byte[] value) throws Exception {
        bytes = value; data = ByteBuffer.wrap(value).order(ByteOrder.LITTLE_ENDIAN);
        UpdateContract.require(value.length >= 112 && value.length <= BinaryPatch.MAX_BYTES &&
                new String(value, 0, 8, StandardCharsets.US_ASCII).matches("dex\\n0(?:35|37|38|39|40)\u0000") &&
                u32(32) == value.length && u32(36) == 112 && u32(40) == 0x12345678, "sdk_dex_header");
        Adler32 checksum = new Adler32(); checksum.update(value, 12, value.length - 12);
        UpdateContract.require((u32(8) & 0xffffffffL) == checksum.getValue() && Arrays.equals(Arrays.copyOfRange(value, 12, 32),
                MessageDigest.getInstance("SHA-1").digest(Arrays.copyOfRange(value, 32, value.length))), "sdk_dex_integrity");
        int[] s = table(56, 4), t = table(64, 4), p = table(72, 12), m = table(88, 8), c = table(96, 32);
        strings = s[0]; stringCount = s[1]; types = t[0]; typeCount = t[1]; protos = p[0]; protoCount = p[1];
        methods = m[0]; methodCount = m[1]; classes = c[0]; classCount = c[1];
        stringCache = new String[stringCount]; typeCache = new String[typeCount]; methodCache = new String[methodCount];
    }
    private void span(int offset, int length) throws Exception { UpdateContract.require(offset >= 0 && length >= 0 && offset <= bytes.length - length, "sdk_dex_range"); }
    private int u32(int offset) throws Exception { span(offset, 4); return data.getInt(offset); }
    private int u16(int offset) throws Exception { span(offset, 2); return data.getShort(offset) & 65535; }
    private int[] table(int offset, int stride) throws Exception {
        int count = u32(offset), start = u32(offset + 4);
        UpdateContract.require(count >= 0 && count <= 2000000 && (count == 0 || start >= 112), "sdk_dex_table"); span(start, count * stride); return new int[]{start, count};
    }
    private int uleb(int[] cursor) throws Exception {
        int value = 0;
        for (int i = 0; i < 5; i++) { span(cursor[0], 1); int b = bytes[cursor[0]++] & 255;
            UpdateContract.require(i != 4 || b <= 15, "sdk_dex_uleb_overflow"); value |= (b & 127) << (i * 7); if (b < 128) return value; }
        throw new java.io.IOException("sdk_dex_uleb_unterminated");
    }
    private String string(int index) throws Exception {
        UpdateContract.require(index >= 0 && index < stringCount, "sdk_dex_string_index"); if (stringCache[index] != null) return stringCache[index];
        int[] cursor = {u32(strings + index * 4)}; int length = uleb(cursor), start = cursor[0];
        UpdateContract.require(length >= 0 && length <= 16384, "sdk_dex_string_length");
        int end = start; while (end < bytes.length && end - start <= 49152 && bytes[end] != 0) end++;
        UpdateContract.require(end < bytes.length && end - start <= 49152, "sdk_dex_string_terminator");
        return stringCache[index] = new String(bytes, start, end - start, StandardCharsets.UTF_8);
    }
    private String type(int index) throws Exception {
        UpdateContract.require(index >= 0 && index < typeCount, "sdk_dex_type_index");
        return typeCache[index] != null ? typeCache[index] : (typeCache[index] = string(u32(types + index * 4)));
    }
    private String method(int index) throws Exception {
        UpdateContract.require(index >= 0 && index < methodCount, "sdk_dex_method_index"); if (methodCache[index] != null) return methodCache[index];
        int offset = methods + index * 8, owner = u16(offset), proto = u16(offset + 2);
        UpdateContract.require(proto < protoCount, "sdk_dex_proto_index"); int declaration = protos + proto * 12;
        int parameters = u32(declaration + 8); StringBuilder signature = new StringBuilder(type(owner)).append("->").append(string(u32(offset + 4))).append('(');
        if (parameters != 0) { int count = u32(parameters); UpdateContract.require(count >= 0 && count <= 256, "sdk_dex_parameter_count"); span(parameters + 4, count * 2);
            for (int i = 0; i < count; i++) signature.append(type(u16(parameters + 4 + i * 2))); }
        return methodCache[index] = signature.append(')').append(type(u32(declaration + 4))).toString();
    }
    private List<Method> definitions(String prefix, String selectedName) throws Exception {
        List<Method> result = new ArrayList<>();
        for (int i = 0; i < classCount; i++) {
            int offset = classes + i * 32; String owner = type(u32(offset)); if (!owner.startsWith(prefix)) continue;
            int classData = u32(offset + 24); if (classData == 0) continue; int[] cursor = {classData}, counts = new int[4]; long total = 0;
            for (int j = 0; j < 4; j++) { counts[j] = uleb(cursor); UpdateContract.require(counts[j] >= 0 && counts[j] <= 200000, "sdk_dex_class_data_count"); total += counts[j]; }
            UpdateContract.require(total >= 0 && total <= 200000, "sdk_dex_class_data_count");
            for (int j = 0; j < counts[0] + counts[1]; j++) { uleb(cursor); uleb(cursor); }
            for (int j = 2; j < 4; j++) {
                int index = 0;
                for (int k = 0; k < counts[j]; k++) {
                    long next = (long) index + (uleb(cursor) & 0xffffffffL); UpdateContract.require(next < methodCount, "sdk_dex_encoded_method_index"); index = (int) next;
                    int flags = uleb(cursor), code = uleb(cursor); String declaration = method(index);
                    UpdateContract.require(declaration.startsWith(owner + "->"), "sdk_dex_encoded_method_owner"); String name = declaration.substring(owner.length() + 2);
                    if (code == 0 || selectedName != null && !name.equals(selectedName)) continue;
                    UpdateContract.require(code % 4 == 0, "sdk_dex_code_alignment"); span(code, 16); int units = u32(code + 12);
                    UpdateContract.require(units > 0 && units <= 2000000, "sdk_dex_code_units"); span(code + 16, units * 2);
                    Method entry = new Method(); entry.owner = owner; entry.name = name; entry.flags = flags; entry.code = code; entry.units = units; result.add(entry);
                }
            }
        }
        return result;
    }
    private int width(int opcode) {
        switch (opcode) {
            case 0x00: case 0x0c: case 0x0d: case 0x0e: case 0x12: case 0x21: case 0x28: return 1;
            case 0x13: case 0x1a: case 0x1f: case 0x22: case 0x23: case 0x35: case 0x38: case 0x39:
            case 0x46: case 0x54: case 0x5b: case 0xd8: return 2;
            case 0x24: case 0x25: case 0x6e: case 0x70: case 0x71: case 0x72: return 3;
            default: return 0;
        }
    }
    private List<Instruction> instructions(Method selected) throws Exception {
        List<Instruction> result = new ArrayList<>(); int end = selected.code + 16 + selected.units * 2;
        for (int offset = selected.code + 16; offset < end;) {
            int first = u16(offset), opcode = first & 255, width = width(opcode);
            UpdateContract.require(width > 0 && offset + width * 2 <= end && (opcode != 0 || first == 0), "sdk_dex_instruction_pattern");
            Instruction item = new Instruction(); item.offset = offset; item.words = new int[width];
            for (int i = 0; i < width; i++) item.words[i] = u16(offset + i * 2);
            if (opcode == 0x1a) item.reference = string(item.words[1]);
            if (opcode == 0x1f || opcode == 0x22) item.reference = type(item.words[1]);
            if (opcode == 0x6e || opcode == 0x70 || opcode == 0x71 || opcode == 0x72) item.reference = method(item.words[1]);
            result.add(item); offset += width * 2;
        }
        return result;
    }
    private int[] key() throws Exception {
        int[] found = null;
        for (Method selected : definitions("Lnet/gree/gamelib/core/", null)) {
            if (!selected.name.endsWith("()V") || (selected.flags & 8) != 0) continue;
            List<Instruction> code; try { code = instructions(selected); } catch (java.io.IOException unsupported) { continue; }
            boolean rsa = false, generate = false;
            for (Instruction item : code) { rsa |= "RSA".equals(item.reference); generate |= "Ljava/security/KeyPairGenerator;->generateKeyPair()Ljava/security/KeyPair;".equals(item.reference); }
            for (int i = 1; rsa && generate && i < code.size(); i++) {
                Instruction call = code.get(i), constant = code.get(i - 1);
                if (!"Ljava/security/KeyPairGenerator;->initialize(ILjava/security/SecureRandom;)V".equals(call.reference) || call.opcode() != 0x6e ||
                        call.words[0] >> 12 != 3 || constant.opcode() != 0x13 || (call.words[2] >> 4 & 15) != constant.words[0] >> 8) continue;
                int bits = constant.words[1]; if (bits != 512 && bits != 1024 && bits != 2048 && bits != 4096) continue;
                UpdateContract.require(found == null, "sdk_rsa_generator_ambiguous"); found = new int[]{constant.offset, bits};
            }
        }
        UpdateContract.require(found != null, "sdk_rsa_generator_pattern_missing"); return found;
    }
    private int products() throws Exception {
        int found = -1;
        for (Method selected : definitions("Lnet/gree/gamelib/payment/", "onSuccess(Ljava/lang/Object;)V")) {
            List<Instruction> code; try { code = instructions(selected); } catch (java.io.IOException unsupported) { continue; }
            for (int i = 3; i < code.size(); i++) {
                Instruction branch = code.get(i), length = code.get(i - 1), move = code.get(i - 2), get = code.get(i - 3);
                if (branch.opcode() != 0x39 || length.opcode() != 0x21 || move.opcode() != 0x0c ||
                        !"Lnet/gree/gamelib/payment/shop/ProductList;->getProducts()[Lnet/gree/gamelib/payment/shop/Product;".equals(get.reference) ||
                        length.words[0] >> 12 != move.words[0] >> 8 || branch.words[0] >> 8 != (length.words[0] >> 8 & 15) || branch.words[1] < 3) continue;
                int target = branch.offset + branch.words[1] * 2; boolean callback = false, store = false, boundary = false;
                for (int j = i + 1; j < code.size(); j++) {
                    Instruction item = code.get(j); boundary |= item.offset == target;
                    if (item.offset < target) callback |= "Lnet/gree/gamelib/core/CallbackListener;->onSuccess(Ljava/lang/Object;)V".equals(item.reference);
                    else store |= "Ljava/util/HashSet;".equals(item.reference);
                }
                if (!boundary || !callback || !store) continue;
                UpdateContract.require(found == -1, "sdk_product_branch_ambiguous"); found = branch.offset;
            }
        }
        UpdateContract.require(found >= 0, "sdk_product_branch_pattern_missing"); return found;
    }
    public static Result patch(byte[] source, boolean localProducts) throws Exception {
        SdkDex dex = new SdkDex(source); int[] key = dex.key(); int branch = localProducts ? dex.products() : -1, bits = Math.max(2048, key[1]);
        byte[] result = source.clone(); ByteBuffer data = ByteBuffer.wrap(result).order(ByteOrder.LITTLE_ENDIAN); data.putShort(key[0] + 2, (short) bits);
        if (branch >= 0) Arrays.fill(result, branch, branch + 4, (byte) 0);
        byte[] digest = MessageDigest.getInstance("SHA-1").digest(Arrays.copyOfRange(result, 32, result.length)); System.arraycopy(digest, 0, result, 12, 20);
        Adler32 checksum = new Adler32(); checksum.update(result, 12, result.length - 12); data.putInt(8, (int) checksum.getValue());
        return new Result(result, bits, key[0], branch);
    }
    public static void verifyKey(byte[] source) throws Exception {
        UpdateContract.require(new SdkDex(source).key()[1] >= 2048, "sdk_device_key_bits_rejected");
    }
}
