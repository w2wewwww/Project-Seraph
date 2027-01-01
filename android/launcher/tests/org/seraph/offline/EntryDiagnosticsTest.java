package org.seraph.offline;

import java.math.BigDecimal;
import java.util.Arrays;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;

/** Host fixture for privacy, exact types and diagnostic integer boundaries. */
public final class EntryDiagnosticsTest {
    private static int checks;
    private static final Object POISON = new Object() {
        @Override public String toString() { throw new AssertionError("raw object stringified"); }
    };
    private static final Number POISON_NUMBER = new Number() {
        @Override public int intValue() { throw new AssertionError("arbitrary Number read"); }
        @Override public long longValue() { throw new AssertionError("arbitrary Number read"); }
        @Override public float floatValue() { throw new AssertionError("arbitrary Number read"); }
        @Override public double doubleValue() { throw new AssertionError("arbitrary Number read"); }
        @Override public String toString() { throw new AssertionError("raw Number stringified"); }
    };

    public static void main(String[] args) {
        privacyAndMetadata();
        strictTypes();
        numericBounds();
        phaseBoundaries();
        for (int metadataCase = 0; metadataCase < 4; metadataCase++) {
            try {
                EntryDiagnostics.sanitize(metadataCase == 0 ? null : new FakeValues(),
                        metadataCase == 1 ? 0 : 42, metadataCase == 2 ? -1 : 1000,
                        metadataCase == 3 ? -1 : 2000);
                throw new AssertionError("invalid metadata accepted");
            } catch (IllegalArgumentException expected) { checks++; }
        }
        System.out.println("entry diagnostics privacy and type checks=" + checks);
    }

    private static void privacyAndMetadata() {
        FakeValues root = new FakeValues();
        FakeValues gate = new FakeValues();
        FakeValues sdk = new FakeValues();
        root.values.put("runtime_gate", gate);
        root.values.put("sdk", sdk);
        root.values.put("phase", "runtime_ready");
        root.values.put("runtime_ready", Boolean.TRUE);
        root.values.put("pid", POISON);
        root.values.put("wallClockUnixMillis", POISON);
        root.values.put("elapsedRealtimeMillis", POISON);
        gate.values.put("phase", "initialization_observed");
        gate.values.put("initialization_completed", Boolean.TRUE);
        sdk.values.put("game_redirect_hooks_installed", Boolean.TRUE);
        sdk.values.put("game_redirect_ready", Boolean.FALSE);
        sdk.values.put("signature_verify_calls", 2);
        sdk.values.put("signature_verify_true_returns", 1L);
        sdk.values.put("signature_verify_false_returns", 1);
        sdk.values.put("installed_catalog_metadata_ready", Boolean.TRUE);
        sdk.values.put("installed_catalog_source_ready", Boolean.FALSE);
        sdk.values.put("installed_catalog_source_error", 4);
        sdk.values.put("installed_catalog_url_rewrites", 3);
        sdk.values.put("catalog_binary_url_rewrites", 3);
        sdk.values.put("supplemental_bundle_url_rejections", 4);
        String[] excluded = {"reason", "build_id", "version", "auth_scope", "installation_id", "subject",
                "x_uid", "account_id", "migration_id", "password", "headers", "session", "signature",
                "public_key", "private_key", "url", "path", "payload", "url_observations", "resource_io",
                "client_version_report"};
        for (FakeValues input : new FakeValues[]{root, gate, sdk}) {
            for (String key : excluded) {
                input.values.put(key, POISON);
                input.forbidden.add(key);
            }
        }
        sdk.values.put("game_login_verified", true);
        Map<String, Object> result = snapshot(root);
        require(result.get("pid").equals(42), "input PID escaped");
        require(result.get("wallClockUnixMillis").equals(1000L), "input wall time escaped");
        require(result.get("elapsedRealtimeMillis").equals(2000L), "input elapsed time escaped");
        require(result.get("schemaVersion").equals(1), "schema missing");
        require(result.get("runtime_ready").equals(true), "root readiness missing");
        Map<String, Object> selectedSdk = child(result, "sdk");
        require(selectedSdk.get("game_redirect_hooks_installed").equals(true), "hook observation missing");
        require(selectedSdk.get("game_redirect_ready").equals(false), "hook and readiness were conflated");
        require(selectedSdk.get("signature_verify_true_returns").equals(1L), "verify result missing");
        require(selectedSdk.get("signature_verify_false_returns").equals(1L), "verify failure missing");
        require(selectedSdk.get("catalog_binary_url_rewrites").equals(3L), "catalog count missing");
        require(selectedSdk.get("installed_catalog_source_ready").equals(false), "source readiness missing");
        require(selectedSdk.get("installed_catalog_source_error").equals(4L), "source rejection reason missing");
        require(selectedSdk.get("installed_catalog_url_rewrites").equals(3L), "installed catalog count missing");
        require(selectedSdk.get("supplemental_bundle_url_rejections").equals(4L), "bundle count missing");
        require(!selectedSdk.containsKey("game_login_verified"), "login claim copied");
        for (Map<String, Object> selected : Arrays.asList(result, child(result, "runtime_gate"), selectedSdk)) {
            for (String key : excluded) require(!selected.containsKey(key), "excluded field escaped");
        }
    }

    private static void strictTypes() {
        Object[] wrong = {null, "true", "1", 1.0d, 1.5d, Float.NaN, Double.POSITIVE_INFINITY,
                (short) 1, new BigDecimal("1"), POISON_NUMBER, POISON, new Object[]{true}, new HashMap<>()};
        for (Object value : wrong) {
            FakeValues root = new FakeValues();
            FakeValues sdk = new FakeValues();
            root.values.put("runtime_ready", value);
            root.values.put("sdk", sdk);
            sdk.values.put("signature_verify_calls", value);
            sdk.values.put("game_redirect_ready", value);
            Map<String, Object> result = snapshot(root);
            require(!result.containsKey("runtime_ready"), "root boolean coerced");
            require(!child(result, "sdk").containsKey("signature_verify_calls"), "counter coerced");
            require(!child(result, "sdk").containsKey("game_redirect_ready"), "SDK boolean coerced");
        }
        FakeValues root = new FakeValues();
        root.values.put("sdk", POISON);
        root.values.put("runtime_gate", new Object[]{POISON});
        Map<String, Object> result = snapshot(root);
        require(!result.containsKey("sdk") && !result.containsKey("runtime_gate"), "non-object group copied");
    }

    private static void numericBounds() {
        bounds("signature_verify_calls", 0, 4294967295L);
        bounds("framework_exception_flags", 0, 4294967295L);
        bounds("installed_catalog_url_rewrites", 0, 4294967295L);
        bounds("error", 0, 24);
        bounds("moderation_error", 0, 3);
        for (String key : new String[]{"prologue_diagnostic_error", "verify_observer_error",
                "state_observer_error", "unity_type_reference_error", "request_type_reference_error",
                "installed_catalog_source_error"})
            bounds(key, 0, 4);
        bounds("prologue_error_code", Integer.MIN_VALUE, Integer.MAX_VALUE);
        bounds("prologue_state_value", -1, 24);
        bounds("prologue_state_seen_mask", 0, 33554431);
        FakeValues root = new FakeValues();
        FakeValues gate = new FakeValues();
        root.values.put("runtime_gate", gate);
        gate.values.put("active_readers", -1);
        gate.values.put("active_forward_calls", 4294967296L);
        gate.values.put("backend_error", (long) Integer.MIN_VALUE);
        gate.values.put("rollback_error", "4");
        Map<String, Object> result = child(snapshot(root), "runtime_gate");
        require(result.get("backend_error").equals((long) Integer.MIN_VALUE), "signed gate error rejected");
        require(!result.containsKey("active_readers") && !result.containsKey("active_forward_calls") &&
                !result.containsKey("rollback_error"), "gate integer boundary failed");
        for (String key : new String[]{"backend_error", "rollback_error"}) {
            for (long value : new long[]{Integer.MIN_VALUE, -1, 0, Integer.MAX_VALUE,
                    (long) Integer.MIN_VALUE - 1, (long) Integer.MAX_VALUE + 1}) {
                gate.values.put(key, value);
                result = child(snapshot(root), "runtime_gate");
                require(result.containsKey(key) == (value >= Integer.MIN_VALUE && value <= Integer.MAX_VALUE),
                        "signed gate error boundary failed");
            }
        }
    }

    private static void bounds(String key, long minimum, long maximum) {
        for (long value : new long[]{minimum, maximum, minimum - 1, maximum + 1, Long.MIN_VALUE, Long.MAX_VALUE}) {
            FakeValues root = new FakeValues();
            FakeValues sdk = new FakeValues();
            root.values.put("sdk", sdk);
            sdk.values.put(key, value);
            Map<String, Object> result = child(snapshot(root), "sdk");
            require(result.containsKey(key) == (value >= minimum && value <= maximum), "integer bound failed");
        }
    }

    private static void phaseBoundaries() {
        FakeValues root = new FakeValues();
        FakeValues gate = new FakeValues();
        root.values.put("runtime_gate", gate);
        for (Object phase : new Object[]{"runtime_ready secret_payload", "RUNTIME_READY", "../private", POISON, 1, null}) {
            root.values.put("phase", phase);
            gate.values.put("phase", phase);
            root.values.put("target_diagnostics_phase", phase);
            root.values.put("native_entry_diagnostics_phase", phase);
            Map<String, Object> result = snapshot(root);
            require(result.get("phase").equals("unknown"), "root phase content escaped");
            require(child(result, "runtime_gate").get("phase").equals("unknown"), "gate phase content escaped");
            require(result.get("target_diagnostics_phase").equals("unknown"), "target phase content escaped");
            require(result.get("native_entry_diagnostics_phase").equals("unknown"), "entry phase content escaped");
        }
        root.values.put("phase", "runtime_probe_incomplete");
        root.values.put("target_diagnostics_phase", "incomplete");
        root.values.put("native_entry_diagnostics_phase", "recorded");
        gate.values.put("phase", "shutdown_forward_timeout_rejected");
        Map<String, Object> result = snapshot(root);
        require(result.get("phase").equals("runtime_probe_incomplete"), "known root phase missing");
        require(result.get("target_diagnostics_phase").equals("incomplete"), "known target phase missing");
        require(result.get("native_entry_diagnostics_phase").equals("recorded"), "known entry phase missing");
        require(child(result, "runtime_gate").get("phase").equals("shutdown_forward_timeout_rejected"),
                "known gate phase missing");
    }

    private static Map<String, Object> snapshot(FakeValues source) {
        return EntryDiagnostics.sanitize(source, 42, 1000, 2000);
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> child(Map<String, Object> source, String key) {
        return (Map<String, Object>) source.get(key);
    }

    private static void require(boolean value, String message) {
        checks++;
        if (!value) throw new AssertionError(message);
    }

    private static final class FakeValues implements EntryDiagnostics.Values {
        final Map<String, Object> values = new HashMap<>();
        final Set<String> forbidden = new HashSet<>();
        @Override public Object scalar(String key) {
            if (forbidden.contains(key)) throw new AssertionError("sensitive field accessed");
            return values.get(key);
        }
        @Override public EntryDiagnostics.Values object(String key) {
            if (!"runtime_gate".equals(key) && !"sdk".equals(key))
                throw new AssertionError("unknown object accessed");
            Object value = values.get(key);
            return value instanceof FakeValues ? (FakeValues) value : null;
        }
    }
}
