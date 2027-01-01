#pragma once

#include <string>
#include <string_view>
#include <cstdint>
#include "client_build_profile.h"
#include "resource_version.h"

namespace seraph::catalog_resource {

enum class Kind { None, Hash, Binary };
inline constexpr std::string_view kHashMember = "assets/assetpack/aa/catalog.hash";
inline constexpr std::string_view kBinaryMember = "assets/assetpack/aa/catalog.bin";
inline constexpr std::string_view kHashUrl = client_build::kBuiltinCatalogHashUrl;
inline constexpr std::string_view kBinaryUrl = client_build::kBuiltinCatalogBinaryUrl;
inline constexpr std::string_view kOrigin = "https://heaven-burns-red-assets.akamaized.net/prod/assets/";
inline constexpr std::string_view kJarPrefix = "jar:file://";

// PackageManager can install system:system directories with mode 0775.
// A writable group is trusted only when it is controlled by root/system;
// application-owned or world-writable directories never supply APK catalogs.
inline bool trusted_directory_metadata(std::uint32_t owner, std::uint32_t group,
    std::uint32_t mode) noexcept {
    return (owner == 0 || owner == 1000) && (mode & 0002U) == 0 &&
        ((mode & 0020U) == 0 || group == 0 || group == 1000);
}

inline std::string_view member(Kind kind) noexcept {
    return kind == Kind::Hash ? kHashMember : kind == Kind::Binary ? kBinaryMember : std::string_view{};
}

struct Request { Kind kind = Kind::None; std::size_t path_bytes = 0; };
inline Request request(std::string_view input) noexcept {
    if (input.substr(0, kOrigin.size()) != kOrigin) return {};
    const auto remainder = input.substr(kOrigin.size());
    const auto slash = remainder.find('/');
    constexpr std::string_view platform = "/Android/catalog_";
    if (slash == std::string_view::npos || !resource_version::valid(remainder.substr(0, slash)) ||
        remainder.substr(slash, platform.size()) != platform) return {};
    const auto catalog = remainder.substr(slash + platform.size());
    if (catalog.size() < 44 || !resource_version::catalog_id(catalog.substr(0, 40))) return {};
    const auto tail = catalog.substr(40);
    const auto kind = tail.substr(0, 5) == ".hash" ? Kind::Hash : tail.substr(0, 4) == ".bin" ? Kind::Binary : Kind::None;
    if (kind == Kind::None) return {};
    const auto extension = kind == Kind::Hash ? 5U : 4U;
    const auto suffix = tail.substr(extension);
    if (!suffix.empty() && suffix.front() != '?' && suffix.front() != '#') return {};
    for (unsigned char value : suffix) if (value < 32 || value == 127) return {};
    return {kind, kOrigin.size() + slash + platform.size() + 40 + extension};
}
inline Kind request_kind(std::string_view input) noexcept { return request(input).kind; }

inline bool rewrite_cdn(std::string_view input, std::string_view version,
    std::string_view catalog, std::string& output) {
    if (!resource_version::selection(version, catalog)) return false;
    const auto parsed = request(input); const auto kind = parsed.kind;
    if (kind == Kind::None) return false;
    const auto suffix = input.substr(parsed.path_bytes);
    std::string candidate = "https://heaven-burns-red-assets.akamaized.net/prod/assets/";
    candidate.append(version).append("/Android/catalog_").append(catalog);
    candidate.append(kind == Kind::Hash ? ".hash" : ".bin").append(suffix);
    output = std::move(candidate);
    return true;
}

// Only the installed-file gate calls this with a full-hash-verified origin.
// Encoding cannot turn a query, fragment or ZIP delimiter into a destination.
inline bool apk_uri(std::string_view origin, Kind kind, std::string& output) {
    const auto fixed_member = member(kind);
    const auto marker = origin.find("!/");
    if (fixed_member.empty() || marker == std::string_view::npos ||
        origin.find("!/", marker + 2) != std::string_view::npos ||
        origin.substr(marker + 2) != fixed_member) return false;
    const auto apk = origin.substr(0, marker);
    if (apk.size() > 4000 || apk.substr(0, 10) != "/data/app/" || apk.size() <= 14 ||
        apk.substr(apk.size() - 4) != ".apk") return false;
    std::size_t start = 1;
    while (start < apk.size()) {
        const auto end = apk.find('/', start);
        const auto segment = apk.substr(start, end == std::string_view::npos ? end : end - start);
        if (segment.empty() || segment == "." || segment == "..") return false;
        if (end == std::string_view::npos) break;
        start = end + 1;
    }
    // '=' is legal in a URI path and occurs in Android installation tokens.
    // Unity's Android archive reader uses it literally when opening the APK.
    std::string candidate(kJarPrefix);
    constexpr char hex[] = "0123456789ABCDEF";
    for (unsigned char value : apk) {
        if (value < 32 || value == 127) return false;
        if ((value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z') ||
            (value >= '0' && value <= '9') || value == '/' || value == '-' ||
            value == '.' || value == '_' || value == '~' || value == '=') candidate.push_back(static_cast<char>(value));
        else {
            candidate.push_back('%');
            candidate.push_back(hex[value >> 4]);
            candidate.push_back(hex[value & 15]);
        }
    }
    candidate.append("!/");
    candidate.append(fixed_member);
    if (candidate.size() > 4096) return false;
    output = std::move(candidate);
    return true;
}

inline bool valid_apk_uri(std::string_view uri, Kind kind) {
    if (uri.substr(0, kJarPrefix.size()) != kJarPrefix) return false;
    const auto origin = uri.substr(kJarPrefix.size());
    const auto marker = origin.find("!/");
    if (marker == std::string_view::npos || origin.size() > 12000) return false;
    std::string decoded;
    const auto hex_value = [](unsigned char value) {
        return value >= '0' && value <= '9' ? value - '0' :
            value >= 'A' && value <= 'F' ? value - 'A' + 10 : -1;
    };
    for (std::size_t i = 0; i < marker; ++i) {
        if (origin[i] != '%') decoded.push_back(origin[i]);
        else {
            if (i + 2 >= marker) return false;
            const int high = hex_value(origin[i + 1]), low = hex_value(origin[i + 2]);
            if (high < 0 || low < 0) return false;
            decoded.push_back(static_cast<char>((high << 4) | low));
            i += 2;
        }
    }
    decoded.append(origin.substr(marker));
    std::string canonical;
    return apk_uri(decoded, kind, canonical) && canonical == uri;
}

// The caller supplies the directory of its verified, currently mapped IL2CPP
// APK. An arbitrary jar/file path is never a resource-update source.
inline bool installed_apk_root(std::string_view module, std::string& root) {
    constexpr std::string_view library = ".apk!/lib/arm64-v8a/libil2cpp.so";
    if (module.size() <= library.size() || module.substr(module.size()-library.size()) != library) return false;
    const auto marker = module.find("!/"), slash = module.rfind('/', marker);
    if (marker == std::string_view::npos || slash == std::string_view::npos) return false;
    const auto candidate = module.substr(0, slash);
    const auto package_start = candidate.rfind('/');
    constexpr std::string_view package = "com.heavenburnsred.seraph-";
    if (package_start == std::string_view::npos || candidate.substr(package_start+1,package.size()) != package ||
        candidate.size() <= package_start+1+package.size()) return false;
    std::string uri;
    if (!apk_uri(std::string(module.substr(0,marker))+"!/"+std::string(kHashMember),Kind::Hash,uri)) return false;
    root.assign(candidate);return true;
}
inline Request installed_request(std::string_view input, std::string_view root, std::string* apk_path=nullptr) {
    if (root.empty() || input.substr(0,kJarPrefix.size()) != kJarPrefix || input.size()>16384) return {};
    const auto end=input.find_first_of("?#");const auto bare=input.substr(0,end);
    Kind kind=Kind::None;
    for (const auto candidate:{Kind::Hash,Kind::Binary}) {
        const auto tail=member(candidate);
        if (bare.size()>tail.size()+2 && bare.substr(bare.size()-tail.size())==tail &&
            bare.substr(bare.size()-tail.size()-2,2)=="!/") kind=candidate;
    }
    if (kind==Kind::None || !valid_apk_uri(bare,kind)) return {};
    std::string probe;
    if (!apk_uri(std::string(root)+"/base.apk!/"+std::string(kHashMember),Kind::Hash,probe)) return {};
    const auto prefix=std::string_view(probe).substr(0,probe.find("base.apk!/"));
    const auto marker=bare.find("!/" );
    if (marker==std::string_view::npos || bare.substr(0,prefix.size())!=prefix || marker<=prefix.size()) return {};
    const auto name=bare.substr(prefix.size(),marker-prefix.size());
    if (name!="base.apk" && (name.substr(0,6)!="split_" || name.size()<=10 || name.substr(name.size()-4)!=".apk")) return {};
    if (name.find("..")!=std::string_view::npos) return {};
    for (const auto c:name) if (!((c>='a'&&c<='z')||(c>='A'&&c<='Z')||(c>='0'&&c<='9')||c=='_'||c=='-'||c=='.')) return {};
    const auto suffix=input.substr(bare.size());
    for (const unsigned char c:suffix) if (c<32 || c==127) return {};
    if (apk_path!=nullptr) *apk_path=std::string(root)+"/"+std::string(name);
    return {kind,bare.size()};
}
inline bool rewrite_installed_cdn(std::string_view input, std::string_view root,
    std::string_view version, std::string_view catalog, std::string& output) {
    if (!resource_version::selection(version,catalog)) return false;
    const auto parsed=installed_request(input,root);
    if (parsed.kind==Kind::None) return false;
    std::string candidate(kOrigin);
    candidate.append(version).append("/Android/catalog_").append(catalog)
        .append(parsed.kind==Kind::Hash?".hash":".bin").append(input.substr(parsed.path_bytes));
    output=std::move(candidate);return true;
}

inline bool rewrite(std::string_view input, std::string_view hash_uri,
    std::string_view binary_uri, std::string& output) {
    const auto kind = request_kind(input);
    if (kind == Kind::None) return false;
    const auto destination = kind == Kind::Hash ? hash_uri : binary_uri;
    if (!valid_apk_uri(destination, kind)) return false;
    // The caller verified the immutable installed member independently of release labels.
    // Remote cache-busting query/fragment values never enter the APK URI.
    output.assign(destination);
    return true;
}

} // namespace seraph::catalog_resource
