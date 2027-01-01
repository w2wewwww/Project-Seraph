#pragma once

#include "entry_probe_memory.h"

// Declaration and ARM64 code from the pinned 6.13.5 / 4712 Android inputs.
// This static initializer is independent of PaymentImplAndroid.initialize.
namespace seraph::moderation_profile {
inline constexpr entry_probe::ModuleProfile kModule{
    "WFS.Gamelib.Moderation.dll", 0x92c29e0, 0x1c42724, 0x9a70d98, 34u};
inline constexpr entry_probe::MethodProfile kInitialize{9, "GreeGameLib.KeywordFilter", "Service", nullptr, "InitializeService", "moderation_initialize", 0x600000au, 3u, 0x96u, 0x0u, 0x8d4b7d8, {{0xff,0xc3,0x05,0xd1,0xfd,0x7b,0x11,0xa9,0xfc,0x6f,0x12,0xa9,0xfa,0x67,0x13,0xa9}}, false};
} // namespace seraph::moderation_profile
