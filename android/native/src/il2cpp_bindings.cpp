#include "il2cpp_bindings.h"

#include <dlfcn.h>

#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

namespace seraph {
namespace {
struct Api {
    void* (*domain_get)() = nullptr;
    void* (*thread_current)() = nullptr;
    void* (*thread_attach)(void*) = nullptr;
    void (*thread_detach)(void*) = nullptr;
    void** (*domain_assemblies)(void*, std::size_t*) = nullptr;
    void* (*assembly_image)(void*) = nullptr;
    const char* (*image_name)(void*) = nullptr;
    void* (*class_from_name)(void*, const char*, const char*) = nullptr;
    void* (*class_nested_types)(void*, void**) = nullptr;
    const char* (*class_name)(void*) = nullptr;
    void* (*class_methods)(void*, void**) = nullptr;
    void* (*class_field)(void*, const char*) = nullptr;
    const char* (*method_name)(void*) = nullptr;
    std::uint32_t (*method_token)(void*) = nullptr;
    std::uint32_t (*method_param_count)(void*) = nullptr;
    const void* (*method_param)(void*, std::uint32_t) = nullptr;
    const void* (*method_return_type)(void*) = nullptr;
    std::uint32_t (*method_flags)(void*, std::uint32_t*) = nullptr;
    bool (*method_is_generic)(void*) = nullptr;
    bool (*method_is_inflated)(void*) = nullptr;
    const void* (*field_type)(void*) = nullptr;
    void* (*field_parent)(void*) = nullptr;
    std::size_t (*field_offset)(void*) = nullptr;
    std::uint32_t (*field_flags)(void*) = nullptr;
    char* (*type_name)(const void*) = nullptr;
    void (*free_memory)(void*) = nullptr;
};

template <typename Function>
bool bind(Function& function, void* library, void* module_base, const char* name,
    TargetDiagnosticsSummary& summary, TargetDiagnosticLog log) {
    void* pointer = dlsym(library, name);
    Dl_info information{};
    if (pointer == nullptr || dladdr(pointer, &information) == 0 || information.dli_fbase != module_base) {
        if (log != nullptr) log(std::string("target_diag export=missing name=") + name);
        return false;
    }
    function = reinterpret_cast<Function>(pointer);
    ++summary.exports_bound;
    return true;
}

bool bind_api(Api& api, void* library, void* module_base,
    TargetDiagnosticsSummary& summary, TargetDiagnosticLog log) {
    bool complete = true;
#define SERAPH_READ_API(member, symbol) \
    complete = bind(api.member, library, module_base, symbol, summary, log) && complete
    SERAPH_READ_API(domain_get, "il2cpp_domain_get");
    SERAPH_READ_API(thread_current, "il2cpp_thread_current");
    SERAPH_READ_API(thread_attach, "il2cpp_thread_attach");
    SERAPH_READ_API(thread_detach, "il2cpp_thread_detach");
    SERAPH_READ_API(domain_assemblies, "il2cpp_domain_get_assemblies");
    SERAPH_READ_API(assembly_image, "il2cpp_assembly_get_image");
    SERAPH_READ_API(image_name, "il2cpp_image_get_name");
    SERAPH_READ_API(class_from_name, "il2cpp_class_from_name");
    SERAPH_READ_API(class_nested_types, "il2cpp_class_get_nested_types");
    SERAPH_READ_API(class_name, "il2cpp_class_get_name");
    SERAPH_READ_API(class_methods, "il2cpp_class_get_methods");
    SERAPH_READ_API(class_field, "il2cpp_class_get_field_from_name");
    SERAPH_READ_API(method_name, "il2cpp_method_get_name");
    SERAPH_READ_API(method_token, "il2cpp_method_get_token");
    SERAPH_READ_API(method_param_count, "il2cpp_method_get_param_count");
    SERAPH_READ_API(method_param, "il2cpp_method_get_param");
    SERAPH_READ_API(method_return_type, "il2cpp_method_get_return_type");
    SERAPH_READ_API(method_flags, "il2cpp_method_get_flags");
    SERAPH_READ_API(method_is_generic, "il2cpp_method_is_generic");
    SERAPH_READ_API(method_is_inflated, "il2cpp_method_is_inflated");
    SERAPH_READ_API(field_type, "il2cpp_field_get_type");
    SERAPH_READ_API(field_parent, "il2cpp_field_get_parent");
    SERAPH_READ_API(field_offset, "il2cpp_field_get_offset");
    SERAPH_READ_API(field_flags, "il2cpp_field_get_flags");
    SERAPH_READ_API(type_name, "il2cpp_type_get_name");
    SERAPH_READ_API(free_memory, "il2cpp_free");
#undef SERAPH_READ_API
    return complete;
}

std::string limited_name(const char* text) {
    if (text == nullptr) return "<unavailable>";
    std::string result;
    for (std::size_t index = 0; index < 512 && text[index] != '\0'; ++index) {
        const auto value = static_cast<unsigned char>(text[index]);
        result += value >= 32 && value < 127 ? static_cast<char>(value) : '?';
    }
    return result;
}

std::string type_name(const Api& api, const void* type) {
    if (type == nullptr) return "<unavailable>";
    char* raw = api.type_name(type);
    if (raw == nullptr) return "<unavailable>";
    struct Release {
        const Api& api;
        char* pointer;
        ~Release() { api.free_memory(pointer); }
    } release{api, raw};
    return limited_name(raw);
}

enum class Kind { Method, Field };
struct Target {
    const char* category;
    const char* assembly;
    const char* name_space;
    const char* klass;
    const char* member;
    Kind kind;
    int parameters;
    bool required;
    const char* nested_class = nullptr;
};

std::string target_name(const Target& target) {
    return std::string(target.assembly) + "/" + target.name_space + "." + target.klass +
        (target.nested_class == nullptr ? "" : std::string("/") + target.nested_class) + "." + target.member;
}

void missing(const Target& target, const char* reason,
    TargetDiagnosticsSummary& summary, TargetDiagnosticLog log) {
    if (target.required) ++summary.required_missing;
    else ++summary.candidates_missing;
    if (log != nullptr) log(std::string("target_diag status=missing category=") + target.category +
        " target=" + target_name(target) + " reason=" + reason);
}

std::string method_signature(const Api& api, void* method) {
    const auto count = api.method_param_count(method);
    if (count > 64) return "<unsupported_parameter_count>";
    std::string result = "(";
    for (std::uint32_t index = 0; index < count; ++index) {
        if (index != 0) result += ",";
        result += type_name(api, api.method_param(method, index));
    }
    result += ")->" + type_name(api, api.method_return_type(method));
    return result;
}

void inspect_target(const Api& api, const std::unordered_map<std::string, void*>& images,
    const Target& target, TargetDiagnosticsSummary& summary, TargetDiagnosticLog log) {
    const auto image = images.find(target.assembly);
    if (image == images.end()) { missing(target, "assembly", summary, log); return; }
    void* klass = api.class_from_name(image->second, target.name_space, target.klass);
    if (klass == nullptr) { missing(target, "class", summary, log); return; }
    if (target.nested_class != nullptr) {
        void* nested = nullptr;
        void* iterator = nullptr;
        for (std::size_t index = 0; index < 1024; ++index) {
            void* candidate = api.class_nested_types(klass, &iterator);
            if (candidate == nullptr) break;
            const char* name = api.class_name(candidate);
            if (name != nullptr && std::strcmp(name, target.nested_class) == 0) { nested = candidate; break; }
        }
        if (nested == nullptr) { missing(target, "nested_class", summary, log); return; }
        klass = nested;
    }
    if (target.kind == Kind::Field) {
        void* field = api.class_field(klass, target.member);
        if (field == nullptr) { missing(target, "field", summary, log); return; }
        if (api.field_parent(field) != klass) { missing(target, "field_declaring_class", summary, log); return; }
        const auto flags = api.field_flags(field);
        const bool is_static = (flags & 0x10u) != 0;
        ++summary.targets_resolved;
        if (log != nullptr) log(std::string("target_diag status=resolved category=") + target.category +
            " target=" + target_name(target) + " type=" + type_name(api, api.field_type(field)) +
            " flags=" + std::to_string(flags) + " static=" + (is_static ? "true" : "false") +
            " offset=" + (is_static ? "n/a" : std::to_string(api.field_offset(field))) + " value_read=false");
        return;
    }
    std::vector<void*> methods;
    void* iterator = nullptr;
    bool bounded = false;
    for (std::size_t index = 0; index < 4096; ++index) {
        void* method = api.class_methods(klass, &iterator);
        if (method == nullptr) { bounded = true; break; }
        const char* name = api.method_name(method);
        if (name == nullptr || std::strcmp(name, target.member) != 0) continue;
        const auto count = api.method_param_count(method);
        if (target.parameters < 0 || count == static_cast<std::uint32_t>(target.parameters)) methods.push_back(method);
    }
    if (!bounded) { missing(target, "method_enumeration_limit", summary, log); return; }
    if (methods.empty()) { missing(target, "method_or_parameter_count", summary, log); return; }
    ++summary.targets_resolved;
    const bool ambiguous = methods.size() != 1;
    const auto visible = methods.size() < 8 ? methods.size() : 8;
    for (std::size_t index = 0; index < visible; ++index) {
        void* method = methods[index];
        std::uint32_t implementation_flags = 0;
        const auto flags = api.method_flags(method, &implementation_flags);
        const bool generic = api.method_is_generic(method);
        const bool inflated = api.method_is_inflated(method);
        char token[11]{};
        std::snprintf(token, sizeof(token), "0x%08x", static_cast<unsigned int>(api.method_token(method)));
        if (log != nullptr) log(std::string("target_diag status=resolved category=") + target.category +
            " target=" + target_name(target) + " signature=" + method_signature(api, method) +
            " metadata_token=" + token +
            " flags=" + std::to_string(flags) + " impl_flags=" + std::to_string(implementation_flags) +
            " static=" + ((flags & 0x10u) != 0 ? "true" : "false") +
            " abstract=" + ((flags & 0x0400u) != 0 ? "true" : "false") +
            " generic=" + (generic ? "true" : "false") + " inflated=" + (inflated ? "true" : "false") +
            " ambiguous=" + (ambiguous ? "true" : "false") + " native_entry=unverified hook_installed=false");
    }
}

// Names and parameter counts are from the verified 6.13.0 Android metadata.
// Native entry addresses and MethodInfo layouts are deliberately not assumed.
constexpr Target kTargets[] = {
    {"request", "HTTPCommGenerated", "HTTPComm", "UWRServerRequest", "BaseUri", Kind::Field, -1, true},
    {"headers", "HTTPCommGenerated", "HTTPComm", "UWRServerRequest", "BaseRequestHeaders", Kind::Field, -1, true},
    {"request", "HTTPCommGenerated", "HTTPComm", "UWRServerRequest", "BaseUriForRouting", Kind::Field, -1, true},
    {"request", "HTTPCommGenerated", "HTTPComm", "UWRServerRequest", "m_uri", Kind::Field, -1, true},
    {"request", "HTTPCommGenerated", "HTTPComm", "UWRServerRequest", "m_unityWebRequest", Kind::Field, -1, true},
    {"headers", "HTTPCommGenerated", "HTTPComm", "UWRServerRequest", "PrepareHeaders", Kind::Method, 1, true},
    {"unity_request", "UnityEngine.UnityWebRequestModule", "UnityEngine.Networking", "UnityWebRequest", "GetUrl", Kind::Method, 0, true},
    {"unity_request", "UnityEngine.UnityWebRequestModule", "UnityEngine.Networking", "UnityWebRequest", "get_url", Kind::Method, 0, true},
    {"unity_request", "UnityEngine.UnityWebRequestModule", "UnityEngine.Networking", "UnityWebRequest", "InternalSetUrl", Kind::Method, 1, true},
    {"unity_request", "UnityEngine.UnityWebRequestModule", "UnityEngine.Networking", "UnityWebRequest", "SendWebRequest", Kind::Method, 0, true},
    {"headers", "UnityEngine.UnityWebRequestModule", "UnityEngine.Networking", "UnityWebRequest", "SetRequestHeader", Kind::Method, 2, true},
    {"signature", "HTTPComm", "HTTPComm", "SignatureProvider", "Verify", Kind::Method, 2, true},
    {"signature_base", "HTTPComm", "HTTPComm", "SignatureProvider", "ServerPublicKey", Kind::Method, 0, false},
    {"signature", "Assembly-CSharp", "Lily", "SignatureProvider", "ServerPublicKey", Kind::Method, 0, true},
    {"new_save_packet", "DeltaComm", "DeltaComm", "DeltaCommController", "addPushPackets", Kind::Method, 6, true},
    {"calendar", "Domain", "Lily", "DomainTimeRepository", "UnixTimeNow", Kind::Method, 0, true},
    {"calendar", "Domain", "Lily", "DomainTimeRepository", "ServerTime", Kind::Method, 0, true},
    {"calendar", "Domain", "Lily", "DomainTimeRepository", "ResetUnixTimeNowCached", Kind::Method, 0, true},
    {"calendar", "Domain", "Lily", "DomainTimeRepository", "threadFixedUnixTime", Kind::Field, -1, true},
    {"transport_clock", "HTTPComm", "HTTPComm", "ServerTime", "get_serverTime", Kind::Method, 0, true},
    {"transport_clock", "HTTPComm", "HTTPComm", "ServerTime", "ResetServerTime", Kind::Method, 1, true},
    {"android_platform_candidate", "WFS.Gamelib.Payment", "GreeGameLib", "PaymentImplAndroid", "initialize", Kind::Method, 3, false},
    {"android_platform_candidate", "WFS.Gamelib.Payment", "GreeGameLib", "PaymentImplAndroid", "setConfig", Kind::Method, 2, false},
    {"android_platform_candidate", "WFS.Gamelib.Payment", "GreeGameLib", "PaymentImplAndroid", "getConfig", Kind::Method, 1, false},
    {"android_platform_candidate", "WFS.Gamelib.Payment", "GreeGameLib", "PaymentImplAndroid", "isInitialized", Kind::Method, 0, false},
    {"platform_facade_candidate", "WFS.Gamelib.Payment", "GreeGameLib", "Payment", "initialize", Kind::Method, 3, false},
    {"platform_facade_candidate", "WFS.Gamelib.Payment", "GreeGameLib", "Payment", "setConfig", Kind::Method, 2, false},
    {"platform_facade_candidate", "WFS.Gamelib.Payment", "GreeGameLib", "Payment", "getConfig", Kind::Method, 1, false},
    {"queued_packet", "DeltaComm", "DeltaComm", "DeltaCommController", "time", Kind::Field, -1, true, "Packet"},
};
} // namespace

TargetDiagnosticsSummary diagnose_il2cpp_targets(void* library, void* module_base,
    bool runtime_read_lease_held, std::size_t expected_assemblies, TargetDiagnosticLog log) {
    (void)expected_assemblies;
    TargetDiagnosticsSummary summary;
    if (!runtime_read_lease_held) {
        summary.phase = "deferred";
        summary.reason = "target diagnostics require the caller's active initialized-VM read lease";
        return summary;
    }
    summary.phase = "running";
    try {
        Api api;
        if (library == nullptr || module_base == nullptr ||
            !bind_api(api, library, module_base, summary, log)) {
            summary.phase = "failed";
            summary.reason = "selected diagnostic exports missing or from another module";
            return summary;
        }
        void* domain = api.domain_get();
        if (domain == nullptr) {
            summary.phase = "failed";
            summary.reason = "domain disappeared after readiness gate";
            return summary;
        }
        void* existing_thread = api.thread_current();
        void* thread = existing_thread == nullptr ? api.thread_attach(domain) : existing_thread;
        if (thread == nullptr) {
            summary.phase = "failed";
            summary.reason = "native thread could not attach to IL2CPP";
            return summary;
        }
        struct Detach {
            const Api& api;
            void* thread;
            bool owned;
            ~Detach() { if (owned) api.thread_detach(thread); }
        } detach{api, thread, existing_thread == nullptr};
        summary.thread_attach_succeeded = true;
        if (log != nullptr) log(std::string("target_diag thread=") +
            (existing_thread == nullptr ? "attached_for_probe" : "already_attached"));
        std::size_t count = 0;
        void** assemblies = api.domain_assemblies(domain, &count);
        if (assemblies == nullptr || count == 0 || count > 8192) {
            summary.phase = "failed";
            summary.reason = "assembly snapshot changed after readiness gate";
            return summary;
        }
        std::unordered_map<std::string, void*> images;
        for (std::size_t index = 0; index < count; ++index) {
            if (assemblies[index] == nullptr) continue;
            void* image = api.assembly_image(assemblies[index]);
            if (image == nullptr) continue;
            const char* raw_name = api.image_name(image);
            if (raw_name == nullptr) continue;
            std::string name(raw_name);
            if (name.size() > 4 && name.compare(name.size() - 4, 4, ".dll") == 0) name.resize(name.size() - 4);
            images.emplace(std::move(name), image);
        }
        for (const auto& target : kTargets) inspect_target(api, images, target, summary, log);
        // These are requested labels absent in the audited metadata, not invented
        // assembly/namespace lookup results or claims about hook installation.
        summary.requested_names_unmapped = 2;
        if (log != nullptr) {
            log("target_diag status=unmapped requested_name=APIConnection evidence=6.13.0_metadata_not_present runtime_lookup=not_attempted");
            log("target_diag status=unmapped requested_name=ApiClient evidence=6.13.0_metadata_not_present runtime_lookup=not_attempted");
        }
        summary.phase = summary.required_missing == 0 ? "recorded" : "incomplete";
        if (summary.required_missing != 0) summary.reason = "required target name or parameter count missing";
        if (log != nullptr) log("target_diag native_thread_probe=finished owned_thread_detaches_on_return=true hook_installed=false");
    } catch (...) {
        summary.phase = "failed";
        summary.reason = "native target diagnostic exception";
    }
    return summary;
}
} // namespace seraph
