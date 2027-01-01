package org.seraph.offline.updates;

import java.io.File;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.security.MessageDigest;
import java.util.List;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.json.JSONObject;

/** Describes the actual APK payload, without consulting a game-version registry. */
public final class ProgramIdentity {
    private ProgramIdentity() {}
    public static JSONObject inspect(List<File> files, String version, long code) throws Exception {
        JSONObject value = new JSONObject().put("versionName", version).put("versionCode", code);
        String[] members = {"lib/arm64-v8a/libil2cpp.so", "assets/bin/Data/Managed/Metadata/global-metadata.dat"};
        String[] hashes = {"il2cppSha256", "metadataSha256"};
        int[] counts = new int[2];
        for (File file : files) try (ZipFile archive = new ZipFile(file)) {
            for (int i = 0; i < members.length; i++) {
                ZipEntry entry = archive.getEntry(members[i]);
                if (entry == null) continue;
                UpdateContract.require(++counts[i] == 1 && !entry.isDirectory() && entry.getSize() > 8 &&
                        entry.getSize() <= 2L * 1024 * 1024 * 1024, "program_payload_boundary");
                MessageDigest digest = MessageDigest.getInstance("SHA-256"); long bytes = 0;
                try (InputStream input = archive.getInputStream(entry)) {
                    byte[] buffer = new byte[131072]; int n;
                    while ((n = input.read(buffer)) != -1) {
                        UpdateContract.require(n > 0 && (bytes += n) <= entry.getSize(), "program_payload_size");
                        digest.update(buffer, 0, n);
                    }
                }
                UpdateContract.require(bytes == entry.getSize(), "program_payload_truncated");
                value.put(hashes[i], UpdateContract.hexBytes(digest.digest()));
                if (i == 0) value.put("il2cppBuildId", buildId(archive, entry));
                else {
                    ByteBuffer header = little(range(archive, entry, 0, 8));
                    UpdateContract.require(header.getInt() == 0xfab11baf, "program_metadata_magic");
                    value.put("metadataVersion", header.getInt());
                }
            }
        }
        UpdateContract.require(counts[0] == 1 && counts[1] == 1, "apk_program_bytes_missing_or_duplicate");
        UpdateContract.validateFingerprint(value); return value;
    }
    public static String id(JSONObject fingerprint) throws Exception {
        UpdateContract.validateFingerprint(fingerprint);
        return "hbr-" + fingerprint.getString("il2cppSha256").substring(0, 20) + "-" +
                fingerprint.getString("metadataSha256").substring(0, 12);
    }
    public static JSONObject catalog(List<File> files) throws Exception {
        JSONObject result = null;
        java.util.regex.Pattern pattern = java.util.regex.Pattern.compile("^https://(?:assets|heaven-burns-red-assets\\.akamaized\\.net/(?:prod/)?assets)/([A-Za-z0-9._+-]{1,64})/Android/catalog_([a-f0-9]{40})\\.hash$");
        for (File file : files) try (ZipFile archive = new ZipFile(file)) {
            java.util.Enumeration<? extends ZipEntry> entries = archive.entries();
            while (entries.hasMoreElements()) {
                ZipEntry entry = entries.nextElement();
                if (!entry.getName().matches("assets/(?:assetpack/)?aa/(?:Android/)?settings\\.json")) continue;
                JSONObject settings;
                try (InputStream input = archive.getInputStream(entry)) { settings = new JSONObject(new String(UpdateContract.read(input, 1024 * 1024),
                        java.nio.charset.StandardCharsets.UTF_8)); }
                org.json.JSONArray locations = settings.getJSONArray("m_CatalogLocations");
                for (int i = 0; i < locations.length(); i++) {
                    JSONObject row = locations.getJSONObject(i); org.json.JSONArray keys = row.getJSONArray("m_Keys"); boolean remote = false;
                    for (int j = 0; j < keys.length(); j++) remote |= "AddressablesMainContentCatalogRemoteHash".equals(keys.getString(j));
                    if (!remote) continue; java.util.regex.Matcher match = pattern.matcher(row.getString("m_InternalId"));
                    UpdateContract.require(match.matches() && UpdateContract.version(match.group(1)) && result == null, "program_catalog_identity");
                    result = new JSONObject().put("resourceVersion", match.group(1)).put("assetHash", match.group(2));
                }
            }
        }
        UpdateContract.require(result != null, "program_builtin_catalog_missing"); return result;
    }
    private static ByteBuffer little(byte[] value) { return ByteBuffer.wrap(value).order(ByteOrder.LITTLE_ENDIAN); }
    private static byte[] range(ZipFile archive, ZipEntry entry, long offset, int size) throws Exception {
        UpdateContract.require(offset >= 0 && size >= 0 && size <= 1024 * 1024 && offset <= entry.getSize() - size,
                "program_elf_range");
        byte[] result = new byte[size];
        try (InputStream input = archive.getInputStream(entry)) {
            long remaining = offset;
            while (remaining > 0) { long n = input.skip(remaining); if (n == 0) { UpdateContract.require(input.read() != -1,
                    "program_elf_truncated"); n = 1; } remaining -= n; }
            int cursor = 0;
            while (cursor < size) { int n = input.read(result, cursor, size - cursor); UpdateContract.require(n > 0,
                    "program_elf_truncated"); cursor += n; }
        }
        return result;
    }
    private static String buildId(ZipFile archive, ZipEntry entry) throws Exception {
        ByteBuffer header = little(range(archive, entry, 0, 64));
        UpdateContract.require(header.getInt(0) == 0x464c457f && header.get(4) == 2 && header.get(5) == 1 &&
                header.getShort(18) == 183 && header.getShort(16) == 3, "program_arm64_elf_required");
        long offset = header.getLong(32); int stride = header.getShort(54) & 65535, count = header.getShort(56) & 65535;
        UpdateContract.require(stride == 56 && count > 0 && count <= 1024, "program_elf_headers");
        ByteBuffer table = little(range(archive, entry, offset, stride * count)); String result = null;
        for (int i = 0; i < count; i++) if (table.getInt(i * stride) == 4) {
            long start = table.getLong(i * stride + 8), size = table.getLong(i * stride + 32);
            UpdateContract.require(size >= 0 && size <= 1024 * 1024, "program_elf_note_size");
            byte[] data = range(archive, entry, start, (int) size); ByteBuffer notes = little(data); int cursor = 0;
            while (cursor + 12 <= data.length) {
                int name = notes.getInt(cursor), description = notes.getInt(cursor + 4), type = notes.getInt(cursor + 8);
                UpdateContract.require(name >= 0 && description >= 0 && name <= data.length - cursor - 12,
                        "program_elf_note_boundary");
                long desc = (long) cursor + 12 + ((long) name + 3 & ~3L), end = desc + ((long) description + 3 & ~3L);
                UpdateContract.require(end <= data.length, "program_elf_note_boundary");
                if (type == 3 && name == 4 && data[cursor + 12] == 'G' && data[cursor + 13] == 'N' &&
                        data[cursor + 14] == 'U' && data[cursor + 15] == 0) {
                    byte[] id = java.util.Arrays.copyOfRange(data, (int) desc, (int) desc + description);
                    String next = UpdateContract.hexBytes(id);
                    UpdateContract.require(UpdateContract.buildId(next) && (result == null || result.equals(next)),
                            "program_elf_build_id"); result = next;
                }
                cursor = (int) end;
            }
        }
        UpdateContract.require(result != null, "program_elf_build_id_missing"); return result;
    }
}
