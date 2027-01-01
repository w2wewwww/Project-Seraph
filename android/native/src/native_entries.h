#pragma once

#include "il2cpp_bindings.h"

#include <cstddef>
#include <string>

namespace seraph {
struct NativeEntryDiagnosticsSummary {
    std::string phase = "not_started";
    std::string reason;
    std::size_t exports_bound = 0;
    std::size_t modules_verified = 0;
    std::size_t targets_expected = 0;
    std::size_t declarations_verified = 0;
    std::size_t slots_verified = 0;
    std::size_t code_entries_verified = 0;
    std::size_t expected_null_slots_verified = 0;
    std::size_t targets_failed = 0;
    std::size_t resource_targets_expected = 0;
    std::size_t resource_targets_verified = 0;
    bool resource_entry_targets_verified = false;
};

// The caller retains the same verified module pin, active initialized-VM read
// lease, and attached thread throughout this call. This inspects fixed module
// slots and entry bytes, and queries only declaration APIs. It never reads a
// MethodInfo layout, invokes a managed method, installs game hooks, or enables
// networking/resources. A false lease returns before any VM API or memory read.
NativeEntryDiagnosticsSummary diagnose_native_entries(void* library, void* module_base,
    const std::string& verified_build_id, bool runtime_read_lease_held,
    std::size_t expected_assemblies, TargetDiagnosticLog log);
} // namespace seraph
