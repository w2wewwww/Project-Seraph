package org.seraph.manager;

import android.content.Context;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.os.Build;
import java.io.File;
import java.io.InputStream;
import java.security.MessageDigest;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.zip.ZipFile;
import org.json.JSONArray;
import org.json.JSONObject;
import org.seraph.offline.updates.ManifestIdentity;
import org.seraph.offline.updates.ProgramIdentity;
import org.seraph.offline.updates.UpdateContract;

/** APK identity and program bytes are checked independently of the resource selection. */
final class InstalledClient {
    final PackageInfo info;
    final ApplicationInfo app;
    final JSONObject program, profile;
    InstalledClient(PackageInfo info, JSONObject program, JSONObject profile) { this.info = info; app = info.applicationInfo; this.program = program; this.profile = profile; }
    boolean supportsResources() { return profile.optInt("updateProtocol", 0) == 1 && profile.optBoolean("officialCdnEnabled", false); }
    boolean matches(UpdateContract.Bundle bundle) throws Exception {
        Set<String> expected = new HashSet<>(), actual = new HashSet<>(); int count = 0;
        for (UpdateContract.Entry entry : bundle.entries) if (entry.path.startsWith("apks/")) { expected.add(entry.sha256); count++; }
        actual.add(UpdateStorage.hash(new File(app.sourceDir)));
        if (app.splitSourceDirs != null) for (String path : app.splitSourceDirs) actual.add(UpdateStorage.hash(new File(path)));
        return expected.size() == count && actual.size() == count && actual.equals(expected);
    }
    /** Game version alone cannot identify a revised launcher, SDK or native adaptation. */
    boolean matchesAdapter(JSONObject adapter) throws Exception {
        JSONArray plans = adapter.getJSONArray("sources"); Map<String, JSONObject> expected = new HashMap<>();
        for (int i = 0; i < plans.length(); i++) {
            JSONObject plan = plans.getJSONObject(i);
            UpdateContract.require(expected.put(plan.getString("split"), plan) == null, "local_adapter_duplicate_split");
        }
        List<File> files = new ArrayList<>(); files.add(new File(app.sourceDir));
        if (app.splitSourceDirs != null) for (String path : app.splitSourceDirs) files.add(new File(path));
        if (files.size() != plans.length()) return false;
        Set<String> actual = new HashSet<>();
        for (File file : files) try (ZipFile archive = new ZipFile(file)) {
            ManifestIdentity identity = ManifestIdentity.read(readEntry(archive, "AndroidManifest.xml", 1024 * 1024));
            String split = identity.split == null || identity.split.isEmpty() ? "base" : identity.split;
            JSONObject plan = expected.get(split);
            if (plan == null || !actual.add(split) || !UpdateContract.PACKAGE.equals(identity.packageName) ||
                    identity.versionCode != UpdateRegistry.code(info)) return false;
            for (String kind : new String[]{"replacements", "additions"}) {
                JSONArray rows = plan.getJSONArray(kind); boolean replacement = kind.equals("replacements");
                for (int i = 0; i < rows.length(); i++) {
                    JSONObject row = rows.getJSONObject(i);
                    if (!matchesEntry(archive, row.getString("entry"), UpdateContract.integer(row, replacement ? "targetBytes" : "bytes"),
                            row.getString(replacement ? "targetSha256" : "sha256"))) return false;
                }
            }
        }
        return actual.equals(expected.keySet());
    }
    private static boolean matchesEntry(ZipFile archive, String member, long size, String expected) throws Exception {
        UpdateContract.require(size > 0 && size <= org.seraph.offline.updates.BinaryPatch.MAX_BYTES &&
                UpdateContract.hex(expected, 64), "local_adapter_target_entry_boundary");
        java.util.zip.ZipEntry entry = archive.getEntry(member);
        if (entry == null || entry.isDirectory() || entry.getSize() != size) return false;
        MessageDigest digest = MessageDigest.getInstance("SHA-256"); long total = 0;
        try (InputStream input = archive.getInputStream(entry)) {
            byte[] buffer = new byte[131072]; int n;
            while ((n = input.read(buffer)) != -1) {
                total += n; UpdateContract.require(total <= size, "local_adapter_target_entry_size"); digest.update(buffer, 0, n);
            }
        }
        return total == size && UpdateContract.hexBytes(digest.digest()).equals(expected);
    }
    static InstalledClient read(Context context, UpdateRegistry registry, boolean verifyBytes) throws Exception {
        PackageInfo info;
        try { info = context.getPackageManager().getPackageInfo(UpdateContract.PACKAGE, Build.VERSION.SDK_INT >= 28 ?
                PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES); }
        catch (PackageManager.NameNotFoundException absent) { return null; }
        UpdateContract.require(info.applicationInfo.uid >= 10000 && registry.signer.equals(UpdateRegistry.signer(info)), "clone_install_identity_rejected");
        JSONObject profile;
        try (ZipFile archive = new ZipFile(info.applicationInfo.sourceDir)) {
            profile = new JSONObject(new String(readEntry(archive, "assets/seraph/profile.json", 65536), StandardCharsets.UTF_8));
        }
        UpdateContract.require(UpdateContract.PACKAGE.equals(profile.getString("package")), "installed_profile_package");
        List<File> files = new ArrayList<>(); files.add(new File(info.applicationInfo.sourceDir));
        if (info.applicationInfo.splitSourceDirs != null) for (String path : info.applicationInfo.splitSourceDirs) files.add(new File(path));
        JSONObject actual = ProgramIdentity.inspect(files, info.versionName, UpdateRegistry.code(info));
        JSONObject program = UpdateRegistry.describe(profile.optString("programProfileId", ProgramIdentity.id(actual)), actual);
        program.put("builtinResourceVersion", profile.optString("resourceVersion", info.versionName));
        program.put("builtinCatalogId", profile.getString("assetHash"));
        UpdateContract.require(UpdateContract.version(program.getString("builtinResourceVersion")) &&
                UpdateContract.hex(program.getString("builtinCatalogId"), 40), "installed_builtin_catalog");
        return new InstalledClient(info, program, profile);
    }
    static byte[] readEntry(ZipFile archive, String name, int maximum) throws Exception {
        java.util.zip.ZipEntry entry = archive.getEntry(name);
        UpdateContract.require(entry != null && entry.getSize() > 0 && entry.getSize() <= maximum, "apk_entry_boundary");
        try (InputStream input = archive.getInputStream(entry)) { return UpdateContract.read(input, maximum); }
    }
    static void verifyProgramBytes(List<File> files, JSONObject program) throws Exception {
        String[] members = {"lib/arm64-v8a/libil2cpp.so", "assets/bin/Data/Managed/Metadata/global-metadata.dat"};
        String[] fields = {"il2cppSha256", "metadataSha256"}; int[] counts = new int[2];
        for (File file : files) try (ZipFile archive = new ZipFile(file)) {
            for (int i = 0; i < members.length; i++) if (archive.getEntry(members[i]) != null) {
                counts[i]++; MessageDigest digest = MessageDigest.getInstance("SHA-256");
                try (InputStream input = archive.getInputStream(archive.getEntry(members[i]))) {
                    byte[] block = new byte[131072]; int n; while ((n = input.read(block)) != -1) digest.update(block, 0, n);
                }
                UpdateContract.require(UpdateContract.hexBytes(digest.digest()).equals(program.getString(fields[i])), "apk_program_bytes_mismatch");
            }
        }
        UpdateContract.require(counts[0] == 1 && counts[1] == 1, "apk_program_bytes_missing_or_duplicate");
    }
    static void validateApks(Context context, UpdateRegistry registry, File stage, UpdateContract.Bundle bundle) throws Exception {
        JSONObject header = bundle.manifest.getJSONObject("program");
        JSONObject program = UpdateRegistry.describe(header.getString("profileId"), header.getJSONObject("fingerprint"));
        Set<String> splits = new HashSet<>(), providers = new HashSet<>(), dependencies = new HashSet<>(); List<File> files = new ArrayList<>();
        Set<String> requiredTypes = new HashSet<>(), providedTypes = new HashSet<>();
        boolean base = false;
        for (UpdateContract.Entry entry : bundle.entries) if (entry.path.startsWith("apks/")) {
            File file = new File(stage, entry.path); files.add(file);
            try (ZipFile archive = new ZipFile(file)) {
                Set<String> names = new HashSet<>(); java.util.Enumeration<? extends java.util.zip.ZipEntry> entries = archive.entries();
                while (entries.hasMoreElements()) UpdateContract.require(names.add(entries.nextElement().getName()), "duplicate_apk_entry");
                ManifestIdentity identity = ManifestIdentity.read(readEntry(archive, "AndroidManifest.xml", 1024 * 1024));
                identity.requireClone(UpdateContract.integer(program, "versionCode"));
                String split = identity.split == null || identity.split.isEmpty() ? "base" : identity.split;
                UpdateContract.require(splits.add(split) && entry.path.equals("apks/base.apk") == split.equals("base"), "apk_split_identity");
                dependencies.addAll(identity.dependencies);
                requiredTypes.addAll(identity.requiredTypes); providedTypes.addAll(identity.providedTypes);
                for (String authority : identity.authorities) UpdateContract.require(providers.add(authority), "duplicate_apk_provider");
                if (split.equals("base")) {
                    base = true; UpdateContract.require(program.getString("versionName").equals(identity.versionName), "apk_version_name");
                    JSONObject profile = new JSONObject(new String(readEntry(archive, "assets/seraph/profile.json", 65536), StandardCharsets.UTF_8));
                    UpdateContract.require(profile.optInt("updateProtocol", 0) == 1 && program.getString("id").equals(profile.getString("programProfileId")) &&
                            UpdateContract.PACKAGE.equals(profile.getString("package")) && profile.optBoolean("sdkMode") && profile.optBoolean("networkEnabled") &&
                            profile.optBoolean("redirectEnabled") && profile.optBoolean("officialCdnEnabled"), "update_aware_client_required");
                    PackageInfo archiveInfo = context.getPackageManager().getPackageArchiveInfo(file.getPath(), Build.VERSION.SDK_INT >= 28 ?
                            PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES);
                    UpdateContract.require(archiveInfo != null && registry.signer.equals(UpdateRegistry.signer(archiveInfo)), "update_apk_base_signer");
                }
            }
        }
        UpdateContract.require(base && splits.contains("android_assetpack") && splits.contains("config.arm64_v8a") && splits.containsAll(dependencies) &&
                providedTypes.containsAll(requiredTypes),
                "update_complete_split_graph_required");
        verifyProgramBytes(files, program);
    }
}
