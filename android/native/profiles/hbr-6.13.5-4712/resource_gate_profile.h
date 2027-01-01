#pragma once

#include <array>
#include <cstdint>
#include "catalog_resource_url.h"

// Fixed current installed inputs; profile.json cannot replace these constants.
namespace seraph::resource_profile {
inline constexpr const char* kPackage = "com.heavenburnsred.seraph";
inline constexpr const char* kVersion = "6.13.5";
inline constexpr std::int64_t kVersionCode = 4712;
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
     "ceb7801f4437e8aedc8a490b364bb1ae91d5e5d4a0c10f6a9339d62aa60a125e", true, "3986f6be6d750cd450e923b8a143d9ecaa347e36"},
    {"libcri_ware_unity.so", "lib/arm64-v8a/libcri_ware_unity.so", 2522632,
     "f35c9684478c9f4773e0ed7ff8e40bba241e06de010b387a30caf67472666c57", true, "277d14d5c9ddcebb4618a556c0b92bd76cf42687"},
    {"libil2cpp.so", "lib/arm64-v8a/libil2cpp.so", 161915848,
     "de1bfd6f51d8e699e2ed5f3bf6a41a1aa32d994219a184f19036a2a26ac4d620", true, "2e139ad5c76530ae02fa9a1e829ad3ee6d8baa98"},
    {"global-metadata.dat", "assets/bin/Data/Managed/Metadata/global-metadata.dat", 32239696,
     "f49575acacd50d6c557f28212524ea108250aebcbfd87b827257fd0c7eb07a3b", false, nullptr},
    {"catalog.hash", catalog_resource::kHashMember.data(), 32,
     "d3c11db07ddf209aa8974a56c50e16e83f5a1d1432cac39995c1d8376cf01f8c", true, nullptr},
    {"catalog.bin", catalog_resource::kBinaryMember.data(), 22181903,
     "2a00d72d8e2d49738f478814f6aa16b5ad0aa364a83c7f2db882b1483aa30766", true, nullptr}
}};
} // namespace seraph::resource_profile
