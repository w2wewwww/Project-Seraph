package org.seraph.manager;

import android.content.Context;
import java.io.File;
import java.io.RandomAccessFile;
import java.nio.channels.FileLock;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Fingerprint changes preserve the existing instance, consumer, secret and account scope. */
final class SdkConfigs {
    static final class Lock implements AutoCloseable {
        final RandomAccessFile file; final FileLock lock;
        Lock(File directory) throws Exception {
            UpdateStorage.directory(directory); file = new RandomAccessFile(new File(directory, "sdk-config.lock"), "rw");
            android.system.Os.chmod(new File(directory, "sdk-config.lock").getAbsolutePath(), 0600); lock = file.getChannel().lock();
        }
        @Override public void close() throws Exception { lock.release(); file.close(); }
    }
    private SdkConfigs() {}
    static JSONObject currentProgram(Context context, UpdateRegistry registry) throws Exception {
        InstalledClient client = InstalledClient.read(context, registry, true);
        return client == null ? registry.description(registry.defaultId) : client.program;
    }
    static JSONObject common(String instance, String secret, JSONObject program) throws Exception {
        return new JSONObject().put("schemaVersion", 1).put("instanceId", instance).put("packageName", UpdateContract.PACKAGE)
                .put("serverUrl", "http://127.0.0.1:18767").put("consumerKey", "seraph-android-native").put("consumerSecret", secret)
                .put("clientFingerprint", UpdateRegistry.fingerprint(program));
    }
    static JSONObject client(JSONObject gateway) throws Exception {
        validateGateway(gateway); JSONObject client = new JSONObject();
        for (String field : new String[] {"schemaVersion", "instanceId", "packageName", "serverUrl", "consumerKey", "consumerSecret", "clientFingerprint"})
            client.put(field, gateway.get(field));
        return client.put("kind", "seraph-android-sdk-client").put("enabled", true);
    }
    static void validateGateway(JSONObject value) throws Exception {
        UpdateContract.require(UpdateContract.integer(value, "schemaVersion") == 1 && "seraph-android-sdk-gateway".equals(value.getString("kind")) &&
                UpdateContract.PACKAGE.equals(value.getString("packageName")) && "http://127.0.0.1:18767".equals(value.getString("serverUrl")) &&
                value.getString("instanceId").matches("[a-zA-Z0-9_-]{1,64}") && !value.getString("consumerKey").isEmpty() &&
                value.getString("consumerSecret").length() >= 32, "sdk_existing_gateway_boundary");
    }
    static File directory(Context context) throws java.io.IOException {
        // Android exposes the same app directory through /data/user/0 and
        // /data/data. Normalize the trusted app root before appending names;
        // UpdateStorage still rejects links within the private SDK directory.
        return new File(context.getFilesDir().getCanonicalFile(), "seraph-server/instance/private");
    }
    static boolean willChange(Context context, JSONObject program) throws Exception {
        File gateway = new File(directory(context), "sdk-gateway.json");
        if (!gateway.exists()) return false;
        try (Lock lock = new Lock(gateway.getParentFile())) {
            JSONObject value = UpdateStorage.json(gateway, 65536); validateGateway(value);
            return !UpdateContract.sameFingerprint(value.getJSONObject("clientFingerprint"), UpdateRegistry.fingerprint(program));
        }
    }
    static void bindInstanceMarker(File privateDirectory, JSONObject gateway, JSONObject program) throws Exception {
        File file = new File(privateDirectory.getParentFile(), "instance.json");
        if (!file.exists()) return; // The service prepares a missing marker before starting.
        JSONObject marker = UpdateStorage.json(file, 65536);
        UpdateContract.require(UpdateContract.integer(marker,"schemaVersion") == 1 && "seraph-android-test".equals(marker.getString("kind")) &&
                "prepared".equals(marker.getString("state")) && gateway.getString("instanceId").equals(marker.getString("instanceId")) &&
                "android-arm64".equals(marker.getString("target")), "sdk_existing_instance_marker_boundary");
        marker.put("clientFingerprint",UpdateRegistry.fingerprint(program)); UpdateStorage.writeJson(file,marker);
    }
    static File synchronize(Context context, JSONObject program) throws Exception {
        File gateway = new File(directory(context), "sdk-gateway.json");
        if (!gateway.exists()) return null; // First installation prepares its existing local instance when the service is started.
        try (Lock lock = new Lock(gateway.getParentFile())) {
            JSONObject value = UpdateStorage.json(gateway, 65536); validateGateway(value);
            value.put("clientFingerprint", UpdateRegistry.fingerprint(program)); value.put("enableMigration", true);
            bindInstanceMarker(gateway.getParentFile(),value,program);
            File client = new File(gateway.getParentFile(), "sdk-client.json");
            UpdateStorage.writeJson(client, client(value)); UpdateStorage.writeJson(gateway, value); return client;
        }
    }
}
