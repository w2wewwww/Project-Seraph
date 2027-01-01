#pragma once
#ifdef SERAPH_RESOURCE_GATE_PROFILE_HEADER
#include SERAPH_RESOURCE_GATE_PROFILE_HEADER
#else

#include <array>
#include <cstdint>
#include "catalog_resource_url.h"

// Fixed current installed inputs; profile.json cannot replace these constants.
namespace seraph::resource_profile {
inline constexpr const char* kPackage = "com.heavenburnsred.seraph";
inline constexpr const char* kVersion = "6.13.0";
inline constexpr std::int64_t kVersionCode = 4696;
inline constexpr const char* kSigner = "da8866de249c47be7d135516a6a33af42cca33f3dcf69829884bf76ceade669f";
inline constexpr const char* kSocket = "@seraph.resources.v1";
struct Input {
    const char* label;
    const char* member;
    std::uint64_t bytes;
    const char* sha256;
    bool stored;
    const char* build_id;
};
inline constexpr std::size_t kCatalogHashInput = 4;
inline constexpr std::size_t kCatalogBinaryInput = 5;
inline constexpr std::array<Input, 6> kInputs{{
    {"libunity.so", "lib/arm64-v8a/libunity.so", 26936792,
     "ceb7801f4437e8aedc8a490b364bb1ae91d5e5d4a0c10f6a9339d62aa60a125e", true,
     "3986f6be6d750cd450e923b8a143d9ecaa347e36"},
    {"libcri_ware_unity.so", "lib/arm64-v8a/libcri_ware_unity.so", 2522632,
     "f35c9684478c9f4773e0ed7ff8e40bba241e06de010b387a30caf67472666c57", true,
     "277d14d5c9ddcebb4618a556c0b92bd76cf42687"},
    {"libil2cpp.so", "lib/arm64-v8a/libil2cpp.so", 159860992,
     "14d89ac076291a0457ad1ba1b622bc7e884070137db4b8bf37b99349f9d2e950", true,
     "4618a298c531e54fcff819fbf369619749e3b3c5"},
    {"global-metadata.dat", "assets/bin/Data/Managed/Metadata/global-metadata.dat", 32033440,
     "f7e4d9b58112d6d37db9cde11535ca0f6478d11d4ee5e95af94b3a5e0658804c", false, nullptr},
    {"catalog.hash", catalog_resource::kHashMember.data(), 32,
     "ac1080594b6b7afe732f51edf30f2e4c26c34effd238e015b06082528948272c", true, nullptr},
    {"catalog.bin", catalog_resource::kBinaryMember.data(), 22181802,
     "b02300143e9d9d18bc2661e838edafdd30f646ee0b96f54c33ac3ba5231269d7", true, nullptr}
}};
} // namespace seraph::resource_profile

#endif
