#pragma once

#include <atomic>
#include <cstddef>
#include <cstdint>
#include <string>
#include <string_view>
#include <sys/stat.h>
#include <sys/types.h>
#include "client_build_profile.h"
#include "resource_version.h"

namespace seraph::bundle_cache {

enum class Storage { UnityCache, Supplemental };
struct Entry {
    const char* version;
    const char* cache_key;
    std::uint64_t observed_bytes;
    const char* observed_sha256;
    Storage storage = Storage::UnityCache;
};
enum class Error { None, Profile, Root, Directory, File, Owner, Metadata, Read, Hash, Changed, Cancelled };
struct Result {
    Error error = Error::Profile;
    struct stat identity{};
    std::uint64_t bytes_read = 0;
    bool full_hash_read = false;
};
inline constexpr std::string_view kBundleOrigin = "https://heaven-burns-red-assets.akamaized.net/prod/assets/";
inline const std::string kBundlePrefix = std::string(kBundleOrigin) + client_build::kBuiltinResourceVersion + "/Android/";
inline std::string_view request_resource_version(std::string_view input) noexcept {
    if (input.substr(0, kBundleOrigin.size()) != kBundleOrigin) return {};
    const auto remainder = input.substr(kBundleOrigin.size());
    const auto slash = remainder.find('/');
    if (slash == std::string_view::npos || remainder.substr(slash, 9) != "/Android/" ||
        !seraph::resource_version::valid(remainder.substr(0, slash))) return {};
    return remainder.substr(0, slash);
}
inline bool hex(std::string_view value, std::size_t count) noexcept {
    if (value.size() != count) return false;
    for (char c : value) if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
    return true;
}
inline std::string_view request_version(std::string_view input) noexcept {
    const auto resource = request_resource_version(input); if (resource.empty()) return {};
    auto remainder = input.substr(kBundleOrigin.size() + resource.size() + 9);
    if (remainder.size() < 39 || !hex(remainder.substr(0, 32), 32) || remainder.substr(32, 7) != ".bundle") return {};
    const auto suffix = remainder.substr(39);
    if (!suffix.empty() && suffix.front() != '?' && suffix.front() != '#') return {};
    for (unsigned char c : suffix) if (c < 32 || c == 127) return {};
    return remainder.substr(0, 32);
}
inline std::string relative_path(const Entry& entry, std::string_view resource = client_build::kBuiltinResourceVersion) {
    if (entry.storage == Storage::UnityCache)
        return std::string("UnityCache/Shared/") + entry.cache_key + "/" + entry.version + "/__data";
    if (entry.storage == Storage::Supplemental && seraph::resource_version::valid(resource))
        return std::string("SeraphResources/Android/") + std::string(resource) + "/" + entry.version + ".bundle";
    return {};
}
bool same_identity(const struct stat& a, const struct stat& b) noexcept;
// Caller supplies a verified clone root FD. Every read hashes all bytes:
// equal metadata does not prove unchanged contents on coarse timestamp clocks.
// No path creation, index replacement, account IO or source-app IO is supported.
Result verify_file(int root_fd, const Entry& entry, uid_t owner,
    const std::atomic<bool>* cancelled, std::string_view resource = client_build::kBuiltinResourceVersion);
const Entry* find_entry(std::string_view url) noexcept;
std::size_t profile_size() noexcept;

} // namespace seraph::bundle_cache
