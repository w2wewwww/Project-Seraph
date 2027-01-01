#pragma once

#include <array>
#include <string>
#include <string_view>
#include "client_build_profile.h"
#include "resource_version.h"

namespace seraph::api_redirect {

inline constexpr std::string_view kGameApiOrigin = "http://127.0.0.1:18443";
inline constexpr std::string_view kBootstrapOrigin = "http://127.0.0.1:18767";
// Public metadata v31 literal 27837 in the pinned 6.13.0 client. This is a
// separate fixed startup resource, not a wildcard for the asset CDN.
inline constexpr std::string_view kPublicMaintenanceUrl =
    "https://heaven-burns-red-assets.akamaized.net/prod/maintenance/seq2pxbps5tx9zrx9s59ewe7356izj6g6rnpj7t9";
inline constexpr std::string_view kLocalMaintenancePath = "/api/android/bootstrap/maintenance";
inline constexpr std::array<std::string_view, 3> kOfficialOrigins{{
    "https://api.heaven-burns-red.wfs.games",
    "https://api-ap.heaven-burns-red.wfs.games",
    "https://api-kr.heaven-burns-red.wfs.games",
}};
inline constexpr std::array<std::string_view, 3> kOfficialAssetOrigins{{
    "https://heaven-burns-red-assets.akamaized.net",
    "https://heaven-burns-red-assets-ap.akamaized.net",
    "https://heaven-burns-red-assets-kr.akamaized.net",
}};
inline constexpr std::string_view kResourceOnlineBlockUrl =
    "http://127.0.0.1:18767/api/android/bootstrap/network-blocked";

inline bool official_android_bundle_url(std::string_view input,
    std::string_view resource = {}) noexcept {
    if (!resource.empty() && !resource_version::valid(resource)) return false;
    std::string_view suffix;
    bool origin_match = false;
    for (const auto origin : kOfficialAssetOrigins) {
        if (input.size() < origin.size() || input.substr(0, origin.size()) != origin) continue;
        suffix = input.substr(origin.size());
        if (!suffix.empty() && suffix.front() == '/') origin_match = true;
        break;
    }
    constexpr std::string_view prefix = "/prod/assets/", platform = "/Android/";
    if (!origin_match || suffix.substr(0, prefix.size()) != prefix) return false;
    const auto remainder = suffix.substr(prefix.size());
    const auto slash = remainder.find('/');
    if (slash == std::string_view::npos) return false;
    const auto actual = remainder.substr(0, slash);
    if (!resource_version::valid(actual) || (!resource.empty() && actual != resource)) return false;
    const auto path_size = prefix.size() + actual.size() + platform.size();
    if (!origin_match || suffix.size() < path_size + 39 || suffix.substr(0, prefix.size()) != prefix ||
        suffix.substr(prefix.size() + actual.size(), platform.size()) != platform) return false;
    const auto version = suffix.substr(path_size, 32);
    for (const unsigned char value : version)
        if (!((value >= '0' && value <= '9') || (value >= 'a' && value <= 'f'))) return false;
    if (suffix.substr(path_size + 32, 7) != ".bundle") return false;
    const auto tail = suffix.substr(path_size + 39);
    if (!tail.empty() && tail.front() != '?' && tail.front() != '#') return false;
    for (const unsigned char value : tail)
        if (value < 32 || value == 127 || value == ' ') return false;
    return true;
}

inline bool rewrite_official_url(std::string_view input, std::string_view replacement_origin,
    std::string& output) {
    if (replacement_origin != kGameApiOrigin) return false;
    for (const auto official : kOfficialOrigins) {
        if (input.size() < official.size() || input.substr(0, official.size()) != official) continue;
        const auto remainder = input.substr(official.size());
        if (!remainder.empty() && remainder.front() != '/') return false;
        output.clear();
        output.reserve(replacement_origin.size() + remainder.size() + 1);
        output.append(replacement_origin);
        if (remainder.empty()) output.push_back('/');
        else output.append(remainder);
        return true;
    }
    return false;
}

inline bool rewrite_public_maintenance_url(std::string_view input,
    std::string_view replacement_origin, std::string& output) {
    if (replacement_origin != kBootstrapOrigin || input.size() < kPublicMaintenanceUrl.size() ||
        input.substr(0, kPublicMaintenanceUrl.size()) != kPublicMaintenanceUrl) return false;
    const auto suffix = input.substr(kPublicMaintenanceUrl.size());
    if (!suffix.empty() && suffix.front() != '?' && suffix.front() != '#') return false;
    output.assign(replacement_origin);
    output.append(kLocalMaintenancePath);
    output.append(suffix);
    return true;
}

} // namespace seraph::api_redirect
