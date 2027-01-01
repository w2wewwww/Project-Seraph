package org.seraph.offline;

import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/** One report attempt. Its worker never enters the bootstrap monitor or changes Unity readiness. */
final class ClientVersionReport {
    static final long RESTORE_WAIT_MILLIS = 1200;
    private static final int REQUEST_TIMEOUT_MILLIS = 3000;
    private enum Phase { PENDING, ACCEPTED, FAILED }
    interface Clock { long elapsedMillis(); }
    interface Operation { boolean post(ClientVersionReport attempt) throws Exception; }

    private final Operation operation;
    private final Clock clock;
    private final long deadline;
    private final boolean bounded;
    private final CountDownLatch done = new CountDownLatch(1);
    private Phase phase = Phase.PENDING;
    private boolean attempted;
    private boolean cancelled;
    private Thread worker;
    private HttpURLConnection activeConnection;

    ClientVersionReport(Operation operation, Clock clock, long waitMillis) {
        if (operation == null || clock == null || waitMillis < 0 || waitMillis > RESTORE_WAIT_MILLIS)
            throw new IllegalArgumentException("client_version_report_boundary");
        this.operation = operation;
        this.clock = clock;
        bounded = waitMillis > 0;
        deadline = bounded ? clock.elapsedMillis() + waitMillis : Long.MAX_VALUE;
    }

    boolean executeSynchronously() {
        synchronized (this) { worker = Thread.currentThread(); }
        runOperation();
        return accepted();
    }

    boolean executeAsyncAndAwait() {
        if (!bounded) throw new IllegalStateException("client_version_report_boundary");
        Thread reportWorker = new Thread(this::runOperation, "SeraphClientVersionReport");
        reportWorker.setDaemon(true);
        synchronized (this) { worker = reportWorker; }
        reportWorker.start();
        try {
            long remaining = deadline - clock.elapsedMillis();
            if (remaining > 0 && done.await(remaining, TimeUnit.MILLISECONDS) &&
                    clock.elapsedMillis() < deadline && accepted()) return true;
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
        }
        cancel();
        return false;
    }

    private void runOperation() {
        boolean result = false;
        try {
            synchronized (this) {
                if (!live()) return;
                attempted = true;
            }
            result = operation.post(this);
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
        } catch (Exception | LinkageError unavailable) {
            // No origin, client identifier, payload or exception details are reported.
        } finally {
            synchronized (this) {
                if (!cancelled && phase == Phase.PENDING)
                    phase = result && live() ? Phase.ACCEPTED : Phase.FAILED;
            }
            done.countDown();
        }
    }

    synchronized boolean live() {
        return !cancelled && phase == Phase.PENDING && !Thread.currentThread().isInterrupted() &&
                (!bounded || clock.elapsedMillis() < deadline);
    }

    synchronized boolean accepted() { return !cancelled && phase == Phase.ACCEPTED; }

    synchronized boolean pending() { return phase == Phase.PENDING; }

    synchronized Map<String, Object> snapshot() {
        Map<String, Object> result = new LinkedHashMap<>();
        result.put("attempted", attempted);
        result.put("accepted", !cancelled && phase == Phase.ACCEPTED);
        result.put("failed", phase == Phase.FAILED);
        result.put("pending", phase == Phase.PENDING);
        return result;
    }

    static Map<String, Object> notRequiredSnapshot() {
        Map<String, Object> result = new LinkedHashMap<>();
        result.put("attempted", false);
        result.put("accepted", false);
        result.put("failed", false);
        result.put("pending", false);
        return result;
    }

    void cancel() {
        final HttpURLConnection connection;
        final Thread reportWorker;
        synchronized (this) {
            if (cancelled) return;
            cancelled = true;
            phase = Phase.FAILED;
            connection = activeConnection;
            reportWorker = worker;
        }
        done.countDown();
        if (reportWorker != null && reportWorker != Thread.currentThread()) reportWorker.interrupt();
        if (connection != null) {
            // disconnect can acquire an HTTP implementation lock. Never wait for it on the UI thread.
            Thread cleanup = new Thread(() -> {
                try { connection.disconnect(); }
                catch (Exception | LinkageError unavailable) { /* No exception data leaves the report boundary. */ }
            }, "SeraphClientVersionReportCancel");
            cleanup.setDaemon(true);
            cleanup.start();
        }
    }

    synchronized boolean register(HttpURLConnection connection) {
        if (!live()) return false;
        activeConnection = connection;
        return true;
    }

    private synchronized void clear(HttpURLConnection connection) {
        if (activeConnection == connection) activeConnection = null;
    }

    private int timeoutMillis() {
        if (!bounded) return REQUEST_TIMEOUT_MILLIS;
        return (int) Math.max(1, Math.min(REQUEST_TIMEOUT_MILLIS, deadline - clock.elapsedMillis()));
    }

    static Operation http(String origin, byte[] payload) {
        if (origin == null || origin.length() > 512 || payload == null || payload.length == 0 || payload.length > 2048)
            throw new IllegalArgumentException("client_version_report_boundary");
        final byte[] body = payload.clone();
        return attempt -> {
            HttpURLConnection connection = null;
            try {
                if (!attempt.live()) return false;
                connection = (HttpURLConnection) new URL(origin + "/api/clientpatch/version").openConnection();
                if (!attempt.register(connection) || !attempt.live()) return false;
                connection.setInstanceFollowRedirects(false);
                connection.setRequestMethod("POST");
                connection.setConnectTimeout(attempt.timeoutMillis());
                connection.setReadTimeout(attempt.timeoutMillis());
                connection.setDoOutput(true);
                connection.setFixedLengthStreamingMode(body.length);
                connection.setRequestProperty("Content-Type", "application/json");
                try (OutputStream output = connection.getOutputStream()) { output.write(body); }
                if (!attempt.live()) return false;
                connection.setReadTimeout(attempt.timeoutMillis());
                // This fixed endpoint reports the version before returning HTTP 200.
                return connection.getResponseCode() == 200 && attempt.live();
            } finally {
                if (connection != null) {
                    attempt.clear(connection);
                    connection.disconnect();
                }
            }
        };
    }
}
