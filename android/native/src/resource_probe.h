#pragma once

#include <string>

namespace seraph {
// Call only after the bootstrap's coexistence main-process start gate succeeds.
// The JSON describes a read-only FD probe, not game resource integration.
std::string probe_readonly_resource(const std::string& socket_name, int kind,
    const std::string& files_relative_path);
// Failure labels must be fixed native strings, never supplied by Java callers.
std::string invalid_resource_probe(const char* reason);
std::string rejected_resource_probe(const char* reason);
} // namespace seraph
