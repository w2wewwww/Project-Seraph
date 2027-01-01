#include "init_gate.h"
#include "elf_exports.h"
#include "runtime_init_profile.h"

#include <chrono>
#include <atomic>
#include <condition_variable>
#include <mutex>
#include <thread>

#if SERAPH_INIT_GATE_ENABLED
#include <android/log.h>
#include <elf.h>
#include <fcntl.h>
#include <link.h>
#include <unistd.h>

#include <array>
#include <cstring>
#include <limits>

#include "shadowhook.h"
#endif

namespace seraph {
namespace {
std::mutex g_mutex;
std::condition_variable g_changed;
std::shared_mutex g_lifecycle_mutex;
std::atomic<bool> g_reads_rejected{true};
std::atomic<std::size_t> g_active_readers{0};
std::atomic<std::size_t> g_active_forwards{0};
std::mutex g_forward_mutex;
std::condition_variable g_forward_changed;
thread_local unsigned g_forward_depth = 0;
RuntimeInitGateStatus g_status;
[[maybe_unused]] std::atomic<RuntimePreInitObserver> g_aux_preinit{nullptr};
[[maybe_unused]] std::atomic<RuntimeReadyObserver> g_aux_ready{nullptr};
[[maybe_unused]] std::atomic<RuntimeCancelObserver> g_aux_cancel{nullptr};
[[maybe_unused]] std::atomic<bool> g_aux_ready_pending{false};
[[maybe_unused]] std::atomic<bool> g_aux_ready_started{false};
[[maybe_unused]] std::atomic<bool> g_aux_preinit_completed{false};
[[maybe_unused]] std::atomic<bool> g_aux_registration_late{false};
[[maybe_unused]] std::atomic<bool> g_shutdown_started{false};

bool auxiliary_phase_terminal_locked() noexcept {
    return g_status.phase != "awaiting_module" &&
        g_status.phase != "installing_init_observers" &&
        g_status.phase != "awaiting_init_return";
}

void terminate_positive_unsafe_start() noexcept {
#if SERAPH_INIT_GATE_ENABLED
    // A positive network profile must never continue into an unprotected SDK
    // body. This pointer is published only by the validated preUnity opt-in.
    // The target ELF's constructors have not run at this failure boundary.
    if (g_aux_preinit.load(std::memory_order_acquire) != nullptr) {
        __android_log_write(ANDROID_LOG_ERROR, "SeraphSdk",
            "sdk_phase=positive_preinit_terminated exit_code=70 original_sdk_body_allowed=false");
        _exit(70);
    }
#endif
}

void reject(const char* phase, const char* reason, int error = 0) {
    g_reads_rejected.store(true, std::memory_order_release);
    std::lock_guard<std::mutex> lock(g_mutex);
    g_status.phase = phase;
    g_status.reason = reason;
    g_status.initialization_completed = false;
    g_status.backend_error = error;
    g_changed.notify_all();
#if SERAPH_INIT_GATE_ENABLED
    __android_log_print(ANDROID_LOG_ERROR, "SeraphNative",
        "runtime_gate phase=%s backend_error=%d reason=%s", phase, error, reason);
#endif
    terminate_positive_unsafe_start();
}

#if SERAPH_INIT_GATE_ENABLED
constexpr const char* kPackage = "com.heavenburnsred.seraph";
constexpr const char* kBackendVersion = "shadowhook version " SHADOWHOOK_VERSION;
bool pinned_backend_version_matches(const char* version) noexcept {
    // The official C API returns this complete description, not the bare
    // SHADOWHOOK_VERSION macro. Keep the runtime match exact and fail closed.
    return version != nullptr && std::strcmp(version, kBackendVersion) == 0;
}

void* g_original_init = nullptr;
void* g_original_utf16 = nullptr;
void* g_original_shutdown = nullptr;
void* g_init_stub = nullptr;
void* g_utf16_stub = nullptr;
void* g_shutdown_stub = nullptr;

bool target_module(const dl_phdr_info& info) noexcept;
struct AuxiliaryPreInitContext {
    RuntimePreInitObserver observer = nullptr;
    bool found = false;
    bool success = false;
};
int run_loaded_auxiliary_preinit(dl_phdr_info* info, std::size_t size, void* context) noexcept;

void run_auxiliary_ready_observer() noexcept {
    RuntimeReadyObserver observer = nullptr;
    std::uintptr_t ready_base = 0;
    try {
        {
            std::unique_lock<std::mutex> lock(g_mutex);
            if (!g_changed.wait_for(lock, std::chrono::milliseconds(120000), [] {
                return g_status.initialization_completed || g_shutdown_started.load(std::memory_order_acquire) ||
                    auxiliary_phase_terminal_locked();
            })) {
                g_aux_ready_pending.store(false, std::memory_order_release);
                g_changed.notify_all();
                return;
            }
            if (!g_status.initialization_completed || g_shutdown_started.load(std::memory_order_acquire)) {
                g_aux_ready_pending.store(false, std::memory_order_release);
                g_changed.notify_all();
                return;
            }
            if (!g_aux_ready_pending.load(std::memory_order_acquire) ||
                g_aux_ready_started.exchange(true, std::memory_order_acq_rel)) return;
            observer = g_aux_ready.load(std::memory_order_acquire);
        }

        // Keep late post-init work away from Unity's first-frame linker activity.
        // This wait is owned exclusively by the detached worker; it never
        // extends the original init proxy or nativeSdkPublish call.
        constexpr auto kAuxiliaryReadyStartupDelay = std::chrono::milliseconds(750);
        __android_log_print(ANDROID_LOG_INFO, "SeraphNative",
            "runtime_gate phase=auxiliary_ready_delayed delay_ms=%lld",
            static_cast<long long>(kAuxiliaryReadyStartupDelay.count()));
        {
            std::unique_lock<std::mutex> delay_lock(g_mutex);
            if (g_changed.wait_for(delay_lock, kAuxiliaryReadyStartupDelay, [] {
                return g_shutdown_started.load(std::memory_order_acquire);
            })) {
                g_aux_ready_pending.store(false, std::memory_order_release);
                g_changed.notify_all();
                return;
            }
        }

        // A late SDK publish happens after the linker callback has already
        // fired. Its module state was already established by the original
        // init observer, so use that verified base directly. Re-running
        // dl_iterate_phdr here can race the loader and can incorrectly fail
        // the positive startup path. Early registration keeps the original
        // preinit inspection below.
        const bool late_registration =
            g_aux_registration_late.load(std::memory_order_acquire);
        bool ready_base_ready = false;
        {
            // The worker may have been registered before the original init
            // completed. Once it reaches this point, use the module state
            // already validated by the init observer regardless of the
            // registration-time late flag. This avoids re-running the ELF
            // preinit inspection after Unity has started loading.
            std::lock_guard<std::mutex> lock(g_mutex);
            if (g_status.initialization_completed && g_status.module_loaded &&
                g_status.build_verified && g_status.module_base != 0) {
                ready_base = g_status.module_base;
                ready_base_ready = true;
            }
        }
        if (!ready_base_ready && late_registration) {
            g_reads_rejected.store(true, std::memory_order_release);
            g_aux_ready_pending.store(false, std::memory_order_release);
            try {
                std::lock_guard<std::mutex> lock(g_mutex);
                g_status.phase = "auxiliary_observer_failed";
                g_status.reason = "late auxiliary registration missing verified module base";
                g_status.initialization_completed = false;
                g_changed.notify_all();
            } catch (...) {}
            // A late registration never re-enters positive preinit failure
            // termination. The validated module base is the only accepted
            // late handoff; report failure and let the caller unwind.
            return;
        }
        if (!ready_base_ready &&
            !g_aux_preinit_completed.load(std::memory_order_acquire)) {
            AuxiliaryPreInitContext context;
            context.observer = g_aux_preinit.load(std::memory_order_acquire);
            if (context.observer == nullptr) {
                g_reads_rejected.store(true, std::memory_order_release);
                g_aux_ready_pending.store(false, std::memory_order_release);
                terminate_positive_unsafe_start();
                return;
            }
            dl_iterate_phdr(run_loaded_auxiliary_preinit, &context);
            if (!context.found || !context.success) {
                g_reads_rejected.store(true, std::memory_order_release);
                g_aux_ready_pending.store(false, std::memory_order_release);
                try {
                    std::lock_guard<std::mutex> lock(g_mutex);
                    g_status.phase = "auxiliary_preinit_failed";
                    g_status.reason = "late auxiliary preinit inspection failed";
                    g_status.initialization_completed = false;
                    g_changed.notify_all();
                } catch (...) {}
                terminate_positive_unsafe_start();
                return;
            }
            g_aux_preinit_completed.store(true, std::memory_order_release);
        }

        if (!ready_base_ready) {
            std::lock_guard<std::mutex> lock(g_mutex);
            ready_base = g_status.module_base;
            ready_base_ready = ready_base != 0;
        }
        const bool valid_observer = observer != nullptr && ready_base != 0;
        if (valid_observer) {
            g_reads_rejected.store(false, std::memory_order_release);
            observer(ready_base);
        } else {
            g_reads_rejected.store(true, std::memory_order_release);
            std::lock_guard<std::mutex> lock(g_mutex);
            g_status.phase = "auxiliary_observer_failed";
            g_status.reason = "ready observer was not registered with a valid module base";
            g_status.initialization_completed = false;
        }
        g_aux_ready_pending.store(false, std::memory_order_release);
        g_changed.notify_all();
        if (valid_observer) {
            __android_log_write(ANDROID_LOG_INFO, "SeraphNative",
                "runtime_gate phase=auxiliary_ready_observed worker=post_init");
        }
    } catch (...) {
        g_reads_rejected.store(true, std::memory_order_release);
        g_aux_ready_pending.store(false, std::memory_order_release);
        try {
            std::lock_guard<std::mutex> lock(g_mutex);
            g_status.phase = "auxiliary_observer_failed";
            g_status.reason = "post-init ready observer worker failed";
            g_status.initialization_completed = false;
            g_changed.notify_all();
        } catch (...) {}
        terminate_positive_unsafe_start();
    }
}

bool start_auxiliary_ready_worker() noexcept {
    try {
        std::thread(run_auxiliary_ready_observer).detach();
        return true;
    } catch (...) {
        g_aux_ready_pending.store(false, std::memory_order_release);
        return false;
    }
}

void rollback_observers(const char* reason, int error) {
    g_reads_rejected.store(true, std::memory_order_release);
    int rollback_error = 0;
    if (g_shutdown_stub != nullptr) {
        if (shadowhook_unhook(g_shutdown_stub) == 0) g_shutdown_stub = nullptr;
        else rollback_error = shadowhook_get_errno();
    }
    if (g_utf16_stub != nullptr) {
        if (shadowhook_unhook(g_utf16_stub) == 0) g_utf16_stub = nullptr;
        else rollback_error = shadowhook_get_errno();
    }
    if (g_init_stub != nullptr) {
        if (shadowhook_unhook(g_init_stub) == 0) g_init_stub = nullptr;
        else if (rollback_error == 0) rollback_error = shadowhook_get_errno();
    }
    std::lock_guard<std::mutex> lock(g_mutex);
    g_status.phase = "observer_failed";
    g_status.reason = rollback_error == 0 ? reason :
        "observer installation and scoped rollback failed; runtime probe stays disabled";
    g_status.initialization_completed = false;
    g_status.init_hook_installed = g_init_stub != nullptr;
    g_status.utf16_hook_installed = g_utf16_stub != nullptr;
    g_status.shutdown_hook_installed = g_shutdown_stub != nullptr;
    g_status.backend_error = error;
    g_status.rollback_error = rollback_error;
    // The original-pointer storage is never reset; in-flight proxies retain
    // the backend's original-function lifetime contract after scoped removal.
    g_changed.notify_all();
    __android_log_print(ANDROID_LOG_ERROR, "SeraphNative",
        "runtime_gate phase=observer_failed backend_error=%d rollback_error=%d reason=%s",
        error, rollback_error, g_status.reason.c_str());
    terminate_positive_unsafe_start();
}

bool target_module(const dl_phdr_info& info) noexcept {
    if (info.dlpi_phdr == nullptr || info.dlpi_phnum == 0 || info.dlpi_phnum > 1024) return false;
    const elf_exports::View exports(info);
    const auto init = exports.function("il2cpp_init");
    const auto utf16 = exports.function("il2cpp_init_utf16");
    const auto shutdown = exports.function("il2cpp_shutdown");
    return init != 0 && utf16 != 0 && shutdown != 0 && init != utf16 && init != shutdown && utf16 != shutdown;
}

int run_loaded_auxiliary_preinit(dl_phdr_info* info, std::size_t size, void* context) noexcept {
    if (info == nullptr || !target_module(*info)) return 0;
    auto& state = *static_cast<AuxiliaryPreInitContext*>(context);
    state.found = true;
    state.success = state.observer != nullptr && state.observer(info, size);
    return 1;
}

bool own_process() {
    const int descriptor = open("/proc/self/cmdline", O_RDONLY | O_CLOEXEC);
    if (descriptor < 0) return false;
    char name[128]{};
    const auto count = read(descriptor, name, sizeof(name) - 1);
    close(descriptor);
    return count > 0 && std::strcmp(name, kPackage) == 0;
}

int find_already_loaded(dl_phdr_info* info, std::size_t, void* context) {
    if (info == nullptr || !target_module(*info)) return 0;
    *static_cast<bool*>(context) = true;
    return 1;
}

void record_result(bool result) noexcept {
    try {
        std::unique_lock<std::shared_mutex> lifecycle(g_lifecycle_mutex);
        std::lock_guard<std::mutex> lock(g_mutex);
        ++g_status.observed_calls;
        if (result && g_status.build_verified && g_status.init_hook_installed && g_status.utf16_hook_installed)
            g_status.successful_init_observed = true;
        if (g_status.phase != "awaiting_init_return" || !g_status.module_loaded || !g_status.build_verified ||
            !g_status.init_hook_installed || !g_status.utf16_hook_installed ||
            !g_status.shutdown_hook_installed || g_shutdown_started.load(std::memory_order_acquire)) return;
        if (!result) {
            g_status.phase = "init_returned_false";
            g_status.reason = "original IL2CPP initialization reported failure";
        } else {
            g_status.phase = "initialization_observed";
            g_status.reason = "verified original IL2CPP init returned true; auxiliary ready observer is pending";
            g_status.initialization_completed = true;
            // Keep runtime leases closed until the post-init worker has run the
            // auxiliary observer. The original init proxy must return without
            // entering runtime_ready or any managed hook installation path.
        }
    } catch (...) {
        // Reporting must never change the original init function's result.
    }
    // Wake the bootstrap worker. It owns the asynchronous ready-observer call
    // and will release the pending barrier only after hooks are installed.
    g_changed.notify_all();
}

bool init_proxy(const char* domain_name) {
    // ShadowHook writes the original pointer atomically before publishing its
    // branch. Retain that storage even on failure/unhook, per its API contract.
    using Function = bool (*)(const char*);
    const auto original = reinterpret_cast<Function>(
        __atomic_load_n(&g_original_init, __ATOMIC_ACQUIRE));
    const bool result = original(domain_name);
    record_result(result);
    return result;
}

bool init_utf16_proxy(const char16_t* domain_name) {
    using Function = bool (*)(const char16_t*);
    const auto original = reinterpret_cast<Function>(
        __atomic_load_n(&g_original_utf16, __ATOMIC_ACQUIRE));
    const bool result = original(domain_name);
    record_result(result);
    return result;
}

void shutdown_proxy() {
    // Reject new leases before waiting for existing short reads. No VM state
    // is destroyed until every lease holder has finished and detached its own
    // thread. The original no-argument shutdown call remains intact.
    g_shutdown_started.store(true, std::memory_order_release);
    g_reads_rejected.store(true, std::memory_order_release);
    const auto cancel = g_aux_cancel.load(std::memory_order_acquire);
    if (cancel != nullptr) cancel();
    // A shutdown callback from this very SDK trampoline cannot wait on itself.
    // Fail closed without destroying the VM or releasing any rooted objects.
    // This exceptional path is available only while an explicit auxiliary
    // forward permit exists; ordinary/default-OFF shutdown remains original.
    if (g_forward_depth != 0) {
        std::lock_guard<std::mutex> lock(g_mutex);
        g_status.shutdown_started = true;
        g_status.initialization_completed = false;
        g_status.phase = "shutdown_forward_reentry_rejected";
        g_status.reason = "same-thread SDK shutdown reentry refused; VM retained and new calls closed";
        g_changed.notify_all();
        return;
    }
    std::unique_lock<std::shared_mutex> lifecycle(g_lifecycle_mutex);
    {
        std::lock_guard<std::mutex> lock(g_mutex);
        g_status.shutdown_started = true;
        g_status.initialization_completed = false;
        g_status.phase = "shutdown_started";
        g_status.reason = "original IL2CPP shutdown is about to run; runtime reads are closed";
        g_changed.notify_all();
    }
    {
        if (!drain_runtime_forward_calls_for_shutdown(30000)) {
            std::lock_guard<std::mutex> lock(g_mutex);
            g_status.phase = "shutdown_forward_timeout_rejected";
            g_status.reason = "SDK call did not drain; VM retained and new calls closed";
            g_changed.notify_all();
            return;
        }
    }
    using Function = void (*)();
    const auto original = reinterpret_cast<Function>(
        __atomic_load_n(&g_original_shutdown, __ATOMIC_ACQUIRE));
    original();
    std::lock_guard<std::mutex> lock(g_mutex);
    g_status.shutdown_returned = true;
    g_status.phase = "shutdown_returned";
    g_status.reason = "original IL2CPP shutdown returned; runtime reads remain closed";
    g_changed.notify_all();
}

void library_pre_init(dl_phdr_info* info, std::size_t size, void*) noexcept {
    try {
        if (info == nullptr || size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum) ||
            !target_module(*info)) return;
        if (info->dlpi_phdr == nullptr || info->dlpi_phnum == 0 || info->dlpi_phnum > 1024) {
            reject("module_rejected", "invalid ELF program-header view"); return;
        }
        const auto base = static_cast<std::uintptr_t>(info->dlpi_addr);
        const elf_exports::View exports(*info);
        const auto init = exports.function("il2cpp_init");
        const auto utf16 = exports.function("il2cpp_init_utf16");
        const auto shutdown = exports.function("il2cpp_shutdown");
        if (init == 0 || utf16 == 0 || shutdown == 0 || init == utf16 || init == shutdown || utf16 == shutdown) {
            reject("module_rejected", "owned ARM64 IL2CPP lifecycle exports are missing or ambiguous"); return;
        }
        {
            std::lock_guard<std::mutex> lock(g_mutex);
            if (g_status.phase != "awaiting_module") return;
            g_status.module_base = base;
            g_status.module_loaded = true;
            g_status.build_verified = true;
            g_status.phase = "installing_init_observers";
        }
        // Do not call dlsym/dlopen or any IL2CPP API in the linker callback.
        // Export addresses came from this module's bounded dynamic tables.
        g_init_stub = shadowhook_hook_func_addr_2(reinterpret_cast<void*>(init),
            reinterpret_cast<void*>(init_proxy), &g_original_init, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
        if (g_init_stub == nullptr || __atomic_load_n(&g_original_init, __ATOMIC_ACQUIRE) == nullptr) {
            rollback_observers("could not install the init observer", shadowhook_get_errno()); return;
        }
        {
            std::lock_guard<std::mutex> lock(g_mutex);
            g_status.init_hook_installed = true;
        }
        g_utf16_stub = shadowhook_hook_func_addr_2(reinterpret_cast<void*>(utf16),
            reinterpret_cast<void*>(init_utf16_proxy), &g_original_utf16, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
        if (g_utf16_stub == nullptr || __atomic_load_n(&g_original_utf16, __ATOMIC_ACQUIRE) == nullptr) {
            const int error = shadowhook_get_errno();
            rollback_observers("UTF16 observer failed; installed observers removed", error);
            return;
        }
        {
            std::lock_guard<std::mutex> lock(g_mutex);
            g_status.utf16_hook_installed = true;
        }
        g_shutdown_stub = shadowhook_hook_func_addr_2(reinterpret_cast<void*>(shutdown),
            reinterpret_cast<void*>(shutdown_proxy), &g_original_shutdown, SHADOWHOOK_HOOK_WITH_UNIQUE_MODE);
        if (g_shutdown_stub == nullptr || __atomic_load_n(&g_original_shutdown, __ATOMIC_ACQUIRE) == nullptr) {
            rollback_observers("shutdown observer failed; installed observers removed", shadowhook_get_errno());
            return;
        }
        const auto auxiliary = g_aux_preinit.load(std::memory_order_acquire);
        if (auxiliary != nullptr) {
            if (!auxiliary(info, size)) {
                reject("auxiliary_protection_failed", "auxiliary runtime protection could not be prepared");
                return;
            }
            g_aux_preinit_completed.store(true, std::memory_order_release);
        }
        std::lock_guard<std::mutex> lock(g_mutex);
        g_status.init_hook_installed = true;
        g_status.utf16_hook_installed = true;
        g_status.shutdown_hook_installed = true;
        g_status.phase = "awaiting_init_return";
        g_status.reason = "init observers installed before ELF constructors; original init has not returned";
        g_changed.notify_all();
    } catch (...) {
        try { rollback_observers("initialization observer callback exception", 0); } catch (...) {}
        terminate_positive_unsafe_start();
    }
}

void library_pre_fini(dl_phdr_info* info, std::size_t, void*) noexcept {
    try {
        if (info == nullptr || !target_module(*info)) return;
        {
            std::lock_guard<std::mutex> lock(g_mutex);
            if (g_status.module_base != static_cast<std::uintptr_t>(info->dlpi_addr)) return;
        }
        g_shutdown_started.store(true, std::memory_order_release);
        g_reads_rejected.store(true, std::memory_order_release);
        g_aux_preinit_completed.store(false, std::memory_order_release);
        g_aux_registration_late.store(false, std::memory_order_release);
        const auto cancel = g_aux_cancel.load(std::memory_order_acquire);
        if (cancel != nullptr) cancel();
        std::unique_lock<std::shared_mutex> lifecycle(g_lifecycle_mutex);
        std::lock_guard<std::mutex> lock(g_mutex);
        if (g_status.module_base != static_cast<std::uintptr_t>(info->dlpi_addr)) return;
        g_status.phase = "module_unloading";
        g_status.reason = "observed IL2CPP module is unloading";
        g_status.module_loaded = false;
        g_status.initialization_completed = false;
        g_changed.notify_all();
    } catch (...) {}
}
#endif
} // namespace

bool arm_runtime_initialization_gate(const char* package, const char* build_id) noexcept {
    try {
#if !SERAPH_INIT_GATE_ENABLED
        (void)package;
        (void)build_id;
        reject("disabled", "runtime initialization observer is disabled at build time");
        return false;
#else
        (void)build_id; // Informational caller descriptor; actual exports select the ABI.
        if (package == nullptr || std::strcmp(package, kPackage) != 0 || !own_process()) {
            reject("context_rejected", "observer requires the actual clone process"); return false;
        }
        {
            std::lock_guard<std::mutex> lock(g_mutex);
            if (!g_status.phase.empty()) return g_status.phase == "awaiting_module" ||
                g_status.phase == "awaiting_init_return" || g_status.initialization_completed;
            g_status.phase = "arming";
        }
        bool already_loaded = false;
        dl_iterate_phdr(find_already_loaded, &already_loaded);
        if (already_loaded) {
            reject("late_arm_rejected", "IL2CPP was loaded before its initialization observer was armed"); return false;
        }
        if (!pinned_backend_version_matches(shadowhook_get_version())) {
            reject("backend_rejected", "ShadowHook runtime version differs from the pinned backend"); return false;
        }
        const int init_error = shadowhook_init(SHADOWHOOK_MODE_UNIQUE, false);
        if (init_error != 0 || shadowhook_get_mode() != SHADOWHOOK_MODE_UNIQUE) {
            reject("backend_failed", "ShadowHook unique-mode initialization failed", init_error); return false;
        }
        {
            std::lock_guard<std::mutex> lock(g_mutex);
            g_status.phase = "awaiting_module";
            g_status.reason = "registered observer before Unity/IL2CPP load";
        }
        if (shadowhook_register_dl_fini_callback(library_pre_fini, nullptr, nullptr) != 0) {
            reject("backend_failed", "could not observe IL2CPP module unloading", shadowhook_get_errno()); return false;
        }
        if (shadowhook_register_dl_init_callback(library_pre_init, nullptr, nullptr) != 0) {
            const int error = shadowhook_get_errno();
            shadowhook_unregister_dl_fini_callback(library_pre_fini, nullptr, nullptr);
            reject("backend_failed", "could not observe IL2CPP module constructors", error); return false;
        }
        return true;
#endif
    } catch (...) {
        try { reject("observer_failed", "could not arm initialization observer"); } catch (...) {}
        return false;
    }
}

bool await_runtime_initialization(std::uint32_t timeout_ms) noexcept {
    try {
        if (timeout_ms > 120000) timeout_ms = 120000;
        const auto deadline = std::chrono::steady_clock::now() +
            std::chrono::milliseconds(timeout_ms);
        std::unique_lock<std::mutex> lock(g_mutex);
        const auto init_finished = [] {
            return g_status.initialization_completed ||
                (auxiliary_phase_terminal_locked() && !g_status.initialization_completed);
        };
        if (!g_changed.wait_until(lock, deadline, init_finished)) return false;
        if (!g_status.initialization_completed) return false;

        // Completion is the entire nativeStart barrier. The auxiliary ready
        // observer has its own worker and may be registered after this return;
        // it must never extend the Unity initialization wait. The read lease
        // is opened here for nativeStart's post-init diagnostics; SDK entry
        // admission still depends on the SDK hook's own runtime_ready flag.
        g_reads_rejected.store(false, std::memory_order_release);
        return true;
    } catch (...) {
        return false;
    }
}

RuntimeInitGateStatus runtime_initialization_status() {
    std::lock_guard<std::mutex> lock(g_mutex);
    auto result = g_status;
    result.reads_rejected = g_reads_rejected.load(std::memory_order_acquire);
    result.active_readers = g_active_readers.load(std::memory_order_acquire);
    result.active_forward_calls = g_active_forwards.load(std::memory_order_acquire);
    return result;
}

bool register_runtime_auxiliary_observer(RuntimePreInitObserver preinit,
    RuntimeReadyObserver ready, RuntimeCancelObserver cancel) noexcept {
#if !SERAPH_INIT_GATE_ENABLED
    (void)preinit;
    (void)ready;
    (void)cancel;
    return false;
#else
    try {
        {
            std::lock_guard<std::mutex> lock(g_mutex);
            const bool phase_allows_registration = g_status.phase == "awaiting_module" ||
                g_status.phase == "installing_init_observers" ||
                g_status.phase == "awaiting_init_return" ||
                g_status.initialization_completed;
            if (preinit == nullptr || ready == nullptr || cancel == nullptr ||
                !phase_allows_registration || g_aux_preinit.load(std::memory_order_acquire) != nullptr)
                return false;
            g_aux_ready.store(ready, std::memory_order_release);
            g_aux_cancel.store(cancel, std::memory_order_release);
            g_aux_preinit.store(preinit, std::memory_order_release);
            g_aux_registration_late.store(g_status.initialization_completed,
                std::memory_order_release);
            g_aux_preinit_completed.store(false, std::memory_order_release);
            g_aux_ready_started.store(false, std::memory_order_release);
            g_aux_ready_pending.store(true, std::memory_order_release);
        }
        // Registration always schedules the independent post-init worker.
        // The worker waits for initialization when registration is early,
        // and proceeds asynchronously when registration is late.
        g_changed.notify_all();
        if (!start_auxiliary_ready_worker()) {
            std::lock_guard<std::mutex> lock(g_mutex);
            g_aux_ready_pending.store(false, std::memory_order_release);
            g_status.phase = "auxiliary_observer_failed";
            g_status.reason = "could not create post-init ready observer worker";
            g_status.initialization_completed = false;
            g_changed.notify_all();
            terminate_positive_unsafe_start();
            return false;
        }
        return true;
    } catch (...) { return false; }
#endif
}

bool await_runtime_auxiliary_observer(std::uint32_t timeout_ms) noexcept {
#if !SERAPH_INIT_GATE_ENABLED
    (void)timeout_ms;
    return false;
#else
    try {
        if (timeout_ms > 120000) timeout_ms = 120000;
        const auto deadline = std::chrono::steady_clock::now() +
            std::chrono::milliseconds(timeout_ms);
        std::unique_lock<std::mutex> lock(g_mutex);
        const auto finished = [] {
            return !g_aux_ready_pending.load(std::memory_order_acquire) ||
                !g_status.initialization_completed ||
                g_shutdown_started.load(std::memory_order_acquire);
        };
        if (!finished() && !g_changed.wait_until(lock, deadline, finished)) return false;
        return !g_aux_ready_pending.load(std::memory_order_acquire) &&
            g_status.initialization_completed &&
            !g_shutdown_started.load(std::memory_order_acquire);
    } catch (...) { return false; }
#endif
}

RuntimeReadLease::~RuntimeReadLease() {
    if (valid_ && lock_.owns_lock()) g_active_readers.fetch_sub(1, std::memory_order_release);
}

RuntimeReadLease::RuntimeReadLease(RuntimeReadLease&& other) noexcept
    : lock_(std::move(other.lock_)), valid_(other.valid_) {
    other.valid_ = false;
}

RuntimeReadLease& RuntimeReadLease::operator=(RuntimeReadLease&& other) noexcept {
    if (this != &other) {
        if (valid_ && lock_.owns_lock()) g_active_readers.fetch_sub(1, std::memory_order_release);
        lock_ = std::move(other.lock_);
        valid_ = other.valid_;
        other.valid_ = false;
    }
    return *this;
}

RuntimeReadLease acquire_runtime_read_lease(std::uintptr_t expected_module_base) {
    RuntimeReadLease lease;
    if (expected_module_base == 0 || g_reads_rejected.load(std::memory_order_acquire)) return lease;
    lease.lock_ = std::shared_lock<std::shared_mutex>(g_lifecycle_mutex);
    std::lock_guard<std::mutex> lock(g_mutex);
    if (g_reads_rejected.load(std::memory_order_acquire) || !g_status.initialization_completed ||
        !g_status.module_loaded || !g_status.build_verified || g_status.module_base != expected_module_base ||
        !g_status.init_hook_installed || !g_status.utf16_hook_installed || !g_status.shutdown_hook_installed) {
        lease.lock_.unlock();
        return lease;
    }
    lease.valid_ = true;
    g_active_readers.fetch_add(1, std::memory_order_release);
    return lease;
}

RuntimeReadLease try_acquire_runtime_read_lease(std::uintptr_t expected_module_base) {
    RuntimeReadLease lease;
    if (expected_module_base == 0 || g_reads_rejected.load(std::memory_order_acquire)) return lease;
    lease.lock_ = std::shared_lock<std::shared_mutex>(g_lifecycle_mutex, std::try_to_lock);
    if (!lease.lock_.owns_lock()) return lease;
    std::unique_lock<std::mutex> lock(g_mutex, std::try_to_lock);
    if (!lock.owns_lock() || g_reads_rejected.load(std::memory_order_acquire) ||
        !g_status.initialization_completed || !g_status.module_loaded || !g_status.build_verified ||
        g_status.module_base != expected_module_base || !g_status.init_hook_installed ||
        !g_status.utf16_hook_installed || !g_status.shutdown_hook_installed) {
        lease.lock_.unlock();
        return lease;
    }
    lease.valid_ = true;
    g_active_readers.fetch_add(1, std::memory_order_release);
    return lease;
}

RuntimeForwardCallPermit::~RuntimeForwardCallPermit() {
    if (valid_) {
        if (g_forward_depth != 0) --g_forward_depth;
        std::lock_guard<std::mutex> lock(g_forward_mutex);
        g_active_forwards.fetch_sub(1, std::memory_order_acq_rel);
        g_forward_changed.notify_all();
    }
}
RuntimeForwardCallPermit::RuntimeForwardCallPermit(RuntimeForwardCallPermit&& other) noexcept
    : valid_(other.valid_) { other.valid_ = false; }
RuntimeForwardCallPermit& RuntimeForwardCallPermit::operator=(RuntimeForwardCallPermit&& other) noexcept {
    if (this != &other) {
        if (valid_) {
            if (g_forward_depth != 0) --g_forward_depth;
            std::lock_guard<std::mutex> lock(g_forward_mutex);
            g_active_forwards.fetch_sub(1, std::memory_order_acq_rel);
            g_forward_changed.notify_all();
        }
        valid_ = other.valid_; other.valid_ = false;
    }
    return *this;
}
RuntimeForwardCallPermit acquire_runtime_forward_call_permit(const RuntimeReadLease& read,
    std::uintptr_t expected_module_base) {
    RuntimeForwardCallPermit permit;
    if (!read || g_forward_depth != 0 || g_reads_rejected.load(std::memory_order_acquire)) return permit;
    std::unique_lock<std::mutex> lock(g_mutex, std::try_to_lock);
    if (!lock.owns_lock() || !g_status.initialization_completed || !g_status.module_loaded ||
        g_status.module_base != expected_module_base || g_reads_rejected.load(std::memory_order_acquire)) return permit;
    // The caller's still-held read lease excludes shutdown until the counter
    // is published, eliminating the last-check / original-call shutdown gap.
    g_active_forwards.fetch_add(1, std::memory_order_acq_rel);
    ++g_forward_depth;
    permit.valid_ = true;
    return permit;
}
bool drain_runtime_forward_calls_for_shutdown(std::uint32_t timeout_ms) noexcept {
    try {
        if (g_forward_depth != 0) return false;
        if (timeout_ms > 30000) timeout_ms = 30000;
        std::unique_lock<std::mutex> forwards(g_forward_mutex);
        return g_forward_changed.wait_for(forwards, std::chrono::milliseconds(timeout_ms), [] {
            return g_active_forwards.load(std::memory_order_acquire) == 0;
        });
    } catch (...) { return false; }
}
} // namespace seraph
