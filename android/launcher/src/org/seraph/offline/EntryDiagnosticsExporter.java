package org.seraph.offline;

import android.content.Context;
import android.os.Process;
import android.os.SystemClock;
import android.system.ErrnoException;
import android.system.Os;
import android.system.OsConstants;
import android.util.AtomicFile;
import android.util.Log;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import org.json.JSONObject;

/** Best-effort app-private persistence; no native JSON or exception text reaches disk/logcat. */
final class EntryDiagnosticsExporter {
    private static final int MAX_STATUS_CHARACTERS = 256 * 1024;

    private EntryDiagnosticsExporter() {}

    static synchronized void export(Context context, String nativeStatus) {
        try {
            if (nativeStatus == null || nativeStatus.length() > MAX_STATUS_CHARACTERS)
                throw new IllegalArgumentException("entry_snapshot_boundary");
            int pid = Process.myPid();
            long wallClock = System.currentTimeMillis();
            long elapsedRealtime = SystemClock.elapsedRealtime();
            JSONObject source = new JSONObject(nativeStatus);
            Map<String, Object> selected = EntryDiagnostics.sanitize(new JsonValues(source), pid, wallClock, elapsedRealtime);
            selected.put("client_version_report", NativeBootstrap.clientVersionReportStatus());
            byte[] snapshot = new JSONObject(selected).toString()
                    .getBytes(StandardCharsets.UTF_8);
            persist(context, snapshot);
            Log.i("SeraphSdk", "entry_diagnostics_phase=exported schema=1 private_storage=true");
        } catch (Exception | LinkageError | StackOverflowError failure) {
            Log.w("SeraphSdk", "entry_diagnostics_phase=unavailable reason=export_boundary");
        }
    }

    private static void persist(Context context, byte[] snapshot) throws Exception {
        File root = context.getFilesDir().getCanonicalFile();
        File directory = new File(root, "seraph");
        requireCanonical(directory);
        if (!directory.isDirectory() && !directory.mkdir()) throw new IOException("entry_storage_boundary");
        requireCanonical(directory);
        if (!OsConstants.S_ISDIR(Os.lstat(directory.getPath()).st_mode))
            throw new IOException("entry_storage_boundary");
        Os.chmod(directory.getPath(), 0700);
        File target = new File(directory, "entry-diagnostics.json");
        requireRegularOrMissing(target);
        requireRegularOrMissing(new File(directory, "entry-diagnostics.json.new"));
        requireRegularOrMissing(new File(directory, "entry-diagnostics.json.bak"));
        AtomicFile atomic = new AtomicFile(target);
        FileOutputStream stream = null;
        try {
            stream = atomic.startWrite();
            Os.fchmod(stream.getFD(), 0600);
            stream.write(snapshot);
            stream.getFD().sync();
            atomic.finishWrite(stream);
            stream = null;
        } finally {
            if (stream != null) atomic.failWrite(stream);
        }
        verifyPersistedSnapshot(target, snapshot);
    }

    private static void verifyPersistedSnapshot(File target, byte[] snapshot) throws Exception {
        requireCanonical(target);
        int mode = Os.lstat(target.getPath()).st_mode;
        if (!OsConstants.S_ISREG(mode) || (mode & 0777) != 0600)
            throw new IOException("entry_storage_boundary");
        // Read at most the sanitized snapshot length plus one; never readFully an existing file.
        try (FileInputStream readback = new FileInputStream(target)) {
            byte[] buffer = new byte[1024];
            int offset = 0;
            while (offset < snapshot.length) {
                int count = readback.read(buffer, 0, Math.min(buffer.length, snapshot.length - offset));
                if (count <= 0) throw new IOException("entry_storage_boundary");
                for (int index = 0; index < count; index++) {
                    if (buffer[index] != snapshot[offset + index])
                        throw new IOException("entry_storage_boundary");
                }
                offset += count;
            }
            if (readback.read() != -1) throw new IOException("entry_storage_boundary");
        }
    }

    private static void requireCanonical(File path) throws IOException {
        if (!path.getAbsoluteFile().equals(path.getCanonicalFile()))
            throw new IOException("entry_storage_boundary");
    }

    private static void requireRegularOrMissing(File path) throws IOException, ErrnoException {
        requireCanonical(path);
        try {
            if (!OsConstants.S_ISREG(Os.lstat(path.getPath()).st_mode))
                throw new IOException("entry_storage_boundary");
        } catch (ErrnoException failure) {
            if (failure.errno != OsConstants.ENOENT) throw failure;
        }
    }

    private static final class JsonValues implements EntryDiagnostics.Values {
        private final JSONObject source;
        JsonValues(JSONObject source) { this.source = source; }
        @Override public Object scalar(String key) { return source.opt(key); }
        @Override public EntryDiagnostics.Values object(String key) {
            JSONObject child = source.optJSONObject(key);
            return child == null ? null : new JsonValues(child);
        }
    }
}
