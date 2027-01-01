package org.seraph.offline;

import java.util.LinkedHashMap;
import java.util.Map;

/** Exact scalar whitelist for the opt-in entry snapshot. Never enumerates native input. */
final class EntryDiagnostics {
    private static final long UINT32_MAX = 4294967295L;
    private static final String[] PHASES = {
        "idle", "starting", "waiting_library", "waiting_init_completion", "failed",
        "runtime_probe_incomplete", "runtime_ready", "runtime_probe_deferred"
    };
    private static final String[] DIAGNOSTIC_PHASES = {
        "not_started", "running", "disabled", "deferred", "failed", "recorded", "incomplete"
    };
    private static final String[] GATE_PHASES = {
        "disabled", "arming", "awaiting_module", "installing_init_observers", "awaiting_init_return",
        "init_returned_false", "initialization_observed", "shutdown_forward_reentry_rejected",
        "shutdown_started", "shutdown_forward_timeout_rejected", "shutdown_returned", "module_unloading",
        "module_rejected", "auxiliary_protection_failed", "context_rejected", "late_arm_rejected",
        "backend_rejected", "backend_failed", "observer_failed"
    };
    private static final String[] ROOT_BOOLEANS = {
        "exports_bound", "runtime_initialization_observed", "runtime_api_probe_started",
        "runtime_init_observer_enabled", "runtime_ready", "target_diagnostics_enabled",
        "target_thread_attach_succeeded", "native_entry_diagnostics_enabled",
        "native_entries_currently_verified", "managed_game_hooks_installed"
    };
    private static final String[] GATE_BOOLEANS = {
        "build_verified", "module_loaded", "init_hook_installed", "utf16_hook_installed",
        "shutdown_hook_installed", "successful_init_observed", "initialization_completed",
        "reads_rejected", "shutdown_started", "shutdown_returned"
    };
    private static final String[] GATE_COUNTERS = {
        "active_readers", "active_forward_calls"
    };
    private static final String[] SDK_BOOLEANS = {
        "compiled", "sdk_mode_requested", "sdk_transport_enabled", "game_redirect_compiled",
        "game_redirect_requested", "game_redirect_hooks_installed", "game_redirect_ready",
        "game_redirect_abi_verified", "redirect_abi_observed", "managed_game_hooks_installed",
        "offline_redirect_observed", "installed_catalog_metadata_ready", "installed_catalog_source_ready", "bundle_cache_enabled",
        "prologue_diagnostic_hooks_installed", "prologue_error_code_present",
        "verify_observer_ready", "verify_observer_installed", "state_observer_ready",
        "state_observer_installed", "game_public_key_spki_prepared", "moderation_ready",
        "moderation_hook_installed", "config_verified", "fixed_entry_protected",
        "pristine_entry_verified", "owned_prefix_diagnostics_verified", "public_dispatcher_readback",
        "public_dictionary_readback", "local_args_ready", "cancelled"
    };
    private static final String[] SDK_COUNTERS = {
        "redirect_urls_seen", "redirect_rewrites", "redirect_header_injections",
        "server_public_key_replacements", "redirect_abi_mismatches",
        "redirect_method_info_identity_mismatches", "redirect_official_api_url_observations",
        "redirect_file_url_observations", "redirect_local_url_observations",
        "redirect_other_http_url_observations", "redirect_other_url_observations",
        "redirect_string_allocation_failures", "redirect_string_root_failures",
        "redirect_get_url_calls", "redirect_get_url_readbacks", "public_maintenance_url_matches",
        "public_maintenance_url_rewrites", "installed_catalog_url_rewrites", "catalog_hash_url_matches", "catalog_hash_url_rewrites",
        "catalog_binary_url_matches", "catalog_binary_url_rewrites", "catalog_target_rejections",
        "bundle_cache_url_matches", "bundle_cache_url_rewrites", "bundle_cache_url_rejections",
        "supplemental_bundle_url_matches", "supplemental_bundle_url_rewrites",
        "supplemental_bundle_url_rejections", "prologue_diagnostic_abi_mismatches",
        "prologue_diagnostic_rejected_calls", "prologue_diagnostic_method_info_mismatches",
        "prologue_dialog_error_calls", "sdk_set_config_observed_calls",
        "sdk_server_url_config_observed_calls", "sdk_config_local_origin_observations",
        "sdk_config_official_origin_observations", "start_diagnostic_abi_mismatches",
        "start_diagnostic_rejected_calls", "start_diagnostic_method_info_mismatches",
        "signature_verify_calls", "signature_verify_true_returns", "signature_verify_false_returns",
        "prologue_state_calls", "prologue_state_invalid_returns", "unity_type_reference_resolutions",
        "unity_class_name_misses", "request_index_resolutions", "request_class_name_misses",
        "moderation_entries", "moderation_original_calls", "moderation_true_returns",
        "moderation_false_returns", "moderation_rejected_calls", "moderation_abi_mismatches",
        "moderation_method_info_mismatches", "observed_entries", "original_calls",
        "original_true_returns", "original_false_returns", "rejected_calls", "framework_exception_flags"
    };
    private static final String[] SDK_DIAGNOSTIC_ERRORS = {
        "prologue_diagnostic_error", "verify_observer_error", "state_observer_error",
        "unity_type_reference_error", "request_type_reference_error", "installed_catalog_source_error"
    };

    interface Values {
        Object scalar(String key);
        Values object(String key);
    }

    private EntryDiagnostics() {}

    static Map<String, Object> sanitize(Values source, int pid, long wallClock, long elapsedRealtime) {
        if (source == null || pid <= 0 || wallClock < 0 || elapsedRealtime < 0)
            throw new IllegalArgumentException("entry_snapshot_boundary");
        Map<String, Object> result = new LinkedHashMap<>();
        result.put("schemaVersion", 1);
        result.put("pid", pid);
        result.put("wallClockUnixMillis", wallClock);
        result.put("elapsedRealtimeMillis", elapsedRealtime);
        phase(result, source, "phase", PHASES);
        phase(result, source, "target_diagnostics_phase", DIAGNOSTIC_PHASES);
        phase(result, source, "native_entry_diagnostics_phase", DIAGNOSTIC_PHASES);
        booleans(result, source, ROOT_BOOLEANS);

        Values gate = source.object("runtime_gate");
        if (gate != null) {
            Map<String, Object> selected = new LinkedHashMap<>();
            phase(selected, gate, "phase", GATE_PHASES);
            booleans(selected, gate, GATE_BOOLEANS);
            integers(selected, gate, GATE_COUNTERS, 0, UINT32_MAX);
            integer(selected, gate, "backend_error", Integer.MIN_VALUE, Integer.MAX_VALUE);
            integer(selected, gate, "rollback_error", Integer.MIN_VALUE, Integer.MAX_VALUE);
            result.put("runtime_gate", selected);
        }

        Values sdk = source.object("sdk");
        if (sdk != null) {
            Map<String, Object> selected = new LinkedHashMap<>();
            booleans(selected, sdk, SDK_BOOLEANS);
            integers(selected, sdk, SDK_COUNTERS, 0, UINT32_MAX);
            integers(selected, sdk, SDK_DIAGNOSTIC_ERRORS, 0, 4);
            integer(selected, sdk, "error", 0, 24);
            integer(selected, sdk, "moderation_error", 0, 3);
            integer(selected, sdk, "prologue_error_code", Integer.MIN_VALUE, Integer.MAX_VALUE);
            integer(selected, sdk, "prologue_state_value", -1, 24);
            integer(selected, sdk, "prologue_state_seen_mask", 0, 33554431);
            result.put("sdk", selected);
        }
        return result;
    }

    private static void phase(Map<String, Object> target, Values source, String key, String[] allowed) {
        Object value = source.scalar(key);
        if (value instanceof String) {
            for (String candidate : allowed) {
                if (candidate.equals(value)) {
                    target.put(key, candidate);
                    return;
                }
            }
        }
        target.put(key, "unknown");
    }

    private static void booleans(Map<String, Object> target, Values source, String[] keys) {
        for (String key : keys) {
            Object value = source.scalar(key);
            if (value instanceof Boolean) target.put(key, value);
        }
    }

    private static void integers(Map<String, Object> target, Values source, String[] keys, long minimum, long maximum) {
        for (String key : keys) integer(target, source, key, minimum, maximum);
    }

    private static void integer(Map<String, Object> target, Values source, String key, long minimum, long maximum) {
        Object value = source.scalar(key);
        // Android JSON integer tokens are Integer or Long. Reject coercion and floating-point tokens.
        if (!(value instanceof Integer) && !(value instanceof Long)) return;
        long number = ((Number) value).longValue();
        if (number >= minimum && number <= maximum) target.put(key, number);
    }
}
