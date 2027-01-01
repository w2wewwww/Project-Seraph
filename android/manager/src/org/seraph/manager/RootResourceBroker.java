package org.seraph.manager;

import android.content.Context;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageManager;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Locale;
import java.util.concurrent.TimeUnit;

/** Controls the KernelSU boot host that owns the local server and resource broker. */
final class RootResourceBroker {
    private static final String CLIENT_PACKAGE = "com.heavenburnsred.seraph";
    private final Context context;

    RootResourceBroker(Context context) {
        this.context = context.getApplicationContext();
    }

    String start() throws Exception {
        ApplicationInfo client;
        try {
            client = context.getPackageManager().getApplicationInfo(CLIENT_PACKAGE, 0);
        } catch (PackageManager.NameNotFoundException error) {
            throw new IOException("共存客户端尚未安装，无法限定资源 broker UID", error);
        }
        if (client.uid < 10000) throw new IOException("共存客户端 UID 无效，拒绝启动资源 broker");

        File serverRoot = new File(context.getFilesDir(), "seraph-server");
        File binary = new File(serverRoot, "resource/seraph-resource-daemon-android-arm64");
        if (!binary.isFile() || binary.length() < 1024) throw new IOException("APK 内的 ARM64 资源 broker 缺失或不完整");
        File configFile = new File(serverRoot, "instance/private/resource-broker.json");
        String config = configJson(client.uid);
        writePrivate(configFile, config.getBytes(StandardCharsets.UTF_8));

        String result = root(hostControlScript("start", client.uid), 180000L).trim();
        if (result.startsWith("REBOOT_REQUIRED|")) {
            return "已安装 KernelSU 常驻宿主；重启设备后再次启动本地服务。";
        }
        String[] fields = result.split("\\|", 3);
        if (fields.length != 3 || !fields[0].matches("[0-9]+") || result.indexOf('\n') >= 0 || !"ready".equals(fields[1])) {
            throw new IOException("KernelSU 本地宿主未就绪：" + result);
        }
        return "KernelSU 常驻宿主已启动 PostgreSQL、Lilypad、SDK 网关与只读资源代理：" + fields[2];
    }

    String stopOwned() throws Exception {
        // The boot host outlives this Java object and APK controller process.
        // STOP must work after a manager restart and with an older APK generation.
        String result = root(hostControlScript("stop", 0), 90000L).trim();
        String[] fields = result.split("\\|", 3);
        if (fields.length != 3 || !fields[0].matches("[0-9]+") || result.indexOf('\n') >= 0 || !"stopped".equals(fields[1])) throw new IOException("KernelSU 本地宿主停止失败：" + result);
        return result;
    }

    private String hostControlScript(String action, int clientUid) throws Exception {
        File serverRoot = new File(context.getFilesDir(), "seraph-server");
        File hostFiles = new File(serverRoot, "ksu-host");
        String module = "/data/adb/modules/seraph_native_host";
        String state = "/data/adb/seraph/native-host";
        boolean installFiles = "start".equals(action);
        File stopHelper = null;
        if (!installFiles) {
            stopHelper = new File(context.getCacheDir(), "seraph-stop-host.sh");
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            InputStream asset;
            try { asset = context.getAssets().open("ksu-host/host.sh"); }
            catch (IOException first) { asset = context.getAssets().open("ksu-host\\host.sh"); }
            try { byte[] buffer = new byte[8192]; int count;
                while ((count = asset.read(buffer)) >= 0) if (count > 0) bytes.write(buffer, 0, count);
            } finally { asset.close(); }
            writePrivate(stopHelper, bytes.toByteArray());
        }
        StringBuilder install = new StringBuilder();
        String[] names = new String[] {"module.prop", "service.sh", "host.sh", "dropuid"};
        String[] modes = new String[] {"644", "755", "755", "700"};
        install.append("set -eu\n");
        install.append("test \"$(id -u)\" = 0 || { echo root_required; exit 91; }\n");
        install.append("test -d /data/adb/modules && [ ! -L /data/adb/modules ] || { echo kernelsu_modules_directory_missing; exit 140; }\n");
        install.append("if [ ! -e /data/adb/seraph ]; then mkdir -m 700 /data/adb/seraph; fi\n");
        install.append("[ -d /data/adb/seraph ] && [ ! -L /data/adb/seraph ] || { echo unsafe_seraph_root; exit 141; }\n");
        install.append("chown 0:0 /data/adb/seraph; chmod 700 /data/adb/seraph\n");
        install.append("if [ ! -e ").append(quote(module)).append(" ]; then mkdir -m 755 ").append(quote(module)).append("; fi\n");
        install.append("[ -d ").append(quote(module)).append(" ] && [ ! -L ").append(quote(module)).append(" ] || { echo unsafe_module_directory; exit 142; }\n");
        install.append("chown 0:0 ").append(quote(module)).append("; chmod 755 ").append(quote(module)).append("\n");
        install.append("if [ ! -e ").append(quote(state)).append(" ]; then mkdir -m 700 ").append(quote(state)).append("; fi\n");
        install.append("[ -d ").append(quote(state)).append(" ] && [ ! -L ").append(quote(state)).append(" ] || { echo unsafe_host_state; exit 143; }\n");
        install.append("chown 0:0 ").append(quote(state)).append("; chmod 700 ").append(quote(state)).append("\n");
        // The kernel releases this lock once the owning root shell/helpers
        // close their descriptors. Keep the inode stable across controllers.
        install.append("control_lock=").append(quote(state + "/control.lockfile")).append("\n");
        install.append("if [ -e \"$control_lock\" ] || [ -L \"$control_lock\" ]; then [ -f \"$control_lock\" ] && [ ! -L \"$control_lock\" ] && [ \"$(stat -c '%u:%g:%a' \"$control_lock\")\" = '0:0:600' ] || { echo UNSAFE_CONTROL_LOCK; exit 155; }; fi\n");
        install.append("exec 9>\"$control_lock\"; chmod 600 \"$control_lock\"\n");
        // mksh marks high descriptors close-on-exec. The explicit self-dup
        // makes FD9 available to flock while the shell retains the lock.
        install.append("lock_tries=0\nwhile ! flock -n 9 9>&9; do lock_tries=$((lock_tries+1)); [ \"$lock_tries\" -lt 20 ] || { echo CONTROL_LOCK_TIMEOUT; exit 156; }; sleep 1; done\n");
        if (!installFiles) {
            String helperPath = state + "/control-host.sh";
            install.append("helper_tmp=").append(quote(helperPath + ".new")).append("\n");
            install.append("[ ! -L \"$helper_tmp\" ] && [ ! -L ").append(quote(helperPath))
                    .append(" ] || { echo UNSAFE_STOP_HELPER; exit 157; }\n");
            install.append("cp ").append(quote(stopHelper.getAbsolutePath())).append(" \"$helper_tmp\"; chown 0:0 \"$helper_tmp\"; chmod 600 \"$helper_tmp\"\n");
            install.append("test \"$(sha256sum \"$helper_tmp\" | cut -d ' ' -f 1)\" = ")
                    .append(quote(sha256(stopHelper))).append(" || { echo STOP_HELPER_HASH_MISMATCH; exit 158; }\n");
            install.append("mv -f \"$helper_tmp\" ").append(quote(helperPath)).append("\n");
            install.append("perform_stop_once() { /system/bin/sh ").append(quote(helperPath)).append(' ')
                    .append(quote(module)).append(' ').append(quote(state)).append(" --stop-once 9>&9; }\n");
        }
        if (installFiles) {
            install.append("install_host_file() { src=\"$1\" dst=\"$2\" expected=\"$3\" mode=\"$4\"; " +
                    "[ -f \"$src\" ] && [ ! -L \"$src\" ] || { echo host_asset_missing:$src; exit 144; }; " +
                    "if [ -e \"$dst\" ] || [ -L \"$dst\" ]; then [ -f \"$dst\" ] && [ ! -L \"$dst\" ] || { echo unsafe_host_destination:$dst; exit 150; }; fi; " +
                    "tmp=\"$dst.manager-new\"; rm -f \"$tmp\"; cp \"$src\" \"$tmp\"; chown 0:0 \"$tmp\"; chmod \"$mode\" \"$tmp\"; " +
                    "test \"$(sha256sum \"$tmp\" | cut -d ' ' -f 1)\" = \"$expected\" || { echo host_asset_hash_mismatch:$dst; exit 145; }; " +
                    "mv -f \"$tmp\" \"$dst\"; }\n");
            for (int i = 0; i < names.length; i++) {
                File source = new File(hostFiles, names[i]);
                if (!source.isFile()) throw new IOException("缺少 KernelSU 宿主 APK 资源：" + source);
                install.append("install_host_file ").append(quote(source.getAbsolutePath())).append(' ')
                        .append(quote(module + "/" + names[i])).append(' ').append(sha256(source)).append(' ').append(modes[i]).append("\n");
            }
            // Drop privileges only after entering the executable APK installation
            // path. The root-private runtime's 0700 ancestors cannot be traversed
            // by the manager UID, even if each copied executable has mode 0755.
            String nativePath = context.getApplicationInfo().nativeLibraryDir;
            if (nativePath == null) throw new IOException("APK native library directory is unavailable");
            File nativeDirectory = new File(nativePath).getCanonicalFile();
            if (!nativeDirectory.isDirectory() || !nativeDirectory.getPath().startsWith("/data/app/")) {
                throw new IOException("Invalid APK native library directory: " + nativeDirectory);
            }
            String[] nativeNames = new String[] {"initdb", "pg_ctl", "postgres", "createdb", "psql", "pg_isready",
                    "lilypad-android-arm64", "seraph-admin-android-arm64", "seraph-supervisor-android-arm64"};
            for (String name : nativeNames) {
                File executable = new File(nativeDirectory, name);
                if (!executable.isFile() || !executable.equals(executable.getCanonicalFile())) {
                    throw new IOException("APK native executable must be a regular file: " + executable);
                }
                install.append("test -f ").append(quote(executable.getPath())).append(" && test -x ")
                        .append(quote(executable.getPath())).append(" && test ! -L ").append(quote(executable.getPath()))
                        .append(" || { echo native_executable_missing:").append(name).append("; exit 151; }\n");
                install.append("test \"$(sha256sum ").append(quote(executable.getPath()))
                        .append(" | cut -d ' ' -f 1)\" = ").append(quote(sha256(executable)))
                        .append(" || { echo native_executable_hash_mismatch:").append(name).append("; exit 152; }\n");
            }
            install.append("native_path_tmp=").append(quote(state + "/native-bin-dir.manager-new")).append("\n");
            install.append("printf '%s\\n' ").append(quote(nativeDirectory.getPath()))
                    .append(" > \"$native_path_tmp\"; chown 0:0 \"$native_path_tmp\"; chmod 600 \"$native_path_tmp\"; mv -f \"$native_path_tmp\" ")
                    .append(quote(state + "/native-bin-dir")).append("\n");
        }
        if ("start".equals(action)) {
            ApplicationInfo client = context.getPackageManager().getApplicationInfo(CLIENT_PACKAGE, 0);
            File clientFiles = new File(client.dataDir, "files");
            File clientConfig = new File(clientFiles, "seraph-sdk-client.json");
            File sourceConfig = new File(serverRoot, "instance/private/sdk-client.json");
            if (client.uid != clientUid || !sourceConfig.isFile()) throw new IOException("Phone-local SDK client configuration unavailable");
            install.append("test -d ").append(quote(client.dataDir)).append(" && test ! -L ")
                    .append(quote(client.dataDir)).append(" || { echo clone_data_directory_missing; exit 153; }\n");
            install.append("if [ ! -e ").append(quote(clientFiles.getPath())).append(" ]; then mkdir -m 700 ")
                    .append(quote(clientFiles.getPath())).append("; chown ").append(clientUid).append(':').append(clientUid)
                    .append(' ').append(quote(clientFiles.getPath())).append("; restorecon -F ")
                    .append(quote(clientFiles.getPath())).append("; fi\n");
            install.append("test -d ").append(quote(clientFiles.getPath())).append(" && test ! -L ")
                    .append(quote(clientFiles.getPath())).append(" && test \"$(stat -c '%u' ")
                    .append(quote(clientFiles.getPath())).append(")\" = ").append(clientUid)
                    .append(" || { echo clone_files_directory_invalid; exit 154; }\n");
            install.append("if [ -e ").append(quote(clientConfig.getPath())).append(" ] || [ -L ")
                    .append(quote(clientConfig.getPath())).append(" ]; then test -f ").append(quote(clientConfig.getPath()))
                    .append(" && test ! -L ").append(quote(clientConfig.getPath()))
                    .append(" || { echo clone_sdk_destination_invalid; exit 155; }; ")
                    .append("if [ ! -e ").append(quote(state + "/clone-sdk-before-native.json")).append(" ]; then cp ")
                    .append(quote(clientConfig.getPath())).append(' ').append(quote(state + "/clone-sdk-before-native.json"))
                    .append("; chown 0:0 ").append(quote(state + "/clone-sdk-before-native.json"))
                    .append("; chmod 600 ").append(quote(state + "/clone-sdk-before-native.json")).append("; fi; fi\n");
            install.append("client_config_tmp=").append(quote(clientConfig.getPath() + ".manager-new")).append("\n");
            install.append("cp ").append(quote(sourceConfig.getPath())).append(" \"$client_config_tmp\"; chown ")
                    .append(clientUid).append(':').append(clientUid).append(" \"$client_config_tmp\"; chmod 600 \"$client_config_tmp\"; ")
                    .append("client_label=$(ls -Zd ").append(quote(clientFiles.getPath())).append(" | awk '{print $1}'); ")
                    .append("chcon \"$client_label\" \"$client_config_tmp\"; mv -f \"$client_config_tmp\" ")
                    .append(quote(clientConfig.getPath())).append("\n");
        }
        // The KernelSU service host is started during boot, outside the
        // application's freezer cgroup.  Reusing that process is essential:
        // starting host.sh from this manager would inherit /apps/uid_* even
        // though the shell itself has UID 0.
        install.append("host_pid=\n");
        install.append("host_cgroup=\n");
        install.append("action=").append(quote(action)).append("\n");
        install.append("if [ -f ").append(quote(state + "/host.pid")).append(" ] && [ ! -L ")
                .append(quote(state + "/host.pid")).append(" ] && [ \"$(stat -c '%u:%g:%a' ")
                .append(quote(state + "/host.pid")).append(")\" = '0:0:600' ]; then host_pid=$(cat ")
                .append(quote(state + "/host.pid")).append("); fi\n");
        install.append("case \"$host_pid\" in ''|*[!0-9]*) host_pid=;; esac\n");
        install.append("if [ -n \"$host_pid\" ] && [ -e \"/proc/$host_pid/exe\" ] && grep -F ").append(quote(module + "/host.sh"))
                .append(" \"/proc/$host_pid/cmdline\" >/dev/null 2>&1; then host_cgroup=$(sed -n 's/^0:://p' \"/proc/$host_pid/cgroup\" 2>/dev/null || true); else host_pid=; fi\n");
        // KernelSU service scripts may be attached directly to the cgroup
        // root (reported as "/") instead of the optional /system/uid_0
        // bucket. Both are outside the app UID freezer hierarchy; reject
        // only a host that is still under /apps/uid_<manager>.
        install.append("case \"$host_cgroup\" in /|/system/uid_0) ;; '') if [ \"$action\" = stop ]; then\n");
        // service.sh takes the same flock while creating a host. Reject a
        // live unrecorded worker rather than racing its pending START.
        install.append(" for entry in /proc/[0-9]*/cmdline; do [ -r \"$entry\" ] || continue; args=$(tr '\\000' '\\n' < \"$entry\" 2>/dev/null || true); if printf '%s\\n' \"$args\" | grep -Fx ")
                .append(quote(module + "/host.sh")).append(" >/dev/null && printf '%s\\n' \"$args\" | grep -Fx ")
                .append(quote(state)).append(" >/dev/null; then echo UNRECORDED_HOST_STOP_UNCONFIRMED; exit 161; fi; done\n");
        install.append(" rm -f ").append(quote(state + "/request")).append("; perform_stop_once; exit $?; fi; printf 'REBOOT_REQUIRED|host-not-running|reboot to start the KernelSU service host\\n'; exit 0;; *) echo HOST_CGROUP_INVALID_STOP_UNCONFIRMED; exit 146;; esac\n");
        // A shell keeps executing its loaded script after an atomic file
        // replacement. Verify the identity recorded by this running host,
        // rather than treating the installed module version as its version.
        install.append("test -f ").append(quote(state + "/host.identity")).append(" && test ! -L ")
                .append(quote(state + "/host.identity")).append(" && test \"$(stat -c '%u:%g:%a' ")
                .append(quote(state + "/host.identity")).append(")\" = '0:0:600' || { echo UNSAFE_HOST_IDENTITY; exit 159; }\n");
        install.append("test \"$(sed -n 's/^Uid:[[:space:]]*\\([0-9]*\\).*/\\1/p' \"/proc/$host_pid/status\")\" = 0 || { echo HOST_UID_INVALID; exit 160; }\n");
        install.append("host_identity=$(cat ").append(quote(state + "/host.identity")).append(" 2>/dev/null || true)\n");
        install.append("identity_pid=$(printf '%s\\n' \"$host_identity\" | cut -d '|' -f 1)\n");
        install.append("identity_hash=$(printf '%s\\n' \"$host_identity\" | cut -d '|' -f 2)\n");
        if (installFiles) install.append("expected_host_hash=")
                .append(quote(sha256(new File(hostFiles, "host.sh")))).append("\n");
        install.append("if [ \"$identity_pid\" != \"$host_pid\" ] || [ \"${#identity_hash}\" != 64 ]; then echo HOST_IDENTITY_INVALID; exit 146; fi\n");
        if (installFiles) install.append("if [ \"$identity_hash\" != \"$expected_host_hash\" ]; then printf 'REBOOT_REQUIRED|host-version-changed|reboot to load the updated KernelSU host\\n'; exit 0; fi\n");
        if (installFiles) install.append("test -f ").append(quote(new File(serverRoot, "instance/private/resource-broker.json").getAbsolutePath()))
                .append(" || { echo broker_config_missing; exit 147; }\n");
        // Android mksh arithmetic is 32-bit. Concatenate numeric fields so
        // request IDs never overflow to a negative value rejected by host.sh.
        install.append("request_id=\"$(date +%s)$$\"\n");
        install.append("request_tmp=").append(quote(state + "/request.manager-new")).append("\n");
        install.append("printf '%s|%s\\n' \"$request_id\" ").append(quote(action)).append(" > \"$request_tmp\"; chown 0:0 \"$request_tmp\"; chmod 600 \"$request_tmp\"; mv -f \"$request_tmp\" ").append(quote(state + "/request")).append("\n");
        install.append("tries=0\nwhile [ \"$tries\" -lt ").append(installFiles ? "150" : "80").append(" ]; do\n");
        install.append("  response=$(cat ").append(quote(state + "/response")).append(" 2>/dev/null || true)\n");
        install.append("  response_id=$(printf '%s\\n' \"$response\" | cut -d '|' -f 1)\n  response_state=$(printf '%s\\n' \"$response\" | cut -d '|' -f 2)\n  if [ \"$response_id\" = \"$request_id\" ]; then ");
        if (!installFiles) install.append("case \"$response_state\" in stopped) /system/bin/sh " + quote(state + "/control-host.sh") + " " + quote(module) + " " + quote(state) + " --verify-stopped >/dev/null 9>&9 || exit 148; printf '%s\\n' \"$response\"; exit 0;; *) exit 148;; esac;");
        else install.append("printf '%s\\n' \"$response\"; case \"$response_state\" in ready) exit 0;; *) exit 148;; esac;");
        install.append(" fi\n");
        install.append("  tries=$((tries+1)); sleep 1\ndone\necho HOST_REQUEST_TIMEOUT; exit 149\n");
        return install.toString();
    }

    private static String configJson(int uid) {
        return "{\n" +
                "  \"socket_name\": \"@seraph.resources.v1\",\n" +
                "  \"allowed_uid\": " + uid + ",\n" +
                "  \"source_files_root\": \"/storage/emulated/0/Android/data/com.heavenburnsred/files\",\n" +
                "  \"max_clients\": 8,\n" +
                "  \"request_timeout_ms\": 3000\n" +
                "}\n";
    }

    String root(String command, long timeoutMs) throws Exception {
        String nativeLibraryDir = context.getApplicationInfo().nativeLibraryDir;
        if (nativeLibraryDir == null || nativeLibraryDir.length() == 0) throw new IOException("Root executable directory unavailable");
        File ksud = new File(nativeLibraryDir, "libseraph-ksud.so");
        if (!ksud.isFile() || !ksud.canExecute()) throw new IOException("KernelSU executable unavailable");
        if (command.contains("\nSERAPH_BROKER_INTERNAL\n")) throw new IOException("reserved Root broker delimiter");
        final String marker = "__SERAPH_ROOT_COMPLETE_" + java.util.UUID.randomUUID().toString().replace("-", "") + "=";
        String body = command.endsWith("\n") ? command : command + "\n";
        // Child shell status is authenticated by a per-call unpredictable local
        // marker. Some KSU debug frontends linger after the child exits; do not
        // block an acknowledged action until ColorOS kills its controller.
        String wrapped = "set +e\n" +
                "if /system/bin/sh /data/adb/modules/seraph_native_host/host.sh /data/adb/modules/seraph_native_host /data/adb/seraph/native-host --check-host >/dev/null 2>&1; then\n" +
                "seraph_host=$(cat /data/adb/seraph/native-host/host.pid)\n" +
                "nsenter -t \"$seraph_host\" -m -- /system/bin/sh <<'SERAPH_BROKER_INTERNAL'\n" + body +
                "SERAPH_BROKER_INTERNAL\n" +
                "else\n/system/bin/sh <<'SERAPH_BROKER_INTERNAL'\n" + body +
                "SERAPH_BROKER_INTERNAL\nfi\n" +
                "seraph_code=$?\nprintf '\n" + marker + "%s\n' \"$seraph_code\"\nexit \"$seraph_code\"\n";
        Process process = new ProcessBuilder(ksud.getAbsolutePath(), "debug", "su", "--global-mnt").redirectErrorStream(true).start();
        final ByteArrayOutputStream output = new ByteArrayOutputStream();
        final IOException[] readFailure = new IOException[1];
        final InputStream stream = process.getInputStream();
        Thread reader = new Thread(() -> {
            byte[] buffer = new byte[4096];
            try { int count; while ((count = stream.read(buffer)) >= 0) { if (count > 0) synchronized (output) {
                int keep = Math.min(count, 1024 * 1024 - output.size()); if (keep > 0) output.write(buffer, 0, keep);
            } } } catch (IOException error) { readFailure[0] = error; }
        }, "SeraphKernelSuOutput");
        reader.setDaemon(true); reader.start();
        try {
            try (OutputStream input = process.getOutputStream()) { input.write(wrapped.getBytes(StandardCharsets.UTF_8)); input.flush(); }
            long deadline = android.os.SystemClock.elapsedRealtime() + timeoutMs;
            while (android.os.SystemClock.elapsedRealtime() < deadline) {
                String text; synchronized (output) { text = new String(output.toByteArray(), StandardCharsets.UTF_8); }
                int at = text.lastIndexOf("\n" + marker);
                if (at >= 0) {
                    int start = at + 1 + marker.length(), end = text.indexOf('\n', start);
                    if (end >= 0) {
                        String codeText = text.substring(start, end).trim();
                        if (!codeText.matches("[0-9]{1,3}")) throw new IOException("invalid Root completion status");
                        int code = Integer.parseInt(codeText); String result = text.substring(0, at).trim();
                        // The child command has completed. Retire only our debug
                        // frontend, never independently hosted service processes.
                        if (process.isAlive()) process.destroyForcibly();
                        // ProcessPipeInputStream.close can wait on a concurrent
                        // blocked read. Never hold the controller on that monitor.
                        reader.join(2000L);
                        if (!reader.isAlive()) { try { stream.close(); } catch (IOException ignored) { } }
                        if (code != 0) {
                            String reason = result.substring(result.lastIndexOf('\n') + 1).trim();
                            if (reason.length() > 256) reason = reason.substring(0, 256);
                            throw new IOException("KernelSU Root action failed (" + code + "): " + reason);
                        }
                        return result;
                    }
                }
                if (!process.isAlive() && !reader.isAlive()) throw new IOException("Root child exited without completion proof");
                Thread.sleep(50L);
            }
            throw new IOException("Root completion unconfirmed; inspect actual state before retry");
        } catch (InterruptedException error) { Thread.currentThread().interrupt(); throw error; }
        finally { if (process.isAlive()) process.destroyForcibly(); if (!reader.isAlive()) { try { stream.close(); } catch (IOException ignored) { } } }
    }

    private static void writePrivate(File file, byte[] bytes) throws IOException {
        File parent = file.getParentFile();
        if (!parent.isDirectory() && !parent.mkdirs() && !parent.isDirectory()) throw new IOException("cannot create " + parent);
        FileOutputStream output = new FileOutputStream(file, false);
        try { output.write(bytes); output.flush(); } finally { output.close(); }
        if (!file.setReadable(false, false) || !file.setWritable(false, false) ||
                !file.setReadable(true, true) || !file.setWritable(true, true)) {
            throw new IOException("cannot set private permissions on " + file);
        }
    }

    private static String sha256(File file) throws Exception {
        MessageDigest digest = MessageDigest.getInstance("SHA-256");
        InputStream input = new FileInputStream(file);
        try {
            byte[] buffer = new byte[32768];
            int count;
            while ((count = input.read(buffer)) >= 0) if (count > 0) digest.update(buffer, 0, count);
        } finally { input.close(); }
        StringBuilder result = new StringBuilder(64);
        for (byte value : digest.digest()) result.append(String.format(Locale.ROOT, "%02x", value & 0xff));
        return result.toString();
    }

    private static String quote(String value) {
        return "'" + value.replace("'", "'\"'\"'") + "'";
    }
}
