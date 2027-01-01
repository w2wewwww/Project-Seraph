package org.seraph.manager;

import android.content.Context;
import java.io.File;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.seraph.offline.updates.UpdateContract;

/** Explicit Root option for devices whose system confirmation UI cannot finish a session. */
final class RootClientInstaller {
    private final Context context;
    private final RootResourceBroker root;
    RootClientInstaller(Context context) {
        this.context = context.getApplicationContext(); root = new RootResourceBroker(this.context);
    }
    private static String prefix() { return "set -eu\n[ \"$(id -u)\" = 0 ] || { echo root_required; exit 91; }\n"; }
    int create(UpdateContract.Bundle bundle) throws Exception {
        UpdateContract.require(bundle.hasProgram(), "root_install_client_bundle_required");
        long bytes = 0; for (UpdateContract.Entry entry : bundle.entries) if (entry.path.startsWith("apks/")) bytes += entry.bytes;
        UpdateContract.require(bytes > 0 && bytes <= UpdateContract.MAX_TOTAL, "root_install_payload_size");
        // MODE_FULL_INSTALL, replacement enabled, fixed current Android user.
        // The platform still checks every APK signature and the complete split graph.
        String value = root.root(prefix() + "pm install-create -r -d --user " + context.getApplicationInfo().uid / 100000 + " -S " + bytes + "\n", 30000L);
        Matcher match = Pattern.compile("^Success: created install session \\[([0-9]+)\\]$").matcher(value);
        UpdateContract.require(match.matches(), "root_install_session_create");
        int id = Integer.parseInt(match.group(1)); UpdateContract.require(id > 0, "root_install_session_id"); return id;
    }
    void writeAndCommit(int id, File stage, UpdateContract.Bundle bundle) throws Exception {
        UpdateContract.require(id > 0 && bundle.hasProgram() && stage.getAbsoluteFile().equals(stage.getCanonicalFile()) &&
                stage.getName().matches("stage-[a-f0-9-]{36}"), "root_install_stage_boundary");
        StringBuilder script = new StringBuilder(prefix());
        script.append("[ -d ").append(RootUpdateFiles.quote(stage.getPath())).append(" ] && [ ! -L ")
                .append(RootUpdateFiles.quote(stage.getPath())).append(" ] || { echo root_install_stage_invalid; exit 92; }\n");
        String apks = new File(stage, "apks").getPath();
        script.append("[ -d ").append(RootUpdateFiles.quote(apks)).append(" ] && [ ! -L ")
                .append(RootUpdateFiles.quote(apks)).append(" ] && [ \"$(stat -c '%u:%a' ")
                .append(RootUpdateFiles.quote(apks)).append(")\" = '").append(context.getApplicationInfo().uid)
                .append(":700' ] || { echo root_install_apk_directory_invalid; exit 92; }\n");
        for (UpdateContract.Entry entry : bundle.entries) if (entry.path.startsWith("apks/")) {
            String name = entry.path.substring(5); File source = new File(stage, entry.path);
            UpdateContract.require(name.equals("base.apk") || name.matches("split_[A-Za-z0-9_.-]+\\.apk"), "root_install_apk_name");
            script.append("src=").append(RootUpdateFiles.quote(source.getAbsolutePath())).append("\n")
                    .append("[ -f \"$src\" ] && [ ! -L \"$src\" ] && [ \"$(stat -c '%u:%a:%h:%s' \"$src\")\" = '")
                    .append(context.getApplicationInfo().uid).append(":600:1:").append(entry.bytes)
                    .append("' ] && [ \"$(sha256sum \"$src\" | cut -d ' ' -f 1)\" = ")
                    .append(RootUpdateFiles.quote(entry.sha256)).append(" ] || { echo root_install_source_changed; exit 93; }\n")
                    .append("pm install-write -S ").append(entry.bytes).append(' ').append(id).append(' ')
                    .append(RootUpdateFiles.quote(name)).append(" \"$src\"\n");
        }
        script.append("pm install-commit ").append(id).append("\necho root_client_install_committed\n");
        String result = root.root(script.toString(), 600000L);
        UpdateContract.require(result.endsWith("root_client_install_committed"), "root_install_commit_unconfirmed");
    }
    boolean active(int id) throws Exception {
        UpdateContract.require(id > 0, "root_install_session_id");
        // Consume the whole dump: an early grep/awk exit makes dumpsys emit
        // a broken-pipe diagnostic into the merged Root command output.
        String script = prefix() + "dumpsys package installs | awk '/^[[:space:]]*Active install sessions:$/ {available=1} " +
                "/^[[:space:]]*Active Session " + id + ":$/ {active=1} END {if (!available) print \"unavailable\"; else print active ? \"active\" : \"missing\"}'\n";
        String value = root.root(script, 30000L);
        UpdateContract.require(value.equals("active") || value.equals("missing"), "root_install_session_query"); return value.equals("active");
    }
    boolean sealed(int id) throws Exception {
        UpdateContract.require(id > 0, "root_install_session_id");
        String script = prefix() + "dumpsys package installs | awk '/^[[:space:]]*Active Session " + id +
                ":$/ {inside=1; next} inside && /^[[:space:]]*(Active Session [0-9]+:|Finalized install sessions:|Historical install sessions:|Legacy install sessions:)/ {inside=0} inside && /(^|[[:space:]])(mSealed|sealed|isSealed)=true/ {sealed=1} END {print sealed ? \"sealed\" : \"open\"}'\n";
        String value = root.root(script, 30000L); UpdateContract.require(value.equals("sealed") || value.equals("open"), "root_install_session_sealed_query");
        return value.equals("sealed");
    }
    void abandon(int id) throws Exception {
        UpdateContract.require(id > 0, "root_install_session_id"); root.root(prefix() + "pm install-abandon " + id + "\n", 30000L);
    }
}
