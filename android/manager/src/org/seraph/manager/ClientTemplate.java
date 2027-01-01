package org.seraph.manager;

import android.content.Context;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.seraph.offline.updates.BinaryPatch;
import org.seraph.offline.updates.UpdateContract;

/** Manager-signed launcher/native payloads shared by every structurally compatible client. */
final class ClientTemplate {
    final String identity;
    final JSONObject profile;
    private final Map<String, byte[]> payloads = new HashMap<>();
    ClientTemplate(Context context) throws Exception {
        byte[] raw = asset(context, "index.json", 16384);
        JSONObject index = new JSONObject(new String(raw, StandardCharsets.UTF_8)); identity = UpdateContract.sha256(raw);
        JSONObject build = new JSONObject(new String(read(context, "update-build.json", 16384), StandardCharsets.UTF_8));
        UpdateContract.require(identity.equals(build.getString("clientTemplateSha256")) && UpdateContract.integer(index, "schemaVersion") == 1 &&
                "seraph-client-template".equals(index.getString("kind")), "client_template_identity");
        JSONArray entries = index.getJSONArray("entries");
        for (int i = 0; i < entries.length(); i++) {
            JSONObject row = entries.getJSONObject(i); String path = row.getString("path"); long bytes = UpdateContract.integer(row, "bytes");
            UpdateContract.require(path.matches("(?:profile\\.json|launcher\\.dex|THIRD_PARTY_NOTICES\\.md|lib(?:seraph_bootstrap|shadowhook|shadowhook_nothing)\\.so)") &&
                    bytes > 0 && bytes <= BinaryPatch.MAX_BYTES && !payloads.containsKey(path), "client_template_entry_boundary");
            byte[] value = asset(context, path, (int) bytes);
            UpdateContract.require(value.length == bytes && UpdateContract.sha256(value).equals(row.getString("sha256")), "client_template_payload_hash"); payloads.put(path, value);
        }
        UpdateContract.require(payloads.size() == 6, "client_template_complete_payloads");
        for (String path : new String[]{"profile.json", "launcher.dex", "THIRD_PARTY_NOTICES.md", "libseraph_bootstrap.so", "libshadowhook.so", "libshadowhook_nothing.so"})
            UpdateContract.require(payloads.containsKey(path), "client_template_missing_payload");
        profile = new JSONObject(new String(payloads.get("profile.json"), StandardCharsets.UTF_8));
        UpdateContract.require(UpdateContract.PACKAGE.equals(profile.getString("package")) && profile.getBoolean("sdkMode") &&
                profile.getBoolean("networkEnabled") && profile.getBoolean("redirectEnabled") && profile.getBoolean("officialCdnEnabled"), "client_template_mode");
    }
    byte[] payload(String path) throws Exception { UpdateContract.require(payloads.containsKey(path), "client_template_payload_missing"); return payloads.get(path); }
    private static byte[] read(Context context, String path, int maximum) throws Exception {
        try (InputStream input = context.getAssets().open(path)) { return UpdateContract.read(input, maximum); }
    }
    private static byte[] asset(Context context, String path, int maximum) throws Exception { return read(context, "client-template/" + path, maximum); }
}
