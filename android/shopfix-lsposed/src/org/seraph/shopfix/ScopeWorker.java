package org.seraph.shopfix;

import android.os.SystemClock;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.IOException;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.nio.ByteBuffer;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

/** HTTP only: these workers never call IL2CPP or create/modify a game packet. */
final class ScopeWorker {
    private static ScopeWorker instance;
    private final SettingsStore store;
    private final ScheduledExecutorService executor;
    private final AtomicBoolean refreshQueued = new AtomicBoolean();
    private long nextScope;
    private volatile String state = "等待读取本机服务";
    private volatile ClockSample clock;
    private static final class ClockSample {
        final SettingsStore.Settings config;
        final ScopeParser.Sample sample;
        ClockSample(SettingsStore.Settings config, ScopeParser.Sample sample) { this.config = config; this.sample = sample; }
        boolean matches(SettingsStore.Settings next) { return config.origin.equals(next.origin) && config.token.equals(next.token); }
    }
    private ScopeWorker(SettingsStore store) {
        this.store = store;
        executor = Executors.newScheduledThreadPool(2, task -> { Thread thread = new Thread(task, "SeraphShopFixScope"); thread.setDaemon(true); return thread; });
        // Clock sampling must not wait for login, or for four slower scope GETs.
        executor.scheduleWithFixedDelay(this::pollClock, 0, 1, TimeUnit.SECONDS);
        executor.scheduleWithFixedDelay(this::poll, 0, 3, TimeUnit.SECONDS);
    }
    static synchronized ScopeWorker start(SettingsStore store) { if (instance == null) instance = new ScopeWorker(store); return instance; }
    String state() { return state; }
    static synchronized void purchaseCommitted() {
        if (instance == null) return;
        // Drop only the stale pack snapshot; never alter a game packet or clock.
        NativeController.invalidate(ScopeParser.PACKS, "PURCHASE_COMMITTED");
        instance.refresh();
    }
    void refresh() {
        if (refreshQueued.compareAndSet(false, true)) executor.execute(() -> { try { nextScope = 0; pollClock(); poll(); } finally { refreshQueued.set(false); } });
    }
    private void clearScopes(String reason) { for (int i = 0; i < 4; i++) NativeController.invalidate(i, reason); }
    private void clear(String reason) { clearScopes(reason); clock = null; NativeController.invalidate(ScopeParser.CLOCK, reason); }
    private void pollClock() {
        try {
            SettingsStore.Settings config = store.read();
            if (!config.enabled) { clear("DISABLED"); state = "已暂停"; return; }
            if (config.token.isEmpty()) { clear("TOKEN_MISSING"); state = "请保存本机服务的管理凭据"; return; }
            long before = SystemClock.elapsedRealtime();
            String json = request(config, ScopeParser.CLOCK);
            long received = SystemClock.elapsedRealtime();
            ScopeParser.Sample sample = new ScopeParser.Sample(json, received, received - before);
            if (!store.read().origin.equals(config.origin) || !store.read().token.equals(config.token)) return;
            // Prefetch publishes a typed immutable sample ONLY. Native use still
            // requires the observed live VM, actual game BaseUri/final origin,
            // enabled group and freshness. There is no pre-login origin bypass.
            if (!NativeController.scope(ScopeParser.CLOCK, ScopeParser.parse(ScopeParser.CLOCK, config.origin, json, sample, received))) throw new IllegalArgumentException("native clock");
            clock = new ClockSample(config, sample);
        } catch (Throwable error) {
            clock = null; NativeController.invalidate(ScopeParser.CLOCK, failureCode(error));
            state = "本机时钟读取失败；新存档同步保持待处理（" + failureCode(error) + "）";
        }
    }
    private void poll() {
        try {
            NativeController.connect();
            SettingsStore.Settings config = store.read();
            if (!config.enabled) { clear("DISABLED"); state = "已暂停"; return; }
            if (config.token.isEmpty()) { clear("TOKEN_MISSING"); state = "请保存本机服务的管理凭据"; return; }
            Map<String, Object> runtime = Json.parse(NativeController.status());
            if (!Json.flag(runtime, "vmReady") || !Json.flag(runtime, "originVerified") || !config.origin.equals(Json.text(runtime, "origin"))) {
                clearScopes("LOCAL_GAME_REQUEST_NOT_OBSERVED"); state = "本机时钟已预取，等待游戏连接已配置的本机服务"; return;
            }
            ClockSample current = clock;
            long received = SystemClock.elapsedRealtime();
            if (current == null || !current.matches(config) || received - current.sample.received < 0 || received - current.sample.received > 15000) {
                clearScopes("CLOCK_NOT_READY"); state = "等待本机真实时钟，新存档不会使用快进日历时间"; return;
            }
            if (received < nextScope) return;
            int successful = 0;
            for (int group = 0; group < 4; group++) {
                if (!config.group(group)) { NativeController.invalidate(group, "DISABLED"); continue; }
                try {
                    String json = request(config, group);
                    String wire = ScopeParser.parse(group, config.origin, json, current.sample, SystemClock.elapsedRealtime());
                    if (!NativeController.scope(group, wire)) throw new IllegalArgumentException("native scope");
                    successful++;
                } catch (Throwable error) { NativeController.invalidate(group, failureCode(error)); }
            }
            nextScope = SystemClock.elapsedRealtime() + 12000;
            state = "已同步 " + successful + " 类排期；存档使用真实时间";
        } catch (Throwable error) { clearScopes(failureCode(error)); nextScope = 0; state = "本机服务读取失败；排期覆盖已撤销（" + failureCode(error) + "）"; }
    }
    private static String failureCode(Throwable error) {
        if (error instanceof IOException) { String value = error.getMessage(); return value != null && value.matches("HTTP_[0-9]{3}") ? value : "NETWORK_UNAVAILABLE"; }
        return "RESPONSE_INVALID";
    }
    private static String request(SettingsStore.Settings settings, int group) throws IOException {
        String origin = ScopeParser.origin(settings.origin);
        HttpURLConnection connection = (HttpURLConnection) new URL(origin + "/api/admin/" + ScopeParser.PATHS[group]).openConnection(Proxy.NO_PROXY);
        int timeout = group == ScopeParser.CLOCK ? 1500 : 5000;
        connection.setInstanceFollowRedirects(false); connection.setConnectTimeout(timeout); connection.setReadTimeout(timeout);
        connection.setRequestMethod("GET"); connection.setRequestProperty("Accept", "application/json");
        connection.setRequestProperty("Accept-Encoding", "identity"); connection.setRequestProperty("X-Admin-Token", settings.token);
        try {
            int code = connection.getResponseCode(); if (code != 200) throw new IOException("HTTP_" + code);
            try (InputStream input = connection.getInputStream(); ByteArrayOutputStream output = new ByteArrayOutputStream()) {
                byte[] buffer = new byte[8192]; int count;
                while ((count = input.read(buffer)) != -1) {
                    if (output.size() + count > 4 * 1024 * 1024) throw new IOException("BODY_TOO_LARGE");
                    output.write(buffer, 0, count);
                }
                return StandardCharsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT).onUnmappableCharacter(CodingErrorAction.REPORT).decode(ByteBuffer.wrap(output.toByteArray())).toString();
            }
        } finally { connection.disconnect(); }
    }
}
