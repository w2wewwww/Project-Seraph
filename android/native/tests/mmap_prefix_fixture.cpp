// Standalone synthetic files only. No broker, original app, JNI or VM is used.
#include "../src/mmap_prefix_probe.cpp"

#include <cstdio>

namespace {
int failures = 0;
int checks = 0;
void check(bool condition, const char* name) {
    ++checks;
    std::printf("%s %s\n", condition ? "PASS" : "FAIL", name);
    if (!condition) ++failures;
}
struct SyntheticFile {
    int fd = -1;
    unsigned char prefix[64]{};
    SyntheticFile() {
        fd = static_cast<int>(syscall(__NR_memfd_create, "seraph-mmap-synthetic", 1));
        if (fd < 0) return;
        for (std::size_t index = 0; index < sizeof(prefix); ++index)
            prefix[index] = static_cast<unsigned char>(index * 3 + 7);
        if (ftruncate(fd, 8192) != 0 || pwrite(fd, prefix, sizeof(prefix), 0) != sizeof(prefix)) {
            close(fd); fd = -1;
        }
    }
    ~SyntheticFile() { if (fd >= 0) close(fd); }
};
void truncate_after_ready(void* opaque, pid_t) {
    auto* source = static_cast<SyntheticFile*>(opaque);
    check(ftruncate(source->fd, 0) == 0, "fixture_only_truncate_after_mmap_ready");
}
void delay_after_ready(void*, pid_t) {
    const timespec delay{0, 60000000};
    nanosleep(&delay, nullptr);
}
void reap_after_ready(void*, pid_t child) {
    check(child > 0 && kill(child, SIGKILL) == 0, "fixture_only_kill_exact_child");
    int status = 0;
    pid_t waited;
    do { waited = waitpid(child, &status, 0); } while (waited < 0 && errno == EINTR);
    check(waited == child && WIFSIGNALED(status), "fixture_only_reap_exact_child");
}
}

int main() {
    using seraph::probe_mmap_prefix_isolated;
    std::puts("synthetic isolated mmap fixture: no broker, original files, JNI or VM");
    SyntheticFile file;
    check(file.fd >= 0, "synthetic_memfd_created");
    if (file.fd < 0) return 1;
    const auto rejected = [&](int fd, const unsigned char* prefix, std::size_t amount,
        std::size_t length, int timeout) {
        const auto result = probe_mmap_prefix_isolated(fd, prefix, amount, length, getuid(), timeout);
        return result.error == EINVAL && !result.child_started;
    };
    check(rejected(-1, file.prefix, 64, 8192, 500), "invalid_fd_no_child");
    check(rejected(file.fd, nullptr, 64, 8192, 500), "null_prefix_no_child");
    check(rejected(file.fd, file.prefix, 0, 8192, 500), "empty_prefix_no_child");
    check(rejected(file.fd, file.prefix, 65, 8192, 500), "oversized_prefix_no_child");
    check(rejected(file.fd, file.prefix, 64, 63, 500), "short_mapping_no_child");
    check(rejected(file.fd, file.prefix, 64, 65537, 500), "oversized_mapping_no_child");
    check(rejected(file.fd, file.prefix, 64, 8192, 0), "zero_timeout_no_child");
    check(rejected(file.fd, file.prefix, 64, 8192, 10001), "oversized_timeout_no_child");
    sigset_t before, after;
    pthread_sigmask(SIG_SETMASK, nullptr, &before);
    const auto positive = probe_mmap_prefix_isolated(file.fd, file.prefix, 64, 8192, getuid(), 1000);
    pthread_sigmask(SIG_SETMASK, nullptr, &after);
    check(positive.error == 0 && positive.child_signal_setup_verified && positive.child_uid_matches &&
        positive.child_pidfd_opened && positive.child_reaped && positive.child_exit_status == 0 &&
        positive.content_access_tested && positive.prefix_matches_pread && positive.bytes_compared == 64 &&
        positive.munmap_success && positive.child_fd_closed, "mmap_matches_pread_child_clean_exit");
    check(sigismember(&before, SIGPIPE) == sigismember(&after, SIGPIPE), "parent_sigpipe_mask_restored");
    check(fcntl(file.fd, F_GETFD) >= 0, "parent_resource_fd_retained");
    unsigned char wrong[64];
    for (std::size_t index = 0; index < sizeof(wrong); ++index) wrong[index] = file.prefix[index];
    wrong[13] ^= 0xff;
    const auto mismatch = probe_mmap_prefix_isolated(file.fd, wrong, 64, 8192, getuid(), 1000);
    check(mismatch.error == EBADMSG && mismatch.content_access_tested && !mismatch.prefix_matches_pread &&
        mismatch.child_fd_closed && mismatch.child_reaped, "prefix_mismatch_reported_and_reaped");
    const auto uid = probe_mmap_prefix_isolated(file.fd, file.prefix, 64, 8192, getuid() + 1, 1000);
    check(uid.error == EACCES && !uid.mmap_success && uid.child_fd_closed && uid.child_reaped,
        "wrong_uid_rejected_before_mapping");
    SyntheticFile truncatable;
    const auto truncated = seraph::run_prefix_probe(truncatable.fd, truncatable.prefix, 64, 8192,
        getuid(), 1000, truncate_after_ready, &truncatable);
    check(truncated.child_signal == SIGBUS && truncated.child_reaped && truncated.error == EFAULT &&
        truncated.content_access_attempted && !truncated.content_access_tested,
        "concurrent_truncate_sigbus_isolated_parent_survives");
    const auto timeout = seraph::run_prefix_probe(file.fd, file.prefix, 64, 8192,
        getuid(), 20, delay_after_ready, nullptr);
    check(timeout.timed_out && timeout.error == ETIMEDOUT && timeout.child_pidfd_opened &&
        timeout.child_cleanup_requested && timeout.child_reaped && timeout.child_signal == SIGKILL,
        "timeout_cleanup_uses_owned_pidfd_and_reaps");
    const auto reaped = seraph::run_prefix_probe(file.fd, file.prefix, 64, 8192,
        getuid(), 1000, reap_after_ready, nullptr);
    check(reaped.child_ownership_lost && !reaped.child_cleanup_requested && reaped.error == EPIPE &&
        reaped.parent_sigpipe_blocked && reaped.parent_sigpipe_consumed,
        "echid_never_signalled_parent_epipe_survives");
    sigset_t block, previous, pending;
    sigemptyset(&block); sigaddset(&block, SIGPIPE);
    pthread_sigmask(SIG_BLOCK, &block, &previous);
    raise(SIGPIPE);
    const auto pending_probe = seraph::run_prefix_probe(file.fd, file.prefix, 64, 8192,
        getuid(), 1000, reap_after_ready, nullptr);
    sigpending(&pending);
    check(pending_probe.child_ownership_lost && !pending_probe.child_cleanup_requested &&
        !pending_probe.parent_sigpipe_consumed && sigismember(&pending, SIGPIPE) == 1,
        "preexisting_pending_sigpipe_preserved");
    const timespec immediate{0, 0};
    sigtimedwait(&block, nullptr, &immediate);
    pthread_sigmask(SIG_SETMASK, &previous, nullptr);
    std::printf("checks=%d failures=%d\n", checks, failures);
    return failures == 0 ? 0 : 1;
}
