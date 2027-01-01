#include "clone_bundle_cache.h"
#include "sha256_stream.h"

#include <cerrno>
#include <array>
#include <cstring>
#include <fcntl.h>
#include <unistd.h>

#ifdef SERAPH_BUNDLE_CACHE_PROFILE_FILE
#include SERAPH_BUNDLE_CACHE_PROFILE_FILE
#else
namespace seraph::bundle_cache_profile {
inline constexpr const bundle_cache::Entry* kEntries = nullptr;
inline constexpr std::size_t kEntryCount = 0;
}
#endif

namespace seraph::bundle_cache {
namespace {
struct Fd {
    int value = -1;
    ~Fd() { if (value >= 0) close(value); }
};
bool valid_entry(const Entry& entry) noexcept {
    return entry.version && entry.cache_key && entry.observed_sha256 &&
        hex(entry.version, 32) && hex(entry.cache_key, 32) && hex(entry.observed_sha256, 64) &&
        (entry.storage == Storage::UnityCache || entry.storage == Storage::Supplemental) &&
        entry.observed_bytes >= 8 && entry.observed_bytes <= 512 * 1024 * 1024;
}
bool is_cancelled(const std::atomic<bool>* cancelled) noexcept {
    return cancelled && cancelled->load(std::memory_order_acquire);
}
}
bool same_identity(const struct stat& a, const struct stat& b) noexcept {
    return a.st_dev == b.st_dev && a.st_ino == b.st_ino && a.st_size == b.st_size &&
        a.st_uid == b.st_uid && a.st_gid == b.st_gid && a.st_mode == b.st_mode && a.st_nlink == b.st_nlink &&
        a.st_mtim.tv_sec == b.st_mtim.tv_sec && a.st_mtim.tv_nsec == b.st_mtim.tv_nsec &&
        a.st_ctim.tv_sec == b.st_ctim.tv_sec && a.st_ctim.tv_nsec == b.st_ctim.tv_nsec;
}
Result verify_file(int root_fd, const Entry& entry, uid_t owner,
    const std::atomic<bool>* cancelled, std::string_view resource) {
    Result result;
    if (!valid_entry(entry) || (entry.storage == Storage::Supplemental && !seraph::resource_version::valid(resource))) return result;
    result.error = Error::Cancelled;
    if (is_cancelled(cancelled)) return result;
    result.error = Error::Root;
    struct stat root{};
    if (fstat(root_fd, &root) != 0 || !S_ISDIR(root.st_mode) || root.st_uid != owner) return result;
    Fd directory;
    int parent = root_fd;
    const std::string resource_label(resource);
    const auto components = entry.storage == Storage::UnityCache
        ? std::array<const char*, 4>{"UnityCache", "Shared", entry.cache_key, entry.version}
        : std::array<const char*, 4>{"SeraphResources", "Android", resource_label.c_str(), nullptr};
    for (const auto* component : components) {
        if (component == nullptr) continue;
        const int next = openat(parent, component, O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
        struct stat metadata{};
        if (next < 0) { result.error = Error::Directory; return result; }
        const bool valid = fstat(next, &metadata) == 0 && S_ISDIR(metadata.st_mode) && metadata.st_uid == owner;
        if (!valid) { close(next); result.error = Error::Owner; return result; }
        if (directory.value >= 0) close(directory.value);
        directory.value = next; parent = next;
    }
    Fd file;
    const std::string file_name = entry.storage == Storage::UnityCache
        ? "__data" : std::string(entry.version) + ".bundle";
    file.value = openat(parent, file_name.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    result.error = Error::File;
    if (file.value < 0) return result;
    struct stat before{}, after{}, named{};
    result.error = Error::Metadata;
    if (fstat(file.value, &before) != 0 || !S_ISREG(before.st_mode) || before.st_nlink != 1 ||
        before.st_size < 0 || static_cast<std::uint64_t>(before.st_size) != entry.observed_bytes) return result;
    result.error = Error::Owner;
    if (before.st_uid != owner) return result;
    {
        // Some Android filesystems can give rapid same-size writes identical
        // mtime/ctime values. Metadata is an IO-race check, never a hash cache.
        Sha256 digest;
        unsigned char buffer[32768];
        result.error = Error::Read;
        while (result.bytes_read < entry.observed_bytes) {
            if (is_cancelled(cancelled)) { result.error = Error::Cancelled; return result; }
            const auto count = read(file.value, buffer, sizeof(buffer));
            if (count < 0 && errno == EINTR) continue;
            if (count <= 0 || static_cast<std::uint64_t>(count) > entry.observed_bytes - result.bytes_read) return result;
            digest.update(buffer, static_cast<std::size_t>(count));
            result.bytes_read += static_cast<std::uint64_t>(count);
        }
        unsigned char extra;
        if (read(file.value, &extra, 1) != 0) return result;
        result.full_hash_read = true;
        result.error = Error::Hash;
        if (digest.finish() != entry.observed_sha256) return result;
    }
    result.error = Error::Changed;
    if (fstat(file.value, &after) != 0 || fstatat(parent, file_name.c_str(), &named, AT_SYMLINK_NOFOLLOW) != 0 ||
        !same_identity(before, after) || !same_identity(before, named)) return result;
    if (is_cancelled(cancelled)) { result.error = Error::Cancelled; return result; }
    const int file_closed = close(file.value);
    file.value = -1;
    const int directory_closed = close(directory.value);
    directory.value = -1;
    if (file_closed != 0 || directory_closed != 0) { result.error = Error::Read; return result; }
    result.identity = before;
    result.error = Error::None;
    return result;
}
const Entry* find_entry(std::string_view url) noexcept {
    const auto version = request_version(url);
    if (version.empty()) return nullptr;
    std::size_t low = 0, high = bundle_cache_profile::kEntryCount;
    while (low < high) {
        const auto middle = low + (high - low) / 2;
        const auto& entry = bundle_cache_profile::kEntries[middle];
        const auto compare = version.compare(entry.version);
        if (compare == 0) return &entry;
        if (compare < 0) high = middle;
        else low = middle + 1;
    }
    return nullptr;
}
std::size_t profile_size() noexcept { return bundle_cache_profile::kEntryCount; }
} // namespace seraph::bundle_cache
