package org.seraph.manager;

import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.os.SystemClock;
import java.io.File;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.UUID;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** A current command acknowledgement plus independent, bounded live HTTP checks. */
final class ServiceCommands implements MasterSync.Lifecycle {
    private final Context context;
    ServiceCommands(Context context) { this.context = context; }
    static boolean completed(JSONObject status,String id,String action,boolean acknowledged) throws Exception {
        if(!id.equals(status.optString("commandId"))) {
            if(acknowledged)throw new java.io.IOException("native_command_superseded");
            return false;
        }
        UpdateContract.require(status.optInt("schemaVersion")==2&&action.equals(status.optString("action")),"native_command_identity");
        String state=status.optString("state");
        if("failed".equals(state)||"interrupted".equals(state)||"reboot-required".equals(state))throw new java.io.IOException("native_command_"+state+":"+status.optString("error"));
        return action.equals("start")&&state.equals("ready")||action.equals("stop")&&state.equals("stopped")||action.equals("prepare")&&state.equals("prepared");
    }
    @Override public JSONObject execute(String action) throws Exception {
        String id = UUID.randomUUID().toString();
        String expectedAction = NativeServerService.ACTION_START.equals(action) ? "start" :
                NativeServerService.ACTION_STOP.equals(action) ? "stop" : "prepare";
        Intent intent = new Intent(context, NativeServerService.class).setAction(action).putExtra(NativeServerService.EXTRA_COMMAND_ID, id);
        long deadline = SystemClock.elapsedRealtime() + 300000L;
        if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(intent); else context.startService(intent);
        File file = new File(context.getFilesDir(), "seraph-server/run/manager-status.json"); boolean acknowledged = false;
        while (SystemClock.elapsedRealtime() < deadline) {
            if (Thread.currentThread().isInterrupted()) throw new InterruptedException("native_command_interrupted");
            if (file.isFile()) {
                JSONObject status = UpdateStorage.json(file, 65536);
                if(completed(status,id,expectedAction,acknowledged))return status;
                if (id.equals(status.optString("commandId"))) {
                    acknowledged = true;
                }
            }
            Thread.sleep(500L);
        }
        throw new java.io.IOException("native_command_timeout:" + expectedAction);
    }
    private JSONObject probe(String address, String expectedVersion, String expectedSource, JSONObject master) throws Exception {
        HttpURLConnection connection = (HttpURLConnection) new URL(address).openConnection();
        connection.setConnectTimeout(1500); connection.setReadTimeout(1500); connection.setInstanceFollowRedirects(false);
        connection.setUseCaches(false); connection.setRequestProperty("Cache-Control", "no-cache");
        try {
            int code = connection.getResponseCode(); UpdateContract.require(code == 200, "service_http_status:" + code);
            byte[] raw; try (java.io.InputStream input = connection.getInputStream()) { raw = UpdateContract.read(input, 4096); }
            String text = new String(raw, StandardCharsets.UTF_8).trim();
            if (address.contains(":18443/")) {
                UpdateContract.require("ok".equals(text) && expectedVersion.equals(connection.getHeaderField("X-Lilypad-Version")) &&
                        expectedSource.equals(connection.getHeaderField("X-Lilypad-Source")), "service_http_backend_identity");
                if (master != null) UpdateContract.require(master.getString("masterSha256").equals(connection.getHeaderField("X-Lilypad-Master-SHA256")) &&
                        Integer.toString(master.getInt("jsonTableCount")).equals(connection.getHeaderField("X-Lilypad-Master-Files")), "service_http_loaded_master_identity");
            } else {
                JSONObject body = new JSONObject(text);
                UpdateContract.require(body.optInt("schemaVersion") == 1 && body.optBoolean("ok") && body.optBoolean("bridgeReady") && body.optBoolean("lilypadReady"), "service_http_sdk_health");
            }
            return new JSONObject().put("url", address).put("status", code).put("checkedAt", System.currentTimeMillis());
        } finally { connection.disconnect(); }
    }
    @Override public JSONObject healthy(JSONObject master) throws Exception {
        JSONObject backend;
        try (java.io.InputStream input = context.getAssets().open("backend-build.json")) {
            backend = new JSONObject(new String(UpdateContract.read(input, 65536), StandardCharsets.UTF_8));
        }
        String version = backend.getString("version"), source = backend.getJSONObject("sharedBackend").getString("fingerprint");
        long deadline = SystemClock.elapsedRealtime() + 90000L; Exception last = null; int consecutive = 0; JSONObject result = null;
        while (SystemClock.elapsedRealtime() < deadline) {
            try {
                org.json.JSONArray probes = new org.json.JSONArray();
                probes.put(probe("http://127.0.0.1:18443/healthz", version, source, master));
                probes.put(probe("http://127.0.0.1:18443/readyz", version, source, master));
                probes.put(probe("http://127.0.0.1:18767/api/health", version, source, master));
                result = new JSONObject().put("schemaVersion", 1).put("ok", true).put("version", version).put("sourceFingerprint", source)
                        .put("probes", probes).put("checkedAt", System.currentTimeMillis());
                if (++consecutive >= 2) return result;
            } catch (Exception error) { last = error; consecutive = 0; }
            Thread.sleep(750L);
        }
        throw new java.io.IOException("service_health_timeout:" + (last == null ? "unconfirmed" : last.getMessage()));
    }
}
