package org.seraph.manager;

import android.content.Context;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.os.Build;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Packaged program descriptions and the existing signing identity; no version allowlist. */
final class UpdateRegistry {
    final String signer, defaultId;
    private final Map<String, JSONObject> programs = new HashMap<>();
    UpdateRegistry(Context context) throws Exception {
        JSONObject value;
        try (InputStream input = context.getAssets().open("client-programs.json")) {
            value = new JSONObject(new String(UpdateContract.read(input, 65536), StandardCharsets.UTF_8));
        }
        UpdateContract.require(UpdateContract.integer(value, "schemaVersion") == 1 &&
                UpdateContract.PACKAGE.equals(value.getString("package")), "program_registry_invalid");
        signer = value.getString("signerSha256"); defaultId = value.getString("defaultProgramId");
        UpdateContract.require(UpdateContract.hex(signer, 64) && signer.equals(signer(context.getPackageManager(), context.getPackageName())),
                "manager_update_identity_mismatch");
        JSONArray rows = value.getJSONArray("programs");
        for (int i = 0; i < rows.length(); i++) {
            JSONObject row = rows.getJSONObject(i); String id = row.getString("id");
            UpdateContract.require(id.matches("[a-z0-9][a-z0-9.-]{1,63}") && !programs.containsKey(id) &&
                    UpdateContract.version(row.getString("builtinResourceVersion")) &&
                    UpdateContract.hex(row.getString("builtinCatalogId"), 40), "program_registry_boundary");
            UpdateContract.validateFingerprint(fingerprint(row)); programs.put(id, row);
        }
        description(defaultId);
    }
    JSONObject description(String id) throws Exception {
        JSONObject result = programs.get(id);
        UpdateContract.require(result != null, "program_description_missing:" + id);
        return result;
    }
    static JSONObject fingerprint(JSONObject row) throws Exception {
        JSONObject result = new JSONObject();
        for (String field : UpdateContract.FINGERPRINT) result.put(field, row.get(field));
        return result;
    }
    void bound(String id, JSONObject value) throws Exception {
        UpdateContract.require(id.matches("[a-z0-9][a-z0-9.-]{1,63}"), "program_description_id");
        UpdateContract.validateFingerprint(value);
    }
    static JSONObject describe(String id, JSONObject value) throws Exception {
        UpdateContract.require(id.matches("[a-z0-9][a-z0-9.-]{1,63}"), "program_description_id");
        UpdateContract.validateFingerprint(value);
        return new JSONObject(value.toString()).put("id", id);
    }
    @SuppressWarnings("deprecation")
    static String signer(PackageManager manager, String packageName) throws Exception {
        return signer(manager.getPackageInfo(packageName, Build.VERSION.SDK_INT >= 28 ?
                PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES));
    }
    @SuppressWarnings("deprecation")
    static String signer(PackageInfo info) throws Exception {
        Signature[] signatures = Build.VERSION.SDK_INT >= 28 ?
                (info.signingInfo == null ? null : info.signingInfo.getApkContentsSigners()) : info.signatures;
        UpdateContract.require(signatures != null && signatures.length == 1, "update_single_apk_signer_required");
        return UpdateContract.sha256(signatures[0].toByteArray());
    }
    @SuppressWarnings("deprecation")
    static long code(PackageInfo info) { return Build.VERSION.SDK_INT >= 28 ? info.getLongVersionCode() : info.versionCode; }
}
