package org.seraph.offline.updates;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

/** Bounded AXML identity reader; never instantiates manifest components. */
public final class ManifestIdentity {
    public String packageName, versionName, split, sharedUserId, configForSplit;
    public long versionCode;
    public final List<String> authorities = new ArrayList<>();
    public final Set<String> dependencies = new HashSet<>();
    public final Set<String> requiredTypes = new HashSet<>(), providedTypes = new HashSet<>();
    private ManifestIdentity() {}
    private static int u16(ByteBuffer data, int offset) { return data.getShort(offset) & 65535; }
    private static void span(byte[] bytes, int offset, int length) throws Exception {
        UpdateContract.require(offset >= 0 && length >= 0 && offset <= bytes.length - length, "manifest_range");
    }
    private static int[] length8(byte[] bytes, int offset) throws Exception {
        span(bytes, offset, 1); int value = bytes[offset++] & 255;
        if ((value & 128) != 0) { span(bytes, offset, 1); value = ((value & 127) << 8) | (bytes[offset++] & 255); }
        return new int[] {value, offset};
    }
    private static int[] length16(byte[] bytes, ByteBuffer data, int offset) throws Exception {
        span(bytes, offset, 2); int value = u16(data, offset); offset += 2;
        if ((value & 32768) != 0) { span(bytes, offset, 2); value = ((value & 32767) << 16) | u16(data, offset); offset += 2; }
        return new int[] {value, offset};
    }
    static String[] pool(byte[] bytes, ByteBuffer data, int start, int header, int size) throws Exception {
        UpdateContract.require(header >= 28, "manifest_string_header");
        int count = data.getInt(start + 8), styles = data.getInt(start + 12), flags = data.getInt(start + 16), stringStart = data.getInt(start + 20);
        int styleStart = data.getInt(start + 24), stringEnd = styles == 0 ? size : styleStart;
        UpdateContract.require(count >= 1 && count <= 16384 && styles >= 0 && styles <= 16384 &&
                stringStart >= header + (count + styles) * 4 && stringStart < stringEnd && stringEnd <= size, "manifest_string_count");
        span(bytes, start + header, count * 4); String[] result = new String[count];
        for (int i = 0; i < count; i++) {
            int relative = data.getInt(start + header + i * 4);
            UpdateContract.require(relative >= 0 && relative < stringEnd - stringStart - 1, "manifest_string_offset");
            int offset = start + stringStart + relative; span(bytes, offset, 2);
            int[] length;
            if ((flags & 256) != 0) {
                length = length8(bytes, offset); length = length8(bytes, length[1]);
                UpdateContract.require(length[0] <= 16384, "manifest_string_size"); span(bytes, length[1], length[0] + 1);
                UpdateContract.require(length[1] + length[0] < start + stringEnd, "manifest_string_chunk_range");
                UpdateContract.require(bytes[length[1] + length[0]] == 0, "manifest_string_terminator");
                result[i] = new String(bytes, length[1], length[0], StandardCharsets.UTF_8);
            } else {
                length = length16(bytes, data, offset); UpdateContract.require(length[0] <= 8192, "manifest_string_size");
                UpdateContract.require(length[1] + length[0] * 2 + 2 <= start + stringEnd, "manifest_string_chunk_range");
                span(bytes, length[1], length[0] * 2 + 2); UpdateContract.require(u16(data, length[1] + length[0] * 2) == 0, "manifest_string_terminator");
                result[i] = new String(bytes, length[1], length[0] * 2, StandardCharsets.UTF_16LE);
            }
        }
        return result;
    }
    private static String string(String[] strings, int index) throws Exception {
        UpdateContract.require(strings != null && index >= 0 && index < strings.length, "manifest_string_index"); return strings[index];
    }
    public static ManifestIdentity read(byte[] bytes) throws Exception {
        UpdateContract.require(bytes.length >= 8 && bytes.length <= 1024 * 1024, "manifest_size");
        ByteBuffer data = ByteBuffer.wrap(bytes).order(ByteOrder.LITTLE_ENDIAN);
        UpdateContract.require(u16(data, 0) == 3 && u16(data, 2) == 8 && data.getInt(4) == bytes.length, "manifest_header");
        ManifestIdentity result = new ManifestIdentity(); String[] strings = null; int roots = 0;
        for (int offset = 8; offset < bytes.length;) {
            span(bytes, offset, 8); int kind = u16(data, offset), header = u16(data, offset + 2), size = data.getInt(offset + 4);
            UpdateContract.require(header >= 8 && size >= header, "manifest_chunk_header"); span(bytes, offset, size);
            if (kind == 1) { UpdateContract.require(strings == null, "manifest_duplicate_strings"); strings = pool(bytes, data, offset, header, size); }
            if (kind == 0x102) {
                UpdateContract.require(header == 16 && size >= 36, "manifest_element_header");
                String tag = string(strings, data.getInt(offset + 20)); int count = u16(data, offset + 28);
                int attrStart = u16(data, offset + 24), attrSize = u16(data, offset + 26);
                UpdateContract.require(attrStart >= 20 && attrSize == 20 && count <= 4096 && 16 + attrStart + count * attrSize <= size, "manifest_attribute_range");
                if (tag.equals("manifest")) roots++;
                Set<String> attributeNames = new HashSet<>();
                for (int i = 0; i < count; i++) {
                    int at = offset + 16 + attrStart + i * attrSize; String name = string(strings, data.getInt(at + 4));
                    int nsIndex = data.getInt(at); String ns = nsIndex == -1 ? "" : string(strings, nsIndex);
                    UpdateContract.require(attributeNames.add(ns + ":" + name), "manifest_duplicate_attribute");
                    int type = bytes[at + 15] & 255; int value = data.getInt(at + 16);
                    String text = type == 3 ? string(strings, value) : null;
                    if (tag.equals("manifest")) {
                        if (name.equals("sharedUserId")) throw new java.io.IOException("manifest_shared_uid_forbidden");
                        if (name.equals("package") || name.equals("split") || name.equals("configForSplit")) UpdateContract.require(ns.isEmpty() && type == 3,
                                "manifest_identity_attribute_namespace");
                        if (name.equals("versionName") || name.equals("versionCode") || name.equals("splitTypes") || name.equals("requiredSplitTypes"))
                            UpdateContract.require(ns.equals("http://schemas.android.com/apk/res/android"), "manifest_android_attribute_namespace");
                        if (name.equals("package")) result.packageName = text;
                        if (name.equals("versionName")) result.versionName = text;
                        if (name.equals("versionCode")) { UpdateContract.require(type == 16 || type == 17, "manifest_version_type"); result.versionCode = value & 0xffffffffL; }
                        if (name.equals("split")) result.split = text;
                        if (name.equals("sharedUserId")) result.sharedUserId = text;
                        if (name.equals("configForSplit")) result.configForSplit = text;
                        if (name.equals("requiredSplitTypes") || name.equals("splitTypes")) {
                            UpdateContract.require(text != null, "manifest_split_type");
                            for (String item : text.split(",")) if (!item.trim().isEmpty())
                                (name.equals("requiredSplitTypes") ? result.requiredTypes : result.providedTypes).add(item.trim());
                        }
                    }
                    if (tag.equals("provider") && name.equals("authorities")) {
                        UpdateContract.require(ns.equals("http://schemas.android.com/apk/res/android") && text != null && !text.isEmpty(), "manifest_authority_missing");
                        for (String authority : text.split(";", -1)) result.authorities.add(authority);
                    }
                    if (tag.equals("uses-split") && name.equals("name")) { UpdateContract.require(ns.equals("http://schemas.android.com/apk/res/android") &&
                            text != null, "manifest_dependency_missing"); result.dependencies.add(text); }
                }
            }
            offset += size;
        }
        UpdateContract.require(roots == 1 && result.packageName != null && result.versionCode > 0 && result.sharedUserId == null, "manifest_identity_rejected");
        if (result.configForSplit != null && !result.configForSplit.isEmpty()) result.dependencies.add(result.configForSplit);
        return result;
    }
    public void requireClone(long expectedVersion) throws Exception {
        UpdateContract.require(UpdateContract.PACKAGE.equals(packageName) && versionCode == expectedVersion, "update_apk_identity");
        for (String authority : authorities) UpdateContract.require(authority.startsWith(UpdateContract.PACKAGE + "."), "update_provider_isolation");
    }
}
