#include "native_entries.h"
#include "runtime_method.h"

#ifndef SERAPH_SDK_ONLY
#define SERAPH_SDK_ONLY 0
#endif
#if SERAPH_SDK_ONLY
#include "sdk_gate.h"
#endif

#ifndef SERAPH_NATIVE_ENTRY_DIAGNOSTICS
#define SERAPH_NATIVE_ENTRY_DIAGNOSTICS 0
#endif

#if SERAPH_NATIVE_ENTRY_DIAGNOSTICS
#include "native_entries_profile.h"
#include "client_build_profile.h"

#include <dlfcn.h>

#include <cstdio>
#include <cstring>
#include <string>
#include <unordered_map>
#endif

namespace seraph {
#if SERAPH_NATIVE_ENTRY_DIAGNOSTICS
namespace {
struct EntryApi {
    void* (*domain_get)() = nullptr;
    void* (*thread_current)() = nullptr;
    void** (*domain_assemblies)(void*, std::size_t*) = nullptr;
    void* (*assembly_image)(void*) = nullptr;
    const char* (*image_name)(void*) = nullptr;
    void* (*class_from_name)(void*, const char*, const char*) = nullptr;
    void* (*class_nested_types)(void*, void**) = nullptr;
    const char* (*class_name)(void*) = nullptr;
    void* (*class_methods)(void*, void**) = nullptr;
    void* (*method_class)(void*) = nullptr;
    const char* (*method_name)(void*) = nullptr;
    std::uint32_t (*method_token)(void*) = nullptr;
    std::uint32_t (*method_parameters)(void*) = nullptr;
    std::uint32_t (*method_flags)(void*, std::uint32_t*) = nullptr;
    bool (*method_generic)(void*) = nullptr;
    bool (*method_inflated)(void*) = nullptr;
    const void* (*method_parameter)(void*, std::uint32_t) = nullptr;
    const void* (*method_return)(void*) = nullptr;
    char* (*type_name)(const void*) = nullptr;
    void (*free_memory)(void*) = nullptr;
};

template <typename Function>
bool bind_entry_api(Function& function, void* library, void* base, const char* name,
    NativeEntryDiagnosticsSummary& summary, TargetDiagnosticLog log) {
    void* address = dlsym(library, name);
    Dl_info owner{};
    if (address == nullptr || dladdr(address, &owner) == 0 || owner.dli_fbase != base) {
        if (log != nullptr) log(std::string("native_entry_diag export=missing name=") + name);
        return false;
    }
    function = reinterpret_cast<Function>(address);
    ++summary.exports_bound;
    return true;
}

bool bind_entry_apis(EntryApi& api, void* library, void* base,
    NativeEntryDiagnosticsSummary& summary, TargetDiagnosticLog log) {
    bool complete = true;
#define SERAPH_ENTRY_API(member, symbol) \
    complete = bind_entry_api(api.member, library, base, symbol, summary, log) && complete
    SERAPH_ENTRY_API(domain_get, "il2cpp_domain_get");
    SERAPH_ENTRY_API(thread_current, "il2cpp_thread_current");
    SERAPH_ENTRY_API(domain_assemblies, "il2cpp_domain_get_assemblies");
    SERAPH_ENTRY_API(assembly_image, "il2cpp_assembly_get_image");
    SERAPH_ENTRY_API(image_name, "il2cpp_image_get_name");
    SERAPH_ENTRY_API(class_from_name, "il2cpp_class_from_name");
    SERAPH_ENTRY_API(class_nested_types, "il2cpp_class_get_nested_types");
    SERAPH_ENTRY_API(class_name, "il2cpp_class_get_name");
    SERAPH_ENTRY_API(class_methods, "il2cpp_class_get_methods");
    SERAPH_ENTRY_API(method_class, "il2cpp_method_get_class");
    SERAPH_ENTRY_API(method_name, "il2cpp_method_get_name");
    SERAPH_ENTRY_API(method_token, "il2cpp_method_get_token");
    SERAPH_ENTRY_API(method_parameters, "il2cpp_method_get_param_count");
    SERAPH_ENTRY_API(method_flags, "il2cpp_method_get_flags");
    SERAPH_ENTRY_API(method_generic, "il2cpp_method_is_generic");
    SERAPH_ENTRY_API(method_inflated, "il2cpp_method_is_inflated");
    SERAPH_ENTRY_API(method_parameter, "il2cpp_method_get_param");
    SERAPH_ENTRY_API(method_return, "il2cpp_method_get_return_type");
    SERAPH_ENTRY_API(type_name, "il2cpp_type_get_name");
    SERAPH_ENTRY_API(free_memory, "il2cpp_free");
#undef SERAPH_ENTRY_API
    return complete;
}

struct FindEntryMemory {
    void* expected_base;
    entry_probe::ModuleMemory memory;
    bool found = false;
};

int find_entry_memory(dl_phdr_info* info, std::size_t size, void* argument) noexcept {
    auto& context = *static_cast<FindEntryMemory*>(argument);
    if (info == nullptr || size < offsetof(dl_phdr_info, dlpi_phnum) + sizeof(info->dlpi_phnum) ||
        reinterpret_cast<void*>(info->dlpi_addr) != context.expected_base || info->dlpi_name == nullptr ||
        info->dlpi_phdr == nullptr || info->dlpi_phnum == 0 || info->dlpi_phnum > 128) return 0;
    const auto* name = std::strrchr(info->dlpi_name, '/');
    name = name == nullptr ? info->dlpi_name : name + 1;
    if (std::strcmp(name, "libil2cpp.so") != 0) return 0;
    context.memory = {static_cast<std::uintptr_t>(info->dlpi_addr), info->dlpi_phdr, info->dlpi_phnum, 0};
    context.found = true;
    return 1;
}

void entry_failure(NativeEntryDiagnosticsSummary& summary, const char* label,
    const char* reason, TargetDiagnosticLog log) {
    ++summary.targets_failed;
    if (summary.reason.empty()) summary.reason = std::string(label) + ": " + reason;
    if (log != nullptr) log(std::string("native_entry_diag status=failed target=") + label +
        " reason=" + reason + " game_hook_installed=false");
}

bool name_matches(const char* value, const char* expected) {
    return value != nullptr && strnlen(value, 513) <= 512 && std::strcmp(value, expected) == 0;
}

void* entry_class(const EntryApi& api, void* image, const entry_probe::MethodProfile& profile) {
    void* klass = api.class_from_name(image, profile.name_space, profile.klass);
    if (klass == nullptr || profile.nested_class == nullptr) return klass;
    void* iterator = nullptr;
    void* selected = nullptr;
    for (std::size_t count = 0; count < 8192; ++count) {
        void* nested = api.class_nested_types(klass, &iterator);
        if (nested == nullptr) return selected;
        if (!name_matches(api.class_name(nested), profile.nested_class)) continue;
        if (selected != nullptr) return nullptr;
        selected = nested;
    }
    return nullptr;
}

void* entry_method(const EntryApi& api, void* klass, const entry_probe::MethodProfile& profile) {
    void* iterator = nullptr;
    void* selected = nullptr;
    for (std::size_t count = 0; count < 8192; ++count) {
        void* method = api.class_methods(klass, &iterator);
        if (method == nullptr) return selected;
        if (!name_matches(api.method_name(method), profile.method) ||
            api.method_parameters(method) != profile.parameters) continue;
        // Never accept an inherited or ambiguous count-only overload.
        if (api.method_class(method) != klass || selected != nullptr) return nullptr;
        selected = method;
    }
    return nullptr;
}

std::string entry_type_name(const EntryApi& api, const void* type) {
    if (type == nullptr) return "<unavailable>";
    char* name = api.type_name(type);
    if (name == nullptr) return "<unavailable>";
    struct FreeName {
        const EntryApi& api;
        char* name;
        ~FreeName() { api.free_memory(name); }
    } owner{api, name};
    const auto size = strnlen(name, 513);
    if (size > 512) return "<too_long>";
    std::string result;
    result.reserve(size);
    for (std::size_t index = 0; index < size; ++index) {
        const auto value = static_cast<unsigned char>(name[index]);
        result += value >= 32 && value < 127 ? name[index] : '?';
    }
    return result;
}

std::string entry_signature(const EntryApi& api, void* method, std::uint32_t parameters) {
    std::string result = "(";
    for (std::uint32_t index = 0; index < parameters; ++index) {
        if (index != 0) result += ',';
        result += entry_type_name(api, api.method_parameter(method, index));
    }
    return result + ")->" + entry_type_name(api, api.method_return(method));
}
} // namespace
#endif

NativeEntryDiagnosticsSummary diagnose_native_entries(void* library, void* module_base,
    const std::string& verified_build_id, bool runtime_read_lease_held,
    std::size_t expected_assemblies, TargetDiagnosticLog log) {
    NativeEntryDiagnosticsSummary summary;
    if (!runtime_read_lease_held) {
        summary.phase = "deferred";
        summary.reason = "native entry checks require the caller's active initialized-VM read lease";
        return summary;
    }
#if !SERAPH_NATIVE_ENTRY_DIAGNOSTICS
    (void)library;
    (void)module_base;
    (void)verified_build_id;
    (void)expected_assemblies;
    (void)log;
    summary.phase = "disabled";
    summary.reason = "native entry diagnostics disabled at build time";
    return summary;
#else
    summary.phase = "running";
    summary.targets_expected = entry_probe::kEntryMethods.size();
    for (const auto& profile : entry_probe::kEntryMethods)
        if (profile.resource_target) ++summary.resource_targets_expected;
    try {
        (void)verified_build_id; (void)expected_assemblies;
        if (library == nullptr || module_base == nullptr) {
            summary.phase = "failed";
            summary.reason = "native entry profile differs from the verified pinned module";
            return summary;
        }
        FindEntryMemory context{module_base, {}, false};
        dl_iterate_phdr(find_entry_memory, &context);
        if (!context.found) {
            summary.phase = "failed";
            summary.reason = "the pinned IL2CPP memory view is unavailable";
            return summary;
        }
        EntryApi api;
        if (!bind_entry_apis(api, library, module_base, summary, log) || api.thread_current() == nullptr) {
            summary.phase = "failed";
            summary.reason = "owned-module C read APIs or the caller's attached thread are unavailable";
            return summary;
        }
        void* domain = api.domain_get();
        std::size_t count = 0;
        void** assemblies = domain == nullptr ? nullptr : api.domain_assemblies(domain, &count);
        if (assemblies == nullptr || count == 0 || count > 8192) {
            summary.phase = "failed";
            summary.reason = "initialized assembly profile disappeared during the active lease";
            return summary;
        }
        std::unordered_map<std::string, void*> images;
        for (std::size_t index = 0; index < count; ++index) {
            if (assemblies[index] == nullptr) continue;
            void* image = api.assembly_image(assemblies[index]);
            if (image == nullptr) continue;
            const char* name = api.image_name(image);
            if (name == nullptr || strnlen(name, 513) > 512) continue;
            if (!images.emplace(name, image).second) {
                summary.phase = "failed";
                summary.reason = "initialized assembly names are ambiguous";
                return summary;
            }
        }
        std::array<bool, entry_probe::kEntryModules.size()> verified_modules{};
        for (std::size_t index = 0; index < entry_probe::kEntryModules.size(); ++index) {
            const auto& module = entry_probe::kEntryModules[index];
            verified_modules[index] = images.count(module.assembly) == 1;
            if (verified_modules[index]) ++summary.modules_verified;
            else if (summary.reason.empty()) summary.reason = std::string(module.assembly) + ": runtime assembly missing";
            if (log != nullptr) log(std::string("native_entry_module status=") +
                (verified_modules[index] ? "verified" : "failed") + " assembly=" + module.assembly);
        }
        for (const auto& profile : entry_probe::kEntryMethods) {
            if (profile.module >= verified_modules.size() || !verified_modules[profile.module]) {
                entry_failure(summary, profile.label, "runtime assembly has not been verified", log);
                continue;
            }
            const auto& module = entry_probe::kEntryModules[profile.module];
            void* klass = entry_class(api, images.at(module.assembly), profile);
            void* method = klass == nullptr ? nullptr : entry_method(api, klass, profile);
            if (method == nullptr) {
                entry_failure(summary, profile.label, "exact declared method is missing or ambiguous", log);
                continue;
            }
            entry_probe::MethodDeclaration declaration;
            declaration.token = api.method_token(method);
            declaration.parameters = api.method_parameters(method);
            declaration.flags = api.method_flags(method, &declaration.implementation_flags);
            declaration.generic = api.method_generic(method);
            declaration.inflated = api.method_inflated(method);
            declaration.declared_on_selected_class = api.method_class(method) == klass;
            if (!declaration.declared_on_selected_class || declaration.generic || declaration.inflated ||
                declaration.parameters != profile.parameters || (declaration.flags & 0x10u) != (profile.flags & 0x10u) ||
                declaration.implementation_flags != profile.implementation_flags) {
                entry_failure(summary, profile.label, "runtime static/instance ABI or declaration owner differs", log);
                continue;
            }
            ++summary.declarations_verified;
#if SERAPH_SDK_ONLY
            const bool owned_sdk = sdk_entry_owned_protection(context.memory, profile);
            const bool game_hook_installed = sdk_game_hook_installed(profile);
            const bool managed_abi_verified = sdk_game_method_abi_verified(profile);
#else
            const bool owned_sdk = false;
            const bool game_hook_installed = false;
            const bool managed_abi_verified = false;
#endif
            std::uintptr_t entry = 0; std::memcpy(&entry, method, sizeof(entry));
            const bool expected_null = entry == 0 && (declaration.flags & 0x400u) != 0;
            runtime_method::Entry actual_entry;
            const bool executable = runtime_method::capture(context.memory, method, actual_entry);
            const entry_probe::CheckResult result{owned_sdk || executable || expected_null, expected_null,
                "actual MethodInfo entry is outside the owned ARM64 module"};
            if (!result.verified) {
                entry_failure(summary, profile.label, result.reason, log);
                continue;
            }
            ++summary.slots_verified;
            if (result.expected_null) ++summary.expected_null_slots_verified;
            else ++summary.code_entries_verified;
            if (profile.resource_target) ++summary.resource_targets_verified;
            if (log != nullptr) {
                char values[128]{};
                std::snprintf(values, sizeof(values), " metadata_token=0x%08x entry_rva=0x%llx",
                    declaration.token, static_cast<unsigned long long>(executable ? actual_entry.rva : 0));
                log(std::string("native_entry_diag status=verified target=") + profile.label + values +
                    " signature=" + entry_signature(api, method, declaration.parameters) +
                    " slot_match=true code_bytes_match=" + (owned_sdk ? "owned_gate_hook" : (result.expected_null ? "n/a_expected_null" : "true")) +
                    " managed_abi_verified=" + (managed_abi_verified ? "true" : "false") +
                    " game_hook_installed=" + (game_hook_installed ? "true" : "false") +
                    " owned_gate_hook=" + (owned_sdk ? "true" : "false"));
            }
        }
        summary.resource_entry_targets_verified = summary.resource_targets_expected != 0 &&
            summary.resource_targets_verified == summary.resource_targets_expected;
        summary.phase = summary.targets_failed == 0 && summary.slots_verified == summary.targets_expected ?
            "recorded" : "incomplete";
        if (summary.phase == "recorded") summary.reason =
            "runtime declarations and actual executable method pointers recorded; managed ABI and hooks remain separate";
    } catch (...) {
        summary.phase = "failed";
        summary.reason = "native entry diagnostic exception; no game hooks were installed";
    }
    return summary;
#endif
}
} // namespace seraph
