package org.seraph.manager;

import android.content.Context;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructStat;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.UUID;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Only app-private staging is writable here; extracted names are contract allowlisted. */
final class UpdateStorage {
    final File root;
    UpdateStorage(Context context) throws Exception { root = new File(context.getFilesDir().getCanonicalFile(), "client-updates"); directory(root); }
    static void directory(File file) throws Exception {
        if (!file.exists()) UpdateContract.require(file.mkdirs() || file.isDirectory(), "update_directory_create");
        StructStat state = Os.lstat(file.getAbsolutePath());
        UpdateContract.require(OsConstants.S_ISDIR(state.st_mode) && state.st_uid == android.os.Process.myUid() &&
                file.getAbsoluteFile().equals(file.getCanonicalFile()), "update_directory_boundary");
        Os.chmod(file.getAbsolutePath(), 0700);
    }
    static byte[] read(File file, int bound) throws Exception {
        java.io.FileDescriptor descriptor = Os.open(file.getAbsolutePath(), OsConstants.O_RDONLY | OsConstants.O_CLOEXEC | OsConstants.O_NOFOLLOW, 0);
        try (FileInputStream input = new FileInputStream(descriptor)) {
            StructStat state = Os.fstat(descriptor);
            UpdateContract.require(OsConstants.S_ISREG(state.st_mode) && state.st_uid == android.os.Process.myUid() &&
                    state.st_nlink == 1 && state.st_size > 0 && state.st_size <= bound && (state.st_mode & 0777) == 0600,
                    "update_private_file_boundary");
            byte[] result = UpdateContract.read(input, bound);
            UpdateContract.require(result.length == state.st_size, "update_private_read_size"); return result;
        }
    }
    static JSONObject json(File file, int bound) throws Exception { return new JSONObject(new String(read(file, bound), StandardCharsets.UTF_8)); }
    static void write(File file, byte[] bytes) throws Exception {
        directory(file.getParentFile());
        File temporary = new File(file.getParentFile(), ".new-" + UUID.randomUUID().toString());
        java.io.FileDescriptor descriptor = Os.open(temporary.getAbsolutePath(), OsConstants.O_WRONLY | OsConstants.O_CLOEXEC |
                OsConstants.O_CREAT | OsConstants.O_EXCL | OsConstants.O_NOFOLLOW, 0600);
        try {
            try (FileOutputStream output = new FileOutputStream(descriptor)) { output.write(bytes); output.getFD().sync(); }
            Os.rename(temporary.getAbsolutePath(), file.getAbsolutePath()); syncDirectory(file.getParentFile());
        } finally { if (temporary.exists()) temporary.delete(); }
    }
    static void writeJson(File file, JSONObject value) throws Exception { write(file, (value.toString() + "\n").getBytes(StandardCharsets.UTF_8)); }
    static void syncDirectory(File file) throws Exception {
        java.io.FileDescriptor descriptor = Os.open(file.getAbsolutePath(), OsConstants.O_RDONLY | OsConstants.O_NOFOLLOW | OsConstants.O_CLOEXEC, 0);
        try { UpdateContract.require(OsConstants.S_ISDIR(Os.fstat(descriptor).st_mode), "update_sync_directory"); Os.fsync(descriptor); }
        finally { Os.close(descriptor); }
    }
    static String hash(File file) throws Exception {
        java.io.FileDescriptor descriptor = Os.open(file.getAbsolutePath(), OsConstants.O_RDONLY | OsConstants.O_CLOEXEC | OsConstants.O_NOFOLLOW, 0);
        try (FileInputStream input = new FileInputStream(descriptor)) {
            StructStat state = Os.fstat(descriptor); MessageDigest digest = MessageDigest.getInstance("SHA-256");
            UpdateContract.require(OsConstants.S_ISREG(state.st_mode) && state.st_nlink == 1, "update_regular_payload_required");
            byte[] buffer = new byte[131072]; int count; long bytes = 0;
            while ((count = input.read(buffer)) != -1) { digest.update(buffer, 0, count); bytes += count; }
            StructStat after = Os.fstat(descriptor);
            UpdateContract.require(bytes == state.st_size && state.st_size == after.st_size && state.st_mtime == after.st_mtime,
                    "update_payload_changed"); return UpdateContract.hexBytes(digest.digest());
        }
    }
    File newStage() throws Exception {
        File stage = new File(root, "stage-" + UUID.randomUUID().toString()); directory(stage); return stage;
    }
    File stage(String name) throws Exception {
        UpdateContract.require(name.matches("stage-[a-f0-9-]{36}"), "update_stage_boundary");
        File stage = new File(root, name); UpdateContract.require(stage.isDirectory(), "update_stage_missing"); directory(stage); return stage;
    }
    void discard(File stage) throws Exception {
        UpdateContract.require(stage.getParentFile().equals(root) && stage.getName().matches("stage-[a-f0-9-]{36}") &&
                stage.getAbsoluteFile().equals(stage.getCanonicalFile()), "update_cleanup_stage_boundary");
        discardChild(stage, stage);
    }
    private static void discardChild(File file, File stage) throws Exception {
        UpdateContract.require(file.equals(stage) || file.getAbsolutePath().startsWith(stage.getAbsolutePath() + File.separator), "update_cleanup_path_boundary");
        StructStat state = Os.lstat(file.getPath()); UpdateContract.require(state.st_uid == android.os.Process.myUid(), "update_cleanup_owner");
        if (OsConstants.S_ISDIR(state.st_mode)) {
            File[] children = file.listFiles(); UpdateContract.require(children != null, "update_cleanup_list");
            for (File child : children) discardChild(child, stage);
        }
        UpdateContract.require(file.delete(), "update_cleanup_delete");
    }
    /** Clear only a decoder-owned output directory; callers must not use this for user data. */
    static void clearDirectory(File directory) throws Exception {
        directory(directory);
        File[] children = directory.listFiles();
        UpdateContract.require(children != null, "update_cleanup_list");
        for (File child : children) discardChild(child, directory);
    }
    void extract(File stage, UpdateContract.Bundle bundle) throws Exception {
        long total = 0; for (UpdateContract.Entry entry : bundle.entries) total += entry.bytes;
        UpdateContract.require(new android.os.StatFs(root.getAbsolutePath()).getAvailableBytes() >= total + 64L * 1024 * 1024,
                "update_insufficient_staging_space");
        try (ZipFile archive = new ZipFile(new File(stage, "bundle.zip"))) {
            for (UpdateContract.Entry entry : bundle.entries) {
                File target = new File(stage, entry.path); directory(target.getParentFile());
                UpdateContract.require(target.getCanonicalPath().startsWith(stage.getCanonicalPath() + File.separator) && !target.exists(),
                        "update_extract_boundary");
                java.io.FileDescriptor descriptor = Os.open(target.getAbsolutePath(), OsConstants.O_WRONLY | OsConstants.O_CLOEXEC |
                        OsConstants.O_CREAT | OsConstants.O_EXCL | OsConstants.O_NOFOLLOW, 0600);
                try (InputStream input = archive.getInputStream(archive.getEntry(entry.path)); FileOutputStream output = new FileOutputStream(descriptor)) {
                    UpdateContract.copyVerified(input, output, entry);
                    output.getFD().sync();
                }
            }
        }
        if (bundle.hasResources()) {
            write(new File(stage, "selection.json"), bundle.rawSelection); write(new File(stage, "selection.sig"), bundle.selectionSignature);
            write(new File(stage, "signer.der"), bundle.certificate);
            File catalog = new File(stage, "resources/catalog.bin");
            UpdateContract.require(hash(catalog).equals(bundle.selection.getString("catalogSha256")), "resource_catalog_sha256");
            String expected = bundle.selection.getString("catalogMd5");
            MessageDigest md5 = MessageDigest.getInstance("MD5");
            try (InputStream input = new FileInputStream(catalog)) { byte[] block = new byte[131072]; int n;
                while ((n = input.read(block)) != -1) md5.update(block, 0, n); }
            UpdateContract.require(UpdateContract.hexBytes(md5.digest()).equals(expected) &&
                    new String(read(new File(stage, "resources/catalog.hash"), 128), StandardCharsets.US_ASCII).trim().equals(expected),
                    "resource_catalog_md5");
        }
    }
    void verifyExtracted(File stage, UpdateContract.Bundle bundle) throws Exception {
        for (UpdateContract.Entry entry : bundle.entries) {
            File file = new File(stage, entry.path);
            UpdateContract.require(file.length() == entry.bytes && hash(file).equals(entry.sha256), "update_staging_payload_changed");
        }
        if (bundle.hasResources()) UpdateContract.require(
                java.util.Arrays.equals(read(new File(stage, "selection.json"), UpdateContract.MAX_HEADER), bundle.rawSelection) &&
                java.util.Arrays.equals(read(new File(stage, "selection.sig"), 1024), bundle.selectionSignature) &&
                java.util.Arrays.equals(read(new File(stage, "signer.der"), 4096), bundle.certificate), "update_staging_metadata_changed");
    }
}
