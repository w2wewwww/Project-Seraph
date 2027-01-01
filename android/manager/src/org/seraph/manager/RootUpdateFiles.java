package org.seraph.manager;

import android.content.Context;
import android.util.Base64;
import java.io.File;
import java.nio.charset.StandardCharsets;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Narrow Root transactions: clone update metadata, verified catalogs and allowlisted resource files. */
final class RootUpdateFiles {
    static final String BUILTIN = "builtin";
    static final class Pointer {
        final String digest, fileSha;
        final byte[] raw;
        final JSONObject selection;
        Pointer(String digest, String fileSha, byte[] raw, JSONObject selection) { this.digest = digest; this.fileSha = fileSha; this.raw = raw; this.selection = selection; }
    }
    private final Context context;
    private final RootResourceBroker root;
    RootUpdateFiles(Context context) { this.context = context.getApplicationContext(); root = new RootResourceBroker(context); }
    static byte[] pointerBytes(String digest) throws Exception {
        UpdateContract.require(BUILTIN.equals(digest) || UpdateContract.hex(digest, 64), "resource_pointer_digest");
        return (new JSONObject().put("schemaVersion", 1).put("selectionSha256", digest).toString() + "\n").getBytes(StandardCharsets.UTF_8);
    }
    static String quote(String value) { return "'" + value.replace("'", "'\\''") + "'"; }
    private void clientBoundary(InstalledClient client) throws Exception {
        int user = context.getApplicationInfo().uid / 100000;
        UpdateContract.require(client != null && client.app.uid >= 10000 && client.app.uid / 100000 == user &&
                (client.app.dataDir.equals("/data/user/" + user + "/" + UpdateContract.PACKAGE) ||
                 user == 0 && client.app.dataDir.equals("/data/data/" + UpdateContract.PACKAGE)), "clone_update_directory_boundary");
        try { UpdateContract.require(context.getPackageManager().getApplicationInfo("com.heavenburnsred", 0).uid != client.app.uid,
                "official_clone_uid_overlap"); } catch (android.content.pm.PackageManager.NameNotFoundException absent) { }
    }
    private String checkParents(InstalledClient client, String relative, boolean mayBeMissing) {
        StringBuilder script = new StringBuilder("set -eu\ntest \"$(id -u)\" = 0 || { echo root_required; exit 91; }\n");
        String path = client.app.dataDir;
        script.append("[ -d ").append(quote(path)).append(" ] && [ ! -L ").append(quote(path)).append(" ] && [ \"$(stat -c '%u' ")
                .append(quote(path)).append(")\" = ").append(client.app.uid).append(" ] || { echo clone_data_directory_invalid; exit 92; }\n");
        String[] parts = relative.split("/");
        for (int i = 0; i < parts.length - 1; i++) {
            path += "/" + parts[i];
            if (mayBeMissing) script.append("if [ ! -e ").append(quote(path)).append(" ] && [ ! -L ").append(quote(path)).append(" ]; then echo missing; exit 0; fi\n");
            script.append("[ -d ").append(quote(path)).append(" ] && [ ! -L ").append(quote(path)).append(" ] && [ \"$(stat -c '%u' ")
                    .append(quote(path)).append(")\" = ").append(client.app.uid).append(" ] || { echo clone_update_parent_invalid; exit 93; }\n");
        }
        return script.toString();
    }
    private byte[] readSmall(InstalledClient client, String relative, int maximum, boolean optional) throws Exception {
        clientBoundary(client);
        UpdateContract.require(relative.matches("files/SeraphUpdates/(?:current\\.json|previous\\.json|updating\\.json|releases/[a-f0-9]{64}/(?:selection\\.json|selection\\.sig|signer\\.der))"),
                "resource_read_path_boundary");
        String path = client.app.dataDir + "/" + relative;
        String script = checkParents(client, relative, optional) +
                "file=" + quote(path) + "\n" +
                "if [ ! -e \"$file\" ] && [ ! -L \"$file\" ]; then echo missing; exit 0; fi\n" +
                "[ -f \"$file\" ] && [ ! -L \"$file\" ] && [ \"$(stat -c '%u:%a:%h' \"$file\")\" = '" + client.app.uid + ":600:1' ] || { echo resource_private_file_invalid; exit 94; }\n" +
                "size=$(stat -c '%s' \"$file\"); [ \"$size\" -gt 0 ] && [ \"$size\" -le " + maximum + " ] || { echo resource_private_size_invalid; exit 95; }\n" +
                "before=$(stat -c '%d:%i:%s:%Y' \"$file\"); base64 \"$file\" | tr -d '\\n'; printf '\\n'; " +
                "[ \"$before\" = \"$(stat -c '%d:%i:%s:%Y' \"$file\")\" ] || { echo resource_private_file_changed; exit 96; }\n";
        String output = root.root(script, 20000L);
        if (output.equals("missing")) { UpdateContract.require(optional, "resource_selection_file_missing"); return null; }
        byte[] bytes = Base64.decode(output, Base64.DEFAULT);
        UpdateContract.require(bytes.length > 0 && bytes.length <= maximum, "resource_private_read_boundary"); return bytes;
    }
    Pointer read(InstalledClient client, UpdateRegistry registry, boolean previous) throws Exception {
        byte[] raw = readSmall(client, "files/SeraphUpdates/" + (previous ? "previous.json" : "current.json"), 2048, true);
        if (raw == null) {
            UpdateContract.require(!previous, "resource_rollback_unavailable");
            return new Pointer(BUILTIN, "missing", pointerBytes(BUILTIN), null);
        }
        JSONObject value = new JSONObject(new String(raw, StandardCharsets.UTF_8));
        String digest = value.getString("selectionSha256");
        UpdateContract.require(UpdateContract.integer(value, "schemaVersion") == 1 && value.length() == 2 &&
                (BUILTIN.equals(digest) || UpdateContract.hex(digest, 64)), "resource_pointer_boundary");
        JSONObject selection = null;
        if (!BUILTIN.equals(digest)) {
            String path = "files/SeraphUpdates/releases/" + digest + "/";
            byte[] header = readSmall(client, path + "selection.json", UpdateContract.MAX_HEADER, false);
            UpdateContract.require(UpdateContract.sha256(header).equals(digest), "resource_selection_digest");
            UpdateContract.verifySignature(header, readSmall(client, path + "selection.sig", 1024, false),
                    readSmall(client, path + "signer.der", 4096, false), registry.signer);
            selection = UpdateContract.parseSelection(header);
        }
        return new Pointer(digest, UpdateContract.sha256(raw), raw, selection);
    }
    void requireStopped(InstalledClient client) throws Exception {
        clientBoundary(client);
        root.root("set -eu\n[ \"$(id -u)\" = 0 ] || exit 91\n" + stoppedScript(client.app.uid), 20000L);
    }
    static String stoppedScript(int uid) {
        return "running=$(ps -A -o UID,PID,NAME | awk '$1 == " + uid + " {print $2}'); " +
                "[ -z \"$running\" ] || { echo clone_is_running_exit_game_before_update; exit 97; }\n";
    }
    private String transactionPrefix(InstalledClient client) throws Exception {
        clientBoundary(client);
        String files = client.app.dataDir + "/files", updates = files + "/SeraphUpdates";
        return "set -eu\nset -f\n[ \"$(id -u)\" = 0 ] || { echo root_required; exit 91; }\n" +
                "data=" + quote(client.app.dataDir) + "\nfiles=" + quote(files) + "\nupdates=" + quote(updates) + "\nuid=" + client.app.uid + "\n" +
                "[ -d \"$data\" ] && [ ! -L \"$data\" ] && [ \"$(stat -c '%u' \"$data\")\" = \"$uid\" ] || { echo clone_data_invalid; exit 92; }\n" +
                "private_dir() { d=\"$1\"; if [ ! -e \"$d\" ] && [ ! -L \"$d\" ]; then mkdir -m 700 \"$d\"; chown \"$uid:$uid\" \"$d\"; restorecon -F \"$d\"; fi; " +
                "[ -d \"$d\" ] && [ ! -L \"$d\" ] && [ \"$(stat -c '%u' \"$d\")\" = \"$uid\" ] || { echo unsafe_private_directory; exit 93; }; chmod 700 \"$d\"; }\n" +
                "private_dir \"$files\"; private_dir \"$updates\"\n" +
                "label=$(ls -Zd \"$files\" | awk '{print $1}')\n" +
                "lock=\"$updates/update.lock\"; if [ -e \"$lock\" ] || [ -L \"$lock\" ]; then [ -f \"$lock\" ] && [ ! -L \"$lock\" ] && [ \"$(stat -c '%u:%a:%h' \"$lock\")\" = \"$uid:600:1\" ] || { echo unsafe_update_lock; exit 94; }; fi\n" +
                "exec 9>\"$lock\"; chown \"$uid:$uid\" \"$lock\"; chmod 600 \"$lock\"; chcon \"$label\" \"$lock\"; flock -n 9 9>&9 || { echo resource_update_busy; exit 95; }\n" +
                stoppedScript(client.app.uid) +
                "tmp=; marker=\"$updates/updating.json\"\n" +
                "[ ! -L \"$marker\" ] && { [ ! -e \"$marker\" ] || { [ -f \"$marker\" ] && [ \"$(stat -c '%u:%a:%h' \"$marker\")\" = \"$uid:600:1\" ] && [ \"$(stat -c '%s' \"$marker\")\" -le 4096 ]; }; } || { echo unsafe_update_marker; exit 96; }\n" +
                "keep_marker=0; if [ -e \"$marker\" ] && grep -Eq '\"state\"[[:space:]]*:[[:space:]]*\"client-installing\"' \"$marker\"; then keep_marker=1; fi\n" +
                "if [ \"$keep_marker\" = 0 ]; then printf '%s\\n' '{\"schemaVersion\":1,\"state\":\"updating\"}' > \"$marker\"; chown \"$uid:$uid\" \"$marker\"; chmod 600 \"$marker\"; chcon \"$label\" \"$marker\"; fi\n" +
                "trap 'if [ -n \"$tmp\" ]; then rm -f -- \"$tmp\"; fi; if [ \"$keep_marker\" = 0 ]; then rm -f -- \"$marker\"; fi' EXIT\n" +
                "put() { src=\"$1\" dst=\"$2\" expected=\"$3\" size=\"$4\" privacy=\"$5\" immutable=\"$6\"; " +
                "[ -f \"$src\" ] && [ ! -L \"$src\" ] && [ \"$(stat -c '%s' \"$src\")\" = \"$size\" ] || { echo update_source_invalid; exit 100; }; " +
                "if [ -e \"$dst\" ] || [ -L \"$dst\" ]; then [ -f \"$dst\" ] && [ ! -L \"$dst\" ] && [ \"$(stat -c '%h' \"$dst\")\" = 1 ] || { echo update_destination_invalid; exit 101; }; " +
                "if [ \"$privacy\" = private ]; then [ \"$(stat -c '%u:%a' \"$dst\")\" = \"$uid:600\" ] || { echo update_destination_owner; exit 102; }; fi; " +
                "if [ \"$(sha256sum \"$dst\" | cut -d ' ' -f 1)\" = \"$expected\" ] || { case \"$dst\" in */com.unity.addressables/catalog_*.hash) clean_dst=$(tr -d '\\r\\n' < \"$dst\"); clean_src=$(tr -d '\\r\\n' < \"$src\"); [ \"${#clean_dst}\" -eq 32 ] && [ \"${#clean_src}\" -eq 32 ] && printf '%s' \"$clean_dst\" | grep -Eq '^[a-f0-9]{32}$' && [ \"$clean_dst\" = \"$clean_src\" ];; *) false;; esac; }; then if [ \"$privacy\" = external ]; then chown \"$uid:$uid\" \"$dst\"; chmod 600 \"$dst\"; fi; return; fi; " +
                "[ \"$immutable\" != yes ] || { echo existing_resource_hash_conflict; exit 103; }; fi; " +
                "tmp=\"$dst.seraph-new\"; [ ! -e \"$tmp\" ] && [ ! -L \"$tmp\" ] || { echo unsafe_update_temporary; exit 104; }; " +
                "cp \"$src\" \"$tmp\"; [ \"$(stat -c '%s' \"$tmp\")\" = \"$size\" ] && [ \"$(sha256sum \"$tmp\" | cut -d ' ' -f 1)\" = \"$expected\" ] || { echo update_copy_hash_mismatch; exit 105; }; " +
                "if [ \"$privacy\" = private ]; then chown \"$uid:$uid\" \"$tmp\"; chmod 600 \"$tmp\"; chcon \"$label\" \"$tmp\"; elif [ \"$privacy\" = external ]; then chown \"$uid:$uid\" \"$tmp\"; chmod 600 \"$tmp\"; fi; mv -f \"$tmp\" \"$dst\"; tmp=; }\n";
    }
    private static String put(File source, String destination, String privacy, boolean immutable) throws Exception {
        return "put " + quote(source.getAbsolutePath()) + " " + quote(destination) + " " + UpdateStorage.hash(source) + " " +
                source.length() + " " + privacy + " " + (immutable ? "yes" : "no") + "\n";
    }
    private static String guard(Pointer expected) {return guard(expected,false);}
    private static String guard(Pointer expected, boolean previous) {
        return "current=\"$updates/"+(previous?"previous":"current")+".json\"\n" +
                "if [ -e \"$current\" ] || [ -L \"$current\" ]; then [ -f \"$current\" ] && [ ! -L \"$current\" ] && " +
                "[ \"$(sha256sum \"$current\" | cut -d ' ' -f 1)\" = " + quote(expected.fileSha) + " ] || { echo resource_pointer_changed; exit 106; }; " +
                "else [ " + quote(expected.fileSha) + " = missing ] || { echo resource_pointer_changed; exit 106; }; fi\n";
    }
    static boolean publicationRequired(String digest, String fileSha, String before, String beforeFileSha, String target) throws Exception {
        UpdateContract.require(UpdateContract.hex(target,64),"resource_publication_target");
        if(digest.equals(target))return false;
        if(before!=null)UpdateContract.require(digest.equals(before)&&fileSha.equals(beforeFileSha),"resource_publication_source_changed");
        return true;
    }
    void publish(InstalledClient client, UpdateRegistry registry, File stage, UpdateContract.Bundle bundle) throws Exception {
        publish(client,registry,stage,bundle,null,null);
    }
    void publish(InstalledClient client, UpdateRegistry registry, File stage, UpdateContract.Bundle bundle, String before, String beforeFileSha) throws Exception {
        String digest = UpdateContract.sha256(bundle.rawSelection); Pointer current = read(client, registry, false);
        if (!publicationRequired(current.digest,current.fileSha,before,beforeFileSha,digest)) {
            repairExternalCatalog(client,stage,bundle);
            return; // Preserve the rollback slot after a committed retry.
        }
        File next = new File(stage, "next-pointer.json"), previous = new File(stage, "old-pointer.json");
        UpdateStorage.write(next, pointerBytes(digest)); UpdateStorage.write(previous, current.raw);
        String external = "/storage/emulated/" + (client.app.uid / 100000) + "/Android/data/" + UpdateContract.PACKAGE + "/files";
        String release = client.app.dataDir + "/files/SeraphUpdates/releases/" + digest;
        StringBuilder script = new StringBuilder(transactionPrefix(client)).append(guard(current));
        script.append("private_dir \"$updates/releases\"; private_dir ").append(quote(release)).append("\n");
        for (String name : new String[] {"selection.json", "selection.sig", "signer.der"}) script.append(put(new File(stage, name), release + "/" + name, "private", true));
        StringBuilder plan = new StringBuilder();
        for (UpdateContract.Entry entry : bundle.entries) if (entry.path.startsWith("resources/")) {
            String relative = entry.path.equals("resources/catalog.bin") ? "com.unity.addressables/catalog_" + bundle.selection.getString("catalogId") + ".bin" :
                    entry.path.equals("resources/catalog.hash") ? "com.unity.addressables/catalog_" + bundle.selection.getString("catalogId") + ".hash" : entry.path.substring("resources/cache/".length());
            plan.append(entry.path).append('|').append(relative).append('|').append(entry.sha256).append('|').append(entry.bytes).append('\n');
        }
        File planFile = new File(stage, "resource-plan.txt"); UpdateStorage.write(planFile, plan.toString().getBytes(StandardCharsets.US_ASCII));
        script.append("external=").append(quote(external)).append("\nstage=").append(quote(stage.getAbsolutePath())).append("\n");
        script.append("for d in ").append(quote("/storage/emulated/" + client.app.uid / 100000)).append(' ')
                .append(quote("/storage/emulated/" + client.app.uid / 100000 + "/Android")).append(' ')
                .append(quote("/storage/emulated/" + client.app.uid / 100000 + "/Android/data")).append("; do [ -d \"$d\" ] && [ ! -L \"$d\" ] || { echo external_parent_invalid; exit 107; }; done\n");
        script.append("external_dir() { d=\"$1\"; if [ ! -e \"$d\" ] && [ ! -L \"$d\" ]; then mkdir -m 700 \"$d\"; fi; [ -d \"$d\" ] && [ ! -L \"$d\" ] || { echo external_directory_invalid; exit 108; }; chown \"$uid:$uid\" \"$d\"; chmod u+rwx \"$d\"; }\n");
        script.append("external_dir ").append(quote(external.substring(0, external.lastIndexOf('/')))).append("; external_dir \"$external\"\n");
        script.append("[ \"$(sha256sum ").append(quote(planFile.getAbsolutePath())).append(" | cut -d ' ' -f 1)\" = ")
                .append(UpdateStorage.hash(planFile)).append(" ] || { echo update_plan_changed; exit 109; }\n");
        script.append("while IFS='|' read -r src rel hash bytes; do\n");
        script.append("printf '%s\\n' \"$rel\" | grep -Eq '^(com\\.unity\\.addressables/catalog_").append(bundle.selection.getString("catalogId"))
                .append("\\.(bin|hash)|UnityCache/Shared/[a-f0-9]{32}/[a-f0-9]{32}/__(data|info)|Sound/[A-F0-9]{32})$' || { echo resource_plan_path; exit 110; }\n");
        script.append("case \"$rel\" in com.unity.addressables/*.bin) [ \"$src\" = resources/catalog.bin ] || exit 111;; com.unity.addressables/*.hash) [ \"$src\" = resources/catalog.hash ] || exit 111;; *) [ \"$src\" = \"resources/cache/$rel\" ] || exit 111;; esac\n");
        script.append("printf '%s\\n' \"$hash\" | grep -Eq '^[a-f0-9]{64}$' || exit 112; printf '%s\\n' \"$bytes\" | grep -Eq '^[0-9]+$' || exit 112\n");
        script.append("parent=${rel%/*}; old_ifs=$IFS; IFS=/; set -- $parent; IFS=$old_ifs; path=\"$external\"; for part; do path=\"$path/$part\"; external_dir \"$path\"; done\n");
        script.append("put \"$stage/$src\" \"$external/$rel\" \"$hash\" \"$bytes\" external yes\ndone < ").append(quote(planFile.getAbsolutePath())).append("\nsync\n");
        script.append(put(previous, client.app.dataDir + "/files/SeraphUpdates/previous.json", "private", false));
        script.append("sync\n").append(put(next, client.app.dataDir + "/files/SeraphUpdates/current.json", "private", false)).append("sync\necho resource_selection_committed\n");
        root.root(script.toString(), 600000L);
    }
    private void repairExternalCatalog(InstalledClient client, File stage, UpdateContract.Bundle bundle) throws Exception {
        String base="/storage/emulated/"+(client.app.uid/100000)+"/Android/data/"+UpdateContract.PACKAGE+"/files";
        String catalogDirectory=base+"/com.unity.addressables",id=bundle.selection.getString("catalogId");
        StringBuilder script=new StringBuilder(transactionPrefix(client));
        for(String directory:new String[]{"/storage/emulated/"+(client.app.uid/100000),"/storage/emulated/"+(client.app.uid/100000)+"/Android",
                "/storage/emulated/"+(client.app.uid/100000)+"/Android/data",base})
            script.append("[ -d ").append(quote(directory)).append(" ] && [ ! -L ").append(quote(directory)).append(" ] || { echo external_parent_invalid; exit 107; }\n");
        script.append("external_dir() { d=\"$1\"; if [ ! -e \"$d\" ] && [ ! -L \"$d\" ]; then mkdir -m 700 \"$d\"; fi; " +
                "[ -d \"$d\" ] && [ ! -L \"$d\" ] || { echo external_directory_invalid; exit 108; }; chown \"$uid:$uid\" \"$d\"; chmod u+rwx \"$d\"; }\n")
                .append("external_dir ").append(quote(catalogDirectory)).append('\n')
                .append(put(new File(stage,"resources/catalog.bin"),catalogDirectory+"/catalog_"+id+".bin","external",true))
                .append(put(new File(stage,"resources/catalog.hash"),catalogDirectory+"/catalog_"+id+".hash","external",true))
                .append("sync\necho resource_catalog_permissions_repaired\n");
        root.root(script.toString(),90000L);
    }
    void rollback(InstalledClient client, UpdateRegistry registry, File stage) throws Exception {
        Pointer current = read(client, registry, false), previous = read(client, registry, true);
        rollback(client,stage,current,previous);
    }
    static boolean rollbackRequired(String current, String expected, String before) throws Exception {
        UpdateContract.require(UpdateContract.hex(expected,64)&&(BUILTIN.equals(before)||UpdateContract.hex(before,64)),"resource_rollback_identity");
        if(current.equals(before))return false;
        UpdateContract.require(current.equals(expected),"resource_rollback_external_selection_changed");return true;
    }
    void verifyCatalog(InstalledClient client, JSONObject selection) throws Exception {
        clientBoundary(client);UpdateContract.parseSelection((selection.toString()+"\n").getBytes(StandardCharsets.UTF_8));
        String base="/storage/emulated/"+(client.app.uid/100000),path=base+"/Android/data/"+UpdateContract.PACKAGE+"/files/com.unity.addressables";
        StringBuilder script=new StringBuilder("set -eu\n[ \"$(id -u)\" = 0 ] || exit 91\n");
        for(String directory:new String[]{base,base+"/Android",base+"/Android/data",base+"/Android/data/"+UpdateContract.PACKAGE,
                base+"/Android/data/"+UpdateContract.PACKAGE+"/files",path})
            script.append("[ -d ").append(quote(directory)).append(" ] && [ ! -L ").append(quote(directory)).append(" ] || { echo resource_catalog_parent; exit 114; }\n");
        script.append("bin=").append(quote(path+"/catalog_"+selection.getString("catalogId")+".bin")).append("\nhash=")
                .append(quote(path+"/catalog_"+selection.getString("catalogId")+".hash")).append("\n")
                .append("[ -f \"$bin\" ] && [ ! -L \"$bin\" ] && [ -f \"$hash\" ] && [ ! -L \"$hash\" ] || { echo resource_catalog_pair_missing; exit 115; }\n")
                .append("uid=").append(client.app.uid).append("\n[ \"$(stat -c '%u:%a:%h' \"$bin\")\" = \"$uid:600:1\" ] && [ \"$(stat -c '%u:%a:%h' \"$hash\")\" = \"$uid:600:1\" ] || { echo resource_catalog_permissions; exit 116; }\n")
                .append("size=$(stat -c '%s' \"$bin\"); hsize=$(stat -c '%s' \"$hash\"); [ \"$size\" -ge 32 ] && [ \"$size\" -le 67108864 ] && [ \"$hsize\" -gt 0 ] && [ \"$hsize\" -le 128 ] || exit 116\n")
                .append("before=$(stat -c '%d:%i:%s:%Y' \"$bin\"); hbefore=$(stat -c '%d:%i:%s:%Y' \"$hash\")\n")
                .append("[ \"$(sha256sum \"$bin\" | cut -d ' ' -f 1)\" = ").append(quote(selection.getString("catalogSha256"))).append(" ] && ")
                .append("[ \"$(md5sum \"$bin\" | cut -d ' ' -f 1)\" = ").append(quote(selection.getString("catalogMd5"))).append(" ] && ")
                .append("[ \"$(cat \"$hash\" | tr -d '\\r\\n')\" = ").append(quote(selection.getString("catalogMd5"))).append(" ] || { echo resource_catalog_integrity; exit 117; }\n")
                .append("[ \"$before\" = \"$(stat -c '%d:%i:%s:%Y' \"$bin\")\" ] && [ \"$hbefore\" = \"$(stat -c '%d:%i:%s:%Y' \"$hash\")\" ] || { echo resource_catalog_changed; exit 118; }\n")
                .append("echo resource_catalog_verified\n");
        root.root(script.toString(),90000L);
    }
    void rollbackPublished(InstalledClient client, UpdateRegistry registry, File stage, String expected, String before) throws Exception {
        Pointer current=read(client,registry,false);
        if(!rollbackRequired(current.digest,expected,before))return; // Recovery after the active pointer was already restored.
        Pointer previous=read(client,registry,true);
        UpdateContract.require(previous.digest.equals(before),"resource_rollback_previous_changed");
        rollback(client,stage,current,previous);
        UpdateContract.require(read(client,registry,false).digest.equals(before),"resource_rollback_unconfirmed");
    }
    private void rollback(InstalledClient client, File stage, Pointer current, Pointer previous) throws Exception {
        File next = new File(stage, "rollback-next.json"), old = new File(stage, "rollback-old.json");
        UpdateStorage.write(next, previous.raw); UpdateStorage.write(old, current.raw);
        // Commit current first: interruption must not consume the only old pointer before restoring it.
        String script = transactionPrefix(client) + guard(current) + guard(previous,true) +
                put(next, client.app.dataDir + "/files/SeraphUpdates/current.json", "private", false) + "sync\n" +
                put(old, client.app.dataDir + "/files/SeraphUpdates/previous.json", "private", false) + "sync\necho resource_selection_rolled_back\n";
        root.root(script, 60000L);
    }
    void selectProgramBuiltin(InstalledClient client, UpdateRegistry registry, File stage) throws Exception {
        // Resource selections survive client replacement. A user may import or
        // roll back any verified catalog independently of the current program.
        read(client, registry, false);
    }
    void publishSdk(InstalledClient client, File source) throws Exception {
        String script = transactionPrefix(client) + put(source, client.app.dataDir + "/files/seraph-sdk-client.json", "private", false) + "sync\necho sdk_client_config_committed\n";
        root.root(script, 30000L);
    }
    private byte[] clientMarker(InstalledClient client) throws Exception { return readSmall(client, "files/SeraphUpdates/updating.json", 4096, true); }
    void beginClientInstall(InstalledClient client, File stage, UpdateContract.Bundle bundle) throws Exception {
        byte[] existing = clientMarker(client);
        if (existing != null) {
            JSONObject marker = new JSONObject(new String(existing, StandardCharsets.UTF_8));
            UpdateContract.require(marker.optString("state").equals("client-installing") && marker.optString("bundleId").equals(bundle.id), "client_update_marker_requires_resume");
            return;
        }
        File source = new File(stage, "client-install-marker.json");
        UpdateStorage.writeJson(source, new JSONObject().put("schemaVersion", 1).put("state", "client-installing").put("bundleId", bundle.id)
                .put("programProfileId", bundle.manifest.getJSONObject("program").getString("profileId")));
        String script = transactionPrefix(client) + put(source, client.app.dataDir + "/files/SeraphUpdates/updating.json", "private", false) +
                "keep_marker=1\nsync\necho client_install_marker_committed\n";
        root.root(script, 30000L);
    }
    void finishClientInstall(InstalledClient client, UpdateContract.Bundle bundle) throws Exception {
        byte[] raw = clientMarker(client); if (raw == null) return;
        JSONObject marker = new JSONObject(new String(raw, StandardCharsets.UTF_8));
        UpdateContract.require(marker.optString("state").equals("client-installing") && marker.optString("bundleId").equals(bundle.id), "client_update_marker_identity");
        String script = transactionPrefix(client) + "[ \"$(sha256sum \"$marker\" | cut -d ' ' -f 1)\" = " + UpdateContract.sha256(raw) +
                " ] || { echo client_update_marker_changed; exit 113; }\nrm -f -- \"$marker\"; keep_marker=0; sync\necho client_install_marker_cleared\n";
        root.root(script, 30000L);
    }
}
