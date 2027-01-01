#pragma once
#ifdef SERAPH_START_DIAGNOSTIC_PROFILE_HEADER
#include SERAPH_START_DIAGNOSTIC_PROFILE_HEADER
#else

#include "native_entries_profile.h"
#include <cstdint>
#include <string_view>

// Read-only return observers for the pinned 6.13.0 / 4696 Android build.
// GGLSequences is an independent diagnostic module, not a Windows RVA.
namespace seraph::start_diagnostic {
constexpr const entry_probe::MethodProfile* find_verify_profile() noexcept {
    const entry_probe::MethodProfile* found = nullptr;
    for (const auto& profile : entry_probe::kEntryMethods) {
        if (profile.module != 3 || profile.token != 0x6000021u) continue;
        if (found != nullptr) return nullptr;
        found = &profile;
    }
    return found;
}
inline constexpr auto* kVerifyProfile = find_verify_profile();
static_assert(kVerifyProfile != nullptr, "Pinned Verify declaration must be unique");
inline constexpr const auto& kVerify = *kVerifyProfile;
static_assert(std::string_view(kVerify.method) == "Verify" && kVerify.parameters == 2 &&
    kVerify.flags == 0x1e6u && kVerify.implementation_flags == 0 &&
    kVerify.entry_rva == 0x7212820, "Preserve the instance/Dictionary/Byte[]/Boolean Verify ABI");

inline constexpr entry_probe::ModuleProfile kSequenceModule{
    "GGLSequences.dll", 0x8c5a810, 0x1befe5e, 0x93ae040, 151u};
inline constexpr entry_probe::MethodProfile kGetState{
    8, "GGLSequences", "Prologue", nullptr, "get_State", "prologue_state_return",
    0x6000046u, 0u, 0x886u, 0u, 0x71f05cc,
    {{0xfe,0x0f,0x1e,0xf8,0xf4,0x4f,0x01,0xa9,0x14,0x35,0x01,0xb0,0xf3,0x03,0x00,0xaa}}, false};

// Selected ID enum defaults were decoded as metadata-v31 compressed int32s.
// Only these fixed public names and the original scalar return are recorded.
inline const char* state_name(std::int32_t value) noexcept {
    constexpr const char* names[]{
        "None", "Start", "TryAgreement", "RetryAgreement", "CheckMaintenance0",
        "Restart", "GGLInitialize", "GGLAutoMigration", "GGLTryPlayGamesManualMigration",
        "GGLCheckDeviceChange", "GGLTryMigrateDevice", "GGLUpdateUserToken", "WaitTapToStart",
        "TryAgreementAfterTap", "RetryAgreementAfterTap", "GGLAuthorize", "GGLRetryAuthorize",
        "GGLQueryXUID", "GGLTryResetAuthorization", "GGLResetAuthorization",
        "GGLUpdateKeywordList", "CheckMaintenance1", "ShowMaintenance", "Error", "End"
    };
    return value >= 0 && value < 25 ? names[value] : "invalid";
}
} // namespace seraph::start_diagnostic

#endif
