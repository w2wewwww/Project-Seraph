#pragma once

#include <elf.h>
#include <link.h>

#include <array>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <limits>

namespace seraph::entry_probe {
struct ModuleProfile {
    const char* assembly;
    std::uintptr_t module_rva;
    std::uintptr_t name_rva;
    std::uintptr_t array_rva;
    std::uint32_t method_count;
};

struct MethodProfile {
    std::size_t module;
    const char* name_space;
    const char* klass;
    const char* nested_class;
    const char* method;
    const char* label;
    std::uint32_t token;
    std::uint32_t parameters;
    std::uint32_t flags;
    std::uint32_t implementation_flags;
    std::uintptr_t entry_rva;
    std::array<unsigned char, 16> entry_bytes;
    bool resource_target;
};

struct MethodDeclaration {
    std::uint32_t token = 0;
    std::uint32_t parameters = 0;
    std::uint32_t flags = 0;
    std::uint32_t implementation_flags = 0;
    bool generic = false;
    bool inflated = false;
    bool declared_on_selected_class = false;
};

inline bool matches_declaration(const MethodProfile& profile,
    const MethodDeclaration& actual) noexcept {
    return actual.declared_on_selected_class && !actual.generic && !actual.inflated &&
        actual.token == profile.token && actual.parameters == profile.parameters &&
        actual.flags == profile.flags && actual.implementation_flags == profile.implementation_flags;
}

struct ModuleMemory {
    std::uintptr_t base = 0;
    const ElfW(Phdr)* programs = nullptr;
    std::size_t program_count = 0;
    mutable std::size_t bounded_reads = 0;

    bool absolute(std::uintptr_t rva, std::uintptr_t& result) const noexcept {
        if (base == 0 || rva > std::numeric_limits<std::uintptr_t>::max() - base) return false;
        result = base + rva;
        return true;
    }

    bool contains(std::uintptr_t rva, std::size_t length, std::uint32_t flags = PF_R) const noexcept {
        std::uintptr_t address = 0;
        if (programs == nullptr || program_count == 0 || program_count > 128 || length == 0 ||
            !absolute(rva, address)) return false;
        std::size_t matches = 0;
        for (std::size_t index = 0; index < program_count; ++index) {
            const auto& segment = programs[index];
            if (segment.p_type != PT_LOAD || (segment.p_flags & flags) != flags ||
                segment.p_vaddr > std::numeric_limits<std::uintptr_t>::max() - base) continue;
            const auto start = base + static_cast<std::uintptr_t>(segment.p_vaddr);
            // The pinned profile was derived from file-backed data/code. Never
            // read BSS or wrap an address past the module's verified segment.
            if (address >= start && length <= segment.p_filesz &&
                address - start <= segment.p_filesz - length) ++matches;
        }
        return matches == 1;
    }

    bool read(std::uintptr_t rva, void* output, std::size_t length,
        std::uint32_t flags = PF_R) const noexcept {
        std::uintptr_t address = 0;
        if (output == nullptr || !contains(rva, length, flags) || !absolute(rva, address)) return false;
        std::memcpy(output, reinterpret_cast<const void*>(address), length);
        ++bounded_reads;
        return true;
    }
};

struct CheckResult {
    bool verified;
    bool expected_null;
    const char* reason;
};

inline CheckResult verify_module(const ModuleMemory& memory, const ModuleProfile& profile) noexcept {
    if (profile.assembly == nullptr || profile.method_count == 0 || profile.module_rva % 8 ||
        profile.array_rva % 8) return {false, false, "invalid fixed module profile"};
    std::array<std::uint64_t, 3> prefix{};
    if (!memory.read(profile.module_rva, prefix.data(), sizeof(prefix)))
        return {false, false, "module prefix is outside one readable file-backed segment"};
    std::uintptr_t expected_name = 0;
    std::uintptr_t expected_array = 0;
    if (!memory.absolute(profile.name_rva, expected_name) ||
        !memory.absolute(profile.array_rva, expected_array) ||
        prefix[0] != expected_name || prefix[2] != expected_array)
        return {false, false, "module name or method table pointer differs from the pinned profile"};
    // uint64 contains the expected uint32 count and its required zero padding.
    if (prefix[1] != profile.method_count)
        return {false, false, "module method count or padding differs from metadata RIDs"};
    const auto name_length = std::strlen(profile.assembly);
    if (name_length == 0 || name_length >= 256 ||
        !memory.contains(profile.array_rva, static_cast<std::size_t>(profile.method_count) * 8))
        return {false, false, "module method array or name bounds are invalid"};
    std::array<char, 256> name{};
    if (!memory.read(profile.name_rva, name.data(), name_length + 1) ||
        std::memcmp(name.data(), profile.assembly, name_length + 1) != 0)
        return {false, false, "module name bytes differ from the exact assembly"};
    return {true, false, "module prefix/name/count/table verified"};
}

inline CheckResult verify_slot_and_code(const ModuleMemory& memory,
    const ModuleProfile& module, const MethodProfile& method) noexcept {
    const auto rid = method.token & 0xFFFFFFu;
    if (method.token >> 24 != 6 || rid == 0 || rid > module.method_count ||
        module.array_rva > std::numeric_limits<std::uintptr_t>::max() - (rid - 1u) * 8u)
        return {false, false, "method token RID is outside the fixed module table"};
    const auto slot = module.array_rva + static_cast<std::uintptr_t>(rid - 1u) * 8u;
    std::uint64_t actual = 0;
    if (!memory.read(slot, &actual, sizeof(actual)))
        return {false, false, "method slot is outside one readable file-backed segment"};
    const bool abstract = (method.flags & 0x400u) != 0;
    if (method.entry_rva == 0) {
        return actual == 0 && abstract ? CheckResult{true, true, "expected abstract null slot verified"} :
            CheckResult{false, false, "unexpected null profile or nonnull abstract slot"};
    }
    std::uintptr_t expected = 0;
    if (abstract || method.entry_rva % 4 || !memory.absolute(method.entry_rva, expected) || actual != expected)
        return {false, false, "method slot differs from its pinned ARM64 entry"};
    std::array<unsigned char, 16> bytes{};
    if (!memory.read(method.entry_rva, bytes.data(), bytes.size(), PF_R | PF_X))
        return {false, false, "entry prefix is outside one readable executable file-backed segment"};
    if (bytes != method.entry_bytes)
        return {false, false, "live entry bytes differ from the original pinned ELF"};
    return {true, false, "method slot and live ARM64 entry bytes verified"};
}
} // namespace seraph::entry_probe
