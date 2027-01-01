package org.seraph.offline.updates;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.Signature;
import java.security.cert.CertificateFactory;
import java.security.cert.X509Certificate;
import java.security.interfaces.RSAKey;
import java.util.ArrayList;
import java.util.Enumeration;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.json.JSONArray;
import org.json.JSONObject;

/** The same signed update format is used by the manager and the clone launcher. */
public final class UpdateContract {
    public static final String PACKAGE = "com.heavenburnsred.seraph";
    public static final int PROTOCOL = 1;
    public static final int MAX_HEADER = 16384;
    public static final long MAX_TOTAL = 20L * 1024 * 1024 * 1024;
    public static final String[] FINGERPRINT = {"versionName", "versionCode", "metadataVersion",
            "il2cppBuildId", "il2cppSha256", "metadataSha256"};

    public static final class Entry {
        public final String path, sha256;
        public final long bytes;
        Entry(JSONObject item) throws Exception {
            path = item.getString("path"); sha256 = item.getString("sha256");
            bytes = integer(item, "bytes");
            require(allowedPath(path) && hex(sha256, 64) && bytes > 0 && bytes <= 2L * 1024 * 1024 * 1024,
                    "update_entry_boundary");
        }
    }
    public static final class Bundle {
        public final JSONObject manifest, selection;
        public final byte[] rawManifest, rawSelection, selectionSignature, certificate;
        public final List<Entry> entries;
        public final String id;
        Bundle(JSONObject manifest, JSONObject selection, byte[] rawManifest, byte[] rawSelection,
                byte[] selectionSignature, byte[] certificate, List<Entry> entries) throws Exception {
            this.manifest = manifest; this.selection = selection; this.rawManifest = rawManifest;
            this.rawSelection = rawSelection; this.selectionSignature = selectionSignature;
            this.certificate = certificate; this.entries = entries; id = sha256(rawManifest);
        }
        public boolean hasProgram() { return manifest.optJSONObject("program") != null; }
        public boolean hasResources() { return selection != null; }
    }

    private UpdateContract() {}
    public static void require(boolean value, String reason) throws IOException {
        if (!value) throw new IOException(reason);
    }
    public static boolean hex(String value, int size) {
        return value != null && value.length() == size && value.matches("[a-f0-9]+");
    }
    public static boolean version(String value) {
        return value != null && value.length() <= 64 && !value.contains("..") &&
                value.matches("[A-Za-z0-9][A-Za-z0-9._+-]*");
    }
    public static long integer(JSONObject object, String key) throws Exception {
        Object value = object.get(key);
        require(value instanceof Integer || value instanceof Long, "update_integer_required");
        return ((Number) value).longValue();
    }
    public static boolean allowedPath(String value) {
        return value != null && (value.matches("apks/(?:base|split_[A-Za-z0-9_.-]+)\\.apk") ||
                value.matches("resources/catalog\\.(?:bin|hash)") ||
                value.matches("resources/cache/UnityCache/Shared/[a-f0-9]{32}/[a-f0-9]{32}/__(?:data|info)") ||
                value.matches("resources/cache/Sound/[A-F0-9]{32}")) && !value.contains("..");
    }
    public static byte[] read(InputStream input, int maximum) throws Exception {
        ByteArrayOutputStream output = new ByteArrayOutputStream(); byte[] block = new byte[8192];
        int count;
        while ((count = input.read(block)) != -1) {
            require(count != 0 && output.size() + count <= maximum, "update_input_size");
            output.write(block, 0, count);
        }
        return output.toByteArray();
    }
    public static String sha256(byte[] value) throws Exception { return hexBytes(MessageDigest.getInstance("SHA-256").digest(value)); }
    /** Used while extracting, so untrusted payloads never become a verified staging result. */
    public static long copyVerified(InputStream input, OutputStream output, Entry entry) throws Exception {
        MessageDigest digest = MessageDigest.getInstance("SHA-256"); byte[] block = new byte[131072]; int count; long bytes = 0;
        while ((count = input.read(block)) != -1) {
            bytes += count; require(count > 0 && bytes <= entry.bytes, "update_extract_size");
            digest.update(block, 0, count); output.write(block, 0, count);
        }
        require(bytes == entry.bytes && hexBytes(digest.digest()).equals(entry.sha256), "update_payload_hash_mismatch:" + entry.path);
        return bytes;
    }
    public static String hexBytes(byte[] value) {
        StringBuilder result = new StringBuilder(value.length * 2);
        for (byte b : value) { result.append(Character.forDigit((b >> 4) & 15, 16)); result.append(Character.forDigit(b & 15, 16)); }
        return result.toString();
    }
    public static void verifySignature(byte[] value, byte[] signature, byte[] certificate, String signer) throws Exception {
        require(hex(signer, 64) && sha256(certificate).equals(signer) && signature.length <= 1024 && certificate.length <= 4096,
                "update_signer_rejected");
        X509Certificate cert = (X509Certificate) CertificateFactory.getInstance("X.509").generateCertificate(new ByteArrayInputStream(certificate));
        require(cert.getPublicKey() instanceof RSAKey && ((RSAKey) cert.getPublicKey()).getModulus().bitLength() >= 2048,
                "update_signing_key_rejected");
        Signature verifier = Signature.getInstance("SHA256withRSA"); verifier.initVerify(cert.getPublicKey()); verifier.update(value);
        require(verifier.verify(signature), "update_signature_rejected");
    }
    public static JSONObject parseSelection(byte[] value) throws Exception {
        require(value.length > 0 && value.length <= MAX_HEADER, "resource_selection_size");
        JSONObject selection = new JSONObject(new String(value, StandardCharsets.UTF_8));
        require(integer(selection, "schemaVersion") == 1 && "seraph-resource-selection".equals(selection.getString("kind")) &&
                PACKAGE.equals(selection.getString("package")) && version(selection.getString("resourceVersion")) &&
                hex(selection.getString("catalogId"), 40) && hex(selection.getString("catalogMd5"), 32) &&
                hex(selection.getString("catalogSha256"), 64),
                "resource_selection_boundary");
        // Older releases recorded the generating program. It is provenance,
        // and does not restrict which installed client may select this catalog.
        if (selection.has("programProfileId")) require(selection.getString("programProfileId").matches("[a-z0-9][a-z0-9.-]{1,63}"),
                "resource_selection_provenance");
        if (selection.has("programFingerprint")) validateFingerprint(selection.getJSONObject("programFingerprint"));
        return selection;
    }
    public static void validateFingerprint(JSONObject value) throws Exception {
        require(value.length() == FINGERPRINT.length && version(value.getString("versionName")) &&
                integer(value, "versionCode") > 0 && integer(value, "metadataVersion") > 0 && integer(value, "metadataVersion") <= 1024 &&
                buildId(value.getString("il2cppBuildId")) && hex(value.getString("il2cppSha256"), 64) &&
                hex(value.getString("metadataSha256"), 64), "program_fingerprint_boundary");
    }
    public static boolean buildId(String value) {
        return value != null && value.length() >= 8 && value.length() <= 128 &&
                value.length() % 2 == 0 && value.matches("[a-f0-9]+");
    }
    public static boolean sameFingerprint(JSONObject a, JSONObject b) throws Exception {
        validateFingerprint(a);
        for (String key : FINGERPRINT) {
            if (key.equals("versionCode") || key.equals("metadataVersion")) {
                if (integer(a, key) != integer(b, key)) return false;
            } else if (!a.getString(key).equals(b.getString(key))) return false;
        }
        return true;
    }
    private static byte[] zipBytes(ZipFile archive, String name, int maximum) throws Exception {
        ZipEntry entry = archive.getEntry(name);
        require(entry != null && !entry.isDirectory() && entry.getSize() > 0 && entry.getSize() <= maximum, "update_metadata_missing");
        try (InputStream input = archive.getInputStream(entry)) { return read(input, maximum); }
    }
    public static Bundle inspect(File file, String signer) throws Exception {
        try (ZipFile archive = new ZipFile(file)) {
            byte[] raw = zipBytes(archive, "update.json", 8 * 1024 * 1024);
            byte[] certificate = zipBytes(archive, "signer.der", 4096);
            verifySignature(raw, zipBytes(archive, "update.sig", 1024), certificate, signer);
            JSONObject manifest = new JSONObject(new String(raw, StandardCharsets.UTF_8));
            require(integer(manifest, "schemaVersion") == 1 && "seraph-android-update".equals(manifest.getString("kind")) &&
                    PACKAGE.equals(manifest.getString("package")), "update_manifest_boundary");
            JSONObject program = manifest.optJSONObject("program");
            if (program != null) {
                require(integer(program, "updateProtocol") == PROTOCOL && program.getString("profileId").matches("[a-z0-9][a-z0-9.-]{1,63}"),
                        "program_update_protocol");
                validateFingerprint(program.getJSONObject("fingerprint"));
            }
            byte[] rawSelection = null, selectionSignature = null; JSONObject selection = null;
            Set<String> expected = new HashSet<>(); expected.add("update.json"); expected.add("update.sig"); expected.add("signer.der");
            if (manifest.has("selectionSha256")) {
                rawSelection = zipBytes(archive, "selection.json", MAX_HEADER); selectionSignature = zipBytes(archive, "selection.sig", 1024);
                require(sha256(rawSelection).equals(manifest.getString("selectionSha256")), "resource_selection_digest");
                verifySignature(rawSelection, selectionSignature, certificate, signer); selection = parseSelection(rawSelection);
                expected.add("selection.json"); expected.add("selection.sig");
            }
            require(program != null || selection != null, "empty_update");
            JSONArray rows = manifest.getJSONArray("entries"); require(rows.length() > 0 && rows.length() <= 50000, "update_entry_count");
            List<Entry> entries = new ArrayList<>(); long total = 0; int apks = 0;
            for (int i = 0; i < rows.length(); i++) {
                Entry entry = new Entry(rows.getJSONObject(i)); require(expected.add(entry.path), "duplicate_update_entry");
                require(archive.getEntry(entry.path) != null && archive.getEntry(entry.path).getSize() == entry.bytes, "update_entry_size");
                if (entry.path.startsWith("apks/")) { apks++; require(program != null, "resource_update_has_apk"); }
                else require(selection != null, "program_update_has_unbound_resources");
                total += entry.bytes; require(total <= MAX_TOTAL, "update_total_size"); entries.add(entry);
            }
            if (program != null) require(apks > 0 && apks <= 64 && expected.contains("apks/base.apk"), "update_base_missing");
            if (selection != null) require(expected.contains("resources/catalog.bin") && expected.contains("resources/catalog.hash"), "update_catalog_pair_missing");
            Set<String> names = new HashSet<>(); Enumeration<? extends ZipEntry> all = archive.entries();
            while (all.hasMoreElements()) {
                ZipEntry entry = all.nextElement(); require(!entry.isDirectory() && names.add(entry.getName()) && expected.contains(entry.getName()), "unexpected_update_entry");
            }
            require(names.equals(expected), "update_entry_set");
            return new Bundle(manifest, selection, raw, rawSelection, selectionSignature, certificate, entries);
        }
    }
}
