package org.seraph.offline;

import android.content.Context;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.os.Build;
import android.os.Process;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructStat;
import java.io.File;
import java.io.FileDescriptor;
import java.io.FileInputStream;
import java.nio.charset.StandardCharsets;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Small owner-only signed selection; resource payload verification belongs to the updater and Unity. */
final class ResourceSelection {
    static final class Choice {
        final String version, catalogId;
        Choice(String version, String catalogId) { this.version = version; this.catalogId = catalogId; }
    }
    private ResourceSelection() {}
    static Choice builtin(JSONObject profile, JSONObject nativeBuild) throws Exception {
        String version = profile.optString("resourceVersion", profile.optString("gameVersion", nativeBuild.getString("builtinResourceVersion")));
        String catalog = profile.optString("assetHash", nativeBuild.getString("builtinCatalogId"));
        UpdateContract.require(UpdateContract.version(version) && UpdateContract.hex(catalog, 40), "resource_selection_builtin");
        return new Choice(version, catalog);
    }
    static Choice load(Context context, JSONObject profile, JSONObject nativeBuild) throws Exception {
        Choice builtin = builtin(profile, nativeBuild);
        File root = new File(context.getFilesDir(), "SeraphUpdates"); File current = new File(root, "current.json");
        if (root.exists()) privateDirectory(root);
        File updating = new File(root, "updating.json");
        if (updating.exists()) { readPrivate(updating, 2048); throw new java.io.IOException("resource_update_in_progress"); }
        if (!current.exists()) return builtin;
        UpdateContract.require(profile.optInt("updateProtocol", 0) == 1 && nativeBuild.getInt("resourceUpdateProtocol") == 1,
                "resource_update_client_required");
        JSONObject pointer = new JSONObject(new String(readPrivate(current, 2048), StandardCharsets.UTF_8));
        String digest = pointer.getString("selectionSha256");
        UpdateContract.require(UpdateContract.integer(pointer, "schemaVersion") == 1 && pointer.length() == 2 &&
                (digest.equals("builtin") || UpdateContract.hex(digest, 64)), "resource_pointer_boundary");
        if (digest.equals("builtin")) return builtin;
        File release = new File(new File(root, "releases"), digest);
        privateDirectory(new File(root, "releases")); privateDirectory(release);
        byte[] selection = readPrivate(new File(release, "selection.json"), UpdateContract.MAX_HEADER);
        UpdateContract.require(UpdateContract.sha256(selection).equals(digest), "resource_selection_digest");
        UpdateContract.verifySignature(selection, readPrivate(new File(release, "selection.sig"), 1024),
                readPrivate(new File(release, "signer.der"), 4096), currentSigner(context));
        JSONObject value = UpdateContract.parseSelection(selection);
        // Signature, ownership and catalog identity establish the selection.
        // Program versions in old selections describe how they were produced.
        return new Choice(value.getString("resourceVersion"), value.getString("catalogId"));
    }
    private static void privateDirectory(File file) throws Exception {
        StructStat state = Os.lstat(file.getAbsolutePath());
        UpdateContract.require(OsConstants.S_ISDIR(state.st_mode) && state.st_uid == Process.myUid() &&
                (state.st_mode & 0777) == 0700, "resource_private_directory_metadata");
    }
    @SuppressWarnings("deprecation")
    private static String currentSigner(Context context) throws Exception {
        int flags = Build.VERSION.SDK_INT >= 28 ? PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES;
        PackageInfo info = context.getPackageManager().getPackageInfo(context.getPackageName(), flags);
        Signature[] signatures = Build.VERSION.SDK_INT >= 28 ? info.signingInfo.getApkContentsSigners() : info.signatures;
        UpdateContract.require(signatures != null && signatures.length == 1, "resource_single_signer_required");
        return UpdateContract.sha256(signatures[0].toByteArray());
    }
    private static byte[] readPrivate(File file, int maximum) throws Exception {
        FileDescriptor fd = Os.open(file.getAbsolutePath(), OsConstants.O_RDONLY | OsConstants.O_CLOEXEC | OsConstants.O_NOFOLLOW, 0);
        try (FileInputStream input = new FileInputStream(fd)) {
            StructStat state = Os.fstat(fd);
            UpdateContract.require(OsConstants.S_ISREG(state.st_mode) && state.st_uid == Process.myUid() && state.st_nlink == 1 &&
                    (state.st_mode & 0777) == 0600 && state.st_size > 0 && state.st_size <= maximum, "resource_private_file_metadata");
            byte[] result = UpdateContract.read(input, maximum); StructStat after = Os.fstat(fd);
            UpdateContract.require(result.length == state.st_size && state.st_ino == after.st_ino && state.st_dev == after.st_dev &&
                    state.st_size == after.st_size && state.st_mtime == after.st_mtime, "resource_selection_changed");
            return result;
        }
    }
}
