#include "../src/clone_bundle_cache.h"
#include "../src/sha256_stream.h"

#include <algorithm>
#include <atomic>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <dirent.h>
#include <fcntl.h>
#include <string>
#include <unistd.h>

namespace {
unsigned checks = 0;
void require(bool value) {
    ++checks;
    if (!value) { std::printf("{\"passed\":false,\"failedAtCheck\":%u,\"scope\":\"clone bundle FD/URL boundary\"}\n", checks); std::exit(1); }
}
unsigned fd_count() {
    DIR* directory = opendir("/proc/self/fd"); require(directory != nullptr);
    unsigned count = 0;
    while (auto* item = readdir(directory)) if (item->d_name[0] != '.') ++count;
    require(closedir(directory) == 0); return count;
}
void vectors() {
    struct Vector { const char* data; const char* hash; };
    for (const auto& vector : {
            Vector{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
            Vector{"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
            Vector{"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq", "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"}}) {
        for (const auto chunk : {1u, 7u, 17u, 63u, 64u, 65u}) {
            seraph::bundle_cache::Sha256 digest;
            const auto bytes = std::strlen(vector.data);
            for (std::size_t start = 0; start < bytes; start += chunk)
                digest.update(vector.data + start, std::min(std::size_t(chunk), bytes - start));
            require(digest.finish() == vector.hash);
        }
    }
    const std::string million(1000000, 'a');
    seraph::bundle_cache::Sha256 digest;
    for (std::size_t start = 0; start < million.size(); start += 32768)
        digest.update(million.data() + start, std::min(std::size_t(32768), million.size() - start));
    require(digest.finish() == "cdc76e5c9914fb9281a1c7e284d73e67f1809a48a497200e046d39ccc7112cd0");
}
void file_boundaries() {
    using namespace seraph::bundle_cache;
    char pattern[] = "/data/local/tmp/seraph-clone-bundle-fixture-XXXXXX";
    char* created = mkdtemp(pattern); require(created != nullptr);
    const std::string root(created), cache = root + "/UnityCache", shared = cache + "/Shared";
    const std::string key = shared + "/00000000000000000000000000000001";
    const std::string version = key + "/00000000000000000000000000000002";
    const std::string data = version + "/__data";
    for (const auto& directory : {cache, shared, key, version}) require(mkdir(directory.c_str(), 0700) == 0);
    const char body[] = "UnityFS\0public cached bundle fixture";
    const auto write_body = [&](bool corrupt) {
        const int fd = open(data.c_str(), O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW, 0600); require(fd >= 0);
        std::string content(body, sizeof(body) - 1); if (corrupt) content.back() ^= 1;
        require(write(fd, content.data(), content.size()) == static_cast<ssize_t>(content.size()));
        require(fsync(fd) == 0 && close(fd) == 0);
    };
    write_body(false);
    Entry entry{"00000000000000000000000000000002", "00000000000000000000000000000001", sizeof(body) - 1,
        "8ed4f76f239fab194f475ebde64bb1f1a7082522b0b80646712dd808d3d29db1"};
    const int root_fd = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW); require(root_fd >= 0);
    std::atomic<bool> cancelled{false};
    const auto before_fds = fd_count();
    auto good = verify_file(root_fd, entry, getuid(), &cancelled);
    require(good.error == Error::None && good.full_hash_read && good.bytes_read == sizeof(body) - 1);
    const auto reread = verify_file(root_fd, entry, getuid(), &cancelled);
    require(reread.error == Error::None && reread.full_hash_read && reread.bytes_read == sizeof(body) - 1);
    cancelled.store(true);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Cancelled);
    cancelled.store(false);
    require(verify_file(root_fd, entry, getuid() + 1, &cancelled).error == Error::Root);
    Entry invalid = entry; invalid.cache_key = "../00000000000000000000000000001";
    require(verify_file(root_fd, invalid, getuid(), &cancelled).error == Error::Profile);
    invalid = entry; invalid.observed_bytes++;
    require(verify_file(root_fd, invalid, getuid(), &cancelled).error == Error::Metadata);
    invalid = entry; invalid.observed_sha256 = "0000000000000000000000000000000000000000000000000000000000000000";
    require(verify_file(root_fd, invalid, getuid(), &cancelled).error == Error::Hash);
    write_body(true);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Hash);
    write_body(false);
    require(link(data.c_str(), (version + "/hardlink").c_str()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Metadata);
    require(unlink((version + "/hardlink").c_str()) == 0);
    require(rename(data.c_str(), (version + "/kept").c_str()) == 0);
    require(symlink("kept", data.c_str()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::File);
    require(unlink(data.c_str()) == 0 && rename((version + "/kept").c_str(), data.c_str()) == 0);
    require(rename(key.c_str(), (key + "-kept").c_str()) == 0 && symlink((key + "-kept").c_str(), key.c_str()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Directory);
    require(unlink(key.c_str()) == 0 && rename((key + "-kept").c_str(), key.c_str()) == 0);
    for (unsigned i = 0; i < 12; ++i) require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::None);
    require(fd_count() == before_fds);
    require(close(root_fd) == 0 && unlink(data.c_str()) == 0);
    for (const auto& directory : {version, key, shared, cache, root}) require(rmdir(directory.c_str()) == 0);
}
void supplemental_boundaries() {
    using namespace seraph::bundle_cache;
    char pattern[] = "/data/local/tmp/seraph-supplemental-fixture-XXXXXX";
    char* created = mkdtemp(pattern); require(created != nullptr);
    const std::string root(created), resources = root + "/SeraphResources", android = resources + "/Android";
    const std::string directory = android + "/6.13.0";
    for (const auto& path : {resources, android, directory}) require(mkdir(path.c_str(), 0700) == 0);
    const char body[] = "UnityFS\0public cached bundle fixture";
    Entry entry{"00000000000000000000000000000002", "00000000000000000000000000000001", sizeof(body) - 1,
        "8ed4f76f239fab194f475ebde64bb1f1a7082522b0b80646712dd808d3d29db1", Storage::Supplemental};
    const std::string data = root + "/" + relative_path(entry);
    require(data == directory + "/00000000000000000000000000000002.bundle");
    const auto write_body = [&](bool corrupt) {
        const int fd = open(data.c_str(), O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW, 0600); require(fd >= 0);
        std::string content(body, sizeof(body) - 1); if (corrupt) content.back() ^= 1;
        require(write(fd, content.data(), content.size()) == static_cast<ssize_t>(content.size()));
        require(fsync(fd) == 0 && close(fd) == 0);
    };
    write_body(false);
    const int root_fd = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW); require(root_fd >= 0);
    std::atomic<bool> cancelled{false};
    const auto before_fds = fd_count();
    auto good = verify_file(root_fd, entry, getuid(), &cancelled);
    require(good.error == Error::None && good.full_hash_read && good.bytes_read == sizeof(body) - 1);
    const auto reread = verify_file(root_fd, entry, getuid(), &cancelled);
    require(reread.error == Error::None && reread.full_hash_read && reread.bytes_read == sizeof(body) - 1);
    Entry invalid = entry; invalid.storage = static_cast<Storage>(2);
    require(relative_path(invalid).empty() && verify_file(root_fd, invalid, getuid(), &cancelled).error == Error::Profile);
    invalid = entry; invalid.storage = Storage::UnityCache;
    require(verify_file(root_fd, invalid, getuid(), &cancelled).error == Error::Directory);
    cancelled.store(true);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Cancelled);
    cancelled.store(false);
    write_body(true);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Hash);
    write_body(false);
    require(link(data.c_str(), (directory + "/hardlink").c_str()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Metadata);
    require(unlink((directory + "/hardlink").c_str()) == 0);
    require(rename(data.c_str(), (directory + "/kept").c_str()) == 0 && symlink("kept", data.c_str()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::File);
    require(unlink(data.c_str()) == 0 && rename((directory + "/kept").c_str(), data.c_str()) == 0);
    require(rename(directory.c_str(), (directory + "-kept").c_str()) == 0 && symlink((directory + "-kept").c_str(), directory.c_str()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Directory);
    require(unlink(directory.c_str()) == 0 && rename((directory + "-kept").c_str(), directory.c_str()) == 0);
    require(chown(data.c_str(), getuid() + 1, getgid()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::Owner);
    require(chown(data.c_str(), getuid(), getgid()) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled).error == Error::None);
    const std::string future = android + "/2027.1-beta+2";
    require(mkdir(future.c_str(), 0700) == 0);
    const std::string future_data = root + "/" + relative_path(entry, "2027.1-beta+2");
    const int future_fd = open(future_data.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW, 0600);
    require(future_fd >= 0 && write(future_fd, body, sizeof(body) - 1) == sizeof(body) - 1 && close(future_fd) == 0);
    require(verify_file(root_fd, entry, getuid(), &cancelled, "2027.1-beta+2").error == Error::None);
    require(relative_path(entry, "../files").empty() &&
            verify_file(root_fd, entry, getuid(), &cancelled, "../files").error == Error::Profile);
    require(unlink(future_data.c_str()) == 0 && rmdir(future.c_str()) == 0);
    require(fd_count() == before_fds);
    require(close(root_fd) == 0 && unlink(data.c_str()) == 0);
    for (const auto& path : {directory, android, resources, root}) require(rmdir(path.c_str()) == 0);
}
}
int main() {
    using namespace seraph::bundle_cache;
    vectors(); file_boundaries(); supplemental_boundaries();
    const auto fixed = std::string(kBundlePrefix) + "00000000000000000000000000000002.bundle";
    require(request_version(fixed) == "00000000000000000000000000000002");
    require(request_version(fixed + "?public=fixture#fragment") == "00000000000000000000000000000002");
    for (const auto& input : {fixed + "/extra", fixed + ".evil", fixed + "?x=public\n",
            std::string("https://heaven-burns-red-assets.akamaized.net:443/prod/assets/6.13.0/Android/00000000000000000000000000000002.bundle"),
            std::string("https://heaven-burns-red-assets.akamaized.net.evil.test/prod/assets/6.13.0/Android/00000000000000000000000000000002.bundle"),
            std::string("https://heaven-burns-red-assets.akamaized.net/prod/assets/../Android/00000000000000000000000000000002.bundle"),
            std::string("https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/../__data")})
        require(request_version(input).empty());
    for (const auto label : {"6.13.1", "2027.1-beta+2", "old.catalog+1"}) {
        const auto url = std::string(kBundleOrigin) + label + "/Android/00000000000000000000000000000002.bundle";
        require(request_resource_version(url) == label && request_version(url) == "00000000000000000000000000000002");
    }
    require(profile_size() == 0 && find_entry(fixed) == nullptr);
    std::printf("{\"passed\":true,\"checks\":%u,\"scope\":\"SHA256 NIST vectors; owned read-only cache and supplemental bundle FD, symlink, hardlink, owner, size/hash change, cancellation, FD lifetime and actual resource URL boundaries; no game/VM/network\"}\n", checks);
    return 0;
}
