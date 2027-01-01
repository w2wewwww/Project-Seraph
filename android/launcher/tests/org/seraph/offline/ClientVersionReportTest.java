package org.seraph.offline;

import com.sun.net.httpserver.HttpServer;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.InetSocketAddress;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

/** Host fixtures for accepted-before-entry ordering, timeout races, cancellation and HTTP boundaries. */
public final class ClientVersionReportTest {
    private static int checks;
    private static final ClientVersionReport.Clock CLOCK = () -> System.nanoTime() / 1000000;

    public static void main(String[] args) throws Exception {
        sameThreadPrelaunch();
        acceptanceBeforeEntry();
        hardDeadlineAndLateCompletion();
        interruption();
        httpBoundary();
        System.out.println("client version report ordering and cancellation checks=" + checks);
    }

    private static void sameThreadPrelaunch() {
        Thread caller = Thread.currentThread();
        AtomicBoolean sameThread = new AtomicBoolean();
        ClientVersionReport report = new ClientVersionReport(attempt -> {
            sameThread.set(Thread.currentThread() == caller);
            return true;
        }, CLOCK, 0);
        require(report.executeSynchronously() && sameThread.get(), "prelaunch became asynchronous");
        snapshot(report, true, true, false, false);
        ClientVersionReport failed = new ClientVersionReport(attempt -> {
            throw new IOException("fixture payload must never reach diagnostics");
        }, CLOCK, 0);
        require(!failed.executeSynchronously(), "report exception accepted");
        snapshot(failed, true, false, true, false);
    }

    private static void acceptanceBeforeEntry() throws Exception {
        CountDownLatch entered = new CountDownLatch(1);
        CountDownLatch accepted = new CountDownLatch(1);
        AtomicBoolean gameEntered = new AtomicBoolean();
        AtomicBoolean networkOffCaller = new AtomicBoolean();
        Thread[] caller = new Thread[1];
        ClientVersionReport report = new ClientVersionReport(attempt -> {
            networkOffCaller.set(Thread.currentThread() != caller[0]);
            entered.countDown();
            if (!accepted.await(2, TimeUnit.SECONDS)) return false;
            return true;
        }, CLOCK, ClientVersionReport.RESTORE_WAIT_MILLIS);
        caller[0] = new Thread(() -> gameEntered.set(report.executeAsyncAndAwait()), "fixture-restoration");
        caller[0].start();
        try {
            require(entered.await(1, TimeUnit.SECONDS), "report worker did not start");
            require(networkOffCaller.get(), "network ran on restoring caller");
            require(!gameEntered.get(), "entry opened before report acceptance");
            snapshot(report, true, false, false, true);
        } finally { accepted.countDown(); }
        caller[0].join(2000);
        require(!caller[0].isAlive() && gameEntered.get(), "accepted report did not open entry");
        snapshot(report, true, true, false, false);
    }

    private static void hardDeadlineAndLateCompletion() throws Exception {
        AtomicLong time = new AtomicLong(1000);
        ClientVersionReport atDeadline = new ClientVersionReport(attempt -> {
            time.set(1050);
            return true;
        }, time::get, 50);
        require(!atDeadline.executeAsyncAndAwait(), "deadline completion accepted");
        snapshot(atDeadline, true, false, true, false);

        CountDownLatch releaseWorker = new CountDownLatch(1);
        CountDownLatch workerReturned = new CountDownLatch(1);
        BlockingConnection connection = new BlockingConnection();
        ClientVersionReport late = new ClientVersionReport(attempt -> {
            if (!attempt.register(connection)) return false;
            // Model a transport that ignores interrupts until its own completion.
            while (releaseWorker.getCount() != 0) {
                try { releaseWorker.await(2, TimeUnit.SECONDS); }
                catch (InterruptedException ignored) { }
            }
            workerReturned.countDown();
            return true;
        }, CLOCK, 100);
        long start = CLOCK.elapsedMillis();
        try {
            require(!late.executeAsyncAndAwait(), "pending report accepted at timeout");
            require(CLOCK.elapsedMillis() - start < 1000, "caller waited for blocked cleanup");
            snapshot(late, true, false, true, false);
            require(connection.disconnectStarted.await(1, TimeUnit.SECONDS), "timeout did not disconnect transport");
            require(!late.register(new BlockingConnection()), "late connection registered after cancellation");
        } finally {
            releaseWorker.countDown();
            connection.releaseDisconnect.countDown();
        }
        require(workerReturned.await(1, TimeUnit.SECONDS), "late worker did not finish");
        require(!late.accepted(), "late success reopened entry");
        snapshot(late, true, false, true, false);
    }

    private static void interruption() throws Exception {
        CountDownLatch entered = new CountDownLatch(1);
        AtomicBoolean callerInterrupted = new AtomicBoolean();
        AtomicBoolean gameEntered = new AtomicBoolean();
        ClientVersionReport report = new ClientVersionReport(attempt -> {
            entered.countDown();
            new CountDownLatch(1).await(2, TimeUnit.SECONDS);
            return true;
        }, CLOCK, ClientVersionReport.RESTORE_WAIT_MILLIS);
        Thread caller = new Thread(() -> {
            gameEntered.set(report.executeAsyncAndAwait());
            callerInterrupted.set(Thread.currentThread().isInterrupted());
        }, "fixture-interrupted-restoration");
        caller.start();
        require(entered.await(1, TimeUnit.SECONDS), "interrupt fixture did not start");
        caller.interrupt();
        caller.join(1000);
        require(!caller.isAlive() && callerInterrupted.get() && !gameEntered.get(), "caller interrupt lost or entry opened");
        snapshot(report, true, false, true, false);
    }

    private static void httpBoundary() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        AtomicInteger response = new AtomicInteger(200);
        AtomicInteger redirectVisits = new AtomicInteger();
        AtomicBoolean validRequest = new AtomicBoolean();
        server.createContext("/api/clientpatch/version", exchange -> {
            ByteArrayOutputStream payload = new ByteArrayOutputStream();
            try (InputStream stream = exchange.getRequestBody()) {
                byte[] buffer = new byte[128];
                int count;
                while ((count = stream.read(buffer)) != -1) {
                    if (payload.size() + count > 2048) throw new IOException("fixture request limit");
                    payload.write(buffer, 0, count);
                }
            }
            validRequest.set("POST".equals(exchange.getRequestMethod()) &&
                    "application/json".equals(exchange.getRequestHeaders().getFirst("Content-Type")) &&
                    "{\"fixture\":true}".equals(new String(payload.toByteArray(), StandardCharsets.UTF_8)));
            int status = response.get();
            if (status == 302) exchange.getResponseHeaders().set("Location", "/must-not-follow");
            byte[] body = "{\"status\":\"ok\"}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status, status == 204 ? -1 : body.length);
            if (status != 204) exchange.getResponseBody().write(body);
            exchange.close();
        });
        server.createContext("/must-not-follow", exchange -> {
            redirectVisits.incrementAndGet();
            exchange.sendResponseHeaders(200, -1);
            exchange.close();
        });
        server.start();
        try {
            String origin = "http://127.0.0.1:" + server.getAddress().getPort();
            byte[] payload = "{\"fixture\":true}".getBytes(StandardCharsets.UTF_8);
            for (int status : new int[]{200, 204, 302, 500}) {
                response.set(status);
                ClientVersionReport report = new ClientVersionReport(ClientVersionReport.http(origin, payload), CLOCK, 0);
                require(report.executeSynchronously() == (status == 200), "HTTP acceptance boundary changed");
                require(validRequest.get(), "fixed POST contract changed");
                snapshot(report, true, status == 200, status != 200, false);
            }
            require(redirectVisits.get() == 0, "report followed redirect");
        } finally { server.stop(0); }
    }

    private static void snapshot(ClientVersionReport report, boolean attempted, boolean accepted, boolean failed, boolean pending) {
        Map<String, Object> snapshot = report.snapshot();
        require(snapshot.keySet().equals(new HashSet<>(Arrays.asList("attempted", "accepted", "failed", "pending"))),
                "snapshot fields escaped whitelist");
        require(snapshot.get("attempted").equals(attempted) && snapshot.get("accepted").equals(accepted) &&
                snapshot.get("failed").equals(failed) && snapshot.get("pending").equals(pending), "report state inconsistent");
        for (Object value : snapshot.values()) require(value instanceof Boolean, "report content escaped scalar whitelist");
    }

    private static void require(boolean value, String message) {
        checks++;
        if (!value) throw new AssertionError(message);
    }

    private static final class BlockingConnection extends HttpURLConnection {
        final CountDownLatch disconnectStarted = new CountDownLatch(1);
        final CountDownLatch releaseDisconnect = new CountDownLatch(1);
        BlockingConnection() throws Exception { super(new URL("http://127.0.0.1/fixture")); }
        @Override public void disconnect() {
            disconnectStarted.countDown();
            try { releaseDisconnect.await(2, TimeUnit.SECONDS); }
            catch (InterruptedException interrupted) { Thread.currentThread().interrupt(); }
        }
        @Override public boolean usingProxy() { return false; }
        @Override public void connect() { }
    }
}
