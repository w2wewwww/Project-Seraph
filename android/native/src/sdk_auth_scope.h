#pragma once

#include "sha256_stream.h"
#include <array>
#include <string>

namespace seraph::sdk_auth {

// Storage namespace only. This hash never signs a request or includes a secret.
inline std::string scope(const std::string& instance, const std::string& origin,
    const std::string& consumer) {
    for (const auto* field : {&instance, &origin, &consumer}) {
        if (field->empty() || field->size() > 128) return {};
        for (const unsigned char byte : *field) if (byte < 32 || byte > 126) return {};
    }
    bundle_cache::Sha256 hash;
    constexpr char domain[] = "seraph-android-sdk-auth-scope-v1";
    hash.update(domain, sizeof(domain) - 1);
    for (const auto* field : {&instance, &origin, &consumer}) {
        const auto size = static_cast<std::uint32_t>(field->size());
        const std::array<unsigned char, 4> length{{
            static_cast<unsigned char>(size >> 24), static_cast<unsigned char>(size >> 16),
            static_cast<unsigned char>(size >> 8), static_cast<unsigned char>(size)}};
        hash.update(length.data(), length.size());
        hash.update(field->data(), field->size());
    }
    return hash.finish();
}

} // namespace seraph::sdk_auth
