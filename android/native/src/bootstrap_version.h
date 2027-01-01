#pragma once

#ifndef SERAPH_BOOTSTRAP_VERSION
#error "The bootstrap version must be provided by the CMake project."
#endif

namespace seraph {
inline constexpr const char* kBootstrapVersion = SERAPH_BOOTSTRAP_VERSION;
}
