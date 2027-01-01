package org.seraph.manager.tests;

import android.app.Activity;
import android.app.Instrumentation;
import android.content.Context;
import android.os.Bundle;
import android.system.Os;
import android.system.OsConstants;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import org.json.JSONObject;

/** Runs the installed launcher's selection reader under the clone UID, without Unity or SDK publication. */
public final class ResourceSelectionInstrumentation extends Instrumentation {
    private Bundle arguments;
    @Override public void onCreate(Bundle args) { arguments = args; start(); }
    private static void require(boolean value, String code) { if (!value) throw new AssertionError(code); }
    private static Object choice(Method load, Context context, JSONObject profile, JSONObject build) throws Exception {
        try { return load.invoke(null, context, profile, build); }
        catch (InvocationTargetException error) {
            if (error.getCause() instanceof Exception) throw (Exception)error.getCause(); throw error;
        }
    }
    @Override public void onStart() {
        Bundle result = new Bundle(); JSONObject output = new JSONObject(); File marker = null;
        try {
            Context context = getTargetContext(); require(context.getPackageName().equals("com.heavenburnsred.seraph"), "selection_test_target");
            require(android.os.Process.myUid() == context.getApplicationInfo().uid, "selection_test_uid");
            JSONObject profile;
            try (InputStream input = context.getAssets().open("seraph/profile.json")) {
                ByteArrayOutputStream bytes = new ByteArrayOutputStream(); byte[] block = new byte[4096]; int count;
                while ((count = input.read(block)) != -1) { bytes.write(block, 0, count); require(bytes.size() <= 65536, "selection_test_profile_size"); }
                profile = new JSONObject(new String(bytes.toByteArray(), StandardCharsets.UTF_8));
            }
            Class<?> bootstrap = Class.forName("org.seraph.offline.NativeBootstrap", true, context.getClassLoader());
            bootstrap.getDeclaredMethod("load").invoke(null);
            Method expected = bootstrap.getDeclaredMethod("nativeSdkExpectedProfile"); expected.setAccessible(true);
            JSONObject build = new JSONObject((String)expected.invoke(null));
            Class<?> selection = Class.forName("org.seraph.offline.ResourceSelection", true, context.getClassLoader());
            Method load = selection.getDeclaredMethod("load", Context.class, JSONObject.class, JSONObject.class); load.setAccessible(true);
            Object selected = choice(load, context, profile, build);
            java.lang.reflect.Field version = selected.getClass().getDeclaredField("version"); version.setAccessible(true);
            java.lang.reflect.Field catalog = selected.getClass().getDeclaredField("catalogId"); catalog.setAccessible(true);
            String actual = (String)version.get(selected); require(actual.equals(arguments.getString("expected")), "selection_test_version");
            int checks = 1;
            if (!actual.equals(build.getString("builtinResourceVersion"))) {
                JSONObject wrong = new JSONObject(build.toString()); wrong.put("metadataSha256", new String(new char[64]).replace('\0', '0'));
                try { choice(load, context, profile, wrong); throw new AssertionError("selection_accepted_wrong_program"); }
                catch (java.io.IOException rejected) { require(rejected.getMessage().equals("resource_program_fingerprint_mismatch"), "selection_wrong_program_reason"); checks++; }
            }
            File candidate = new File(context.getFilesDir(), "SeraphUpdates/updating.json");
            java.io.FileDescriptor fd = Os.open(candidate.getPath(), OsConstants.O_WRONLY | OsConstants.O_CREAT | OsConstants.O_EXCL | OsConstants.O_NOFOLLOW, 0600);
            marker = candidate;
            try (FileOutputStream stream = new FileOutputStream(fd)) { stream.write("{\"schemaVersion\":1,\"state\":\"selection-test\"}\n".getBytes(StandardCharsets.UTF_8)); stream.getFD().sync(); }
            try { choice(load, context, profile, build); throw new AssertionError("selection_ignored_transaction_marker"); }
            catch (java.io.IOException rejected) { require(rejected.getMessage().equals("resource_update_in_progress"), "selection_marker_reason"); checks++; }
            require(marker.delete(), "selection_test_marker_cleanup"); marker = null;
            output.put("passed", true).put("uid", android.os.Process.myUid()).put("resourceVersion", actual).put("catalogId", catalog.get(selected))
                    .put("programProfileId", build.getString("programProfileId")).put("checks", checks)
                    .put("scope", "installed launcher and native build profile under actual clone UID; no Unity or SDK publication");
            result.putString("stream", output.toString() + "\n"); finish(Activity.RESULT_OK, result);
            android.os.Process.killProcess(android.os.Process.myPid());
        } catch (Throwable error) {
            if (marker != null) marker.delete();
            try { output.put("passed", false).put("error", error.toString()).put("stack", android.util.Log.getStackTraceString(error)); } catch (Exception ignored) { }
            result.putString("stream", output.toString() + "\n"); finish(Activity.RESULT_CANCELED, result);
            android.os.Process.killProcess(android.os.Process.myPid());
        }
    }
}
