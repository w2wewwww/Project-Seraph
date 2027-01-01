#pragma once

#include "api_redirect_url.h"
#include <cstddef>
#include <cstdint>
#include <string_view>

// Diagnostics only. This parser never decides whether to forward or rewrite.
// It keeps fixed labels and fingerprints, excluding query/fragment contents.
namespace seraph::api_observation {
enum class Scheme : std::uint32_t { Other, Http, Https, File, JarFile };
enum class Origin : std::uint32_t {
    Other, OfficialGlobal, OfficialAp, OfficialKr, AssetsGlobal, AssetsAp,
    AssetsKr, LocalApi, File, JarFile, OtherHttp, MalformedAuthority
};
enum class Kind : std::uint32_t {
    Other, CatalogHash, CatalogBinary, CatalogJson, Bundle, Json, Binary, Hash
};
enum Flag : std::uint32_t { QueryPresent = 1, FragmentPresent = 2, AuthorityRejected = 4 };
struct Record {
    std::uint64_t authority_fingerprint = 0;
    std::uint64_t path_fingerprint = 0;
    std::uint32_t scheme = 0, origin = 0, kind = 0, flags = 0;
    std::uint32_t setter_observations = 0, getter_observations = 0;
};
static_assert(sizeof(Record) == 40 && offsetof(Record, setter_observations) == 32 &&
    offsetof(Record, getter_observations) == 36, "fixed diagnostic record layout");
inline constexpr std::size_t kCapacity = 128;
inline constexpr std::string_view kAssetOrigins[]{
    "https://heaven-burns-red-assets.akamaized.net",
    "https://heaven-burns-red-assets-ap.akamaized.net",
    "https://heaven-burns-red-assets-kr.akamaized.net"
};
inline std::uint64_t fingerprint(std::string_view value) noexcept {
    std::uint64_t result = UINT64_C(14695981039346656037);
    for (const unsigned char byte : value) { result ^= byte; result *= UINT64_C(1099511628211); }
    return result;
}
inline bool ends_with(std::string_view value, std::string_view suffix) noexcept {
    return value.size() >= suffix.size() && value.substr(value.size() - suffix.size()) == suffix;
}
inline Kind path_kind(std::string_view path) noexcept {
    const bool catalog = path.find("catalog") != std::string_view::npos;
    if (ends_with(path, ".hash")) return catalog ? Kind::CatalogHash : Kind::Hash;
    if (ends_with(path, ".bin")) return catalog ? Kind::CatalogBinary : Kind::Binary;
    if (ends_with(path, ".json")) return catalog ? Kind::CatalogJson : Kind::Json;
    if (ends_with(path, ".bundle")) return Kind::Bundle;
    return Kind::Other;
}
inline bool public_authority_syntax(std::string_view value) noexcept {
    if (value.empty() || value.size() > 255) return false;
    for (const unsigned char byte : value) {
        if ((byte >= 'a' && byte <= 'z') || (byte >= 'A' && byte <= 'Z') ||
            (byte >= '0' && byte <= '9') || byte == '-' || byte == '.' ||
            byte == ':' || byte == '[' || byte == ']') continue;
        return false;
    }
    return true;
}
inline Record inspect(std::string_view input) noexcept {
    Record result;
    if (input.find('?') != std::string_view::npos) result.flags |= QueryPresent;
    if (input.find('#') != std::string_view::npos) result.flags |= FragmentPresent;
    if (input.size() > 16384) return result;
    Scheme scheme = Scheme::Other;
    Origin origin = Origin::Other;
    std::string_view suffix;
    if (input.substr(0, 7) == "http://" || input.substr(0, 8) == "https://") {
        const auto prefix_length = input.substr(0, 7) == "http://" ? 7u : 8u;
        scheme = prefix_length == 7 ? Scheme::Http : Scheme::Https;
        const auto authority_end = input.find_first_of("/?#", prefix_length);
        const auto end = authority_end == std::string_view::npos ? input.size() : authority_end;
        const auto authority = input.substr(prefix_length, end - prefix_length);
        if (!public_authority_syntax(authority)) {
            result.scheme = static_cast<std::uint32_t>(scheme);
            result.origin = static_cast<std::uint32_t>(Origin::MalformedAuthority);
            result.flags |= AuthorityRejected;
            return result;
        }
        result.authority_fingerprint = fingerprint(authority);
        origin = Origin::OtherHttp;
        const auto origin_text = input.substr(0, end);
        for (std::size_t i = 0; i < api_redirect::kOfficialOrigins.size(); ++i)
            if (origin_text == api_redirect::kOfficialOrigins[i])
                origin = static_cast<Origin>(static_cast<unsigned>(Origin::OfficialGlobal) + i);
        for (std::size_t i = 0; i < 3; ++i)
            if (origin_text == kAssetOrigins[i])
                origin = static_cast<Origin>(static_cast<unsigned>(Origin::AssetsGlobal) + i);
        if (origin_text == api_redirect::kGameApiOrigin) origin = Origin::LocalApi;
        suffix = input.substr(end);
    } else if (input.substr(0, 11) == "jar:file://") {
        scheme = Scheme::JarFile; origin = Origin::JarFile; suffix = input.substr(11);
    } else if (input.substr(0, 7) == "file://") {
        scheme = Scheme::File; origin = Origin::File; suffix = input.substr(7);
    }
    result.scheme = static_cast<std::uint32_t>(scheme);
    result.origin = static_cast<std::uint32_t>(origin);
    if (scheme != Scheme::Other) {
        auto path = suffix.substr(0, suffix.find_first_of("?#"));
        if (path.empty()) path = "/";
        result.path_fingerprint = fingerprint(path);
        result.kind = static_cast<std::uint32_t>(path_kind(path));
    }
    return result;
}
inline bool same(const Record& a, const Record& b) noexcept {
    return a.authority_fingerprint == b.authority_fingerprint &&
        a.path_fingerprint == b.path_fingerprint && a.scheme == b.scheme &&
        a.origin == b.origin && a.kind == b.kind && a.flags == b.flags;
}
inline const char* scheme_name(std::uint32_t value) noexcept {
    constexpr const char* names[]{"other", "http", "https", "file", "jar_file"};
    return value < 5 ? names[value] : "invalid";
}
inline const char* origin_name(std::uint32_t value) noexcept {
    constexpr const char* names[]{"other", "official_global", "official_ap", "official_kr",
        "assets_global", "assets_ap", "assets_kr", "local_api", "file", "jar_file",
        "other_http", "malformed_authority"};
    return value < 12 ? names[value] : "invalid";
}
inline const char* kind_name(std::uint32_t value) noexcept {
    constexpr const char* names[]{"other", "catalog_hash", "catalog_binary", "catalog_json",
        "bundle", "json", "binary", "hash"};
    return value < 8 ? names[value] : "invalid";
}
} // namespace seraph::api_observation
