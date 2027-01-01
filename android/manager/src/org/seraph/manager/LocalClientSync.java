package org.seraph.manager;

import android.content.Context;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.os.StatFs;
import android.system.Os;
import android.system.OsConstants;
import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import java.util.zip.ZipOutputStream;
import org.json.JSONArray;
import org.json.JSONObject;
import org.seraph.offline.updates.BinaryPatch;
import org.seraph.offline.updates.ManifestIdentity;
import org.seraph.offline.updates.StoredApk;
import org.seraph.offline.updates.UpdateContract;

/** Reads only installed official APKs, rebuilding and signing inside manager-private staging. */
final class LocalClientSync {
    interface Progress { void update(String message) throws Exception; }
    private final Context context;
    private final UpdateRegistry registry;
    LocalClientSync(Context context, UpdateRegistry registry) { this.context = context; this.registry = registry; }
    boolean matchesInstalled(InstalledClient installed, JSONObject program) throws Exception {
        ClientTemplate template = new ClientTemplate(context);
        return installed.supportsResources() && template.identity.equals(installed.profile.optString("clientTemplateSha256")) &&
                UpdateContract.sameFingerprint(UpdateRegistry.fingerprint(installed.program), UpdateRegistry.fingerprint(program));
    }
    static PackageInfo official(Context context) throws Exception {
        PackageInfo result = context.getPackageManager().getPackageInfo("com.heavenburnsred", 0);
        UpdateContract.require(result.applicationInfo != null && result.applicationInfo.uid >= 10000 &&
                result.applicationInfo.uid / 100000 == android.os.Process.myUid() / 100000, "local_official_package_boundary"); return result;
    }
    static List<File> paths(PackageInfo info) throws Exception {
        List<File> result = new ArrayList<>(); result.add(new File(info.applicationInfo.sourceDir));
        if (info.applicationInfo.splitSourceDirs != null) for (String path : info.applicationInfo.splitSourceDirs) result.add(new File(path));
        UpdateContract.require(result.size() > 0 && result.size() <= 64, "local_official_apk_count"); Set<String> seen = new HashSet<>();
        for (File file : result) UpdateContract.require(file.getAbsolutePath().matches("/data/app/(?:[A-Za-z0-9_+=.~-]+/){1,3}(?:base|split_[A-Za-z0-9_.-]+)\\.apk") &&
                !file.getAbsolutePath().contains("..") && file.getCanonicalFile().equals(file.getAbsoluteFile()) && seen.add(file.getPath()), "local_official_apk_path");
        return result;
    }
    File readable(File source, File stage) throws Exception {
        try (InputStream input = new java.io.FileInputStream(source)) { if (input.read() >= 0) return source; }
        catch (java.io.IOException denied) { /* Root fallback copies only this explicit installed APK. */ }
        File directory = new File(stage, "official-apks"); UpdateStorage.directory(directory); File target = new File(directory, source.getName());
        UpdateContract.require(!target.exists(), "local_official_copy_destination"); int uid = android.os.Process.myUid();
        String script = "set -eu\n[ \"$(id -u)\" = 0 ] || exit 91\n" +
                "src=" + RootUpdateFiles.quote(source.getPath()) + "\ndst=" + RootUpdateFiles.quote(target.getPath()) + "\n" +
                "[ -f \"$src\" ] && [ ! -L \"$src\" ] && [ \"$(stat -c '%h' \"$src\")\" = 1 ] || { echo official_apk_boundary; exit 92; }\n" +
                "[ -d " + RootUpdateFiles.quote(directory.getPath()) + " ] && [ ! -L " + RootUpdateFiles.quote(directory.getPath()) +
                " ] && [ \"$(stat -c '%u:%a' " + RootUpdateFiles.quote(directory.getPath()) + ")\" = '" + uid + ":700' ] || exit 93\n" +
                "[ ! -e \"$dst\" ] && [ ! -L \"$dst\" ] || exit 94\nbefore=$(stat -c '%d:%i:%s:%Y' \"$src\")\n" +
                "umask 077; cp \"$src\" \"$dst\"; chown " + uid + ":" + uid + " \"$dst\"; chmod 600 \"$dst\"; restorecon -F \"$dst\"\n" +
                "[ \"$before\" = \"$(stat -c '%d:%i:%s:%Y' \"$src\")\" ] || { echo official_apk_changed; exit 95; }\necho official_apk_copied\n";
        UpdateContract.require(new RootResourceBroker(context).root(script, 300000L).equals("official_apk_copied"), "local_official_copy_unconfirmed"); return target;
    }
    void prepare(File stage, Progress progress) throws Exception {
        PackageInfo source = official(context); List<File> originalPaths = paths(source);
        ClientTemplate template = new ClientTemplate(context);
        ClientSigningKey key = new ClientSigningKey(context); UpdateContract.require(key.ready(), "client_signing_key_setup_required");
        Map<String, File> readable = new LinkedHashMap<>(); Map<String, String> hashes = new HashMap<>();
        long sourceBytes = 0;
        for (File path : originalPaths) {
            File file = readable(path, stage);
            try (ZipFile archive = new ZipFile(file)) {
                ManifestIdentity identity = ManifestIdentity.read(InstalledClient.readEntry(archive, "AndroidManifest.xml", 1024 * 1024));
                String split = identity.split == null || identity.split.isEmpty() ? "base" : identity.split;
                UpdateContract.require(identity.packageName.equals("com.heavenburnsred") && identity.versionCode == UpdateRegistry.code(source) &&
                        readable.put(split, file) == null, "local_official_split_identity");
            }
            sourceBytes += file.length(); hashes.put(file.getPath(), UpdateStorage.hash(file));
        }
        UpdateContract.require(readable.containsKey("base") && sourceBytes > 0 && sourceBytes <= UpdateContract.MAX_TOTAL &&
                new StatFs(stage.getPath()).getAvailableBytes() >= sourceBytes * 3 + 256L * 1024 * 1024, "local_sync_insufficient_space");
        List<File> inputs = new ArrayList<>(readable.values());
        progress.update("正在读取官服实际程序与资源目录……");
        JSONObject fingerprint = org.seraph.offline.updates.ProgramIdentity.inspect(inputs, source.versionName, UpdateRegistry.code(source));
        JSONObject program = UpdateRegistry.describe(org.seraph.offline.updates.ProgramIdentity.id(fingerprint), fingerprint);
        JSONObject catalog = org.seraph.offline.updates.ProgramIdentity.catalog(inputs);
        JSONObject profile = new JSONObject(template.profile.toString()).put("gameVersion", source.versionName)
                .put("gameVersionCode", UpdateRegistry.code(source)).put("programProfileId", program.getString("id")).put("programFingerprint", fingerprint)
                .put("expectedIl2cppBuildId", fingerprint.getString("il2cppBuildId")).put("expectedAssemblyCount", 0).put("updateProtocol", 1)
                .put("resourceVersion", catalog.getString("resourceVersion")).put("assetHash", catalog.getString("assetHash"))
                .put("clientTemplateSha256", template.identity);
        File apks = new File(stage, "apks"); UpdateStorage.directory(apks); JSONArray entries = new JSONArray(); int index = 0, nativeCount = 0;
        for (Map.Entry<String, File> item : readable.entrySet()) {
            File input = item.getValue(); boolean base = item.getKey().equals("base");
            String name = base ? "base.apk" : input.getName(); index++;
            progress.update("正在按实际结构生成分包 " + index + "/" + readable.size() + "（" + name + "）");
            Map<String, byte[]> replacements = new LinkedHashMap<>(), additions = new LinkedHashMap<>();
            try (ZipFile archive = new ZipFile(input)) {
                replacements.put("AndroidManifest.xml", org.seraph.offline.updates.CloneManifest.rebuild(
                        InstalledClient.readEntry(archive, "AndroidManifest.xml", 1024 * 1024), base));
                if (archive.getEntry("resources.arsc") != null) replacements.put("resources.arsc", org.seraph.offline.updates.CloneResources.rebuild(
                        InstalledClient.readEntry(archive, "resources.arsc", BinaryPatch.MAX_BYTES)));
                if (base) {
                    java.util.Enumeration<? extends ZipEntry> all = archive.entries(); int next = 1, sdk = 0;
                    while (all.hasMoreElements()) {
                        String member = all.nextElement().getName(); java.util.regex.Matcher dex = java.util.regex.Pattern.compile("classes([0-9]*)\\.dex").matcher(member);
                        if (!dex.matches()) continue;
                        int ordinal = dex.group(1).isEmpty() ? 1 : Integer.parseInt(dex.group(1)); UpdateContract.require(ordinal > 0 && ordinal < 1024, "local_dex_count"); next = Math.max(next, ordinal + 1);
                        byte[] bytes = InstalledClient.readEntry(archive, member, BinaryPatch.MAX_BYTES);
                        // DEX table declarations identify the SDK; unrelated DEX files stay untouched.
                        if (!containsSdk(bytes)) continue;
                        org.seraph.offline.updates.SdkDex.Result patched;
                        try {
                            patched = org.seraph.offline.updates.SdkDex.patch(bytes, profile.optBoolean("sdkLocalProductCatalog", false));
                        } catch (java.io.IOException failure) {
                            // Other DEX files can reference the SDK without defining its generator.
                            if ("sdk_rsa_generator_pattern_missing".equals(failure.getMessage())) continue;
                            throw failure;
                        }
                        UpdateContract.require(++sdk == 1, "local_sdk_dex_ambiguous"); replacements.put(member, patched.bytes); profile.put("sdkDeviceKeyBits", patched.keyBits);
                    }
                    UpdateContract.require(sdk == 1, "local_sdk_dex_missing");
                    additions.put("classes" + next + ".dex", template.payload("launcher.dex"));
                    additions.put("assets/seraph/profile.json", (profile.toString() + "\n").getBytes(StandardCharsets.UTF_8));
                }
                if (archive.getEntry("lib/arm64-v8a/libil2cpp.so") != null) {
                    nativeCount++;
                    for (String library : new String[]{"libseraph_bootstrap.so", "libshadowhook.so", "libshadowhook_nothing.so"})
                        additions.put("lib/arm64-v8a/" + library, template.payload(library));
                    additions.put("assets/seraph/THIRD_PARTY_NOTICES.md", template.payload("THIRD_PARTY_NOTICES.md"));
                }
            }
            File unsigned = new File(stage, "unsigned-" + name), signed = new File(apks, name);
            StoredApk.rebuild(input, unsigned, replacements, additions); Os.chmod(unsigned.getPath(), 0600);
            key.signApk(unsigned, signed); UpdateContract.require(unsigned.delete(), "local_unsigned_cleanup");
            entries.put(new JSONObject().put("path", "apks/" + name).put("bytes", signed.length()).put("sha256", UpdateStorage.hash(signed)));
        }
        UpdateContract.require(nativeCount == 1, "local_arm64_payload_count");
        for (File input : inputs) UpdateContract.require(UpdateStorage.hash(input).equals(hashes.get(input.getPath())), "local_official_apk_changed_during_rebuild");
        PackageInfo after = official(context);
        UpdateContract.require(UpdateRegistry.code(after) == UpdateRegistry.code(source) && source.versionName.equals(after.versionName) &&
                paths(after).equals(originalPaths), "local_official_install_changed_retry");
        JSONArray sourceInputs = new JSONArray(), sourcePaths = new JSONArray();
        for (File input : inputs) sourceInputs.put(new JSONObject().put("path", input.getPath()).put("sha256", hashes.get(input.getPath())));
        for (File input : originalPaths) sourcePaths.put(input.getPath());
        UpdateStorage.writeJson(new File(stage, "official-inputs.json"), new JSONObject().put("schemaVersion", 1)
                .put("versionName", source.versionName).put("versionCode", UpdateRegistry.code(source)).put("sourcePaths", sourcePaths)
                .put("apks", sourceInputs).put("fingerprint", fingerprint).put("catalog", catalog));
        JSONObject manifest = new JSONObject().put("schemaVersion", 1).put("kind", "seraph-android-update").put("package", UpdateContract.PACKAGE)
                .put("program", new JSONObject().put("profileId", program.getString("id")).put("updateProtocol", 1).put("fingerprint", UpdateRegistry.fingerprint(program)))
                .put("entries", entries);
        byte[] raw = (manifest.toString() + "\n").getBytes(StandardCharsets.UTF_8), signature = key.sign(raw), certificate = key.certificate();
        UpdateContract.verifySignature(raw, signature, certificate, registry.signer);
        progress.update("完整官服分包已生成，正在验证本机签名更新包……");
        try (FileOutputStream file = new FileOutputStream(new File(stage, "bundle.zip")); ZipOutputStream zip = new ZipOutputStream(file)) {
            zip.setLevel(0);
            for (Map.Entry<String, byte[]> metadata : metadata(raw, signature, certificate).entrySet()) {
                zip.putNextEntry(new ZipEntry(metadata.getKey())); zip.write(metadata.getValue()); zip.closeEntry();
            }
            byte[] buffer = new byte[131072];
            for (int i = 0; i < entries.length(); i++) {
                String path = entries.getJSONObject(i).getString("path"); zip.putNextEntry(new ZipEntry(path));
                try (InputStream input = new java.io.FileInputStream(new File(stage, path))) { int n; while ((n = input.read(buffer)) != -1) zip.write(buffer, 0, n); }
                zip.closeEntry();
            }
            zip.finish(); zip.flush(); file.getFD().sync();
        }
        Os.chmod(new File(stage, "bundle.zip").getPath(), 0600);
    }
    private static boolean containsSdk(byte[] bytes) {
        byte[] needle = "Lnet/gree/gamelib/core/".getBytes(StandardCharsets.US_ASCII);
        outer: for (int i = 112; i <= bytes.length - needle.length; i++) {
            for (int j = 0; j < needle.length; j++) if (bytes[i + j] != needle[j]) continue outer;
            return true;
        }
        return false;
    }
    private static Map<String, byte[]> metadata(byte[] raw, byte[] signature, byte[] certificate) {
        Map<String, byte[]> result = new LinkedHashMap<>(); result.put("update.json", raw); result.put("update.sig", signature); result.put("signer.der", certificate); return result;
    }
}
