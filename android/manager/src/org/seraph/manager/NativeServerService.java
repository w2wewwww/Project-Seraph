package org.seraph.manager;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.os.Build;
import android.os.IBinder;
import android.system.ErrnoException;
import android.system.Os;

import java.io.BufferedReader;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONObject;

/** Sends explicit commands to the independent KernelSU server host. */
public final class NativeServerService extends Service {
    public static final String ACTION_START = "org.seraph.manager.START_NATIVE";
    public static final String ACTION_STOP = "org.seraph.manager.STOP_NATIVE";
    public static final String ACTION_PREPARE = "org.seraph.manager.PREPARE_NATIVE";
    public static final String EXTRA_COMMAND_ID = "command_id";
    private static final String CHANNEL = "seraph_native_service";
    private static final int NOTIFICATION_ID = 18443;
    private static final String ASSET_VERSION = ManagerBuildInfo.ASSET_VERSION;
    private static final Object lock = new Object();
    private static final Object executionLock = new Object();
    private static long publicationGeneration;
    private final ExecutorService commands = Executors.newSingleThreadExecutor();
    private String requestedCommandId = "";
    private String activeCommandId = "";
    private String activeAction = "";
    private long activeStartedAt;
    private long activeGeneration;
    private long requestedGeneration;
    private String requestedAction = "";
    private long requestedAt;
    private boolean lastCommandComplete = true;

    @Override public void onCreate() {
        super.onCreate();
        createChannel();
        startForeground(NOTIFICATION_ID, notification("准备本地 PostgreSQL、Lilypad 和 SDK 网关"));
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        final String action = intent == null ? "" : intent.getAction();
        if (!ACTION_START.equals(action) && !ACTION_STOP.equals(action) && !ACTION_PREPARE.equals(action)) {
            stopSelfResult(startId); return START_NOT_STICKY;
        }
        String suppliedId = intent.getStringExtra(EXTRA_COMMAND_ID);
        final String commandId = suppliedId != null && suppliedId.matches("[A-Za-z0-9-]{1,80}")
                ? suppliedId : java.util.UUID.randomUUID().toString();
        synchronized (lock) {
            requestedCommandId = commandId;
            requestedGeneration = ++publicationGeneration;
            requestedAction = ACTION_START.equals(action) ? "start" : ACTION_STOP.equals(action) ? "stop" : "prepare";
            requestedAt = System.currentTimeMillis();
            lastCommandComplete = false;
        }
        final long generation = requestedGeneration;
        commands.execute(() -> executeCommand(action, commandId, generation, startId));
        return START_NOT_STICKY;
    }

    @Override public void onDestroy() {
        // Android can destroy this controller during upgrades or reclaim it.
        // That is not an acknowledged STOP of the independent root host.
        synchronized (lock) {
            if (!lastCommandComplete && requestedGeneration == publicationGeneration) {
                activeCommandId = requestedCommandId; activeAction = requestedAction;
                activeStartedAt = requestedAt; activeGeneration = requestedGeneration;
                writeStatus("interrupted", "管理命令中断；请检查实际服务状态");
                ++publicationGeneration;
            }
        }
        commands.shutdownNow();
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return null; }

    private File root() { return new File(getFilesDir(), "seraph-server"); }
    private File bin() { return new File(root(), "exec"); }
    private File instance() { return new File(root(), "instance"); }
    private File pg() { return new File(root(), "pg"); }
    private File run() { return new File(root(), "run"); }

    private void executeCommand(String action, String commandId, long generation, int startId) {
        synchronized (executionLock) {
            executeCommandInOrder(action, commandId, generation, startId);
        }
    }
    private void executeCommandInOrder(String action, String commandId, long generation, int startId) {
        synchronized (lock) {
            // A superseded START need not launch anything. Every explicit
            // STOP still runs, including one queued while START was waiting.
            if (Thread.currentThread().isInterrupted() || (ACTION_START.equals(action)
                    && (!commandId.equals(requestedCommandId) || generation != publicationGeneration))) {
                stopSelfResult(startId); return;
            }
            activeCommandId = commandId;
            activeAction = ACTION_START.equals(action) ? "start" : ACTION_STOP.equals(action) ? "stop" : "prepare";
            activeStartedAt = System.currentTimeMillis();
            activeGeneration = generation;
        }
        try {
            boolean start = ACTION_START.equals(action);
            boolean prepare = ACTION_PREPARE.equals(action);
            // Restore only an absent/empty server; never replace an existing database.
            if (start || prepare) RepairArchive.restore(this);
            writeStatus(prepare ? "preparing" : start ? "starting" : "stopping", "");
            updateNotification(prepare ? "正在准备本地服务文件" : start ? "正在启动本地服务" : "正在停止并确认本地进程退出");
            if (start || prepare) {
                prepareFiles();
                synchronized (lock) {
                    if (Thread.currentThread().isInterrupted() || generation != publicationGeneration)
                        throw new InterruptedException("启动请求已取消或被后续命令替代");
                }
            }
            if (prepare) { writeStatus("prepared", ""); updateNotification("本地服务文件已准备，等待 master 同步后启动"); return; }
            RootResourceBroker broker = new RootResourceBroker(this);
            String hostStatus;
            if(start){RepairArchive.start(this,commandId);hostStatus="Ownership-verified Root services ready";}
            else {RepairArchive.stopCheckpoint(this);hostStatus="Ownership-verified services stopped; external checkpoint saved";}
            android.util.Log.i("SeraphNative", hostStatus);
            if (hostStatus.startsWith("已安装 KernelSU 常驻宿主")) {
                writeStatus("reboot-required", hostStatus);
                updateNotification("已安装 KernelSU 常驻宿主，请重启设备后再启动服务");
                return;
            }
            writeStatus(start ? "ready" : "stopped", "");
            updateNotification(start ? "本地服务已通过实际就绪检查" : "本地服务已确认停止");
        } catch (Throwable error) {
            android.util.Log.e("SeraphNative", "native host command failed", error);
            writeStatus("failed", error.toString());
            updateNotification("启停未确认成功：" + error.getClass().getSimpleName());
        } finally {
            synchronized (lock) {
                if (generation == requestedGeneration) lastCommandComplete = true;
            }
            stopSelfResult(startId);
        }
    }

    private void prepareFiles() throws IOException {
        JSONObject programBuild;
        try { UpdateRegistry registry = new UpdateRegistry(this); programBuild = SdkConfigs.currentProgram(this, registry); }
        catch (Exception error) { throw new IOException("Cannot resolve the installed client's verified program profile", error); }
        mkdirs(root()); mkdirs(bin()); mkdirs(instance()); mkdirs(pg()); mkdirs(run());
        mkdirs(new File(getFilesDir(), "s"));
        File marker = new File(root(), ".asset-version");
        String old = marker.isFile() ? readText(marker).trim() : "";
        if (!ASSET_VERSION.equals(old)) {
            BufferedReader list = new BufferedReader(new InputStreamReader(getAssets().open("asset-manifest.txt"), StandardCharsets.UTF_8));
            try {
                String line;
                while ((line = list.readLine()) != null) {
                    line = line.trim();
                    if (line.length() == 0 || line.startsWith("#")) continue;
                    // Preserve the asset's top-level directory.  The runtime
                    // layout is root/bin, root/lib and root/share; stripping
                    // the first component would make ProcessBuilder point at
                    // files that do not exist.
                    String normalized = line.replace('\\', '/');
                    copyAsset(line, new File(root(), normalized));
                }
            } finally { list.close(); }
            writeText(marker, ASSET_VERSION + "\n", false);
        }
        File packagedBin = new File(root(), "bin");
        File packagedLib = new File(root(), "lib");
        File libraryRoot = packagedLib;
        ensureLibraryAlias(libraryRoot, "libicui18n.so.79.1", "libicui18n.so.79");
        ensureLibraryAlias(libraryRoot, "libicuuc.so.79.1", "libicuuc.so.79");
        ensureLibraryAlias(libraryRoot, "libicudata.so.79.1", "libicudata.so.79");
        ensureLibraryAlias(libraryRoot, "libxml2.so.16.1.4", "libxml2.so.16");
        ensureLibraryAlias(libraryRoot, "libz.so.1.3.1", "libz.so.1");
        ensureLibraryAlias(libraryRoot, "libssl.so.3", "libssl.so");
        ensureLibraryAlias(libraryRoot, "libcrypto.so.3", "libcrypto.so");
        ensureLibraryAlias(libraryRoot, "libreadline.so.8.2", "libreadline.so.8");
        ensureLibraryAlias(libraryRoot, "libncursesw.so.6.5", "libncursesw.so.6");
        File master = new File(instance(), "master"); mkdirs(master);
        File packagedMaster = new File(root(), "master");
        if (packagedMaster.isDirectory() && !hasFiles(master)) copyTree(packagedMaster, master);
        // The Android PostgreSQL tools are extracted under root/lib and
        // root/share; keep PostgreSQL's expected share path explicit.
        File lilypad = new File(instance(), "lilypad"); mkdirs(lilypad);
        File privateDir = SdkConfigs.directory(this); mkdirs(privateDir);
        File state = new File(instance(), "state"); mkdirs(state);
        File log = new File(instance(), "log"); mkdirs(log);
        // The PostgreSQL binaries in this APK resolve their share data from
        // this stable private path; point it at the extracted runtime data.
        File postgresShare = new File(getFilesDir(), "pg");
        if (postgresShare.exists() && !postgresShare.delete()) throw new IOException("cannot replace PostgreSQL share link");
        try { Os.symlink(pgShareDir().getAbsolutePath(), postgresShare.getAbsolutePath()); }
        catch (ErrnoException error) { throw new IOException("cannot link PostgreSQL share directory: " + error, error); }
        // PostgreSQL's $libdir is compiled into the Android package.  The
        // build replaces that long Termux path with this short app-private
        // alias so initdb can load dict_snowball before a data-directory
        // configuration exists.
        File postgresModules = new File(new File(getFilesDir(), "s"), "p");
        if (postgresModules.exists() && !postgresModules.delete()) throw new IOException("cannot replace PostgreSQL module link");
        try { Os.symlink(new File(root(), "lib/postgresql").getAbsolutePath(), postgresModules.getAbsolutePath()); }
        catch (ErrnoException error) { throw new IOException("cannot link PostgreSQL module directory: " + error, error); }
        File config = new File(lilypad, "config.android-test.yaml");
        if (!config.isFile()) {
            String dbPassword = randomHex(32);
            String adminToken = randomHex(32);
            writeText(new File(privateDir, "db-password"), dbPassword + "\n", true);
            writeText(new File(privateDir, "admin-token"), adminToken + "\n", true);
            String yaml = "listen: \"127.0.0.1:18443\"\n" +
                    "tls:\n  enabled: false\n" +
                    "db:\n  dsn: \"postgres://seraph_android:" + dbPassword + "@127.0.0.1:15432/seraph_android_test?sslmode=disable&pool_max_conns=2&pool_min_conns=0\"\n" +
                    "data_dir: \"../master\"\nfixtures: \"\"\n" +
                    "signing:\n  mode: \"rsa\"\n  private_key_pem: \"/data/user/0/org.seraph.manager/files/seraph-server/instance/private/game-response-rsa.pem\"\n" +
                    "portal:\n  base_url: \"http://127.0.0.1:18443\"\n  require_email_verification: false\n  country_code: \"CN\"\n  currency_code: \"CNY\"\n" +
                    "asset:\n  version: \"" + programBuild.optString("builtinResourceVersion") + "\"\n  hash: \"\"\n" +
                    "gem:\n  validate_cost: true\nconstants:\n  systemLock: []\n  lotteryShop: []\n  lotteryShopAuto: true\n  lotteryShopOverridesFile: \"../state/lottery-overrides.json\"\n  adminToken: \"" + adminToken + "\"\n  serverClockFile: \"../state/server-clock.json\"\n  exchangeOverridesFile: \"../state/exchange-overrides.json\"\n  eventOverridesFile: \"../state/event-overrides.json\"\n  shopPackOverridesFile: \"../state/pack-overrides.json\"\n  purchaseLedgerFile: \"../state/purchase-ledger.json\"\n  shopPacks: []\n  shopPacksAuto: true\n  shopPacksAutoPrice: 0\n  newPlayerGifts: []\n  web_shop_products: []\n";
            writeText(config, yaml, true);
            writeText(new File(state, "server-clock.json"), "{\"schemaVersion\":1,\"offsetSeconds\":0,\"revision\":0,\"updatedAt\":0}\n", true);
        }
        // A root-cgroup process with the app UID can still lose TCP traffic
        // to ColorOS Hans. Use the private PostgreSQL Unix socket from the
        // KernelSU-hosted HTTP services, preserving the existing database.
        String existingConfig = readText(config);
        String socketConfig = existingConfig.replace("@127.0.0.1:15432/seraph_android_test?",
                "@/seraph_android_test?host=" + run().getAbsolutePath() + "&port=15432&");
        if (!socketConfig.equals(existingConfig)) writeText(config, socketConfig, true);
        // The SDK gateway binds its registry to an explicitly prepared,
        // empty Android instance.  Older diagnostic APKs created the gateway
        // JSON but omitted this marker (and used the placeholder instanceId
        // "native"), so repair that state before starting the admin process.
        File sdkGateway = new File(privateDir, "sdk-gateway.json");
        File instanceMarker = new File(instance(), "instance.json");
        // Publish the same instance and consumer credentials used by this
        // phone-local gateway. Preserve them across manager upgrades.
        try (SdkConfigs.Lock sdkLock = new SdkConfigs.Lock(privateDir)) {
            if (!sdkGateway.isFile()) writeSdkConfig(sdkGateway, new File(privateDir, "sdk-client.json"), randomHex(16), programBuild);
            JSONObject gateway = UpdateStorage.json(sdkGateway, 65536);
            SdkConfigs.validateGateway(gateway);
            if (!instanceMarker.isFile()) writeInstanceMarker(instanceMarker, gateway.getString("instanceId"), programBuild.getString("builtinResourceVersion"));
            // The isolated Portal creates local takeover credentials. Keep
            // the authenticated SDK migration flow available to bind them.
            gateway.put("enableMigration", true); gateway.put("clientFingerprint", UpdateRegistry.fingerprint(programBuild));
            SdkConfigs.bindInstanceMarker(privateDir,gateway,programBuild);
            UpdateStorage.writeJson(sdkGateway, gateway);
            UpdateStorage.writeJson(new File(privateDir, "sdk-client.json"), SdkConfigs.client(gateway));
        } catch (Exception error) {
            throw new IOException("Cannot prepare phone-local SDK client configuration", error);
        }
        RepairArchive.signed(this);
        ensureNativeLinks();
        writeStatus("prepared", "");
    }

    private File pgShareDir() { return new File(root(), "share/postgresql"); }

    private File nativeLibraryDir() {
        String path = getApplicationInfo().nativeLibraryDir;
        File base = path == null ? bin() : new File(path);
        String[] candidates = new String[] {"", "arm64", "arm64-v8a"};
        for (String suffix : candidates) {
            File candidate = suffix.length() == 0 ? base : new File(base, suffix);
            if (new File(candidate, "postgres").isFile() || new File(candidate, "libpostgres.so").isFile()) return candidate;
        }
        return base;
    }
    private File nativeExecutable(String name) {
        File candidate = new File(nativeLibraryDir(), name);
        if (candidate.isFile()) return candidate;
        File libCandidate = new File(nativeLibraryDir(), "lib" + name + ".so");
        if (libCandidate.isFile()) return libCandidate;
        throw new IllegalStateException("native executable missing from APK: " + name);
    }
    private File binFile(String name) { return new File(bin(), name); }
    private void ensureNativeLinks() throws IOException {
        File libraries = nativeLibraryDir();
        if (!libraries.isDirectory()) throw new IOException("native library directory unavailable: " + libraries);
        String[] names = new String[] {"initdb", "pg_ctl", "postgres", "createdb", "psql", "pg_isready", "lilypad-android-arm64", "seraph-admin-android-arm64", "seraph-supervisor-android-arm64"};
        for (String name : names) {
            File target = new File(libraries, name);
            if (!target.isFile()) target = new File(libraries, "lib" + name + ".so");
            if (!target.isFile()) throw new IOException("native executable missing from APK: " + target);
            // Native executables must remain on Android's executable APK
            // extraction mount.  The app files mount is writable but its
            // app_data_file label may reject execve from Java/SELinux.  Use a
            // refreshed absolute symlink, and remove dangling links
            // unconditionally so an APK upgrade cannot leave an old path.
            File link = new File(bin(), name);
            if (!link.delete() && link.exists()) throw new IOException("cannot replace native executable " + name);
            try { Os.symlink(target.getAbsolutePath(), link.getAbsolutePath()); }
            catch (ErrnoException error) { throw new IOException("cannot link native executable " + name + ": " + error, error); }
        }
    }
    private void writeSdkConfig(File gateway, File client, String instanceId, JSONObject programBuild) throws Exception {
        JSONObject value = SdkConfigs.common(instanceId, randomHex(32), programBuild).put("kind", "seraph-android-sdk-gateway")
                .put("enabled", true).put("lilypadOrigin", "http://127.0.0.1:18443").put("enableMigration", true).put("config", new JSONObject());
        UpdateStorage.writeJson(gateway, value); UpdateStorage.writeJson(client, SdkConfigs.client(value));
    }
    private void writeInstanceMarker(File marker, String instanceId, String assetVersion) throws IOException {
        writeText(marker, "{\"schemaVersion\":1,\"kind\":\"seraph-android-test\",\"state\":\"prepared\",\"instanceId\":\"" + instanceId + "\",\"target\":\"android-arm64\",\"assetVersion\":\"" + assetVersion + "\",\"containsImportedAccounts\":false,\"ports\":{\"game\":18443,\"postgres\":15432,\"admin\":18767}}\n", true);
    }

    private void copyAsset(String asset, File destination) throws IOException { mkdirs(destination.getParentFile()); InputStream in; try { in = getAssets().open(asset); } catch (IOException first) { in = getAssets().open(asset.replace('/', '\\')); } File tmp = new File(destination.getPath() + ".tmp"); OutputStream out = new FileOutputStream(tmp); byte[] buffer = new byte[32768]; int n; while ((n = in.read(buffer)) >= 0) { if (n > 0) out.write(buffer, 0, n); } out.close(); in.close(); if (destination.exists() && !destination.delete()) throw new IOException("cannot replace " + destination); if (!tmp.renameTo(destination)) throw new IOException("cannot install " + destination); chmod(destination); }
    private static void copyFile(File source, File destination) throws IOException { mkdirs(destination.getParentFile()); FileInputStream in = new FileInputStream(source); FileOutputStream out = new FileOutputStream(destination); byte[] buffer = new byte[32768]; int n; while ((n = in.read(buffer)) >= 0) { if (n > 0) out.write(buffer, 0, n); } out.close(); in.close(); chmod(destination); }
    private static void copyTree(File source, File destination) throws IOException { mkdirs(destination); File[] children = source.listFiles(); if (children == null) return; for (File child : children) { File target = new File(destination, child.getName()); if (child.isDirectory()) copyTree(child, target); else if (child.isFile()) copyFile(child, target); } }
    private static boolean hasFiles(File directory) { File[] children = directory.listFiles(); if (children == null) return false; for (File child : children) { if (child.isFile() || (child.isDirectory() && hasFiles(child))) return true; } return false; }
    private static void ensureLibraryAlias(File root, String sourceName, String aliasName) throws IOException { File source = new File(root, sourceName); File alias = new File(root, aliasName); if (source.isFile() && (!alias.isFile() || alias.length() != source.length())) copyFile(source, alias); }
    private static void mkdirs(File f) throws IOException { if (f != null && !f.isDirectory() && !f.mkdirs() && !f.isDirectory()) throw new IOException("cannot create " + f); }
    private static void chmod(File f) { if (f != null) f.setExecutable(true, true); }
    private static String randomHex(int bytes) { byte[] data = new byte[bytes]; new SecureRandom().nextBytes(data); StringBuilder b = new StringBuilder(bytes * 2); for (byte x : data) b.append(String.format("%02x", x & 255)); return b.toString(); }
    private static String readText(File f) { try { FileInputStream in = new FileInputStream(f); byte[] data = new byte[(int)f.length()]; int n = in.read(data); in.close(); return new String(data, 0, Math.max(0, n), StandardCharsets.UTF_8); } catch (Exception error) { return ""; } }
    private static void writeText(File f, String text, boolean privateFile) throws IOException { mkdirs(f.getParentFile()); FileOutputStream out = new FileOutputStream(f); out.write(text.getBytes(StandardCharsets.UTF_8)); out.flush(); out.close(); if (privateFile) { f.setReadable(true, true); f.setWritable(true, true); f.setExecutable(false, false); } }
    private void writeStatus(String state, String error) {
        synchronized (lock) {
            if (!activeCommandId.equals(requestedCommandId) || activeGeneration != publicationGeneration) return;
            try {
                JSONObject value = new JSONObject();
                value.put("schemaVersion", 2); value.put("state", state); value.put("error", error);
                value.put("commandId", activeCommandId); value.put("action", activeAction);
                value.put("controllerPid", android.os.Process.myPid());
                value.put("startedAtUnixMillis", activeStartedAt);
                value.put("updatedAtUnixMillis", System.currentTimeMillis());
                File status = new File(run(), "manager-status.json");
                File temporary = new File(run(), "manager-status.json.tmp");
                writeText(temporary, value.toString() + "\n", true);
                Os.rename(temporary.getAbsolutePath(), status.getAbsolutePath());
            } catch (Exception failure) {
                android.util.Log.e("SeraphNative", "cannot publish manager command result", failure);
            }
        }
    }
    private void createChannel() { if (Build.VERSION.SDK_INT >= 26) { NotificationManager m = (NotificationManager)getSystemService(NOTIFICATION_SERVICE); m.createNotificationChannel(new NotificationChannel(CHANNEL, "Seraph 本地服务", NotificationManager.IMPORTANCE_LOW)); } }
    private Notification notification(String text) { Intent i = new Intent(this, ManagerActivity.class); PendingIntent pi = PendingIntent.getActivity(this, 0, i, Build.VERSION.SDK_INT >= 23 ? PendingIntent.FLAG_IMMUTABLE : 0); if (Build.VERSION.SDK_INT >= 26) return new Notification.Builder(this, CHANNEL).setContentTitle("Seraph 本地服务").setContentText(text).setSmallIcon(android.R.drawable.stat_sys_download_done).setContentIntent(pi).setOngoing(true).build(); return new Notification.Builder(this).setContentTitle("Seraph 本地服务").setContentText(text).setSmallIcon(android.R.drawable.stat_sys_download_done).setContentIntent(pi).setOngoing(true).build(); }
    private void updateNotification(String text) {
        synchronized (lock) {
            if (!activeCommandId.equals(requestedCommandId) || activeGeneration != publicationGeneration) return;
            try { ((NotificationManager)getSystemService(NOTIFICATION_SERVICE)).notify(NOTIFICATION_ID, notification(text)); }
            catch (Exception ignored) { }
        }
    }
}
