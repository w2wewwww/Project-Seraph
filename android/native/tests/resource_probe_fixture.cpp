// This mock returns only freshly created synthetic FDs; no broker is contacted.
#include "../src/mmap_prefix_probe.cpp"
#include "../src/resource_probe.cpp"

#include <cstdio>
#include <cstdlib>

namespace {
int mode = 0;
int returned_fd = -1;
int failures = 0;
int checks = 0;
void check(bool condition, const char* name) {
    ++checks;
    std::printf("%s %s\n", condition ? "PASS" : "FAIL", name);
    if (!condition) ++failures;
}
bool contains(const std::string& text, const char* value) { return text.find(value) != std::string::npos; }
}

extern "C" int seraph_resource_open(const char*, uid_t, uint16_t, const char*, int,
    struct seraph_resource_result* result) {
    char name[] = "/data/local/tmp/seraph-resource-synthetic-XXXXXX";
    const int writer = mkstemp(name);
    if (writer < 0) { result->status = SERAPH_RESOURCE_IO_ERROR; return -1; }
    unsigned char prefix[64]{};
    for (std::size_t index = 0; index < sizeof(prefix); ++index) prefix[index] = static_cast<unsigned char>(index + 1);
    const bool made = ftruncate(writer, 8192) == 0 && pwrite(writer, prefix, sizeof(prefix), 0) == sizeof(prefix);
    returned_fd = made ? open(name, (mode == 1 ? O_RDWR : O_RDONLY) | O_CLOEXEC | O_NOFOLLOW) : -1;
    unlink(name); close(writer);
    if (returned_fd < 0) { result->status = SERAPH_RESOURCE_IO_ERROR; return -1; }
    result->fd = returned_fd;
    result->size = mode == 2 ? 8193 : 8192;
    result->status = mode == 3 ? SERAPH_RESOURCE_IO_ERROR : SERAPH_RESOURCE_OK;
    if (mode == 3) { errno = EIO; return -1; }
    return 0;
}

int main() {
    std::puts("synthetic resource FD fixture: no broker, original files, JNI or VM");
    const std::string path = "UnityCache/Shared/" + std::string(32, 'a') + "/" + std::string(32, 'b') + "/__data";
    mode = 0;
    const auto positive = seraph::probe_readonly_resource("@fixture-not-contacted", SERAPH_UNITY_BUNDLE, path);
    check(contains(positive, "\"ok\":true") && contains(positive, "\"mmap_content_access_tested\":true") &&
        contains(positive, "\"mmap_prefix_matches_pread\":true"), "positive_pread_seek_and_isolated_mmap");
    check(contains(positive, "\"broker_fd_close_attempted\":true") && contains(positive, "\"broker_fd_closed\":true") &&
        fcntl(returned_fd, F_GETFD) == -1 && errno == EBADF, "positive_json_generated_after_actual_fd_close");
    for (mode = 1; mode <= 3; ++mode) {
        const auto rejected = seraph::probe_readonly_resource("@fixture-not-contacted", SERAPH_UNITY_BUNDLE, path);
        check(contains(rejected, "\"ok\":false") && contains(rejected, "\"broker_fd_closed\":true") &&
            fcntl(returned_fd, F_GETFD) == -1 && errno == EBADF,
            mode == 1 ? "writable_fd_rejected_and_closed" : mode == 2 ? "changed_size_rejected_and_closed" :
            "broker_failure_with_fd_closed");
    }
    const auto invalid = seraph::probe_readonly_resource("@fixture-not-contacted", SERAPH_UNITY_BUNDLE, "../__data");
    check(contains(invalid, "\"ok\":false") && contains(invalid, "\"fd_received\":false") &&
        contains(invalid, "\"broker_fd_close_attempted\":false"), "invalid_path_never_contacts_broker");
    std::printf("checks=%d failures=%d\n", checks, failures);
    return failures == 0 ? 0 : 1;
}
