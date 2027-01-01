#pragma once

#include <cstddef>
#include <string>

namespace seraph {
using TargetDiagnosticLog = void (*)(const std::string&);

struct TargetDiagnosticsSummary {
    std::string phase = "not_started";
    std::string reason;
    std::size_t exports_bound = 0;
    std::size_t targets_resolved = 0;
    std::size_t required_missing = 0;
    std::size_t candidates_missing = 0;
    std::size_t requested_names_unmapped = 0;
    bool thread_attach_succeeded = false;
};

// The caller owns a pinned, Build-ID-verified library, has witnessed the game's
// actual successful VM initialization return, and has completed the assembly
// readiness gate. Loaded-library discovery or a delay cannot satisfy this
// contract. The active read lease also excludes concurrent VM shutdown through
// the caller's observed shutdown boundary. False returns before any VM API.
TargetDiagnosticsSummary diagnose_il2cpp_targets(void* library, void* module_base,
    bool runtime_read_lease_held, std::size_t expected_assemblies, TargetDiagnosticLog log);
} // namespace seraph
