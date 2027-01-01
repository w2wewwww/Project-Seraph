#pragma once
#include "entry_probe_memory.h"

namespace seraph::runtime_method {
struct Entry {
    const void* method = nullptr;
    std::uintptr_t rva = 0;
    std::array<unsigned char, 16> pristine{};
};
// IL2CPP's ARM64 MethodInfo begins with its executable method pointer. This
// small ABI assumption is checked against the actual module, never a saved RVA.
inline bool capture(const entry_probe::ModuleMemory& memory, const void* method, Entry& result) noexcept {
    if (method == nullptr) return false;
    std::uintptr_t address = 0; std::memcpy(&address, method, sizeof(address));
    if (address <= memory.base || address % 4 != 0) return false;
    Entry next; next.method = method; next.rva = address - memory.base;
    if (!memory.read(next.rva, next.pristine.data(), next.pristine.size(), PF_R | PF_X)) return false;
    result = next; return true;
}
inline bool current(const entry_probe::ModuleMemory& memory, const Entry& entry,
    const std::array<unsigned char, 16>& prefix) noexcept {
    if (entry.method == nullptr || entry.rva == 0) return false;
    std::uintptr_t address = 0; std::memcpy(&address, entry.method, sizeof(address));
    std::uintptr_t expected = 0; std::array<unsigned char, 16> actual{};
    return memory.absolute(entry.rva, expected) && address == expected &&
        memory.read(entry.rva, actual.data(), actual.size(), PF_R | PF_X) && actual == prefix;
}
inline bool same_declaration(const entry_probe::MethodProfile& a, const entry_probe::MethodProfile& b) noexcept {
    const auto same = [](const char* x, const char* y) { return x == nullptr || y == nullptr ? x == y : std::strcmp(x, y) == 0; };
    return a.parameters == b.parameters && same(a.name_space, b.name_space) && same(a.klass, b.klass) &&
        same(a.nested_class, b.nested_class) && same(a.method, b.method);
}
}
