#pragma once
#ifdef SERAPH_PROLOGUE_DIAGNOSTIC_PROFILE_HEADER
#include SERAPH_PROLOGUE_DIAGNOSTIC_PROFILE_HEADER
#else

#include "native_entries_profile.h"
#include <string_view>

namespace seraph::prologue_diagnostic {
// Pinned 6.13.0 ARM64: DialogError(Nullable<Int32>, String, Action) -> Void.
// Metadata registration type 30007 is the closed Nullable<Int32>. The owning
// caller and callee pass its entire eight-byte value in x1; x4 is MethodInfo.
inline constexpr entry_probe::MethodProfile kDialogError{
    0, "Lily", "Prologue", nullptr, "DialogError", "prologue_dialog_error",
    0x60083ecu, 3u, 0xc6u, 0u, 0x4a266e4,
    {{0xfe,0x0f,0x1c,0xf8,0xf8,0x5f,0x01,0xa9,0xf6,0x57,0x02,0xa9,0xf4,0x4f,0x03,0xa9}}, false};
constexpr const entry_probe::MethodProfile* find_set_config_profile() noexcept {
    const entry_probe::MethodProfile* found = nullptr;
    for (const auto& profile : entry_probe::kEntryMethods) {
        if (profile.module != 6 || profile.token != 0x60002e2u) continue;
        if (found != nullptr) return nullptr;
        found = &profile;
    }
    return found;
}
inline constexpr auto* kSetConfigProfile = find_set_config_profile();
static_assert(kSetConfigProfile != nullptr, "Pinned Android SDK setConfig declaration must be unique");
inline constexpr const auto& kSetConfig = *kSetConfigProfile;
static_assert(std::string_view(kSetConfig.name_space) == "GreeGameLib" &&
    std::string_view(kSetConfig.klass) == "PaymentImplAndroid" &&
    std::string_view(kSetConfig.method) == "setConfig" && kSetConfig.parameters == 2 &&
    kSetConfig.flags == 0xc6u && kSetConfig.implementation_flags == 0 &&
    kSetConfig.entry_rva == 0x8ba90b4,
    "Pinned setConfig instance/String/String/Void ABI must not select adjacent getConfig");

struct NullableInt32Observation {
    bool valid;
    bool present;
    std::int32_t value;
};

inline NullableInt32Observation observe_nullable_int32(std::uint64_t word) noexcept {
    const auto flag = static_cast<unsigned char>(word);
    if (flag > 1) return {false, false, 0};
    if (flag == 0) return {true, false, 0};
    // Padding is opaque and is not required to be zero. Forward the original
    // word unchanged; observe only HasValue and the signed upper int32.
    const auto raw = static_cast<std::uint32_t>(word >> 32);
    const auto value = (raw & 0x80000000u) == 0
        ? static_cast<std::int32_t>(raw)
        : static_cast<std::int32_t>(static_cast<std::int64_t>(raw) - 0x100000000ll);
    return {true, true, value};
}
} // namespace seraph::prologue_diagnostic

#endif
