package org.seraph.offline.updates;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.zip.ZipFile;
import org.json.JSONObject;

/** Runs on Android app_process using the real platform JSON and crypto implementations. */
public final class UpdateContractTest {
    private static int checks;
    interface Work { void run() throws Exception; }
    private static void yes(boolean value) throws Exception { UpdateContract.require(value, "fixture_assertion"); checks++; }
    private static void rejects(String reason, Work work) throws Exception {
        try { work.run(); throw new AssertionError("accepted:" + reason); }
        catch (java.io.IOException expected) {
            // Android rejects duplicate ZIP names when opening the archive, before enumeration.
            if (reason.equals("unexpected_update_entry") && expected instanceof java.util.zip.ZipException &&
                    expected.getMessage().contains("Duplicate entry")) { checks++; return; }
            if (!expected.getMessage().contains(reason)) throw new AssertionError("expected:" + reason + ",actual:" + expected.getMessage());
            checks++;
        }
    }
    private static byte[] read(File file) throws Exception { try (FileInputStream input = new FileInputStream(file)) { return UpdateContract.read(input, 1024 * 1024); } }
    public static void main(String[] args) throws Exception {
        File root = new File(args[0]); String signer = args[1];
        UpdateContract.Bundle good = UpdateContract.inspect(new File(root, "good.zip"), signer);
        yes(good.hasResources() && !good.hasProgram() && good.entries.size() == 2);
        yes(good.selection.getString("resourceVersion").equals("6.13.10") &&
                good.selection.getJSONObject("programFingerprint").getString("versionName").equals("6.13.0"));
        UpdateContract.Bundle independent = UpdateContract.inspect(new File(root, "no-provenance.zip"), signer);
        yes(independent.hasResources() && !independent.hasProgram() && !independent.selection.has("programProfileId") &&
                !independent.selection.has("programFingerprint") && independent.selection.getString("resourceVersion").equals("old.catalog+1"));
        UpdateContract.Bundle combined = UpdateContract.inspect(new File(root, "cross-program.zip"), signer);
        yes(combined.hasResources() && combined.hasProgram());
        yes(!UpdateContract.sameFingerprint(combined.manifest.getJSONObject("program").getJSONObject("fingerprint"),
                                           combined.selection.getJSONObject("programFingerprint")));
        try (ZipFile archive = new ZipFile(new File(root, "good.zip"))) {
            for (UpdateContract.Entry entry : good.entries) try (java.io.InputStream input = archive.getInputStream(archive.getEntry(entry.path))) {
                UpdateContract.copyVerified(input, new java.io.OutputStream() { @Override public void write(int value) {} @Override public void write(byte[] value, int start, int count) {} }, entry);
                checks++;
            }
        }
        rejects("update_signature_rejected", () -> UpdateContract.inspect(new File(root, "manifest-tamper.zip"), signer));
        rejects("update_signer_rejected", () -> UpdateContract.inspect(new File(root, "cert-tamper.zip"), signer));
        rejects("unexpected_update_entry", () -> UpdateContract.inspect(new File(root, "extra-entry.zip"), signer));
        rejects("unexpected_update_entry", () -> UpdateContract.inspect(new File(root, "duplicate-entry.zip"), signer));
        rejects("update_entry_boundary", () -> UpdateContract.inspect(new File(root, "state-path.zip"), signer));
        rejects("resource_selection_boundary", () -> UpdateContract.inspect(new File(root, "invalid-selection.zip"), signer));
        UpdateContract.Bundle damaged = UpdateContract.inspect(new File(root, "payload-tamper.zip"), signer);
        try (ZipFile archive = new ZipFile(new File(root, "payload-tamper.zip"))) {
            UpdateContract.Entry entry = damaged.entries.get(0);
            rejects("update_payload_hash_mismatch", () -> {
                try (java.io.InputStream input = archive.getInputStream(archive.getEntry(entry.path))) {
                    UpdateContract.copyVerified(input, new ByteArrayOutputStream(), entry);
                }
            });
        }
        byte[] payload = {1, 2, 3, 4};
        UpdateContract.Entry entry = new UpdateContract.Entry(new JSONObject().put("path", "resources/catalog.bin").put("bytes", 4).put("sha256", UpdateContract.sha256(payload)));
        rejects("update_payload_hash_mismatch", () -> UpdateContract.copyVerified(new ByteArrayInputStream(new byte[] {1, 2, 3}), new ByteArrayOutputStream(), entry));
        rejects("update_extract_size", () -> UpdateContract.copyVerified(new ByteArrayInputStream(new byte[] {1, 2, 3, 4, 5}), new ByteArrayOutputStream(), entry));
        rejects("update_payload_hash_mismatch", () -> UpdateContract.copyVerified(new ByteArrayInputStream(new byte[] {1, 2, 3, 5}), new ByteArrayOutputStream(), entry));
        yes(UpdateContract.version("6.13.10") && UpdateContract.version("2027.1-beta+2") && UpdateContract.version("6.013.10"));
        yes(!UpdateContract.version("../client") && !UpdateContract.version("v/new") && !UpdateContract.version(""));
        for (String name : new String[] {"../base.apk", "apks/../base.apk", "resources/cache/DeltaComm/a.db", "resources/cache/UnityCache/Shared/__info", "resources/cache/Sound/" + new String(new char[32]).replace('\0', 'a')})
            yes(!UpdateContract.allowedPath(name));
        for (String name : new String[] {"base", "android_assetpack", "config.arm64_v8a", "gpdeku", "gpdeku.config.arm64_v8a"}) {
            ManifestIdentity identity = ManifestIdentity.read(read(new File(root, "manifest-" + name + ".bin")));
            identity.requireClone(4712); checks++;
            if (name.equals("gpdeku.config.arm64_v8a")) yes(identity.dependencies.contains("gpdeku"));
        }
        rejects("update_provider_isolation", () -> ManifestIdentity.read(read(new File(root, "provider-official.bin"))).requireClone(4712));
        rejects("manifest_shared_uid_forbidden", () -> ManifestIdentity.read(read(new File(root, "shared-uid.bin"))));
        rejects("manifest_authority_missing", () -> ManifestIdentity.read(read(new File(root, "wrong-namespace.bin"))));
        rejects("manifest_string_offset", () -> ManifestIdentity.read(read(new File(root, "pool-escape.bin"))));
        System.out.println(new JSONObject().put("passed", true).put("checks", checks).put("scope", "real signatures, streaming payload hashes, path/version boundaries and five-split AXML isolation").toString());
    }
}
