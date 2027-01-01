package org.seraph.offline;

import android.content.Context;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageManager;
import android.os.Looper;
import android.os.SystemClock;
import java.io.File;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import org.json.JSONObject;
import android.util.Log;

/** Explicit JNI entry point; loading this class does not load the game runtime. */
public final class NativeBootstrap {
    private static volatile boolean started;
    private static volatile boolean loaded;
    private static volatile boolean sdkDiagnosticsAllowed;
    private static volatile String sdkAuthScope = "";
    private static volatile String networkBoundaryStatus = "not_required";
    private static volatile ClientVersionReport clientVersionReport;
    private static String resourceSocket = "@seraph.resources.v1";
    private NativeBootstrap() {}

    public static void load() {
        System.loadLibrary("seraph_bootstrap");
        loaded = true;
    }

    public static native int nativeStart(String packageName, String filesDir,
                                         String externalFilesRoot, String expectedIl2cppBuildId,
                                         int expectedAssemblyCount);

    public static native String nativeStatus();
    public static native String nativeProbeResource(String socketName, int kind, String relativePath);
    private static native String nativeResourceExpectedProfile();
    private static native int nativeResourcePublish(String packageName, String versionName, long versionCode,
            int uid, String signerSha256, String[] labels, String[] hashes, String[] origins);
    private static native int nativeResourcePrepareTitle();
    private static native int nativeResourceStartWorker();
    private static native void nativeResourceReject(String fixedReason);
    private static native void nativeResourceCancel();
    private static native String nativeSdkExpectedProfile();
    private static native String nativeSdkClientPatchId();
    private static native String nativeSdkAuthScope();
    private static native int nativeSdkPublish(String filesDir, boolean sdkMode,
            boolean networkEnabled, boolean redirectEnabled, boolean officialCdnEnabled,
            String gameApiOrigin,
            String gameServerPublicKeyPkcs1Base64, String resourceVersion, String resourceCatalogId);
    private static native void nativeSdkCancel();

    public static String resourceSocket() { return resourceSocket; }
    public static String networkBoundaryStatus() { return networkBoundaryStatus; }
    static boolean isStarted() { return started; }
    static String sdkAuthScope() { return sdkAuthScope; }
    static boolean sdkDiagnosticsAllowed() { return started && sdkDiagnosticsAllowed; }
    static Map<String, Object> clientVersionReportStatus() {
        ClientVersionReport report = clientVersionReport;
        return report == null ? ClientVersionReport.notRequiredSnapshot() : report.snapshot();
    }
    static void cancelResources() {
        sdkDiagnosticsAllowed = false;
        ClientVersionReport report = clientVersionReport;
        if (report != null && report.pending()) report.cancel();
        if (loaded) { nativeSdkCancel(); nativeResourceCancel(); }
    }

    public static synchronized void initialize(Context context) throws Exception {
        initialize(context, true);
    }

    // A direct Unity Activity restoration cannot run slow file verification
    // before its required synchronous super.onCreate. Keep resources disabled
    // in that path; the launcher owns opt-in prelaunch work on a background thread.
    // CDN restoration still requires an accepted version report. Only its network
    // I/O runs asynchronously, with a bounded wait before permitting Unity startup.
    static synchronized void initialize(Context context, boolean resourcePrelaunchAllowed) throws Exception {
        if (started) return;
        JSONObject profile;
        try (InputStream stream = context.getAssets().open("seraph/profile.json")) {
            ByteArrayOutputStream data = new ByteArrayOutputStream();
            byte[] block = new byte[4096];
            int count;
            while ((count = stream.read(block)) != -1) {
                if (data.size() + count > 65536) throw new IllegalStateException("离线配置过大");
                data.write(block, 0, count);
            }
            profile = new JSONObject(new String(data.toByteArray(), StandardCharsets.UTF_8));
        }
        if (!context.getPackageName().equals(profile.getString("package")) ||
                !"com.heavenburnsred.seraph".equals(context.getPackageName())) {
            throw new IllegalStateException("离线包标识与配置不一致");
        }
        final boolean sdkMode = profile.optBoolean("sdkMode", false);
        final boolean networkEnabled = profile.optBoolean("networkEnabled", false);
        final boolean redirectEnabled = profile.optBoolean("redirectEnabled", false);
        final boolean officialCdnEnabled = profile.optBoolean("officialCdnEnabled", false);
        if (networkEnabled != sdkMode || (redirectEnabled && !sdkMode))
            throw new IllegalStateException("sdk_mode_or_game_redirect_rejected");
        if (officialCdnEnabled && (!networkEnabled || !redirectEnabled))
            throw new IllegalStateException("official_cdn_requires_clone_game_redirect");
        // A restored Unity activity normally skips the slow local resource
        // verification. Official CDN mode has no local resource broker to
        // verify, so it remains valid on that restoration path.
        if (sdkMode && !resourcePrelaunchAllowed && !officialCdnEnabled)
            throw new IllegalStateException("sdk_restore_requires_clean_prelaunch");
        boolean internet = context.getPackageManager().checkPermission("android.permission.INTERNET",
                context.getPackageName()) == PackageManager.PERMISSION_GRANTED;
        if (internet != networkEnabled) throw new IllegalStateException("sdk_internet_profile_mismatch");
        if (sdkMode) {
            ApplicationInfo actual = context.getPackageManager().getApplicationInfo(context.getPackageName(),
                    PackageManager.GET_META_DATA);
            if (actual.metaData == null || !Boolean.TRUE.equals(actual.metaData.get("skip_decryption")))
                throw new IllegalStateException("sdk_plaintext_manifest_required");
            // The SDK key-generator upgrade is packaged with the APK. Do not
            // hash the installed DEX again as a condition of entering Unity.
        }
        load();
        JSONObject sdkBuild = new JSONObject(nativeSdkExpectedProfile());
        if (sdkMode && !sdkBuild.optBoolean("compiled", false))
            throw new IllegalStateException("sdk_build_gate_off");
        if (redirectEnabled && !sdkBuild.optBoolean("gameRedirectCompiled", false))
            throw new IllegalStateException("game_api_redirect_build_gate_off");
        // Context resolves this clone's storage for the actual Android user.
        // Unavailable external storage disables only the future resource I/O
        // feature; the internal bootstrap diagnostics remain usable.
        File externalFiles = context.getExternalFilesDir(null);
        int result = nativeStart(context.getPackageName(), context.getFilesDir().getAbsolutePath(),
                externalFiles == null ? null : externalFiles.getAbsolutePath(),
                profile.getString("expectedIl2cppBuildId"), profile.getInt("expectedAssemblyCount"));
        if (result < 0) throw new IllegalStateException("离线模块拒绝启动，状态码 " + result);
        resourceSocket = profile.optString("resourceSocket", "@seraph.resources.v1");
        JSONObject expected = new JSONObject(nativeResourceExpectedProfile());
        final boolean resourceIoEnabled = profile.optBoolean("resourceIoEnabled", false);
        if (officialCdnEnabled) {
            // Unity Addressables owns the official catalog and bundle
            // downloads in this mode. Do not require a local broker, catalog
            // cache, or bundle cache before entering Unity.
            nativeResourceReject("official_cdn_direct");
        } else if (resourceIoEnabled && resourcePrelaunchAllowed &&
                expected.optBoolean("compiled", false)) {
            String resourceStage = "installed_package_signer_inputs";
            try {
                if (!"@seraph.resources.v1".equals(resourceSocket))
                    throw new IllegalStateException("resource_socket_mismatch");
                InstalledResourceGate.Result actual = InstalledResourceGate.verify(context, expected);
                if (Thread.currentThread().isInterrupted()) throw new IllegalStateException("prelaunch_cancelled");
                resourceStage = "native_fixed_file_gate";
                int publish = nativeResourcePublish(actual.packageName, actual.versionName, actual.versionCode,
                        actual.uid, actual.signerSha256, actual.inputs.labels, actual.inputs.hashes, actual.inputs.origins);
                if (publish != 0) throw new IllegalStateException("native_fixed_file_gate_rejected");
                if (Thread.currentThread().isInterrupted()) throw new IllegalStateException("prelaunch_cancelled");
                resourceStage = "title_index_preparation";
                if (nativeResourcePrepareTitle() != 0) throw new IllegalStateException("title_index_not_ready");
                if (Thread.currentThread().isInterrupted()) throw new IllegalStateException("prelaunch_cancelled");
                resourceStage = "early_worker_start";
                if (nativeResourceStartWorker() != 0) throw new IllegalStateException("early_resource_worker_not_started");
            } catch (Exception | LinkageError error) {
                String fixedReason = safeResourceReason(error.getMessage());
                nativeResourceReject(fixedReason == null ? resourceStage : fixedReason);
                if (sdkMode) {
                    nativeSdkCancel();
                    throw new IllegalStateException("sdk_preunity_resource_gate_rejected");
                }
                // Do not echo full APK paths or unrelated exception data.
                Log.e("SeraphBootstrap", "Resource feature rejected; diagnostics remain available");
            }
        } else {
            nativeResourceReject(!resourcePrelaunchAllowed ? "restore_without_prelaunch" : "profile_or_build_off");
            if (sdkMode) {
                nativeSdkCancel();
                throw new IllegalStateException("sdk_preunity_resource_gate_required");
            }
        }
        // The bounded owner-only file reader runs natively on this existing
        // prelaunch thread. Java never reads or copies the local SDK secret.
        if (Thread.currentThread().isInterrupted()) {
            nativeSdkCancel();
            throw new IllegalStateException("prelaunch_cancelled");
        }
        String gameApiOrigin = redirectEnabled ? profile.getString("apiBase") : "";
        String gameServerPublicKey = redirectEnabled ?
                profile.getString("gameServerPublicKeyPkcs1Base64") : "";
        ResourceSelection.Choice resourceSelection = officialCdnEnabled ? ResourceSelection.load(context, profile, sdkBuild) :
                ResourceSelection.builtin(profile, sdkBuild);
        if (nativeSdkPublish(context.getFilesDir().getAbsolutePath(), sdkMode, networkEnabled,
                redirectEnabled, officialCdnEnabled, gameApiOrigin, gameServerPublicKey,
                resourceSelection.version, resourceSelection.catalogId) != 0) {
            nativeSdkCancel();
            throw new IllegalStateException("sdk_preunity_private_config_or_protection_rejected");
        }
        if (sdkMode) {
            String scope = nativeSdkAuthScope();
            if (!SdkAuthScope.valid(scope)) {
                nativeSdkCancel();
                throw new IllegalStateException("sdk_auth_storage_scope_unavailable");
            }
            sdkAuthScope = scope;
            Log.i("SeraphSdk", "sdk_auth_storage_phase=prepared scope_valid=true legacy_storage_untouched=true");
        }
        if (officialCdnEnabled) {
            String programVersion = profile.getString("gameVersion");
            String assetVersion = resourceSelection.version;
            String assetHash = resourceSelection.catalogId;
            if (!assetHash.matches("[0-9a-fA-F]{40}"))
                throw new IllegalStateException("official_cdn_asset_hash_invalid");
            String clientPatchId = nativeSdkClientPatchId();
            if (!postClientVersionReport(gameApiOrigin, clientPatchId, programVersion, assetVersion, assetHash)) {
                networkBoundaryStatus = "failed:client_version_report";
                nativeSdkCancel();
                throw new IllegalStateException("official_cdn_client_version_report_required");
            }
        }
        if (sdkMode) {
            networkBoundaryStatus = "running";
            if (Thread.currentThread().isInterrupted()) {
                networkBoundaryStatus = "failed:prelaunch_cancelled";
                nativeSdkCancel();
                throw new IllegalStateException("network_boundary_prelaunch_cancelled");
            }
            // Loopback routing and official CDN networking are exercised by
            // normal requests. A separate TCP preflight must not block Unity.
            networkBoundaryStatus = "startup_probe_skipped";
            if (Thread.currentThread().isInterrupted()) {
                networkBoundaryStatus = "failed:prelaunch_cancelled";
                nativeSdkCancel();
                throw new IllegalStateException("network_boundary_prelaunch_cancelled");
            }
        } else {
            networkBoundaryStatus = "not_required";
        }
        sdkDiagnosticsAllowed = sdkMode && (resourcePrelaunchAllowed || officialCdnEnabled);
        started = true;
    }

    private static String safeResourceReason(String reason) {
        if (reason == null) return null;
        switch (reason) {
            case "resource_package_mismatch":
            case "resource_context_identity_mismatch":
            case "resource_version_mismatch":
            case "resource_current_signer_unavailable":
            case "resource_single_current_signer_required":
            case "resource_signer_mismatch":
            case "resource_split_path_missing":
            case "resource_fixed_inputs_invalid":
            case "installed_apk_unavailable":
            case "duplicate_installed_apk":
            case "duplicate_verified_member":
            case "verified_member_contract_mismatch":
            case "verified_member_stalled":
            case "verified_member_too_long":
            case "verified_member_fingerprint_mismatch":
            case "verified_member_missing":
            case "installed_apk_close_failed":
            case "verification_cancelled":
            case "prelaunch_cancelled":
            case "resource_socket_mismatch":
                return reason;
            default: return null;
        }
    }

    private static boolean postClientVersionReport(String origin, String clientId,
                                                   String programVersion, String assetVersion, String assetHash) {
        try {
            boolean mainThread = Looper.myLooper() == Looper.getMainLooper();
            ClientVersionReport report = new ClientVersionReport(attempt -> {
                if (clientId == null || clientId.isEmpty() || clientId.length() > 128 ||
                        assetVersion == null || assetVersion.isEmpty() || assetVersion.length() > 64 ||
                        assetHash == null || !assetHash.matches("[0-9a-fA-F]{40}"))
                    throw new IllegalArgumentException("client_version_report_boundary");
                JSONObject body = new JSONObject();
                body.put("clientId", clientId);
                body.put("programVersion", programVersion);
                body.put("assetVersion", assetVersion);
                body.put("assetHash", assetHash);
                return ClientVersionReport.http(origin, body.toString().getBytes(StandardCharsets.UTF_8)).post(attempt);
            },
                    SystemClock::elapsedRealtime, mainThread ? ClientVersionReport.RESTORE_WAIT_MILLIS : 0);
            clientVersionReport = report;
            boolean accepted = mainThread ? report.executeAsyncAndAwait() : report.executeSynchronously();
            Log.i("SeraphBootstrap", accepted ? "client_version_report_phase=accepted" : "client_version_report_phase=failed");
            return accepted;
        } catch (Exception | LinkageError unavailable) {
            ClientVersionReport report = clientVersionReport;
            if (report != null) report.cancel();
            Log.w("SeraphBootstrap", "client_version_report_phase=failed reason=report_boundary");
            return false;
        }
    }
}
