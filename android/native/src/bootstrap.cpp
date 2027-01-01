#include "il2cpp_bindings.h"
#include "native_entries.h"
#include "resource_probe.h"
#include "resource_gate.h"
#include "sdk_gate.h"
#include "bootstrap_version.h"
#include "seraph_resource_integration.h"

#ifndef SERAPH_RUNTIME_INIT_OBSERVER
#define SERAPH_RUNTIME_INIT_OBSERVER 0
#endif
#ifndef SERAPH_NATIVE_ENTRY_DIAGNOSTICS
#define SERAPH_NATIVE_ENTRY_DIAGNOSTICS 0
#endif
#include "elf_exports.h"
#if SERAPH_RUNTIME_INIT_OBSERVER
#include "init_gate.h"
#endif

#include <jni.h>
#include <android/log.h>
#if SERAPH_TARGET_DIAGNOSTICS || SERAPH_NATIVE_ENTRY_DIAGNOSTICS
#include <dlfcn.h>
#endif
#include <elf.h>
#include <fcntl.h>
#include <link.h>
#include <pthread.h>
#include <sys/stat.h>
#include <unistd.h>

#include <chrono>
#include <cerrno>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <limits.h>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <utility>

namespace {
constexpr const char* kPackage = "com.heavenburnsred.seraph";
constexpr const char* kTag = "SeraphNative";
constexpr bool kTargetDiagnosticsEnabled = SERAPH_TARGET_DIAGNOSTICS != 0;
constexpr bool kRuntimeInitObserverEnabled = SERAPH_RUNTIME_INIT_OBSERVER != 0;
constexpr bool kNativeEntryDiagnosticsEnabled = SERAPH_NATIVE_ENTRY_DIAGNOSTICS != 0;
#if SERAPH_TARGET_DIAGNOSTICS || SERAPH_NATIVE_ENTRY_DIAGNOSTICS
#define SERAPH_BOOTSTRAP_NEEDS_LOADER 1
#else
#define SERAPH_BOOTSTRAP_NEEDS_LOADER 0
#endif
using Clock = std::chrono::steady_clock;

struct Options {
    std::string package;
    std::string files_dir;
    std::string external_files_dir;
    std::string build_id;
    int expected_assemblies = 0;
};
struct State {
    std::string phase = "idle";
    std::string reason;
    std::string build_id;
    std::size_t assemblies = 0;
    bool started = false;
    bool exports_bound = false;
    bool runtime_initialization_observed = false;
    bool runtime_api_probe_started = false;
    bool runtime_ready = false;
    bool resource_external_root_verified = false;
    std::string resource_external_root_reason = "unavailable";
    seraph::TargetDiagnosticsSummary target_diagnostics;
    seraph::NativeEntryDiagnosticsSummary native_entries;
    Options options;
};
State g_state;
std::mutex g_state_mutex;
std::mutex g_log_mutex;
int g_log_fd = -1;

void log_line(const std::string& text) {
    __android_log_write(ANDROID_LOG_INFO, kTag, text.c_str());
    std::lock_guard<std::mutex> guard(g_log_mutex);
    if (g_log_fd < 0) return;
    const std::string line = text + "\n";
    std::size_t offset = 0;
    while (offset < line.size()) {
        const auto count = write(g_log_fd, line.data() + offset, line.size() - offset);
        if (count <= 0) break;
        offset += static_cast<std::size_t>(count);
    }
}

void phase(const char* name, const std::string& reason = {}) {
    {
        std::lock_guard<std::mutex> guard(g_state_mutex);
        g_state.phase = name;
        g_state.reason = reason;
    }
    log_line(std::string("phase=") + name + (reason.empty() ? "" : " reason=" + reason));
}

std::string process_name() {
    const int fd = open("/proc/self/cmdline", O_RDONLY | O_CLOEXEC);
    if (fd < 0) return {};
    char text[256]{};
    const auto size = read(fd, text, sizeof(text) - 1);
    close(fd);
    return size > 0 ? std::string(text, strnlen(text, static_cast<std::size_t>(size))) : std::string{};
}

bool open_private_log(const std::string& path) {
    char canonical[PATH_MAX]{};
    if (realpath(path.c_str(), canonical) == nullptr) return false;
    const std::string root(canonical);
    const std::string suffix = std::string("/") + kPackage + "/files";
    const bool internal = root.rfind("/data/user/", 0) == 0 ||
        root.rfind("/data/user_de/", 0) == 0 || root.rfind("/data/data/", 0) == 0;
    if (!internal || root.size() < suffix.size() ||
        root.compare(root.size() - suffix.size(), suffix.size(), suffix) != 0) return false;
    const int directory = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
    if (directory < 0) return false;
    struct stat directory_stat{};
    if (fstat(directory, &directory_stat) != 0 || directory_stat.st_uid != getuid()) {
        close(directory);
        return false;
    }
    const int fd = openat(directory, "seraph-native.log",
        O_WRONLY | O_APPEND | O_CREAT | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK, 0600);
    close(directory);
    if (fd < 0) return false;
    struct stat file_stat{};
    if (fstat(fd, &file_stat) != 0 || !S_ISREG(file_stat.st_mode) ||
        file_stat.st_uid != getuid() || file_stat.st_nlink != 1) {
        close(fd);
        return false;
    }
    std::lock_guard<std::mutex> guard(g_log_mutex);
    if (g_log_fd >= 0) close(g_log_fd);
    g_log_fd = fd;
    return true;
}

bool verify_clone_external_root(const std::string& path, std::string& reason) {
    reason = "external_storage_unavailable";
    if (path.empty()) return false;
    reason = "external_root_invalid";
    if (path.size() > SERAPH_RESOURCE_IO_ROOT_LIMIT || path.front() != '/') return false;
    char canonical[PATH_MAX]{};
    if (realpath(path.c_str(), canonical) == nullptr) { reason = "external_root_resolution_failed"; return false; }
    const std::string root(canonical);
    const std::string suffix = std::string("/Android/data/") + kPackage + "/files";
    if (root.size() <= suffix.size() || root.size() > SERAPH_RESOURCE_IO_ROOT_LIMIT ||
        root.compare(root.size() - suffix.size(), suffix.size(), suffix) != 0) return false;
    const int fd = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
    if (fd < 0) { reason = "external_root_open_failed"; return false; }
    struct stat information{};
    const bool verified = fstat(fd, &information) == 0 && S_ISDIR(information.st_mode) &&
        information.st_uid == getuid();
    const int close_result = close(fd);
    reason = verified && close_result == 0 ? "verified_context_clone_directory" : "external_root_owner_or_close_failed";
    return verified && close_result == 0;
}

struct Module {
    std::string path;
    std::string build_id;
    void* base = nullptr;
    bool error = false;
};

bool readable_range(const dl_phdr_info& info, std::uintptr_t address, std::size_t length) {
    for (ElfW(Half) index = 0; index < info.dlpi_phnum; ++index) {
        const auto& segment = info.dlpi_phdr[index];
        if (segment.p_type != PT_LOAD || (segment.p_flags & PF_R) == 0) continue;
        const auto begin = static_cast<std::uintptr_t>(info.dlpi_addr + segment.p_vaddr);
        const auto end = begin + static_cast<std::uintptr_t>(segment.p_memsz);
        if (end >= begin && address >= begin && address <= end && length <= end - address) return true;
    }
    return false;
}

std::string loaded_build_id(const dl_phdr_info& info) {
    constexpr char hex[] = "0123456789abcdef";
    for (ElfW(Half) index = 0; index < info.dlpi_phnum; ++index) {
        const auto& segment = info.dlpi_phdr[index];
        if (segment.p_type != PT_NOTE || segment.p_memsz > 1024 * 1024) continue;
        const auto address = static_cast<std::uintptr_t>(info.dlpi_addr + segment.p_vaddr);
        const auto size = static_cast<std::size_t>(segment.p_memsz);
        if (!readable_range(info, address, size)) continue;
        const auto* bytes = reinterpret_cast<const unsigned char*>(address);
        std::size_t cursor = 0;
        while (cursor + sizeof(ElfW(Nhdr)) <= size) {
            ElfW(Nhdr) note{};
            std::memcpy(&note, bytes + cursor, sizeof(note));
            const auto name = cursor + sizeof(note);
            if (note.n_namesz > size - name) break;
            const auto description = (name + note.n_namesz + 3u) & ~std::size_t(3u);
            if (description > size || note.n_descsz > size - description) break;
            if (note.n_type == NT_GNU_BUILD_ID && note.n_namesz == 4 &&
                std::memcmp(bytes + name, "GNU\0", 4) == 0 && note.n_descsz <= 64) {
                std::string result;
                for (std::size_t item = 0; item < note.n_descsz; ++item) {
                    result += hex[bytes[description + item] >> 4];
                    result += hex[bytes[description + item] & 15];
                }
                return result;
            }
            cursor = (description + note.n_descsz + 3u) & ~std::size_t(3u);
        }
    }
    return {};
}

bool target_module(const dl_phdr_info& info) noexcept {
    if (info.dlpi_phdr == nullptr || info.dlpi_phnum == 0 || info.dlpi_phnum > 1024) return false;
    const seraph::elf_exports::View exports(info);
    const auto init = exports.function("il2cpp_init");
    const auto utf16 = exports.function("il2cpp_init_utf16");
    const auto shutdown = exports.function("il2cpp_shutdown");
    return init != 0 && utf16 != 0 && shutdown != 0 && init != utf16 && init != shutdown && utf16 != shutdown;
}

int find_module(dl_phdr_info* info, std::size_t, void* context) noexcept {
    auto& module = *static_cast<Module*>(context);
    try {
        if (info == nullptr || !target_module(*info)) return 0;
        module.path = info->dlpi_name == nullptr ? std::string{} : info->dlpi_name;
        module.base = reinterpret_cast<void*>(info->dlpi_addr);
        module.build_id = loaded_build_id(*info);
        return 1;
    } catch (...) {
        module.error = true;
        return 1;
    }
}

#if SERAPH_BOOTSTRAP_NEEDS_LOADER
template <typename Function>
Function bind_export(void* handle, void* expected_base, const char* name) {
    void* address = dlsym(handle, name);
    Dl_info info{};
    if (address == nullptr || dladdr(address, &info) == 0 || info.dli_fbase != expected_base)
        return nullptr;
    return reinterpret_cast<Function>(address);
}
#endif

void probe(const Options& options) {
    (void)options;
    phase("waiting_library");
    const auto library_deadline = Clock::now() + std::chrono::seconds(60);
    Module module;
    while (Clock::now() < library_deadline) {
        module = {};
        dl_iterate_phdr(find_module, &module);
        if (module.error) { phase("failed", "loaded library inspection failed"); return; }
        if (module.base != nullptr) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
    }
    if (module.base == nullptr) { phase("failed", "libil2cpp.so was not observed within 60 seconds"); return; }
    {
        std::lock_guard<std::mutex> guard(g_state_mutex);
        g_state.build_id = module.build_id;
    }
    log_line("loaded IL2CPP build_id=" + module.build_id);
#if SERAPH_BOOTSTRAP_NEEDS_LOADER
    struct Pin {
        void* handle;
        ~Pin() { if (handle != nullptr) dlclose(handle); }
    } pin{dlopen(module.path.c_str(), RTLD_NOW | RTLD_NOLOAD)};
    if (pin.handle == nullptr) { phase("failed", "could not pin the already loaded IL2CPP module"); return; }

    using DomainGet = void* (*)();
    using GetCorlib = void* (*)();
    using DomainAssemblies = void** (*)(void*, std::size_t*);
    const auto domain_get = bind_export<DomainGet>(pin.handle, module.base, "il2cpp_domain_get");
    const auto get_corlib = bind_export<GetCorlib>(pin.handle, module.base, "il2cpp_get_corlib");
    const auto get_assemblies = bind_export<DomainAssemblies>(pin.handle, module.base, "il2cpp_domain_get_assemblies");
    if (domain_get == nullptr || get_corlib == nullptr || get_assemblies == nullptr) {
        phase("failed", "required IL2CPP exports are missing or belong to a different module");
        return;
    }
    {
        std::lock_guard<std::mutex> guard(g_state_mutex);
        g_state.exports_bound = true;
    }
#endif
    std::string deferred_reason = "awaiting a verified IL2CPP initialization completion event";

#if SERAPH_RUNTIME_INIT_OBSERVER
    phase("waiting_init_completion", "verified library loaded; waiting for the original successful init return");
    const bool completed = seraph::await_runtime_initialization(120000);
    const auto gate = seraph::runtime_initialization_status();
    log_line("runtime_gate phase=" + gate.phase + " build_verified=" +
        (gate.build_verified ? "true" : "false") + " init_hook_installed=" +
        (gate.init_hook_installed ? "true" : "false") + " utf16_hook_installed=" +
        (gate.utf16_hook_installed ? "true" : "false") + " shutdown_hook_installed=" +
        (gate.shutdown_hook_installed ? "true" : "false") + " completion_observed=" +
        (gate.initialization_completed ? "true" : "false") + " backend_error=" +
        std::to_string(gate.backend_error) + " rollback_error=" + std::to_string(gate.rollback_error));
    if (!completed) deferred_reason = "initialization gate " + gate.phase +
        (gate.reason.empty() ? "" : ": " + gate.reason);
    if (completed) {
        Module current;
        dl_iterate_phdr(find_module, &current);
        if (current.error || current.base != module.base || current.build_id != module.build_id ||
            gate.module_base != reinterpret_cast<std::uintptr_t>(module.base)) {
            phase("failed", "initialization witness does not match the revalidated pinned module");
            return;
        }
        if (!kTargetDiagnosticsEnabled && !kNativeEntryDiagnosticsEnabled) {
            {
                std::lock_guard<std::mutex> guard(g_state_mutex);
                g_state.runtime_initialization_observed = true;
                g_state.runtime_ready = true;
                g_state.target_diagnostics.phase = "disabled";
                g_state.target_diagnostics.reason = "post-init VM diagnostics disabled at build time";
                g_state.native_entries.phase = "disabled";
                g_state.native_entries.reason = "post-init VM diagnostics disabled at build time";
            }
            log_line("runtime_probe=post_init_skipped diagnostics_disabled");
            phase("runtime_ready", "runtime init completion observed; post-init VM diagnostics disabled");
            return;
        }
#if SERAPH_BOOTSTRAP_NEEDS_LOADER
        auto lease = seraph::acquire_runtime_read_lease(reinterpret_cast<std::uintptr_t>(module.base));
        if (lease) {
            using ThreadCurrent = void* (*)();
            using ThreadAttach = void* (*)(void*);
            using ThreadDetach = void (*)(void*);
            const auto thread_current = bind_export<ThreadCurrent>(pin.handle, module.base, "il2cpp_thread_current");
            const auto thread_attach = bind_export<ThreadAttach>(pin.handle, module.base, "il2cpp_thread_attach");
            const auto thread_detach = bind_export<ThreadDetach>(pin.handle, module.base, "il2cpp_thread_detach");
            if (thread_current == nullptr || thread_attach == nullptr || thread_detach == nullptr) {
                phase("runtime_probe_incomplete", "post-init thread exports are missing or belong to another module");
                return;
            }
            {
                std::lock_guard<std::mutex> guard(g_state_mutex);
                g_state.runtime_initialization_observed = true;
                g_state.runtime_api_probe_started = true;
            }
            // The VM has returned true and its read lease excludes shutdown.
            // Domain/corlib/assembly APIs were never called to infer readiness.
            void* domain = domain_get();
            if (domain == nullptr) {
                phase("runtime_probe_incomplete", "observed init succeeded but the initialized domain is unavailable");
                return;
            }
            void* existing_thread = thread_current();
            void* thread = existing_thread == nullptr ? thread_attach(domain) : existing_thread;
            if (thread == nullptr) {
                phase("runtime_probe_incomplete", "native thread could not attach after verified initialization");
                return;
            }
            struct Detach {
                ThreadDetach function;
                void* thread;
                bool owned;
                ~Detach() { if (owned) function(thread); }
            } detach{thread_detach, thread, existing_thread == nullptr};
            log_line(std::string("runtime_probe thread=") +
                (existing_thread == nullptr ? "attached_after_init" : "already_attached") +
                " VM_read_lease_held=true owned_detach_on_return=" + (detach.owned ? "true" : "false"));
            if (get_corlib() == nullptr) {
                phase("runtime_probe_incomplete", "corlib unavailable after verified initialization");
                return;
            }
            std::size_t count = 0;
            void** assemblies = get_assemblies(domain, &count);
            if (assemblies == nullptr || count == 0 || count > 8192) {
                phase("runtime_probe_incomplete", "post-init assembly count does not meet the verified profile");
                return;
            }
            {
                std::lock_guard<std::mutex> guard(g_state_mutex);
                g_state.assemblies = count;
                g_state.runtime_ready = true;
                g_state.target_diagnostics.phase = kTargetDiagnosticsEnabled ? "running" : "disabled";
            }
            log_line("runtime_probe initialized_assembly_count=" + std::to_string(count));
            if (kTargetDiagnosticsEnabled) {
                const auto diagnostics = seraph::diagnose_il2cpp_targets(pin.handle, module.base,
                    static_cast<bool>(lease), static_cast<std::size_t>(options.expected_assemblies), log_line);
                {
                    std::lock_guard<std::mutex> guard(g_state_mutex);
                    g_state.target_diagnostics = diagnostics;
                }
                log_line("target_diag phase=" + diagnostics.phase + " resolved=" +
                    std::to_string(diagnostics.targets_resolved) + " required_missing=" +
                    std::to_string(diagnostics.required_missing) + " candidates_missing=" +
                    std::to_string(diagnostics.candidates_missing) +
                    (diagnostics.reason.empty() ? "" : " reason=" + diagnostics.reason));
                bool entry_checks_complete = true;
                if (kNativeEntryDiagnosticsEnabled) {
                    seraph::NativeEntryDiagnosticsSummary entries;
                    if (diagnostics.phase == "recorded") {
                        {
                            std::lock_guard<std::mutex> guard(g_state_mutex);
                            g_state.native_entries.phase = "running";
                        }
                        entries = seraph::diagnose_native_entries(pin.handle, module.base, current.build_id,
                            static_cast<bool>(lease), static_cast<std::size_t>(options.expected_assemblies), log_line);
                    } else {
                        entries.phase = "deferred";
                        entries.reason = "selected declarations did not complete; fixed entry checks remain deferred";
                    }
                    {
                        std::lock_guard<std::mutex> guard(g_state_mutex);
                        g_state.native_entries = entries;
                    }
                    log_line("native_entry_diag phase=" + entries.phase + " modules=" +
                        std::to_string(entries.modules_verified) + " declarations=" +
                        std::to_string(entries.declarations_verified) + " slots=" +
                        std::to_string(entries.slots_verified) + " code_entries=" +
                        std::to_string(entries.code_entries_verified) + " expected_null_slots=" +
                        std::to_string(entries.expected_null_slots_verified) + " failed=" +
                        std::to_string(entries.targets_failed) + " resource_targets=" +
                        std::to_string(entries.resource_targets_verified) +
                        (entries.reason.empty() ? "" : " reason=" + entries.reason));
                    entry_checks_complete = entries.phase == "recorded";
                }
                phase(diagnostics.phase == "recorded" && entry_checks_complete ? "runtime_ready" : "runtime_probe_incomplete",
                    "original init completion observed; selected diagnostic checks finished; managed game hooks and networking remain disabled");
            } else {
                log_line("target_diag phase=disabled");
                phase("runtime_ready", "original init completion and initialized assembly profile verified; target diagnostics disabled");
            }
            // Reverse declaration order detaches the owned VM thread, then
            // releases its read lease, then releases the module pin.
            return;
        }
        const auto cancelled = seraph::runtime_initialization_status();
        deferred_reason = "initialized-VM read lease unavailable: " + cancelled.phase;
#endif
    }
#endif
    // A loaded module is not an initialized VM. In this Unity 6000.0.65f1
    // build, il2cpp_domain_get can allocate/initialize the domain using corlib
    // metadata before returning. Calling it from this early worker caused the
    // observed null-class SIGSEGV. Corlib/assembly polling and an early
    // thread_attach cannot establish initialization completion safely.
    // Keep these exports bound-only until a fingerprint-verified completion
    // event from the actual il2cpp_init/il2cpp_init_utf16 call is available.
    // A sleep, Activity lifecycle callback, or executable MethodInfo word is
    // not such an event. Resource FD diagnostics do not require the VM.
    {
        std::lock_guard<std::mutex> guard(g_state_mutex);
        g_state.target_diagnostics.phase = kTargetDiagnosticsEnabled ? "deferred" : "disabled";
        g_state.target_diagnostics.reason = kTargetDiagnosticsEnabled ?
            deferred_reason :
            "target diagnostics disabled at build time";
        g_state.native_entries.phase = kNativeEntryDiagnosticsEnabled ? "deferred" : "disabled";
        g_state.native_entries.reason = kNativeEntryDiagnosticsEnabled ? deferred_reason :
            "native entry diagnostics disabled at build time";
    }
    log_line("runtime_gate=init_completion_event_unavailable runtime_api_calls=0 thread_attach_attempted=false");
    phase("runtime_probe_deferred", "loaded build verified; VM initialization not observed; resource diagnostics available");
}

void* worker(void* raw) noexcept {
    std::unique_ptr<Options> options(static_cast<Options*>(raw));
    try { probe(*options); }
    catch (...) {
        try { phase("failed", "native diagnostic worker exception"); }
        catch (...) { __android_log_write(ANDROID_LOG_ERROR, kTag, "native diagnostic worker failed"); }
    }
    return nullptr;
}

std::string java_string(JNIEnv* environment, jstring value) {
    if (value == nullptr || environment->GetStringLength(value) > PATH_MAX) return {};
    const char* text = environment->GetStringUTFChars(value, nullptr);
    if (text == nullptr) return {};
    try {
        std::string result(text);
        environment->ReleaseStringUTFChars(value, text);
        return result;
    } catch (...) {
        environment->ReleaseStringUTFChars(value, text);
        throw;
    }
}

jint start(JNIEnv* environment, jclass, jstring package, jstring files, jstring external_files,
    jstring build, jint expected_assemblies) noexcept {
    try {
        Options options{java_string(environment, package), java_string(environment, files),
            java_string(environment, external_files),
            java_string(environment, build), expected_assemblies};
        if (environment->ExceptionCheck()) return -1;
        if (options.package != kPackage || process_name() != kPackage) {
            phase("failed", "bootstrap is restricted to the coexistence main process");
            return -2;
        }
        if (expected_assemblies < 0 || expected_assemblies > 8192) {
            phase("failed", "invalid verified build identity or expected assembly count");
            return -3;
        }
        {
            std::lock_guard<std::mutex> guard(g_state_mutex);
            if (g_state.started) {
                const auto& previous = g_state.options;
                return previous.package == options.package && previous.files_dir == options.files_dir &&
                    previous.external_files_dir == options.external_files_dir &&
                    previous.build_id == options.build_id && previous.expected_assemblies == expected_assemblies ? 1 : -4;
            }
            if (!open_private_log(options.files_dir)) {
                g_state.phase = "failed";
                g_state.reason = "coexistence internal log directory validation failed";
                __android_log_write(ANDROID_LOG_ERROR, kTag, g_state.reason.c_str());
                return -5;
            }
            g_state.options = options;
            g_state.resource_external_root_verified = verify_clone_external_root(options.external_files_dir,
                g_state.resource_external_root_reason);
            g_state.started = true;
        }
        seraph::configure_resource_bootstrap(true, g_state.resource_external_root_verified,
            options.external_files_dir);
        phase("starting", std::string("Seraph bootstrap ") + seraph::kBootstrapVersion + "; diagnostic and opt-in resource mode");
        log_line("process_pid=" + std::to_string(getpid()) + " process_uid=" + std::to_string(getuid()));
        log_line(std::string("resource_external_root_verified=") +
            (g_state.resource_external_root_verified ? "true" : "false") +
            " resource_io_feature_enabled=false resource_io_start_gate=not_eligible_signature_and_file_sha_gates_pending");
#if SERAPH_RUNTIME_INIT_OBSERVER
        const bool armed = seraph::arm_runtime_initialization_gate(options.package.c_str(), options.build_id.c_str());
        const auto gate = seraph::runtime_initialization_status();
        log_line(std::string("runtime_gate arm_return=") + (armed ? "true" : "false") +
            " phase=" + gate.phase + " backend_error=" + std::to_string(gate.backend_error) +
            (gate.reason.empty() ? "" : " reason=" + gate.reason));
#endif
        auto* argument = new Options(std::move(options));
        pthread_t thread{};
        const int result = pthread_create(&thread, nullptr, worker, argument);
        if (result != 0) {
            delete argument;
            {
                std::lock_guard<std::mutex> guard(g_state_mutex);
                g_state.started = false;
            }
            phase("failed", "could not create native diagnostic worker");
            return -6;
        }
        if (pthread_detach(thread) != 0)
            log_line("warning: diagnostic worker could not detach; it remains bounded");
        return 0;
    } catch (...) {
        __android_log_write(ANDROID_LOG_ERROR, kTag, "nativeStart exception");
        try { phase("failed", "nativeStart exception"); } catch (...) {}
        return -7;
    }
}

std::string quoted(const std::string& text) {
    std::string result = "\"";
    for (const unsigned char value : text) {
        if (value == '"' || value == '\\') result += '\\';
        if (value >= 32) result += static_cast<char>(value);
        else result += '?';
    }
    return result + "\"";
}

jstring status(JNIEnv* environment, jclass) noexcept {
    try {
#if SERAPH_RUNTIME_INIT_OBSERVER
        const auto gate = seraph::runtime_initialization_status();
        const std::string gate_json = "{\"phase\":" + quoted(gate.phase) +
            ",\"reason\":" + quoted(gate.reason) + ",\"build_verified\":" +
            (gate.build_verified ? "true" : "false") + ",\"module_loaded\":" +
            (gate.module_loaded ? "true" : "false") + ",\"init_hook_installed\":" +
            (gate.init_hook_installed ? "true" : "false") + ",\"utf16_hook_installed\":" +
            (gate.utf16_hook_installed ? "true" : "false") + ",\"shutdown_hook_installed\":" +
            (gate.shutdown_hook_installed ? "true" : "false") + ",\"successful_init_observed\":" +
            (gate.successful_init_observed ? "true" : "false") + ",\"initialization_completed\":" +
            (gate.initialization_completed ? "true" : "false") + ",\"reads_rejected\":" +
            (gate.reads_rejected ? "true" : "false") + ",\"active_readers\":" +
            std::to_string(gate.active_readers) + ",\"active_forward_calls\":" +
            std::to_string(gate.active_forward_calls) + ",\"shutdown_started\":" +
            (gate.shutdown_started ? "true" : "false") + ",\"shutdown_returned\":" +
            (gate.shutdown_returned ? "true" : "false") + ",\"backend_error\":" +
            std::to_string(gate.backend_error) + ",\"rollback_error\":" +
            std::to_string(gate.rollback_error) + "}";
#else
        const std::string gate_json = "{\"phase\":\"disabled\",\"successful_init_observed\":false,\"initialization_completed\":false}";
#endif
        std::lock_guard<std::mutex> guard(g_state_mutex);
        bool initialization_observed = g_state.runtime_initialization_observed;
        bool currently_ready = g_state.runtime_ready;
#if SERAPH_RUNTIME_INIT_OBSERVER
        initialization_observed = gate.successful_init_observed;
        currently_ready = currently_ready && gate.initialization_completed && !gate.reads_rejected && gate.module_loaded;
#endif
        const auto text = std::string("{\"version\":") + quoted(seraph::kBootstrapVersion) + ",\"mode\":\"diagnostic\",\"phase\":" +
            quoted(g_state.phase) + ",\"reason\":" + quoted(g_state.reason) +
            ",\"build_id\":" + quoted(g_state.build_id) +
            ",\"assembly_count\":" + std::to_string(g_state.assemblies) +
            ",\"expected_assembly_count\":" + std::to_string(g_state.options.expected_assemblies) +
            ",\"exports_bound\":" + (g_state.exports_bound ? "true" : "false") +
            ",\"runtime_initialization_observed\":" + (initialization_observed ? "true" : "false") +
            ",\"runtime_api_probe_started\":" + (g_state.runtime_api_probe_started ? "true" : "false") +
            ",\"runtime_init_observer_enabled\":" + (kRuntimeInitObserverEnabled ? "true" : "false") +
            ",\"runtime_ready\":" + (currently_ready ? "true" : "false") +
            ",\"runtime_gate\":" + gate_json +
            ",\"target_diagnostics_enabled\":" + (kTargetDiagnosticsEnabled ? "true" : "false") +
            ",\"target_diagnostics_phase\":" + quoted(g_state.target_diagnostics.phase) +
            ",\"target_diagnostics_reason\":" + quoted(g_state.target_diagnostics.reason) +
            ",\"target_exports_bound\":" + std::to_string(g_state.target_diagnostics.exports_bound) +
            ",\"targets_resolved\":" + std::to_string(g_state.target_diagnostics.targets_resolved) +
            ",\"required_targets_missing\":" + std::to_string(g_state.target_diagnostics.required_missing) +
            ",\"candidate_targets_missing\":" + std::to_string(g_state.target_diagnostics.candidates_missing) +
            ",\"requested_names_unmapped\":" + std::to_string(g_state.target_diagnostics.requested_names_unmapped) +
            ",\"target_thread_attach_succeeded\":" + (g_state.target_diagnostics.thread_attach_succeeded ? "true" : "false") +
            ",\"native_entry_diagnostics_enabled\":" + (kNativeEntryDiagnosticsEnabled ? "true" : "false") +
            ",\"native_entry_diagnostics_phase\":" + quoted(g_state.native_entries.phase) +
            ",\"native_entry_diagnostics_reason\":" + quoted(g_state.native_entries.reason) +
            ",\"native_entry_targets_expected\":" + std::to_string(g_state.native_entries.targets_expected) +
            ",\"native_entry_modules_verified\":" + std::to_string(g_state.native_entries.modules_verified) +
            ",\"native_entry_declarations_verified\":" + std::to_string(g_state.native_entries.declarations_verified) +
            ",\"native_entry_slots_verified\":" + std::to_string(g_state.native_entries.slots_verified) +
            ",\"native_entry_code_prefixes_verified\":" + std::to_string(g_state.native_entries.code_entries_verified) +
            ",\"native_entry_expected_null_slots_verified\":" + std::to_string(g_state.native_entries.expected_null_slots_verified) +
            ",\"native_entry_targets_failed\":" + std::to_string(g_state.native_entries.targets_failed) +
            ",\"resource_entry_targets_verified\":" + (g_state.native_entries.resource_entry_targets_verified ? "true" : "false") +
            ",\"native_entries_currently_verified\":" +
            (currently_ready && g_state.native_entries.phase == "recorded" ? "true" : "false") +
            ",\"managed_entry_abi_verified\":false,\"sdk\":" + seraph::sdk_status_json() +
            ",\"resource_io\":" + seraph::resource_gate_status_json() +
            ",\"resource_io_integration_abi\":" + std::to_string(SERAPH_RESOURCE_INTEGRATION_ABI) +
            ",\"resource_external_root_verified\":" + (g_state.resource_external_root_verified ? "true" : "false") +
            ",\"resource_external_root_reason\":" + quoted(g_state.resource_external_root_reason) +
            ",\"managed_game_hooks_installed\":" + (seraph::sdk_game_hooks_installed() ? "true" : "false") +
            ",\"game_redirect_managed_abi_verified\":" + (seraph::sdk_game_abi_verified() ? "true" : "false") +
            ",\"offline_redirect_observed\":" + (seraph::sdk_offline_redirect_observed() ? "true" : "false") +
            ",\"resource_decoding_verified\":false}";
        __android_log_print(ANDROID_LOG_INFO, "SeraphStatus",
            "runtime phase=%s ready=%d assemblies=%zu target_resolved=%zu target_missing=%zu entry_modules=%zu entry_declarations=%zu entry_slots=%zu entry_failures=%zu managed_entry_abi_verified=false",
            g_state.phase.c_str(), static_cast<int>(currently_ready), g_state.assemblies,
            g_state.target_diagnostics.targets_resolved, g_state.target_diagnostics.required_missing,
            g_state.native_entries.modules_verified, g_state.native_entries.declarations_verified,
            g_state.native_entries.slots_verified, g_state.native_entries.targets_failed);
        return environment->NewStringUTF(text.c_str());
    } catch (...) {
        return environment->NewStringUTF("{\"phase\":\"failed\",\"reason\":\"nativeStatus exception\"}");
    }
}

jstring probe_resource(JNIEnv* environment, jclass, jstring socket_name,
    jint kind, jstring relative_path) noexcept {
    bool gate_passed = false;
    try {
        bool started_in_coexistence_process = false;
        {
            std::lock_guard<std::mutex> guard(g_state_mutex);
            started_in_coexistence_process = g_state.started && g_state.options.package == kPackage &&
                g_state.phase != "failed";
        }
        gate_passed = started_in_coexistence_process && process_name() == kPackage;
        if (!gate_passed) {
            const auto text = seraph::rejected_resource_probe("bootstrap_start_gate_not_passed");
            return environment->NewStringUTF(text.c_str());
        }
        // An absent/empty socket selects the default. Oversized strings must
        // not silently become empty through the bounded java_string helper.
        if ((socket_name != nullptr && environment->GetStringLength(socket_name) > PATH_MAX) ||
            (relative_path != nullptr && environment->GetStringLength(relative_path) > PATH_MAX)) {
            const auto text = seraph::invalid_resource_probe("resource_probe_argument_too_long");
            return environment->NewStringUTF(text.c_str());
        }
        const auto socket = java_string(environment, socket_name);
        if (environment->ExceptionCheck()) return nullptr;
        const auto path = java_string(environment, relative_path);
        if (environment->ExceptionCheck()) return nullptr;
        const auto text = seraph::probe_readonly_resource(socket, kind, path);
        log_line("resource_probe " + text);
        return environment->NewStringUTF(text.c_str());
    } catch (...) {
        __android_log_write(ANDROID_LOG_ERROR, kTag, "nativeProbeResource exception");
        if (environment->ExceptionCheck()) return nullptr;
        // A fixed stack buffer preserves failure reporting even if the C++
        // exception was an allocation failure. It includes no resource path.
        char failure[1024]{};
        std::snprintf(failure, sizeof(failure),
            "{\"mode\":\"readonly_resource_probe\",\"ok\":false,\"status\":6,"
            "\"status_name\":\"io_error\",\"broker_status\":8,\"stage\":\"native\","
            "\"reason\":\"native_resource_probe_exception\",\"errno\":%d,\"size\":0,"
            "\"app_uid\":%lu,\"expected_daemon_uid\":0,\"gate_passed\":%s,"
            "\"daemon_identity_verified\":false,\"fd_received\":false,"
            "\"readonly\":false,\"regular\":false,\"cloexec\":false,"
            "\"read_success\":false,\"seek_success\":false,\"mmap_success\":false,"
            "\"munmap_success\":false,\"mmap_content_access_tested\":false,"
            "\"write_attempted\":false,\"resource_shared\":false}",
            EIO, static_cast<unsigned long>(getuid()), gate_passed ? "true" : "false");
        return environment->NewStringUTF(failure);
    }
}
void cancel_sdk(JNIEnv*, jclass) noexcept { seraph::sdk_cancel(); }
} // namespace

extern "C" JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM* vm, void*) {
    JNIEnv* environment = nullptr;
    if (vm->GetEnv(reinterpret_cast<void**>(&environment), JNI_VERSION_1_6) != JNI_OK) return JNI_ERR;
    const auto bootstrap_class = environment->FindClass("org/seraph/offline/NativeBootstrap");
    if (bootstrap_class == nullptr) return JNI_ERR;
    const JNINativeMethod methods[] = {
        {const_cast<char*>("nativeStart"), const_cast<char*>("(Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;I)I"), reinterpret_cast<void*>(start)},
        {const_cast<char*>("nativeStatus"), const_cast<char*>("()Ljava/lang/String;"), reinterpret_cast<void*>(status)},
        {const_cast<char*>("nativeProbeResource"), const_cast<char*>("(Ljava/lang/String;ILjava/lang/String;)Ljava/lang/String;"), reinterpret_cast<void*>(probe_resource)},
        {const_cast<char*>("nativeResourceExpectedProfile"), const_cast<char*>("()Ljava/lang/String;"), reinterpret_cast<void*>(seraph::resource_expected_profile)},
        {const_cast<char*>("nativeResourcePublish"), const_cast<char*>("(Ljava/lang/String;Ljava/lang/String;JILjava/lang/String;[Ljava/lang/String;[Ljava/lang/String;[Ljava/lang/String;)I"), reinterpret_cast<void*>(seraph::resource_publish)},
        {const_cast<char*>("nativeResourcePrepareTitle"), const_cast<char*>("()I"), reinterpret_cast<void*>(seraph::resource_prepare_title)},
        {const_cast<char*>("nativeResourceStartWorker"), const_cast<char*>("()I"), reinterpret_cast<void*>(seraph::resource_start_worker)},
        {const_cast<char*>("nativeResourceReject"), const_cast<char*>("(Ljava/lang/String;)V"), reinterpret_cast<void*>(seraph::resource_reject)},
        {const_cast<char*>("nativeResourceCancel"), const_cast<char*>("()V"), reinterpret_cast<void*>(seraph::resource_cancel)}
        ,{const_cast<char*>("nativeSdkExpectedProfile"), const_cast<char*>("()Ljava/lang/String;"), reinterpret_cast<void*>(seraph::sdk_expected_profile)}
        ,{const_cast<char*>("nativeSdkClientPatchId"), const_cast<char*>("()Ljava/lang/String;"), reinterpret_cast<void*>(seraph::sdk_client_patch_id)}
        ,{const_cast<char*>("nativeSdkAuthScope"), const_cast<char*>("()Ljava/lang/String;"), reinterpret_cast<void*>(seraph::sdk_auth_scope)}
        ,{const_cast<char*>("nativeSdkPublish"), const_cast<char*>("(Ljava/lang/String;ZZZZLjava/lang/String;Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;)I"), reinterpret_cast<void*>(seraph::sdk_publish)}
        ,{const_cast<char*>("nativeSdkCancel"), const_cast<char*>("()V"), reinterpret_cast<void*>(cancel_sdk)}
    };
    const auto method_count = static_cast<jint>(sizeof(methods) / sizeof(methods[0]));
    const int result = environment->RegisterNatives(bootstrap_class, methods, method_count);
    environment->DeleteLocalRef(bootstrap_class);
    if (result != 0) return JNI_ERR;
    __android_log_write(ANDROID_LOG_INFO, kTag, "JNI loaded; waiting for explicit diagnostic start");
    return JNI_VERSION_1_6;
}
