package org.seraph.manager.tests;

import android.app.Activity;
import android.app.Instrumentation;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;
import android.os.SystemClock;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.lang.reflect.Constructor;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import org.json.JSONObject;

/** Separate same-signer test APK; invokes the production controller in its actual UID. */
public final class UpdateInstrumentation extends Instrumentation {
    private Bundle arguments;
    private Context context;
    private Object controller;
    private Class<?> type;
    @Override public void onCreate(Bundle args) { arguments = args; start(); }
    private Object call(String method, Class<?>[] signature, Object... args) throws Exception {
        Method target = type.getDeclaredMethod(method, signature); target.setAccessible(true);
        try { return target.invoke(controller, args); }
        catch (InvocationTargetException error) {
            Throwable cause = error.getCause(); if (cause instanceof Exception) throw (Exception) cause; throw error;
        }
    }
    private Object call(String method) throws Exception { return call(method, new Class<?>[0]); }
    private Object invoke(Object target, Class<?> owner, String method, Class<?>[] signature, Object... args) throws Exception {
        Method found = owner.getDeclaredMethod(method, signature); found.setAccessible(true);
        try { return found.invoke(target, args); }
        catch (InvocationTargetException error) {
            Throwable cause = error.getCause(); if (cause instanceof Exception) throw (Exception)cause; throw error;
        }
    }
    private Object field(String name) throws Exception {
        java.lang.reflect.Field found = type.getDeclaredField(name); found.setAccessible(true); return found.get(controller);
    }
    private File storageRoot() throws Exception {
        Object storage = field("storage"); java.lang.reflect.Field found = storage.getClass().getDeclaredField("root");
        found.setAccessible(true); return (File)found.get(storage);
    }
    private String root(String script) throws Exception {
        Class<?> owner = Class.forName("org.seraph.manager.RootResourceBroker", true, context.getClassLoader());
        Constructor<?> constructor = owner.getDeclaredConstructor(Context.class); constructor.setAccessible(true);
        return (String)invoke(constructor.newInstance(context), owner, "root", new Class<?>[]{String.class,long.class}, script, 20000L);
    }
    private static void require(boolean value, String code) { if (!value) throw new AssertionError(code); }
    private static String hash(byte[] bytes) throws Exception {
        StringBuilder output = new StringBuilder(); for (byte value : MessageDigest.getInstance("SHA-256").digest(bytes)) output.append(String.format("%02x", value & 255));
        return output.toString();
    }
    private File testFile(String name) { return new File(context.getCacheDir(), "seraph-update-tests/" + name); }
    private static JSONObject read(File file) throws Exception {
        try (FileInputStream input = new FileInputStream(file)) { byte[] bytes = new byte[(int)file.length()]; int total = 0, n;
            while (total < bytes.length && (n = input.read(bytes, total, bytes.length - total)) > 0) total += n;
            return new JSONObject(new String(bytes, 0, total, StandardCharsets.UTF_8)); }
    }
    private String credentials() throws Exception {
        Class<?> rootType = Class.forName("org.seraph.manager.RootResourceBroker", true, context.getClassLoader());
        Constructor<?> constructor = rootType.getDeclaredConstructor(Context.class); constructor.setAccessible(true);
        Object root = constructor.newInstance(context); Method method = rootType.getDeclaredMethod("root", String.class, long.class); method.setAccessible(true);
        String value = (String)method.invoke(root, "set -eu\ncat /data/user/0/com.heavenburnsred.seraph/files/seraph-sdk-client.json\n", 20000L);
        JSONObject data = new JSONObject(value); StringBuilder fields = new StringBuilder();
        for (String key : new String[] {"instanceId", "serverUrl", "consumerKey", "consumerSecret"}) fields.append(data.getString(key)).append('\n');
        return hash(fields.toString().getBytes(StandardCharsets.UTF_8));
    }
    @Override public void onStart() {
        Bundle result = new Bundle(); JSONObject output = new JSONObject();
        try {
            context = getTargetContext(); type = Class.forName("org.seraph.manager.UpdateController", true, context.getClassLoader());
            Constructor<?> constructor = type.getDeclaredConstructor(Context.class); constructor.setAccessible(true); controller = constructor.newInstance(context);
            context.startActivity(new Intent().setClassName(context.getPackageName(), "org.seraph.manager.UpdateActivity").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            SystemClock.sleep(750L); String mode = arguments.getString("mode", "check");
            output.put("mode", mode);
            if (mode.equals("signing-status") || mode.equals("import-signing") || mode.equals("signing-apk")) {
                Class<?> signingType = Class.forName("org.seraph.manager.ClientSigningKey", true, context.getClassLoader());
                Constructor<?> signingConstructor = signingType.getDeclaredConstructor(Context.class); signingConstructor.setAccessible(true);
                Object signing = signingConstructor.newInstance(context);
                if (mode.equals("import-signing")) {
                    File source = testFile("client-signing-setup.p12"), password = testFile("client-signing-setup-password.txt");
                    byte[] keyBytes = null; char[] secret = null;
                    try {
                        for (File file : new File[]{source,password}) {
                            android.system.StructStat state = android.system.Os.lstat(file.getPath());
                            require(android.system.OsConstants.S_ISREG(state.st_mode) && state.st_uid == android.os.Process.myUid() &&
                                    state.st_nlink == 1 && (state.st_mode & 0777) == 0600 && state.st_size > 0 && state.st_size <= 65536,
                                    "signing_private_setup_boundary");
                        }
                        keyBytes = java.nio.file.Files.readAllBytes(source.toPath());
                        byte[] passwordBytes = java.nio.file.Files.readAllBytes(password.toPath());
                        try { secret = new String(passwordBytes, StandardCharsets.UTF_8).trim().toCharArray(); }
                        finally { java.util.Arrays.fill(passwordBytes, (byte)0); }
                        Method method = signingType.getDeclaredMethod("importPkcs12", byte[].class, char[].class); method.setAccessible(true); method.invoke(signing,keyBytes,secret);
                    } finally {
                        if (keyBytes != null) java.util.Arrays.fill(keyBytes,(byte)0); if (secret != null) java.util.Arrays.fill(secret,'\0');
                        require(!source.exists() || source.delete(), "signing_key_input_cleanup"); require(!password.exists() || password.delete(), "signing_password_input_cleanup");
                    }
                } else if (mode.equals("signing-apk")) {
                    File target = testFile("client-signing-fixture-signed.apk"); require(!target.exists() || target.delete(), "signing_fixture_cleanup");
                    Method method = signingType.getDeclaredMethod("signApk", File.class, File.class); method.setAccessible(true);
                    method.invoke(signing,testFile("client-signing-fixture-unsigned.apk"),target);
                    output.put("apkSha256", hash(java.nio.file.Files.readAllBytes(target.toPath()))).put("apk", target.getPath());
                }
                Method ready = signingType.getDeclaredMethod("ready"); ready.setAccessible(true); output.put("keystoreReady",ready.invoke(signing));
            } else if (mode.equals("adapter-current")) {
                Object registry = field("registry");
                Class<?> clientType = Class.forName("org.seraph.manager.InstalledClient",true,context.getClassLoader());
                Object client = invoke(null,clientType,"read",new Class<?>[]{Context.class,registry.getClass(),boolean.class},context,registry,true);
                require(client != null,"installed_client_required");
                java.lang.reflect.Field programField = clientType.getDeclaredField("program"); programField.setAccessible(true);
                JSONObject program = (JSONObject)programField.get(client);
                Class<?> syncType = Class.forName("org.seraph.manager.LocalClientSync",true,context.getClassLoader());
                Constructor<?> syncConstructor = syncType.getDeclaredConstructor(Context.class,registry.getClass()); syncConstructor.setAccessible(true);
                Object sync = syncConstructor.newInstance(context,registry);
                boolean current = (Boolean)invoke(sync,syncType,"matchesInstalled",new Class<?>[]{clientType,JSONObject.class},client,program);
                require(current == Boolean.parseBoolean(arguments.getString("expected","true")),"installed_adapter_revision_detection");
                output.put("current",current);
                if (current) {
                    JSONObject adapter = (JSONObject)invoke(sync,syncType,"adapter",new Class<?>[]{JSONObject.class},program);
                    JSONObject altered = new JSONObject(adapter.toString()); boolean changed = false;
                    org.json.JSONArray plans = altered.getJSONArray("sources");
                    for (int i = 0; i < plans.length(); i++) {
                        org.json.JSONArray additions = plans.getJSONObject(i).getJSONArray("additions");
                        for (int j = 0; j < additions.length(); j++) if (additions.getJSONObject(j).getString("entry").equals("lib/arm64-v8a/libseraph_bootstrap.so")) {
                            additions.getJSONObject(j).put("sha256","0000000000000000000000000000000000000000000000000000000000000000"); changed = true;
                        }
                    }
                    require(changed && !(Boolean)invoke(client,clientType,"matchesAdapter",new Class<?>[]{JSONObject.class},altered),"changed_native_adapter_accepted");
                    altered = new JSONObject(adapter.toString()); altered.getJSONArray("sources").remove(0);
                    require(!(Boolean)invoke(client,clientType,"matchesAdapter",new Class<?>[]{JSONObject.class},altered),"incomplete_adapter_set_accepted");
                    output.put("changedNativeRejected",true).put("incompleteSetRejected",true);
                }
            } else if (mode.equals("prepare-local")) {
                output.put("prepared",call("prepareOfficial")).put("state",call("status"));
            } else if (mode.equals("local-state")) {
                output.put("state",call("status")).put("pending",call("pending"));
            } else if (mode.equals("stage-root-open")) {
                require(call("pending") == null, "existing_pending_test_refused");
                JSONObject prepared = (JSONObject)call("prepared"); require(prepared != null, "prepared_client_required");
                File stage = new File(storageRoot(), prepared.getString("stage"));
                Class<?> bundleType = Class.forName("org.seraph.offline.updates.UpdateContract$Bundle", true, context.getClassLoader());
                Object bundle = call("load", new Class<?>[]{File.class,String.class}, stage, prepared.getString("bundleId"));
                Class<?> installerType = Class.forName("org.seraph.manager.RootClientInstaller", true, context.getClassLoader());
                Constructor<?> installerConstructor = installerType.getDeclaredConstructor(Context.class); installerConstructor.setAccessible(true);
                Object installer = installerConstructor.newInstance(context);
                int id = (Integer)invoke(installer,installerType,"create",new Class<?>[]{bundleType},bundle);
                output.put("sessionId",id);
                JSONObject pending = new JSONObject().put("schemaVersion",1).put("stage",stage.getName()).put("bundleId",prepared.getString("bundleId"))
                        .put("state","root-installing").put("installer","root").put("sessionId",id).put("restartService",false);
                Class<?> storageType = Class.forName("org.seraph.manager.UpdateStorage",true,context.getClassLoader());
                invoke(null,storageType,"writeJson",new Class<?>[]{File.class,JSONObject.class},new File(storageRoot(),"pending.json"),pending);
                require((Boolean)invoke(installer,installerType,"active",new Class<?>[]{int.class},id),"open_session_not_active");
                require(!(Boolean)invoke(installer,installerType,"sealed",new Class<?>[]{int.class},id),"open_session_misread_as_sealed");
                Object registry = field("registry"), files = field("files");
                Class<?> clientType = Class.forName("org.seraph.manager.InstalledClient",true,context.getClassLoader());
                Object client = invoke(null,clientType,"read",new Class<?>[]{Context.class,registry.getClass(),boolean.class},context,registry,true);
                require(client != null,"installed_client_required");
                invoke(files,files.getClass(),"beginClientInstall",new Class<?>[]{clientType,File.class,bundleType},client,stage,bundle);
                String readMarker = "set -eu\ncat /data/user/0/com.heavenburnsred.seraph/files/SeraphUpdates/updating.json\n";
                String marker = root(readMarker); JSONObject value = new JSONObject(marker);
                require(value.getString("state").equals("client-installing") && value.getString("bundleId").equals(prepared.getString("bundleId")),"persistent_marker_binding");
                File sdk = testFile("marker-sdk-replay.json"); sdk.getParentFile().mkdirs();
                try {
                    String config = root("set -eu\ncat /data/user/0/com.heavenburnsred.seraph/files/seraph-sdk-client.json\n");
                    try (FileOutputStream stream = new FileOutputStream(sdk)) { stream.write((config + "\n").getBytes(StandardCharsets.UTF_8)); stream.getFD().sync(); }
                    android.system.Os.chmod(sdk.getPath(),0600);
                    invoke(files,files.getClass(),"publishSdk",new Class<?>[]{clientType,File.class},client,sdk);
                    require(root(readMarker).equals(marker),"sdk_transaction_removed_client_marker");
                } finally { require(!sdk.exists() || sdk.delete(),"marker_sdk_fixture_cleanup"); }
                output.put("sessionId",id).put("active",true).put("sealed",false).put("markerPreservedAcrossSdkTransaction",true);
            } else if (mode.equals("reject-cancel-installed")) {
                JSONObject pending = (JSONObject)call("pending"); require(pending != null,"pending_required");
                try { call("cancelInstall"); throw new AssertionError("cancel_accepted_after_target_install"); }
                catch (java.io.IOException expected) { require(expected.getMessage().equals("installed_client_must_finalize"),"unexpected_cancel_failure"); }
                require(((JSONObject)call("pending")).getString("bundleId").equals(pending.getString("bundleId")),"cancel_removed_pending");
                output.put("cancelRejected",true).put("pendingPreserved",true);
            } else if (mode.equals("session")) {
                JSONObject pending = (JSONObject)call("pending");
                android.content.pm.PackageInstaller.SessionInfo info = context.getPackageManager().getPackageInstaller().getSessionInfo(pending.getInt("sessionId"));
                output.put("sessionId", info.getSessionId()).put("packageName", info.getAppPackageName()).put("sealed", info.isSealed())
                        .put("installer", info.getInstallerPackageName()).put("progress", info.getProgress()).put("label", info.getAppLabel());
                try {
                    java.lang.reflect.Field base = info.getClass().getDeclaredField("resolvedBaseCodePath"); base.setAccessible(true);
                    output.put("baseCodePath", base.get(info));
                } catch (ReflectiveOperationException unavailable) { output.put("baseCodePathDiagnostic", unavailable.toString()); }
                Intent intent = Intent.parseUri(pending.getString("confirmation"), 0);
                output.put("confirmationSession", intent.getIntExtra(android.content.pm.PackageInstaller.EXTRA_SESSION_ID, -1))
                        .put("confirmationAction", intent.getAction());
            } else if (mode.equals("storage")) {
                java.lang.reflect.Field storageField = type.getDeclaredField("storage"); storageField.setAccessible(true);
                Object storage = storageField.get(controller); java.lang.reflect.Field rootField = storage.getClass().getDeclaredField("root"); rootField.setAccessible(true);
                File root = (File)rootField.get(storage); JSONObject prepared = (JSONObject)call("prepared");
                File stage = new File(root, prepared.getString("stage")); android.system.StructStat state = android.system.Os.lstat(stage.getPath());
                output.put("root", root.getPath()).put("rootCanonical", root.getCanonicalPath())
                        .put("stage", stage.getPath()).put("stageCanonical", stage.getCanonicalPath())
                        .put("directory", android.system.OsConstants.S_ISDIR(state.st_mode)).put("owner", state.st_uid).put("uid", android.os.Process.myUid());
            } else if (mode.equals("snapshot")) {
                String digest = credentials(); File file = testFile("credentials-before.json"); file.getParentFile().mkdirs();
                try (FileOutputStream stream = new FileOutputStream(file)) { stream.write(new JSONObject().put("sha256", digest).toString().getBytes(StandardCharsets.UTF_8)); }
                android.system.Os.chmod(file.getPath(), 0600); output.put("credentialsSnapshotCreated", true);
            } else if (mode.equals("credentials")) {
                require(read(testFile("credentials-before.json")).getString("sha256").equals(credentials()), "sdk_credentials_changed");
                output.put("credentialsUnchanged", true);
            } else if (mode.equals("import")) {
                String name = arguments.getString("file"); require(name.matches("[A-Za-z0-9_.-]+\\.zip"), "test_input_name");
                output.put("description", call("importBundle", new Class<?>[] {Uri.class}, Uri.fromFile(testFile(name))));
            } else if (mode.equals("apply") || mode.equals("prepare") || mode.equals("apply-root")) {
                output.put("message", call(mode.equals("apply-root") ? "applyRoot" : "apply"));
                JSONObject pending = (JSONObject)call("pending"); output.put("pending", pending);
                if (!mode.equals("prepare") && pending != null && pending.optString("state").equals("finalizing")) {
                    Class<?> service = Class.forName("org.seraph.manager.UpdateFinalizeService", true, context.getClassLoader());
                    Method enqueue = service.getDeclaredMethod("enqueue", Context.class); enqueue.setAccessible(true); enqueue.invoke(null, context);
                }
                // Let the real receiver persist the system confirmation before this test process exits.
                for (int i = 0; pending != null && pending.optString("state").equals("installing") && i < 16; i++) {
                    SystemClock.sleep(250L); pending = (JSONObject)call("pending");
                }
                output.put("pending", pending);
            } else if (mode.equals("resume")) {
                output.put("message", call("resume")); require(call("pending") == null, "pending_not_finalized");
            } else if (mode.equals("lost-root-result") || mode.equals("lost-system-callback")) {
                require(call("pending") == null, "existing_pending_test_refused");
                JSONObject prepared = (JSONObject)call("prepared"); int session = Integer.parseInt(arguments.getString("session"));
                require(session > 0 && prepared.getString("description").startsWith("客户端 "), "lost_result_client_test_input");
                JSONObject pending = new JSONObject().put("schemaVersion", 1).put("stage", prepared.getString("stage"))
                        .put("bundleId", prepared.getString("bundleId")).put("state", mode.equals("lost-root-result") ? "root-installing" : "installing")
                        .put("sessionId", session).put("restartService", false);
                if (mode.equals("lost-root-result")) pending.put("installer", "root");
                File file = new File(context.getFilesDir(), "client-updates/pending.json");
                try (FileOutputStream stream = new FileOutputStream(file)) { stream.write((pending.toString() + "\n").getBytes(StandardCharsets.UTF_8)); stream.getFD().sync(); }
                android.system.Os.chmod(file.getPath(), 0600); output.put("message", call("resume"));
                require(call("pending") == null, "lost_result_pending_not_finalized");
            } else if (mode.equals("replay-commit")) {
                JSONObject prepared = (JSONObject)call("prepared");
                JSONObject pending = new JSONObject().put("schemaVersion", 1).put("stage", prepared.getString("stage"))
                        .put("bundleId", prepared.getString("bundleId")).put("state", "finalizing").put("sessionId", -1).put("restartService", false);
                File file = new File(context.getFilesDir(), "client-updates/pending.json");
                try (FileOutputStream stream = new FileOutputStream(file)) { stream.write((pending.toString() + "\n").getBytes(StandardCharsets.UTF_8)); stream.getFD().sync(); }
                android.system.Os.chmod(file.getPath(), 0600); output.put("message", call("resume")); require(call("pending") == null, "replay_pending_not_finalized");
            } else if (mode.equals("clear")) output.put("message", call("clearPrepared"));
            else if (mode.equals("cancel")) output.put("message", call("cancelInstall"));
            else if (mode.equals("rollback")) output.put("message", call("rollback"));
            else if (mode.equals("negative")) {
                JSONObject previous = (JSONObject)call("prepared"); int rejected = 0;
                for (String name : new String[] {"manifest-tamper.zip", "cert-tamper.zip", "state-path.zip", "payload-tamper.zip"}) {
                    try { call("importBundle", new Class<?>[] {Uri.class}, Uri.fromFile(testFile(name))); throw new AssertionError("accepted:" + name); }
                    catch (java.io.IOException expected) { rejected++; }
                }
                require(((JSONObject)call("prepared")).getString("bundleId").equals(previous.getString("bundleId")) && call("pending") == null,
                        "negative_changed_prepared_or_pending"); output.put("rejectedBundles", rejected);
            } else output.put("state", call("check"));
            output.put("passed", true); result.putString("stream", output.toString() + "\n"); finish(Activity.RESULT_OK, result);
        } catch (Throwable error) {
            try { output.put("passed", false).put("error", error.toString()).put("stack", android.util.Log.getStackTraceString(error)); } catch (Exception ignored) { }
            result.putString("stream", output.toString() + "\n"); finish(Activity.RESULT_CANCELED, result);
        }
    }
}
