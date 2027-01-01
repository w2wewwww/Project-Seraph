package org.seraph.offline;

import android.os.SystemClock;
import android.security.NetworkSecurityPolicy;
import android.util.Log;
import java.io.IOException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.ProxySelector;
import java.net.URI;
import java.net.URL;
import java.util.List;
import java.util.concurrent.atomic.AtomicBoolean;
import org.json.JSONObject;

/** One opt-in diagnostic after the verified original SDK initializer returns.
 * Uses four fixed public Java getters. Never reads identity, credentials,
 * config maps or response bodies. The separate health GET is a transport probe. */
final class SdkJavaNetworkObservation implements AutoCloseable {
    private static final String ORIGIN = "http://127.0.0.1:18767";
    private static final String HEALTH = ORIGIN + "/api/health";
    private final AtomicBoolean cancelled = new AtomicBoolean();
    private final Thread worker;

    private SdkJavaNetworkObservation() {
        worker = new Thread(this::run, "SeraphSdkJavaNetworkObservation");
    }

    static SdkJavaNetworkObservation start() {
        if (!NativeBootstrap.sdkDiagnosticsAllowed()) return null;
        SdkJavaNetworkObservation observation = new SdkJavaNetworkObservation();
        observation.worker.start();
        return observation;
    }

    @Override public void close() {
        cancelled.set(true);
        worker.interrupt();
    }

    private boolean live() {
        return !cancelled.get() && !Thread.currentThread().isInterrupted() &&
                NativeBootstrap.sdkDiagnosticsAllowed();
    }

    private void run() {
        try {
            long deadline = SystemClock.elapsedRealtime() + 60000;
            while (live() && SystemClock.elapsedRealtime() < deadline) {
                JSONObject status = new JSONObject(NativeBootstrap.nativeStatus());
                JSONObject sdk = status.getJSONObject("sdk");
                JSONObject gate = status.getJSONObject("runtime_gate");
                if (sdk.optBoolean("cancelled", true) || gate.optBoolean("shutdown_started", true) ||
                        (gate.optBoolean("initialization_completed", false) && gate.optBoolean("reads_rejected", true))) return;
                if (sdk.optBoolean("fixed_entry_protected", false) && sdk.optBoolean("local_args_ready", false) &&
                        sdk.optInt("error", -1) == 0 && sdk.optLong("original_true_returns", 0) > 0 &&
                        gate.optBoolean("build_verified", false) && gate.optBoolean("initialization_completed", false)) {
                    JSONObject report = observeEndpoint();
                    if (!live()) return;
                    observeJavaTransport(report);
                    if (live()) Log.i("SeraphSdk", "sdk_java_network_phase=observed diagnostic_only=true " + report.toString());
                    return;
                }
                Thread.sleep(1000);
            }
        } catch (InterruptedException cancelledWait) {
            Thread.currentThread().interrupt();
        } catch (Exception | LinkageError unavailable) {
            if (live()) Log.w("SeraphSdk", "sdk_java_network_phase=unavailable reason=observation_boundary");
        }
    }

    private static Method getter(Class<?> owner, String name, Class<?> result, boolean isStatic) throws Exception {
        Method method = owner.getMethod(name);
        if (method.getReturnType() != result || method.getParameterTypes().length != 0 ||
                Modifier.isStatic(method.getModifiers()) != isStatic || method.getDeclaringClass() != owner)
            throw new IllegalStateException("public_getter_declaration");
        return method;
    }

    private static Object exact(Object value, Class<?> type) {
        if (value == null || value.getClass() != type) throw new IllegalStateException("public_getter_object_type");
        return value;
    }

    private static JSONObject observeEndpoint() throws Exception {
        JSONObject report = new JSONObject();
        report.put("endpoint_available", false);
        report.put("sdk_authentication_verified", false);
        try {
            ClassLoader loader = SdkJavaNetworkObservation.class.getClassLoader();
            Class<?> payment = Class.forName("net.gree.gamelib.payment.Payment", false, loader);
            Class<?> core = Class.forName("net.gree.gamelib.core.Core", false, loader);
            Class<?> config = Class.forName("net.gree.gamelib.core.Config", false, loader);
            Object paymentObject = exact(getter(payment, "getInstance", payment, true).invoke(null), payment);
            Object coreObject = exact(getter(payment, "getCore", core, false).invoke(paymentObject), core);
            Object configObject = exact(getter(core, "getConfig", config, false).invoke(coreObject), config);
            String base = (String) exact(getter(config, "getServerBaseUrl", String.class, false).invoke(configObject), String.class);
            if (base.length() > 512) throw new IllegalStateException("public_endpoint_size");
            URI uri = new URI(base);
            boolean plain = "http".equals(uri.getScheme()), tls = "https".equals(uri.getScheme());
            boolean clean = uri.getRawUserInfo() == null && uri.getRawQuery() == null && uri.getRawFragment() == null;
            boolean official = clean && (plain || tls) && "gl-payment.gree-apps.net".equals(uri.getHost());
            report.put("endpoint_available", true);
            report.put("endpoint_is_exact_local_origin", ORIGIN.equals(base));
            report.put("endpoint_is_official_origin", official);
            report.put("endpoint_http", plain);
            report.put("endpoint_https", tls);
            report.put("endpoint_has_userinfo_query_or_fragment", !clean);
            report.put("endpoint_has_v1_path", "/v1.0".equals(uri.getRawPath()) || "/v1.0/".equals(uri.getRawPath()));
            report.put("endpoint_local_sdk_port", clean && "127.0.0.1".equals(uri.getHost()) && uri.getPort() == 18767);
        } catch (Exception | LinkageError unavailable) {
            report.put("endpoint_reason", "fixed_public_getter_unavailable");
        }
        return report;
    }

    private static void observeJavaTransport(JSONObject report) throws Exception {
        report.put("cleartext_local_permitted", NetworkSecurityPolicy.getInstance().isCleartextTrafficPermitted("127.0.0.1"));
        boolean httpProxy = false, socksProxy = false;
        try {
            ProxySelector selector = ProxySelector.getDefault();
            List<Proxy> proxies = selector == null ? null : selector.select(new URI(HEALTH));
            if (proxies != null) for (Proxy proxy : proxies) {
                httpProxy |= proxy.type() == Proxy.Type.HTTP;
                socksProxy |= proxy.type() == Proxy.Type.SOCKS;
            }
            report.put("java_proxy_selection_available", true);
        } catch (RuntimeException unavailable) {
            report.put("java_proxy_selection_available", false);
        }
        report.put("java_http_proxy_selected", httpProxy);
        report.put("java_socks_proxy_selected", socksProxy);
        report.put("java_health_probe_scope", "fixed_local_public_health_only");
        HttpURLConnection connection = null;
        try {
            connection = (HttpURLConnection) new URL(HEALTH).openConnection();
            connection.setConnectTimeout(1500);
            connection.setReadTimeout(1500);
            connection.setInstanceFollowRedirects(false);
            connection.setRequestMethod("GET");
            report.put("java_health_http_status", connection.getResponseCode());
        } catch (SecurityException denied) {
            report.put("java_health_http_status", 0);
            report.put("java_health_permission_denied", true);
        } catch (IOException failure) {
            String message = failure.getMessage();
            String lower = message == null ? "" : message.toLowerCase(java.util.Locale.ROOT);
            report.put("java_health_http_status", 0);
            report.put("java_health_permission_denied", lower.contains("permission denied") || lower.contains("eacces") || lower.contains("eperm"));
            report.put("java_health_connection_refused", lower.contains("connection refused") || lower.contains("econnrefused"));
            report.put("java_health_cleartext_rejected", lower.contains("cleartext"));
            report.put("java_health_timeout", failure instanceof java.net.SocketTimeoutException);
            // Failure messages and proxy addresses are never logged.
        } finally {
            if (connection != null) connection.disconnect();
        }
    }
}
