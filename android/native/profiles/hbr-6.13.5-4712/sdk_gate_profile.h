#pragma once

#include "entry_probe_memory.h"
#include "sdk_local_profile.h"

namespace seraph::sdk_profile {
inline constexpr entry_probe::ModuleProfile kModule{
    "WFS.Gamelib.Payment.dll", 0x92c2b58, 0x1c0595e, 0x9a70ee8, 1081u};
inline constexpr entry_probe::MethodProfile kMethod{0, "GreeGameLib", "PaymentImplAndroid", nullptr, "initialize", "sdk_initialize", 0x60002a4u, 3u, 0xc6u, 0x0u, 0x8d75530, {{0xff,0x03,0x06,0xd1,0xfd,0x7b,0x12,0xa9,0xfc,0x6f,0x13,0xa9,0xfa,0x67,0x14,0xa9}}, false};
} // namespace seraph::sdk_profile
