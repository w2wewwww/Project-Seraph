#include "resource_gate.h"
#include "resource_gate_profile.h"
#include "resource_index_profile.h"
#include "bootstrap_version.h"
#include "clone_bundle_cache.h"
#include "seraph_resource_integration.h"

#include <android/log.h>
#include <dlfcn.h>
#include <elf.h>
#include <fcntl.h>
#include <link.h>
#include <pthread.h>
#include <sys/stat.h>
#include <unistd.h>

#include <array>
#include <atomic>
#include <chrono>
#include <cerrno>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <limits.h>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <unordered_map>

#ifndef SERAPH_RESOURCE_IO_INTEGRATION
#define SERAPH_RESOURCE_IO_INTEGRATION 0
#endif

namespace seraph {
namespace {
namespace profile = resource_profile;
constexpr bool kCompiled = SERAPH_RESOURCE_IO_INTEGRATION != 0;
using Clock = std::chrono::steady_clock;
struct State {
    bool bootstrap_started = false;
    bool root_verified = false;
    bool published = false;
    bool files_verified = false;
    bool index_started = false;
    bool index_ready = false;
    bool index_report_recorded = false;
    int index_start_rc = 0;
    int index_start_errno = 0;
    bool index_cancelled_at_return = false;
    bool worker_started = false;
    bool module_verified = false;
    bool install_attempted = false;
    bool hooks_installed = false;
    bool install_report_recorded = false;
    int install_start_rc = 0;
    int install_start_errno = 0;
    bool install_cancelled_at_return = false;
    std::string phase = kCompiled ? "profile_opt_in_pending" : "compiled_off";
    std::string reason;
    std::string root;
    std::array<std::string, profile::kInputs.size()> origins;
    std::string mapped_origin;
    std::string mapped_build_id;
    std::int64_t index_finished_ms = 0;
    std::int64_t worker_started_ms = 0;
    std::int64_t worker_poll_started_ms = 0;
    std::int64_t module_seen_ms = 0;
    std::int64_t hooks_finished_ms = 0;
    std::array<seraph_resource_index_entry_result, profile::kIndexEntryCount> index_results{};
    seraph_resource_index_batch_result batch{};
    seraph_index_batch_summary index_summary{};
    seraph_resource_integration_report integration{};
};
State g_state;
std::mutex g_mutex;
std::atomic<bool> g_cancelled{false};

std::int64_t monotonic_ms() {
    return std::chrono::duration_cast<std::chrono::milliseconds>(Clock::now().time_since_epoch()).count();
}
const char* boolean(bool value) { return value ? "true" : "false"; }
std::string quote(const std::string& value) {
    std::string out = "\"";
    for (const unsigned char c : value) {
        if (c == '\\' || c == '"') out += '\\';
        out += c >= 32 ? static_cast<char>(c) : '?';
    }
    return out + "\"";
}

const char* index_outcome_name(int outcome, bool processed) {
    if (!processed) return "not_processed";
    switch (outcome) {
        case SERAPH_INDEX_CREATED: return "created";
        case SERAPH_INDEX_PRESERVED_INFO: return "preserved_info";
        case SERAPH_INDEX_PRESERVED_LOCAL_DATA: return "preserved_local_data";
        case SERAPH_INDEX_REJECTED_ENTRY: return "rejected_entry";
        case SERAPH_INDEX_SOURCE_FAILED: return "source_failed";
        case SERAPH_INDEX_CLONE_FAILED: return "clone_failed";
        case SERAPH_INDEX_CANCELLED: return "cancelled";
        default: return "unknown";
    }
}
std::string index_entry_json(std::size_t ordinal,
    const seraph_resource_index_entry_result& result, bool processed) {
    const auto& fixed = profile::kIndexEntries[ordinal];
    return std::string("{\"ordinal\":") + std::to_string(ordinal) +
        ",\"cache_key\":" + quote(fixed.cache_key) + ",\"version\":" + quote(fixed.version) +
        ",\"processed\":" + boolean(processed) + ",\"outcome\":" + std::to_string(result.outcome) +
        ",\"outcome_name\":" + quote(index_outcome_name(result.outcome, processed)) +
        ",\"error_number\":" + std::to_string(result.error_number) +
        ",\"source_header_verified\":" + std::to_string(result.source_header_verified) +
        ",\"index_created\":" + std::to_string(result.index_created) +
        ",\"directory_sync_succeeded\":" + std::to_string(result.directory_sync_succeeded) + "}";
}
std::string index_summary_json(const seraph_index_batch_summary& s, int start_rc,
    int start_errno, bool cancelled_at_return) {
    return std::string("{\"profile_id\":") + quote(profile::kIndexProfileId) +
        ",\"observation_sha256\":" + quote(profile::kIndexObservationSha256) +
        ",\"expected_bytes\":" + std::to_string(profile::kIndexExpectedBytes) +
        ",\"expected\":" + std::to_string(s.expected) + ",\"processed\":" + std::to_string(s.processed) +
        ",\"unprocessed\":" + std::to_string(s.unprocessed) +
        ",\"created\":" + std::to_string(s.created) + ",\"preserved_info\":" + std::to_string(s.preserved_info) +
        ",\"preserved_local_data\":" + std::to_string(s.preserved_local_data) +
        ",\"source_verified\":" + std::to_string(s.source_verified) + ",\"rejected\":" + std::to_string(s.rejected) +
        ",\"source_failed\":" + std::to_string(s.source_failed) + ",\"clone_failed\":" + std::to_string(s.clone_failed) +
        ",\"cancelled\":" + std::to_string(s.cancelled) + ",\"unknown_outcomes\":" + std::to_string(s.unknown_outcomes) +
        ",\"directory_sync_unconfirmed\":" + std::to_string(s.directory_sync_unconfirmed) +
        ",\"semantic_errors\":" + std::to_string(s.semantic_errors) +
        ",\"arguments_valid\":" + boolean(s.arguments_valid) + ",\"counts_match_api\":" + boolean(s.counts_match_api) +
        ",\"logical_ready\":" + boolean(s.logical_ready) + ",\"start_rc\":" + std::to_string(start_rc) +
        ",\"start_errno\":" + std::to_string(start_errno) + ",\"cancelled_at_return\":" + boolean(cancelled_at_return) +
        ",\"root_source_whole_hashes_recorded\":true,\"official_published_digests_verified\":false," +
        "\"runtime_clone_whole_hashes_verified\":false,\"game_usability_verified\":false}";
}
std::string index_entries_json(const State& s) {
    std::string text = "[";
    for (std::size_t i = 0; i < s.index_results.size(); ++i) {
        if (i) text += ',';
        text += index_entry_json(i, s.index_results[i], i < s.batch.processed);
    }
    return text + "]";
}

const char* install_stage_name(int stage) {
    switch (stage) {
        case SERAPH_INSTALL_NONE: return "none";
        case SERAPH_INSTALL_VALIDATE_CONFIG: return "validate_config";
        case SERAPH_INSTALL_RESOLVE_ORIGINALS: return "resolve_originals";
        case SERAPH_INSTALL_ADAPTER_INIT: return "adapter_init";
        case SERAPH_INSTALL_PAGE_SIZE: return "page_size";
        case SERAPH_INSTALL_PIN_MODULES: return "pin_modules";
        case SERAPH_INSTALL_READ_MAPS: return "read_maps";
        case SERAPH_INSTALL_VERIFY_MODULE: return "verify_module";
        case SERAPH_INSTALL_READ_DYNAMIC: return "read_dynamic";
        case SERAPH_INSTALL_COLLECT_RELOCATIONS: return "collect_relocations";
        case SERAPH_INSTALL_APPLY_SLOTS: return "apply_slots";
        case SERAPH_INSTALL_FINALIZE: return "finalize";
        case SERAPH_INSTALL_COMPLETE: return "complete";
        default: return "unknown";
    }
}

// All labels come from fixed native constants. The report has no paths,
// resource content, arbitrary exceptions or game/SDK function pointers.
std::string install_report_json(const seraph_resource_integration_report& report,
    int start_rc, int start_errno, bool mapped_gate_verified,
    bool installed_postconditions, bool cancelled_at_return) {
    return std::string("{\"bootstrap_version\":") + quote(kBootstrapVersion) +
        ",\"report_abi\":" + std::to_string(report.abi_version) +
        ",\"start_rc\":" + std::to_string(start_rc) +
        ",\"start_errno\":" + std::to_string(start_errno) +
        ",\"install_stage\":" + std::to_string(report.install_stage) +
        ",\"install_stage_name\":" + quote(install_stage_name(report.install_stage)) +
        ",\"failure_stage\":" + std::to_string(report.failure_stage) +
        ",\"failure_stage_name\":" + quote(install_stage_name(report.failure_stage)) +
        ",\"install_error\":" + std::to_string(report.install_error) +
        ",\"initialized\":" + boolean(report.initialized) +
        ",\"enabled\":" + boolean(report.enabled) +
        ",\"mapped_gate_verified\":" + boolean(mapped_gate_verified) +
        ",\"installed_postconditions\":" + boolean(installed_postconditions) +
        ",\"cancelled_at_return\":" + boolean(cancelled_at_return) +
        ",\"modules_verified\":" + std::to_string(report.modules_verified) +
        ",\"slots_prepared\":" + std::to_string(report.slots_prepared) +
        ",\"import_slots_installed\":" + std::to_string(report.import_slots_installed) +
        ",\"import_slots_rolled_back\":" + std::to_string(report.import_slots_rolled_back) +
        ",\"import_slots_preserved_unknown\":" + std::to_string(report.import_slots_preserved_unknown) +
        ",\"protection_restore_failures\":" + std::to_string(report.protection_restore_failures) +
        ",\"map_count\":" + std::to_string(report.map_count) +
        ",\"map_capacity\":" + std::to_string(report.map_capacity) +
        ",\"map_lines_seen\":" + std::to_string(report.map_lines_seen) +
        ",\"maps_complete\":" + boolean(report.maps_complete) +
        ",\"loader_broker_requests\":" + std::to_string(report.loader_broker_requests) +
        ",\"loader_broker_failures\":" + std::to_string(report.loader_broker_failures) +
        ",\"loader_shared_opens\":" + std::to_string(report.loader_shared_opens) +
        ",\"loader_shared_stats\":" + std::to_string(report.loader_shared_stats) +
        ",\"loader_read_calls\":" + std::to_string(report.loader_read_calls) +
        ",\"loader_read_bytes\":" + std::to_string(report.loader_read_bytes) +
        ",\"loader_mmap_calls\":" + std::to_string(report.loader_mmap_calls) +
        ",\"loader_mmap_successes\":" + std::to_string(report.loader_mmap_successes) +
        ",\"loader_mmap_denied\":" + std::to_string(report.loader_mmap_denied) +
        ",\"loader_shared_closes\":" + std::to_string(report.loader_shared_closes) +
        ",\"fd_tracking_overflow\":" + std::to_string(report.fd_tracking_overflow) + "}";
}
void event(const char* name, const char* reason = "") {
    {
        std::lock_guard<std::mutex> guard(g_mutex);
        g_state.phase = name;
        g_state.reason = reason;
    }
    const auto message = std::string("resource phase=") + name + " reason=" + reason +
        " monotonic_ms=" + std::to_string(monotonic_ms());
    __android_log_write(ANDROID_LOG_INFO, "SeraphResourceGate", message.c_str());
}
bool main_process() {
    const int fd = open("/proc/self/cmdline", O_RDONLY | O_CLOEXEC);
    if (fd < 0) return false;
    char name[128]{};
    const auto count = read(fd, name, sizeof(name) - 1);
    const int closed = close(fd);
    return count > 0 && closed == 0 && std::strcmp(name, profile::kPackage) == 0;
}
bool copy_java(JNIEnv* env, jstring value, std::string& out, std::size_t max) {
    if (!value || env->GetStringLength(value) < 1 ||
        static_cast<std::size_t>(env->GetStringLength(value)) > max) return false;
    const char* text = env->GetStringUTFChars(value, nullptr);
    if (!text) return false;
    try {
        const auto size = std::strlen(text);
        const bool valid = size <= max;
        if (valid) out.assign(text, size);
        env->ReleaseStringUTFChars(value, text);
        return valid;
    } catch (...) { env->ReleaseStringUTFChars(value, text); throw; }
}
bool copy_array(JNIEnv* env, jobjectArray values, std::array<std::string, profile::kInputs.size()>& out,
    std::size_t limit) {
    if (!values || env->GetArrayLength(values) != static_cast<jsize>(out.size())) return false;
    for (std::size_t i = 0; i < out.size(); ++i) {
        auto item = static_cast<jstring>(env->GetObjectArrayElement(values, static_cast<jsize>(i)));
        if (env->ExceptionCheck()) return false;
        const bool valid = copy_java(env, item, out[i], limit);
        if (item) env->DeleteLocalRef(item);
        if (!valid || env->ExceptionCheck()) return false;
    }
    return true;
}
bool verified_origin(const std::string& origin, const char* member) {
    const auto marker = origin.find("!/");
    if (marker == std::string::npos || origin.find("!/", marker + 2) != std::string::npos ||
        origin.substr(marker + 2) != member) return false;
    const auto apk = origin.substr(0, marker);
    if (apk.rfind("/data/app/", 0) != 0 || apk.size() < 5 ||
        apk.compare(apk.size() - 4, 4, ".apk") != 0) return false;
    char canonical[PATH_MAX]{};
    if (!realpath(apk.c_str(), canonical) || apk != canonical) return false;
    const int fd = open(apk.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW);
    if (fd < 0) return false;
    struct stat info{};
    const bool valid = fstat(fd, &info) == 0 && S_ISREG(info.st_mode) && info.st_size > 0;
    return close(fd) == 0 && valid;
}

#if SERAPH_RESOURCE_IO_INTEGRATION
int is_cancelled(void*) { return g_cancelled.load(std::memory_order_acquire) ? 1 : 0; }
seraph_resource_io_config io_config(const std::string& root) {
    return {root.c_str(), profile::kSocket, 0, 1000};
}
struct Module {
    std::size_t matches = 0;
    std::uintptr_t base = 0;
    const ElfW(Phdr)* phdr = nullptr;
    ElfW(Half) phnum = 0;
    char path[PATH_MAX]{};
    char build_id[129]{};
    bool invalid = false;
};
bool readable(const dl_phdr_info& info, std::uintptr_t address, std::size_t length) {
    for (ElfW(Half) i = 0; i < info.dlpi_phnum; ++i) {
        const auto& p = info.dlpi_phdr[i];
        if (p.p_type != PT_LOAD || !(p.p_flags & PF_R) || p.p_vaddr > UINTPTR_MAX - info.dlpi_addr) continue;
        const auto begin = static_cast<std::uintptr_t>(info.dlpi_addr + p.p_vaddr);
        if (p.p_memsz > UINTPTR_MAX - begin) continue;
        const auto end = begin + static_cast<std::uintptr_t>(p.p_memsz);
        if (address >= begin && address <= end && length <= end - address) return true;
    }
    return false;
}
bool build_id(const dl_phdr_info& info, char (&out)[129]) {
    constexpr char hex[] = "0123456789abcdef";
    bool found = false;
    for (ElfW(Half) i = 0; i < info.dlpi_phnum; ++i) {
        const auto& p = info.dlpi_phdr[i];
        if (p.p_type != PT_NOTE || p.p_memsz > 1024 * 1024 || p.p_vaddr > UINTPTR_MAX - info.dlpi_addr) continue;
        const auto address = static_cast<std::uintptr_t>(info.dlpi_addr + p.p_vaddr);
        const auto size = static_cast<std::size_t>(p.p_memsz);
        if (!readable(info, address, size)) continue;
        const auto* bytes = reinterpret_cast<const unsigned char*>(address);
        std::size_t cursor = 0;
        while (cursor <= size && sizeof(ElfW(Nhdr)) <= size - cursor) {
            ElfW(Nhdr) note{};
            std::memcpy(&note, bytes + cursor, sizeof(note));
            const auto name = cursor + sizeof(note);
            if (note.n_namesz > size - name) return false;
            const auto description = (name + note.n_namesz + 3u) & ~std::size_t(3u);
            if (description > size || note.n_descsz > size - description) return false;
            if (note.n_type == NT_GNU_BUILD_ID && note.n_namesz == 4 &&
                std::memcmp(bytes + name, "GNU\0", 4) == 0) {
                if (found || note.n_descsz == 0 || note.n_descsz > 64) return false;
                for (std::size_t n = 0; n < note.n_descsz; ++n) {
                    out[n * 2] = hex[bytes[description + n] >> 4];
                    out[n * 2 + 1] = hex[bytes[description + n] & 15];
                }
                out[note.n_descsz * 2] = '\0';
                found = true;
            }
            cursor = (description + note.n_descsz + 3u) & ~std::size_t(3u);
        }
    }
    return found;
}
int find_unity(dl_phdr_info* info, std::size_t, void* raw) noexcept {
    auto& result = *static_cast<Module*>(raw);
    if (!info->dlpi_name) return 0;
    const auto length = strnlen(info->dlpi_name, PATH_MAX);
    if (length == PATH_MAX) { result.invalid = true; return 0; }
    const char* basename = std::strrchr(info->dlpi_name, '/');
    basename = basename ? basename + 1 : info->dlpi_name;
    if (std::strcmp(basename, profile::kInputs[0].label) != 0) return 0;
    ++result.matches;
    if (result.matches != 1 || !info->dlpi_phdr || !info->dlpi_phnum ||
        info->dlpi_phnum > 256 || !info->dlpi_addr) { result.invalid = true; return 0; }
    result.base = static_cast<std::uintptr_t>(info->dlpi_addr);
    result.phdr = info->dlpi_phdr;
    result.phnum = info->dlpi_phnum;
    std::memcpy(result.path, info->dlpi_name, length + 1);
    if (!build_id(*info, result.build_id)) result.invalid = true;
    return 0;
}
bool same_module(const Module& a, const Module& b, const std::string& origin) {
    return !a.invalid && !b.invalid && a.matches == 1 && b.matches == 1 &&
        a.base == b.base && a.phdr == b.phdr && a.phnum == b.phnum &&
        origin == a.path && origin == b.path &&
        std::strcmp(a.build_id, profile::kInputs[0].build_id) == 0 &&
        std::strcmp(b.build_id, profile::kInputs[0].build_id) == 0;
}
void* early_worker(void*) noexcept {
    try {
        std::string root, origin;
        { std::lock_guard<std::mutex> guard(g_mutex); root = g_state.root; origin = g_state.origins[0]; }
        { std::lock_guard<std::mutex> guard(g_mutex); g_state.worker_poll_started_ms = monotonic_ms(); }
        event("waiting_original_unity_mapping");
        const auto deadline = Clock::now() + std::chrono::seconds(90);
        Module module;
        while (!g_cancelled.load(std::memory_order_acquire) && Clock::now() < deadline) {
            module = {};
            dl_iterate_phdr(find_unity, &module);
            if (module.invalid || module.matches > 1) { event("rejected", "unity_mapping_not_unique_or_invalid"); return nullptr; }
            if (module.matches == 1) break;
            std::this_thread::sleep_for(std::chrono::milliseconds(2));
        }
        if (g_cancelled.load(std::memory_order_acquire)) { event("cancelled"); return nullptr; }
        if (module.matches != 1) { event("rejected", "unity_mapping_timeout"); return nullptr; }
        {
            std::lock_guard<std::mutex> guard(g_mutex);
            g_state.module_seen_ms = monotonic_ms();
            g_state.mapped_origin = module.path;
            g_state.mapped_build_id = module.build_id;
        }
        if (origin != module.path || std::strcmp(module.build_id, profile::kInputs[0].build_id)) {
            event("rejected", "mapped_unity_origin_or_build_id_mismatch"); return nullptr;
        }
        // NOLOAD cannot execute an unobserved candidate's constructors.
        void* pin = dlopen(origin.c_str(), RTLD_NOW | RTLD_LOCAL | RTLD_NOLOAD);
        if (!pin) { event("rejected", "verified_unity_noload_pin_failed"); return nullptr; }
        Module pinned;
        dl_iterate_phdr(find_unity, &pinned);
        if (!same_module(module, pinned, origin) || g_cancelled.load(std::memory_order_acquire)) {
            dlclose(pin); event("rejected", "pinned_unity_revalidation_failed_or_cancelled"); return nullptr;
        }
        const auto identity_log = std::string("mapped_unity_verified dlpi_name=") + origin +
            " build_id=" + module.build_id + " monotonic_ms=" + std::to_string(monotonic_ms());
        __android_log_write(ANDROID_LOG_INFO, "SeraphResourceGate", identity_log.c_str());
        {
            std::lock_guard<std::mutex> guard(g_mutex);
            g_state.module_verified = true;
            g_state.install_attempted = true;
        }
        const auto& unity = profile::kInputs[0];
        const seraph_resource_module_gate gate{unity.label, unity.build_id, unity.sha256};
        const seraph_resource_integration_config config{SERAPH_RESOURCE_INTEGRATION_ABI,
            static_cast<std::uint32_t>(getuid()), 1, io_config(root), &gate, 1};
        seraph_resource_integration_report report{};
        const int rc = seraph_resource_integration_start(&config, &report);
        // The callee defines errno at return. Pin release, formatting, logging
        // or a later disable must not replace the original error observation.
        const int start_errno = errno;
        const bool cancelled_at_return = g_cancelled.load(std::memory_order_acquire);
        const bool installed = rc == 0 && start_errno == 0 && report.install_error == 0 &&
            report.abi_version == SERAPH_RESOURCE_INTEGRATION_ABI &&
            report.enabled && report.install_stage == SERAPH_INSTALL_COMPLETE &&
            report.failure_stage == SERAPH_INSTALL_NONE && report.maps_complete &&
            report.map_count > 0 && report.map_count <= report.map_capacity &&
            report.modules_verified == 1 &&
            report.import_slots_installed > 0 && report.import_slots_rolled_back == 0 &&
            report.slots_prepared == report.import_slots_installed &&
            report.import_slots_preserved_unknown == 0 && report.protection_restore_failures == 0;
        {
            std::lock_guard<std::mutex> guard(g_mutex);
            g_state.integration = report;
            g_state.install_report_recorded = true;
            g_state.install_start_rc = rc;
            g_state.install_start_errno = start_errno;
            g_state.install_cancelled_at_return = cancelled_at_return;
            g_state.hooks_installed = installed;
            g_state.hooks_finished_ms = monotonic_ms();
        }
        const auto install_log = std::string("scoped_install_result monotonic_ms=") +
            std::to_string(monotonic_ms()) + " report=" +
            install_report_json(report, rc, start_errno, true, installed, cancelled_at_return);
        __android_log_write(ANDROID_LOG_INFO, "SeraphResourceGate", install_log.c_str());
        // Integration owns lifetime pins; release this extra NOLOAD reference.
        dlclose(pin);
        if (!installed || g_cancelled.load(std::memory_order_acquire)) {
            seraph_resource_integration_disable();
            event("rejected", "scoped_unity_install_failed_or_cancelled");
            return nullptr;
        }
        event("scoped_unity_installed_game_reads_unverified");
        std::uint64_t last_requests = 0, last_reads = 0, last_maps = 0, last_closes = 0;
        const auto observe_deadline = Clock::now() + std::chrono::seconds(120);
        while (!g_cancelled.load(std::memory_order_acquire) && Clock::now() < observe_deadline) {
            seraph_resource_integration_report live{};
            seraph_resource_integration_snapshot(&live);
            if (live.loader_broker_requests != last_requests || live.loader_read_calls != last_reads ||
                live.loader_mmap_calls != last_maps || live.loader_shared_closes != last_closes) {
                const auto message = std::string("scoped_game_io monotonic_ms=") + std::to_string(monotonic_ms()) +
                    " broker_requests=" + std::to_string(live.loader_broker_requests) +
                    " broker_failures=" + std::to_string(live.loader_broker_failures) +
                    " shared_opens=" + std::to_string(live.loader_shared_opens) +
                    " shared_stats=" + std::to_string(live.loader_shared_stats) +
                    " read_calls=" + std::to_string(live.loader_read_calls) +
                    " read_bytes=" + std::to_string(live.loader_read_bytes) +
                    " mmap_calls=" + std::to_string(live.loader_mmap_calls) +
                    " mmap_successes=" + std::to_string(live.loader_mmap_successes) +
                    " mmap_denied=" + std::to_string(live.loader_mmap_denied) +
                    " shared_closes=" + std::to_string(live.loader_shared_closes);
                __android_log_write(ANDROID_LOG_INFO, "SeraphResourceGate", message.c_str());
                last_requests = live.loader_broker_requests;
                last_reads = live.loader_read_calls;
                last_maps = live.loader_mmap_calls;
                last_closes = live.loader_shared_closes;
            }
            std::this_thread::sleep_for(std::chrono::milliseconds(100));
        }
    } catch (...) {
        seraph_resource_integration_disable();
        try { event("rejected", "resource_worker_exception"); } catch (...) {}
    }
    return nullptr;
}
#endif
} // namespace

void configure_resource_bootstrap(bool started, bool root_verified, const std::string& root) {
    std::lock_guard<std::mutex> guard(g_mutex);
    if (g_state.bootstrap_started) return;
    g_state.bootstrap_started = started;
    g_state.root_verified = root_verified;
    g_state.root = root;
}

bool resource_installed_inputs_eligible() {
    std::lock_guard<std::mutex> guard(g_mutex);
    return kCompiled && g_state.bootstrap_started && g_state.root_verified &&
        g_state.files_verified && g_state.index_ready && g_state.worker_started &&
        !g_cancelled.load(std::memory_order_acquire);
}

bool resource_verified_catalog_uris(std::string& hash_uri, std::string& binary_uri) {
    hash_uri.clear();
    binary_uri.clear();
    std::lock_guard<std::mutex> guard(g_mutex);
    if (!kCompiled || !g_state.bootstrap_started || !g_state.root_verified ||
        !g_state.files_verified || !g_state.index_ready || !g_state.worker_started ||
        g_cancelled.load(std::memory_order_acquire)) return false;
    const auto& hash = g_state.origins[profile::kCatalogHashInput];
    const auto& binary = g_state.origins[profile::kCatalogBinaryInput];
    std::string verified_hash, verified_binary;
    if (!verified_origin(hash, profile::kInputs[profile::kCatalogHashInput].member) ||
        !verified_origin(binary, profile::kInputs[profile::kCatalogBinaryInput].member) ||
        !catalog_resource::apk_uri(hash, catalog_resource::Kind::Hash, verified_hash) ||
        !catalog_resource::apk_uri(binary, catalog_resource::Kind::Binary, verified_binary) ||
        g_cancelled.load(std::memory_order_acquire)) return false;
    hash_uri = std::move(verified_hash);
    binary_uri = std::move(verified_binary);
    return true;
}

bool resource_bundle_profile_ready() {
    return bundle_cache::profile_size() != 0 && resource_installed_inputs_eligible();
}

bool resource_verified_bundle_uri(std::string_view url, std::string& uri, bool* supplemental_entry) {
    uri.clear();
    if (supplemental_entry) *supplemental_entry = false;
    const auto* entry = bundle_cache::find_entry(url);
    if (!entry) return false;
    if (supplemental_entry) *supplemental_entry = entry->storage == bundle_cache::Storage::Supplemental;
    std::string root;
    {
        std::lock_guard<std::mutex> guard(g_mutex);
        if (!kCompiled || !g_state.bootstrap_started || !g_state.root_verified ||
            !g_state.files_verified || !g_state.index_ready || !g_state.worker_started ||
            g_cancelled.load(std::memory_order_acquire)) return false;
        root = g_state.root;
    }
    const std::string fixed_suffix = std::string("/Android/data/") + profile::kPackage + "/files";
    char canonical[PATH_MAX]{};
    if (root.size() >= PATH_MAX || !realpath(root.c_str(), canonical)) return false;
    root = canonical;
    if (root.size() <= fixed_suffix.size() || root.compare(root.size() - fixed_suffix.size(), fixed_suffix.size(), fixed_suffix) != 0)
        return false;
    const int root_fd = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
    if (root_fd < 0) return false;
    const auto resource = bundle_cache::request_resource_version(url);
    const auto result = bundle_cache::verify_file(root_fd, *entry, getuid(), &g_cancelled, resource);
    const bool closed = close(root_fd) == 0;
    if (!closed || result.error != bundle_cache::Error::None || !resource_installed_inputs_eligible()) {
        return false;
    }
    uri = "file://" + root + "/" + bundle_cache::relative_path(*entry, resource);
    return true;
}

jstring resource_expected_profile(JNIEnv* env, jclass) noexcept {
    try {
        std::string text = std::string("{\"bootstrapVersion\":") + quote(kBootstrapVersion) + ",\"compiled\":" + boolean(kCompiled) +
            ",\"resourceIoEnabledByDefault\":false,\"package\":" + quote(profile::kPackage) +
            ",\"versionName\":" + quote(profile::kVersion) + ",\"versionCode\":" +
            std::to_string(profile::kVersionCode) + ",\"signerSha256\":" + quote(profile::kSigner) +
            ",\"indexProfileId\":" + quote(profile::kIndexProfileId) +
            ",\"indexEntryCount\":" + std::to_string(profile::kIndexEntryCount) + ",\"inputs\":[";
        for (std::size_t i = 0; i < profile::kInputs.size(); ++i) {
            const auto& input = profile::kInputs[i];
            if (i) text += ',';
            text += "{\"label\":" + quote(input.label) + ",\"member\":" + quote(input.member) +
                ",\"bytes\":" + std::to_string(input.bytes) + ",\"sha256\":" + quote(input.sha256) +
                ",\"stored\":" + boolean(input.stored) + "}";
        }
        text += "]}";
        return env->NewStringUTF(text.c_str());
    } catch (...) { return env->NewStringUTF("{\"compiled\":false,\"reason\":\"native_profile_exception\"}"); }
}

jint resource_publish(JNIEnv* env, jclass, jstring package, jstring version, jlong version_code,
    jint uid, jstring signer, jobjectArray labels, jobjectArray hashes, jobjectArray origins) noexcept {
    try {
        if (!kCompiled || g_cancelled.load(std::memory_order_acquire) || !main_process()) return -1;
        std::string actual_package, actual_version, actual_signer;
        std::array<std::string, profile::kInputs.size()> actual_labels, actual_hashes, actual_origins;
        if (!copy_java(env, package, actual_package, 128) || !copy_java(env, version, actual_version, 64) ||
            !copy_java(env, signer, actual_signer, 64) || !copy_array(env, labels, actual_labels, 64) ||
            !copy_array(env, hashes, actual_hashes, 64) || !copy_array(env, origins, actual_origins, PATH_MAX - 1)) {
            g_cancelled.store(true, std::memory_order_release);
            event("rejected", "actual_file_gate_arguments_invalid"); return -2;
        }
        if (env->ExceptionCheck()) return -2;
        bool verified = actual_package == profile::kPackage && !actual_version.empty() &&
            version_code > 0 && uid >= 0 && static_cast<uid_t>(uid) == getuid() &&
            actual_signer == profile::kSigner;
        for (std::size_t i = 0; i < profile::kInputs.size(); ++i)
            verified = verified && actual_labels[i] == profile::kInputs[i].label &&
                actual_hashes[i] == profile::kInputs[i].sha256 && verified_origin(actual_origins[i], profile::kInputs[i].member);
        bool bootstrap_gate_passed;
        {
            std::lock_guard<std::mutex> guard(g_mutex);
            bootstrap_gate_passed = !g_state.published && g_state.bootstrap_started && g_state.root_verified;
            if (bootstrap_gate_passed) {
                g_state.published = true;
                g_state.files_verified = verified;
                if (verified) g_state.origins = std::move(actual_origins);
            }
        }
        if (!bootstrap_gate_passed) {
            g_cancelled.store(true, std::memory_order_release);
            event("rejected", "bootstrap_clone_root_or_single_publish_gate_failed"); return -3;
        }
        if (!verified) g_cancelled.store(true, std::memory_order_release);
        event(verified ? "actual_installed_inputs_verified" : "rejected",
            verified ? "" : "package_uid_signer_hash_or_origin_mismatch");
        return verified ? 0 : -4;
    } catch (...) {
        g_cancelled.store(true, std::memory_order_release);
        try { event("rejected", "actual_file_gate_exception"); } catch (...) {} return -5;
    }
}

jint resource_prepare_title(JNIEnv*, jclass) noexcept {
#if SERAPH_RESOURCE_IO_INTEGRATION
    try {
        std::string root;
        {
            std::lock_guard<std::mutex> guard(g_mutex);
            if (!g_state.files_verified || !g_state.root_verified || g_state.index_started ||
                g_cancelled.load(std::memory_order_acquire)) return -1;
            g_state.index_started = true;
            root = g_state.root;
        }
        if (!seraph_fixed_index_profiles_valid(profile::kIndexEntries, profile::kIndexEntryCount)) {
            g_cancelled.store(true, std::memory_order_release);
            event("rejected", "fixed_index_profile_invalid"); return -2;
        }
        event("preparing_clone_title_dependency_indexes");
        std::array<seraph_resource_unity_index_entry, profile::kIndexEntryCount> entries{};
        for (std::size_t i = 0; i < entries.size(); ++i) {
            const auto& fixed = profile::kIndexEntries[i];
            std::memcpy(entries[i].cache_key, fixed.cache_key, sizeof(entries[i].cache_key));
            std::memcpy(entries[i].version, fixed.version, sizeof(entries[i].version));
            entries[i].expected_size = fixed.expected_size;
            entries[i].expected_mtime_unix = fixed.expected_mtime_unix;
        }
        const seraph_resource_index_config config{SERAPH_RESOURCE_INTEGRATION_ABI,
            static_cast<std::uint32_t>(getuid()), 1, io_config(root), nullptr, nullptr, is_cancelled};
        std::array<seraph_resource_index_entry_result, profile::kIndexEntryCount> results{};
        seraph_resource_index_batch_result batch{};
        // One fixed ABI2 batch before Unity launch and outside every VM lease.
        const int rc = seraph_resource_index_initialize_batch(&config, entries.data(), entries.size(), results.data(), &batch);
        const int start_errno = errno;
        const bool cancelled_at_return = g_cancelled.load(std::memory_order_acquire);
        const auto summary = seraph_index_batch_evaluate(results.data(), results.size(), &batch, rc, cancelled_at_return);
        const bool ready = summary.logical_ready != 0;
        {
            std::lock_guard<std::mutex> guard(g_mutex);
            g_state.index_results = results;
            g_state.batch = batch;
            g_state.index_summary = summary;
            g_state.index_report_recorded = true;
            g_state.index_start_rc = rc;
            g_state.index_start_errno = start_errno;
            g_state.index_cancelled_at_return = cancelled_at_return;
            g_state.index_ready = ready;
            g_state.index_finished_ms = monotonic_ms();
        }
        // Bounded fixed diagnostics are complete before the caller may start
        // the resource worker or hand off to the original Unity Activity.
        for (std::size_t i = 0; i < results.size(); ++i) {
            const auto log = std::string("clone_index_entry report=") + index_entry_json(i, results[i], i < batch.processed);
            __android_log_write(ANDROID_LOG_INFO, "SeraphResourceGate", log.c_str());
        }
        const auto log = std::string("clone_index_batch report=") + index_summary_json(summary, rc, start_errno, cancelled_at_return);
        __android_log_write(ANDROID_LOG_INFO, "SeraphResourceGate", log.c_str());
        event(ready ? "clone_title_dependency_indexes_prepared_game_usability_unverified" : "rejected",
            ready ? "" : "clone_title_dependency_index_batch_failed_or_cancelled");
        return ready ? 0 : -2;
    } catch (...) {
        g_cancelled.store(true, std::memory_order_release);
        try {
            { std::lock_guard<std::mutex> guard(g_mutex); g_state.index_ready = false; }
            event("rejected", "title_index_exception");
        } catch (...) {}
        return -3;
    }
#else
    return -1;
#endif
}

jint resource_start_worker(JNIEnv*, jclass) noexcept {
#if SERAPH_RESOURCE_IO_INTEGRATION
    try {
        {
            std::lock_guard<std::mutex> guard(g_mutex);
            if (!g_state.files_verified || !g_state.index_ready || g_state.worker_started ||
                g_cancelled.load(std::memory_order_acquire)) return -1;
            g_state.worker_started = true;
            g_state.worker_started_ms = monotonic_ms();
        }
        pthread_attr_t attr;
        if (pthread_attr_init(&attr) != 0) { event("rejected", "resource_worker_attributes_failed"); return -2; }
        const int detached = pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
        pthread_t thread{};
        const int created = detached == 0 ? pthread_create(&thread, &attr, early_worker, nullptr) : detached;
        pthread_attr_destroy(&attr);
        if (created != 0) { event("rejected", "resource_worker_create_failed"); return -3; }
        return 0;
    } catch (...) { try { event("rejected", "resource_worker_start_exception"); } catch (...) {} return -4; }
#else
    return -1;
#endif
}

void resource_reject(JNIEnv* env, jclass, jstring reason) noexcept {
    g_cancelled.store(true, std::memory_order_release);
#if SERAPH_RESOURCE_IO_INTEGRATION
    seraph_resource_integration_disable();
#endif
    try {
        std::string supplied;
        const char* fixed = "java_resource_gate_rejected";
        if (reason && copy_java(env, reason, supplied, 64)) {
            constexpr const char* allowed[] = {
                "resource_package_mismatch", "resource_context_identity_mismatch", "resource_version_mismatch",
                "resource_current_signer_unavailable", "resource_single_current_signer_required", "resource_signer_mismatch",
                "resource_split_path_missing", "resource_fixed_inputs_invalid", "installed_apk_unavailable",
                "duplicate_installed_apk", "duplicate_verified_member", "verified_member_contract_mismatch",
                "verified_member_stalled", "verified_member_too_long", "verified_member_fingerprint_mismatch",
                "verified_member_missing", "installed_apk_close_failed", "verification_cancelled", "prelaunch_cancelled",
                "resource_socket_mismatch", "official_cdn_direct", "installed_package_signer_inputs", "native_fixed_file_gate",
                "title_index_preparation", "early_worker_start", "restore_without_prelaunch", "profile_or_build_off"
            };
            for (const char* candidate : allowed) if (supplied == candidate) { fixed = candidate; break; }
        }
        bool preserve_native_reason;
        { std::lock_guard<std::mutex> guard(g_mutex); preserve_native_reason = g_state.phase == "rejected" && !g_state.reason.empty(); }
        if (!preserve_native_reason) event(kCompiled ? "profile_off_or_gate_rejected" : "compiled_off", fixed);
    } catch (...) {}
}
void resource_cancel(JNIEnv*, jclass) noexcept {
    g_cancelled.store(true, std::memory_order_release);
#if SERAPH_RESOURCE_IO_INTEGRATION
    seraph_resource_integration_disable();
#endif
    try { event(kCompiled ? "cancelled" : "compiled_off", "activity_destroyed_before_handoff_or_game_finished"); } catch (...) {}
}

std::string resource_gate_status_json() {
    seraph_resource_integration_report live{};
#if SERAPH_RESOURCE_IO_INTEGRATION
    seraph_resource_integration_snapshot(&live);
#endif
    std::lock_guard<std::mutex> guard(g_mutex);
    const auto& s = g_state;
    const auto& title = s.index_results[0]; // Existing title diagnostics remain entry zero.
    const auto& batch = s.index_summary;
    __android_log_print(ANDROID_LOG_INFO, "SeraphResourceGate",
        "status phase=%s compiled=%d inputs=%d index_ready=%d processed=%zu created=%zu preserved_info=%zu source_verified=%zu worker=%d module_verified=%d install_attempted=%d hooks_installed=%d enabled=%d install_stage=%d failure_stage=%d maps=%llu/%llu slots=%llu/%llu broker_requests=%llu broker_failures=%llu opens=%llu reads=%llu read_bytes=%llu mmap=%llu mmap_ok=%llu mmap_denied=%llu closes=%llu title_ui_verified=false",
        s.phase.c_str(), static_cast<int>(kCompiled), static_cast<int>(s.files_verified),
        static_cast<int>(s.index_ready), batch.processed, batch.created, batch.preserved_info,
        batch.source_verified, static_cast<int>(s.worker_started), static_cast<int>(s.module_verified),
        static_cast<int>(s.install_attempted), static_cast<int>(s.hooks_installed), live.enabled,
        live.install_stage, live.failure_stage,
        static_cast<unsigned long long>(live.map_count), static_cast<unsigned long long>(live.map_capacity),
        static_cast<unsigned long long>(live.slots_prepared), static_cast<unsigned long long>(live.import_slots_installed),
        static_cast<unsigned long long>(live.loader_broker_requests), static_cast<unsigned long long>(live.loader_broker_failures),
        static_cast<unsigned long long>(live.loader_shared_opens), static_cast<unsigned long long>(live.loader_read_calls),
        static_cast<unsigned long long>(live.loader_read_bytes), static_cast<unsigned long long>(live.loader_mmap_calls),
        static_cast<unsigned long long>(live.loader_mmap_successes), static_cast<unsigned long long>(live.loader_mmap_denied),
        static_cast<unsigned long long>(live.loader_shared_closes));
    return std::string("{\"bootstrap_version\":") + quote(kBootstrapVersion) + ",\"compiled\":" + boolean(kCompiled) + ",\"default_enabled\":false,\"phase\":" + quote(s.phase) +
        ",\"reason\":" + quote(s.reason) + ",\"cancelled\":" + boolean(g_cancelled.load(std::memory_order_acquire)) +
        ",\"actual_installed_inputs_verified\":" + boolean(s.files_verified) +
        ",\"index_ready\":" + boolean(s.index_ready) + ",\"index_processed\":" + std::to_string(s.batch.processed) +
        ",\"index_outcome\":" + std::to_string(title.outcome) + ",\"index_errno\":" + std::to_string(title.error_number) +
        ",\"source_header_verified\":" + boolean(title.source_header_verified) +
        ",\"index_created\":" + boolean(title.index_created) +
        ",\"index_directory_synced\":" + boolean(title.directory_sync_succeeded) +
        ",\"index_batch_report\":" + (s.index_report_recorded ?
            index_summary_json(s.index_summary, s.index_start_rc, s.index_start_errno, s.index_cancelled_at_return) : "null") +
        ",\"index_entries\":" + (s.index_report_recorded ? index_entries_json(s) : "[]") +
        ",\"worker_started\":" + boolean(s.worker_started) + ",\"mapped_module_verified\":" + boolean(s.module_verified) +
        ",\"mapped_origin\":" + quote(s.mapped_origin) + ",\"mapped_build_id\":" + quote(s.mapped_build_id) +
        ",\"install_attempted\":" + boolean(s.install_attempted) + ",\"hooks_installed\":" + boolean(s.hooks_installed) +
        ",\"install_start_report\":" + (s.install_report_recorded ?
            install_report_json(s.integration, s.install_start_rc, s.install_start_errno,
                s.module_verified, s.hooks_installed, s.install_cancelled_at_return) : "null") +
        ",\"enabled\":" + boolean(live.enabled) + ",\"install_error\":" + std::to_string(live.install_error) +
        ",\"integration_initialized\":" + boolean(live.initialized) +
        ",\"integration_modules_verified\":" + std::to_string(live.modules_verified) +
        ",\"install_stage\":" + std::to_string(live.install_stage) +
        ",\"install_stage_name\":" + quote(install_stage_name(live.install_stage)) +
        ",\"failure_stage\":" + std::to_string(live.failure_stage) +
        ",\"failure_stage_name\":" + quote(install_stage_name(live.failure_stage)) +
        ",\"map_count\":" + std::to_string(live.map_count) +
        ",\"map_capacity\":" + std::to_string(live.map_capacity) +
        ",\"map_lines_seen\":" + std::to_string(live.map_lines_seen) +
        ",\"maps_complete\":" + boolean(live.maps_complete) +
        ",\"slots_prepared\":" + std::to_string(live.slots_prepared) +
        ",\"import_slots_installed\":" + std::to_string(live.import_slots_installed) +
        ",\"import_slots_rolled_back\":" + std::to_string(live.import_slots_rolled_back) +
        ",\"import_slots_preserved_unknown\":" + std::to_string(live.import_slots_preserved_unknown) +
        ",\"protection_restore_failures\":" + std::to_string(live.protection_restore_failures) +
        ",\"loader_broker_requests\":" + std::to_string(live.loader_broker_requests) +
        ",\"loader_broker_failures\":" + std::to_string(live.loader_broker_failures) +
        ",\"loader_shared_opens\":" + std::to_string(live.loader_shared_opens) +
        ",\"loader_shared_stats\":" + std::to_string(live.loader_shared_stats) +
        ",\"loader_read_calls\":" + std::to_string(live.loader_read_calls) +
        ",\"loader_read_bytes\":" + std::to_string(live.loader_read_bytes) +
        ",\"loader_mmap_calls\":" + std::to_string(live.loader_mmap_calls) +
        ",\"loader_mmap_successes\":" + std::to_string(live.loader_mmap_successes) +
        ",\"loader_mmap_denied\":" + std::to_string(live.loader_mmap_denied) +
        ",\"loader_shared_closes\":" + std::to_string(live.loader_shared_closes) +
        ",\"fd_tracking_overflow\":" + std::to_string(live.fd_tracking_overflow) +
        ",\"index_finished_monotonic_ms\":" + std::to_string(s.index_finished_ms) +
        ",\"worker_started_monotonic_ms\":" + std::to_string(s.worker_started_ms) +
        ",\"worker_poll_started_monotonic_ms\":" + std::to_string(s.worker_poll_started_ms) +
        ",\"module_seen_monotonic_ms\":" + std::to_string(s.module_seen_ms) +
        ",\"hooks_finished_monotonic_ms\":" + std::to_string(s.hooks_finished_ms) +
        ",\"first_read_order_verified\":false,\"resource_decoding_verified\":false,\"title_ui_verified\":false," +
        "\"cri_enabled\":false,\"managed_game_calls_enabled\":false,\"network_enabled\":false}";
}
} // namespace seraph
