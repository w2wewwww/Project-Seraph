#pragma once
#ifdef SERAPH_API_REDIRECT_PROFILE_HEADER
#include SERAPH_API_REDIRECT_PROFILE_HEADER
#else

#include "native_entries_profile.h"

namespace seraph::api_redirect_profile {
// Every entry is tied to the 6.13.0 / 4696 IL2CPP build fingerprint and the
// declaration/slot/entry profile in native_entries_profile.h. These are the
// only managed methods the local game-API redirect may replace.
inline constexpr const auto& kServerPublicKey = entry_probe::kEntryMethods[0];
inline constexpr const auto& kPrepareHeaders = entry_probe::kEntryMethods[9];
inline constexpr const auto& kGetUrl = entry_probe::kEntryMethods[10];
inline constexpr const auto& kInternalSetUrl = entry_probe::kEntryMethods[12];
inline constexpr const auto& kSendWebRequest = entry_probe::kEntryMethods[13];

// Declaration-only type reference. No hook or native call is installed here.
// Resolving this pinned request parameter avoids relying exclusively on the
// Unity image's early class-name cache; ownership/type checks still apply.
inline constexpr entry_probe::MethodProfile kUnityTypeReference{
    0, "Lily", "Prologue", nullptr, "WebRequestOverride", "unity_type_reference",
    0x60083edu, 1u, 0xc6u, 0u, 0, {}, false};

inline constexpr std::array<const entry_probe::MethodProfile*, 5> kMethods{{
    &kServerPublicKey, &kPrepareHeaders, &kGetUrl, &kInternalSetUrl, &kSendWebRequest,
}};
} // namespace seraph::api_redirect_profile

#endif
