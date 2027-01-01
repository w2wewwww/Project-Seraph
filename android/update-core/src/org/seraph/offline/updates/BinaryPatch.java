package org.seraph.offline.updates;

import java.io.ByteArrayInputStream;
import java.io.DataInputStream;
import java.io.IOException;
import java.security.MessageDigest;
import java.util.Arrays;

/** Bounded byte edits produced from an assessed original and its coexistence copy. */
public final class BinaryPatch {
    public static final int MAX_BYTES = 64 * 1024 * 1024;
    private BinaryPatch() {}
    private static void require(boolean value, String reason) throws IOException {
        if (!value) throw new IOException("adapter_patch_" + reason);
    }
    public static byte[] apply(byte[] source, byte[] patch) throws Exception {
        require(source.length > 0 && source.length <= MAX_BYTES && patch.length >= 80 && patch.length <= MAX_BYTES, "size");
        DataInputStream input = new DataInputStream(new ByteArrayInputStream(patch));
        require(input.readInt() == 0x53425031, "format"); // SBP1, big endian
        int sourceSize = input.readInt(), targetSize = input.readInt();
        byte[] sourceHash = new byte[32], targetHash = new byte[32];
        input.readFully(sourceHash); input.readFully(targetHash); int count = input.readInt();
        require(sourceSize == source.length && targetSize > 0 && targetSize <= MAX_BYTES && count >= 0 && count <= 8192, "header");
        MessageDigest digest = MessageDigest.getInstance("SHA-256");
        require(MessageDigest.isEqual(sourceHash, digest.digest(source)), "source_hash");
        byte[] result = new byte[targetSize]; int cursor = 0, written = 0;
        for (int i = 0; i < count; i++) {
            require(input.available() >= 12, "truncated_record");
            int offset = input.readInt(), deleted = input.readInt(), literal = input.readInt();
            require(offset >= cursor && offset <= sourceSize && deleted >= 0 && deleted <= sourceSize - offset &&
                    literal >= 0 && literal <= input.available() && (deleted > 0 || literal > 0), "record");
            int copied = offset - cursor;
            require(copied <= targetSize - written && literal <= targetSize - written - copied, "output_bounds");
            System.arraycopy(source, cursor, result, written, copied); written += copied;
            input.readFully(result, written, literal); written += literal; cursor = offset + deleted;
        }
        int tail = sourceSize - cursor;
        require(tail == targetSize - written && input.available() == 0, "trailing_bytes");
        System.arraycopy(source, cursor, result, written, tail);
        require(MessageDigest.isEqual(targetHash, digest.digest(result)), "target_hash");
        return result;
    }
}
