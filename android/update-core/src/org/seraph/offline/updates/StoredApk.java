package org.seraph.offline.updates;

import java.io.File;
import java.io.FileOutputStream;
import java.io.FilterOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Enumeration;
import java.util.HashSet;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.zip.CRC32;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import java.util.zip.ZipOutputStream;

/** Rewrites a private APK copy with stored entries and 16 KiB native-library alignment. */
public final class StoredApk {
    private StoredApk() {}
    private static final class Counted extends FilterOutputStream {
        long bytes;
        Counted(OutputStream out) { super(out); }
        @Override public void write(int value) throws java.io.IOException { out.write(value); bytes++; }
        @Override public void write(byte[] value, int offset, int count) throws java.io.IOException { out.write(value, offset, count); bytes += count; }
    }
    public static boolean signatureEntry(String name) {
        String upper = name.toUpperCase(Locale.ROOT);
        return name.equals("stamp-cert-sha256") || upper.equals("META-INF/MANIFEST.MF") || upper.matches("META-INF/[^/]+\\.(SF|RSA|DSA|EC)");
    }
    private static void name(String name) throws Exception {
        UpdateContract.require(!name.isEmpty() && name.length() <= 4096 && !name.startsWith("/") && !name.contains("\\") &&
                !name.contains("\u0000") && !name.matches(".*(^|/)\\.\\.?(/|$).*"), "adapter_zip_entry_name");
    }
    private static void entry(ZipOutputStream zip, Counted counted, String name, long size, long crc) throws Exception {
        name(name); UpdateContract.require(size >= 0 && size <= 2L * 1024 * 1024 * 1024 && crc >= 0, "adapter_zip_entry_bounds");
        ZipEntry entry = new ZipEntry(name); entry.setMethod(ZipEntry.STORED); entry.setSize(size); entry.setCompressedSize(size); entry.setCrc(crc);
        entry.setTime(946684800000L); // Legal DOS time, avoiding extended timestamp extras.
        int alignment = name.startsWith("lib/arm64-v8a/") && name.endsWith(".so") ? 16384 : 4;
        long position = counted.bytes + 30 + name.getBytes(StandardCharsets.UTF_8).length;
        int padding = (int) ((alignment - position % alignment) % alignment);
        if (padding > 0) {
            if (padding < 4) padding += alignment;
            byte[] extra = new byte[padding]; extra[0] = 0x35; extra[1] = (byte) 0xd9;
            extra[2] = (byte) (padding - 4); extra[3] = (byte) ((padding - 4) >> 8); entry.setExtra(extra);
        }
        zip.putNextEntry(entry);
        UpdateContract.require(counted.bytes % alignment == 0, "adapter_zip_alignment");
    }
    public static void rebuild(File source, File target, Map<String, byte[]> replacements, Map<String, byte[]> additions) throws Exception {
        UpdateContract.require(!target.exists() && !source.getCanonicalFile().equals(target.getCanonicalFile()), "adapter_zip_destination");
        try (ZipFile original = new ZipFile(source); FileOutputStream file = new FileOutputStream(target);
             Counted counted = new Counted(file); ZipOutputStream zip = new ZipOutputStream(counted, StandardCharsets.UTF_8)) {
            Set<String> seen = new HashSet<>(), replaced = new HashSet<>(); byte[] block = new byte[131072]; long total = 0;
            Enumeration<? extends ZipEntry> entries = original.entries();
            while (entries.hasMoreElements()) {
                ZipEntry item = entries.nextElement(); String name = item.getName(); name(name);
                UpdateContract.require(seen.add(name) && seen.size() <= 100000 && !additions.containsKey(name), "adapter_zip_duplicate");
                if (signatureEntry(name) || item.isDirectory()) continue;
                byte[] replacement = replacements.get(name);
                long size = replacement == null ? item.getSize() : replacement.length;
                long crc = item.getCrc();
                if (replacement != null) { CRC32 value = new CRC32(); value.update(replacement); crc = value.getValue(); replaced.add(name); }
                total += size; UpdateContract.require(total <= 3L * 1024 * 1024 * 1024, "adapter_apk_total_size");
                entry(zip, counted, name, size, crc);
                if (replacement != null) zip.write(replacement);
                else try (InputStream input = original.getInputStream(item)) {
                    long copied = 0; int count;
                    while ((count = input.read(block)) != -1) {
                        copied += count; UpdateContract.require(count > 0 && copied <= size, "adapter_zip_payload_size"); zip.write(block, 0, count);
                    }
                    UpdateContract.require(copied == size, "adapter_zip_payload_truncated");
                }
                zip.closeEntry();
            }
            UpdateContract.require(replaced.equals(replacements.keySet()), "adapter_zip_replacement_missing");
            for (Map.Entry<String, byte[]> item : additions.entrySet()) {
                UpdateContract.require(!signatureEntry(item.getKey()) && item.getValue().length > 0 && item.getValue().length <= BinaryPatch.MAX_BYTES,
                        "adapter_zip_addition_boundary");
                CRC32 crc = new CRC32(); crc.update(item.getValue()); entry(zip, counted, item.getKey(), item.getValue().length, crc.getValue());
                zip.write(item.getValue()); zip.closeEntry();
            }
            zip.finish(); zip.flush(); file.getFD().sync();
        }
    }
}
