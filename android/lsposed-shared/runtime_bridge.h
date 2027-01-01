#pragma once
#include <cstdint>

// A process-local C ABI. The provider observes Unity once; consumers resolve
// their own actual IL2CPP declarations and own only their feature hooks.
namespace seraph_bridge {
using Hook = int (*)(void*, void*, void**);
using Unhook = int (*)(void*);
constexpr std::uint32_t abi = 1;
struct Consumer {
    std::uint32_t size, version;
    const char* identity;
    const char* source;
    void (*ready)(void* library, Hook hook, Unhook unhook);
    void (*origin)(const char* base_uri, const char* final_origin);
    void (*shutdown)();
};
struct Provider {
    std::uint32_t size, version;
    const char* source;
    int (*subscribe)(const Consumer*);
};
using GetProvider = const Provider* (*)();
} // namespace seraph_bridge
