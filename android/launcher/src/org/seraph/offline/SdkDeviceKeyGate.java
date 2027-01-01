package org.seraph.offline;

import android.content.Context;
import java.util.zip.ZipFile;
import java.util.zip.ZipEntry;
import org.json.JSONObject;
import org.seraph.offline.updates.SdkDex;
import org.seraph.offline.updates.UpdateContract;

/** Optional semantic SDK key check on this clone's DEX, independent of release identifiers. */
final class SdkDeviceKeyGate {
    private SdkDeviceKeyGate() {}
    static void verify(Context context, JSONObject profile) throws Exception {
        if (profile.optInt("sdkDeviceKeyBits", 0) == 0) return;
        UpdateContract.require("com.heavenburnsred.seraph".equals(context.getPackageName()) && profile.optBoolean("sdkMode"), "sdk_device_key_profile_rejected");
        try (ZipFile archive = new ZipFile(context.getApplicationInfo().sourceDir)) {
            java.util.Enumeration<? extends ZipEntry> entries = archive.entries(); int found = 0;
            while (entries.hasMoreElements()) {
                ZipEntry entry = entries.nextElement(); if (!entry.getName().matches("classes(?:[0-9]+)?\\.dex")) continue;
                byte[] bytes; try (java.io.InputStream input = archive.getInputStream(entry)) { bytes = UpdateContract.read(input, 64 * 1024 * 1024); }
                try { SdkDex.verifyKey(bytes); found++; } catch (java.io.IOException absent) {
                    if (!absent.getMessage().contains("sdk_rsa_generator_pattern_missing")) throw absent;
                }
            }
            UpdateContract.require(found == 1, "sdk_device_key_generator_missing_or_ambiguous");
        }
    }
}
