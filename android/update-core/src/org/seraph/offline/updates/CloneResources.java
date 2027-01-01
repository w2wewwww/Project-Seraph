package org.seraph.offline.updates;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;

/** Renames ARSC package names while preserving every resource ID and table offset. */
public final class CloneResources {
    private CloneResources() {}
    private static void span(byte[] data, int offset, int bytes) throws Exception {
        UpdateContract.require(offset >= 0 && bytes >= 0 && offset <= data.length - bytes, "clone_arsc_range");
    }
    private static boolean name(byte[] data, int offset) throws Exception {
        span(data, offset, 256); String value = new String(data, offset, 256, StandardCharsets.UTF_16LE).split("\u0000", 2)[0];
        if (!value.equals("com.heavenburnsred")) return false;
        byte[] replacement = UpdateContract.PACKAGE.getBytes(StandardCharsets.UTF_16LE); Arrays.fill(data, offset, offset + 256, (byte) 0);
        System.arraycopy(replacement, 0, data, offset, replacement.length);
        return true;
    }
    public static byte[] rebuild(byte[] source) throws Exception {
        span(source, 0, 12); byte[] result = source.clone(); ByteBuffer data = ByteBuffer.wrap(result).order(ByteOrder.LITTLE_ENDIAN);
        UpdateContract.require(data.getShort(0) == 2 && data.getShort(2) == 12 && data.getInt(4) == result.length, "clone_arsc_header");
        int packages = 0, renamed = 0;
        for (int offset = 12; offset < result.length;) {
            span(result, offset, 8); int kind = data.getShort(offset) & 65535, header = data.getShort(offset + 2) & 65535, size = data.getInt(offset + 4);
            UpdateContract.require(header >= 8 && size >= header, "clone_arsc_chunk"); span(result, offset, size);
            if (kind == 0x200) {
                UpdateContract.require(header >= 268, "clone_arsc_package"); packages++; if (name(result, offset + 12)) renamed++;
                for (int child = offset + header; child < offset + size;) {
                    span(result, child, 8); int childKind = data.getShort(child) & 65535, childHeader = data.getShort(child + 2) & 65535, childSize = data.getInt(child + 4);
                    UpdateContract.require(childHeader >= 8 && childSize >= childHeader && childSize <= offset + size - child, "clone_arsc_child");
                    if (childKind == 0x203) {
                        UpdateContract.require(childHeader == 12 && childSize >= 12, "clone_arsc_library_map_header");
                        int count = data.getInt(child + 8); UpdateContract.require(childHeader == 12 && count >= 0 && count <= (childSize - 12) / 260, "clone_arsc_library_map");
                        for (int i = 0; i < count; i++) name(result, child + 16 + i * 260);
                    }
                    child += childSize;
                }
            }
            offset += size;
        }
        UpdateContract.require(packages == data.getInt(8) && renamed > 0, "clone_arsc_package_count_or_identity"); return result;
    }
}
