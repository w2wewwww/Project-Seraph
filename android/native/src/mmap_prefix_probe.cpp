#include "mmap_prefix_probe.h"

#include <asm/unistd.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#include <cerrno>
#include <cstdint>

#if !defined(__aarch64__)
#error This isolated prefix probe is built only for the verified Android ARM64 target.
#endif

namespace seraph {
namespace {
constexpr std::uint32_t kWireMagic = 0x534d5052u;
struct ChildWire {
    std::uint32_t magic;
    std::uint32_t phase;
    std::uint32_t uid;
    std::uint32_t signal_setup_verified;
    std::uint32_t mmap_success;
    std::uint32_t content_tested;
    std::uint32_t prefix_matches;
    std::uint32_t munmap_success;
    std::uint32_t fd_closed;
    std::uint32_t bytes_compared;
    std::uint32_t error;
};
static_assert(sizeof(ChildWire) == 44, "prefix report must remain a fixed bounded pipe record");

struct ChildInput {
    int resource_fd;
    int result_read;
    int result_write;
    int control_read;
    int control_write;
    const unsigned char* prefix;
    std::size_t prefix_size;
    std::size_t mapping_size;
    uid_t expected_uid;
};

// Child code uses svc directly. There is no libc fork/atfork callback, lazy
// symbol binding, errno/TLS access, C++ allocation, logging, locking or VM call.
__attribute__((always_inline)) inline long raw_call(long number, long a0 = 0, long a1 = 0, long a2 = 0,
    long a3 = 0, long a4 = 0, long a5 = 0) noexcept {
    register long x0 asm("x0") = a0;
    register long x1 asm("x1") = a1;
    register long x2 asm("x2") = a2;
    register long x3 asm("x3") = a3;
    register long x4 asm("x4") = a4;
    register long x5 asm("x5") = a5;
    register long x8 asm("x8") = number;
    asm volatile("svc #0" : "+r"(x0) : "r"(x1), "r"(x2), "r"(x3), "r"(x4), "r"(x5), "r"(x8) : "memory", "cc");
    return x0;
}

bool raw_write_wire(int fd, const ChildWire& wire) noexcept {
    const auto* bytes = reinterpret_cast<const unsigned char*>(&wire);
    std::size_t position = 0;
    while (position < sizeof(wire)) {
        const auto count = raw_call(__NR_write, fd, reinterpret_cast<long>(bytes + position),
            static_cast<long>(sizeof(wire) - position));
        if (count == -EINTR) continue;
        if (count <= 0) return false;
        position += static_cast<std::size_t>(count);
    }
    return true;
}

[[noreturn]] void raw_child_exit() noexcept {
    for (;;) raw_call(__NR_exit_group, 0);
}

[[noreturn]] __attribute__((no_stack_protector)) void child_prefix_probe(const ChildInput& input) noexcept {
    raw_call(__NR_close, input.result_read);
    raw_call(__NR_close, input.control_write);
    // Only this new process's handlers/mask change. No Unity/ART signal handler
    // may execute in the child after a mapped file is concurrently truncated.
    // AArch64 asm/signal.h defines handler, unsigned-long flags, restorer and
    // kernel sigset_t in this order, all eight bytes. Kernel _NSIG is 64.
    struct KernelAction { std::uint64_t handler, flags, restorer, mask; } default_action{};
    static_assert(sizeof(KernelAction) == 32, "AArch64 kernel sigaction layout");
    ChildWire report{kWireMagic, 1, static_cast<std::uint32_t>(raw_call(__NR_getuid)),
        0, 0, 0, 0, 0, 0, 0, 0};
    long setup = raw_call(__NR_rt_sigaction, SIGBUS, reinterpret_cast<long>(&default_action), 0, 8);
    if (setup == 0) setup = raw_call(__NR_rt_sigaction, SIGSEGV, reinterpret_cast<long>(&default_action), 0, 8);
    const std::uint64_t blocked = ~((std::uint64_t{1} << (SIGBUS - 1)) |
        (std::uint64_t{1} << (SIGSEGV - 1)));
    if (setup == 0) setup = raw_call(__NR_rt_sigprocmask, SIG_SETMASK, reinterpret_cast<long>(&blocked), 0, 8);
    if (setup != 0) {
        report.error = setup < 0 ? static_cast<std::uint32_t>(-setup) : EPROTO;
        report.fd_closed = raw_call(__NR_close, input.resource_fd) == 0;
        raw_write_wire(input.result_write, report);
        raw_call(__NR_close, input.control_read);
        raw_call(__NR_close, input.result_write);
        raw_child_exit();
    }
    report.signal_setup_verified = 1;
    raw_call(__NR_prctl, PR_SET_NAME, reinterpret_cast<long>("SeraphMmapProbe"));

    if (report.uid != input.expected_uid) report.error = EACCES;
    long mapping = -EACCES;
    if (report.error == 0) mapping = raw_call(__NR_mmap, 0, static_cast<long>(input.mapping_size),
        PROT_READ, MAP_PRIVATE, input.resource_fd, 0);
    if (mapping < 0) {
        if (report.error == 0) report.error = static_cast<std::uint32_t>(-mapping);
        report.fd_closed = raw_call(__NR_close, input.resource_fd) == 0;
        raw_write_wire(input.result_write, report);
        raw_call(__NR_close, input.control_read);
        raw_call(__NR_close, input.result_write);
        raw_child_exit();
    }
    report.mmap_success = 1;
    if (!raw_write_wire(input.result_write, report)) {
        raw_call(__NR_munmap, mapping, static_cast<long>(input.mapping_size));
        raw_call(__NR_close, input.resource_fd);
        raw_call(__NR_close, input.control_read);
        raw_call(__NR_close, input.result_write);
        raw_child_exit();
    }
    unsigned char go = 0;
    long received;
    do { received = raw_call(__NR_read, input.control_read, reinterpret_cast<long>(&go), 1); }
    while (received == -EINTR);
    report.phase = 2;
    if (received == 1 && go == 0xa5) {
        const auto* mapped = reinterpret_cast<const volatile unsigned char*>(mapping);
        bool matches = true;
        for (std::size_t index = 0; index < input.prefix_size; ++index)
            if (mapped[index] != input.prefix[index]) matches = false;
        report.content_tested = 1;
        report.prefix_matches = matches;
        report.bytes_compared = static_cast<std::uint32_t>(input.prefix_size);
        if (!matches) report.error = EBADMSG;
    } else report.error = received < 0 ? static_cast<std::uint32_t>(-received) : ECANCELED;
    const auto unmapped = raw_call(__NR_munmap, mapping, static_cast<long>(input.mapping_size));
    report.munmap_success = unmapped == 0;
    if (unmapped < 0 && report.error == 0) report.error = static_cast<std::uint32_t>(-unmapped);
    const auto closed = raw_call(__NR_close, input.resource_fd);
    report.fd_closed = closed == 0;
    if (closed < 0 && report.error == 0) report.error = static_cast<std::uint32_t>(-closed);
    raw_write_wire(input.result_write, report);
    raw_call(__NR_close, input.control_read);
    raw_call(__NR_close, input.result_write);
    raw_child_exit();
}

struct Pipes {
    int result[2]{-1, -1};
    int control[2]{-1, -1};
    ~Pipes() {
        for (int fd : result) if (fd >= 0) close(fd);
        for (int fd : control) if (fd >= 0) close(fd);
    }
};

std::int64_t monotonic_ms() noexcept {
    timespec time{};
    if (clock_gettime(CLOCK_MONOTONIC, &time) != 0) return -1;
    return static_cast<std::int64_t>(time.tv_sec) * 1000 + time.tv_nsec / 1000000;
}

bool read_wire(int fd, ChildWire& wire, std::int64_t deadline, int& error) noexcept {
    auto* bytes = reinterpret_cast<unsigned char*>(&wire);
    std::size_t position = 0;
    while (position < sizeof(wire)) {
        const auto count = read(fd, bytes + position, sizeof(wire) - position);
        if (count > 0) { position += static_cast<std::size_t>(count); continue; }
        if (count == 0) { error = EPIPE; return false; }
        if (errno == EINTR) continue;
        if (errno != EAGAIN && errno != EWOULDBLOCK) { error = errno; return false; }
        const auto now = monotonic_ms();
        if (now < 0) { error = EIO; return false; }
        if (now >= deadline) { error = ETIMEDOUT; return false; }
        pollfd event{fd, POLLIN, 0};
        const auto waited = poll(&event, 1, static_cast<int>(deadline - now));
        if (waited > 0) continue;
        if (waited == 0) { error = ETIMEDOUT; return false; }
        if (errno != EINTR) { error = errno; return false; }
    }
    if (wire.magic != kWireMagic || wire.phase < 1 || wire.phase > 2) {
        error = EPROTO;
        return false;
    }
    return true;
}

void record_exit(MmapPrefixProbeResult& result, int status) noexcept {
    result.child_reaped = true;
    if (WIFSIGNALED(status)) result.child_signal = WTERMSIG(status);
    if (WIFEXITED(status)) result.child_exit_status = WEXITSTATUS(status);
}

bool wait_child(MmapPrefixProbeResult& result, std::int64_t deadline) noexcept {
    int status = 0;
    for (;;) {
        const auto waited = waitpid(result.child_pid, &status, WNOHANG);
        if (waited == result.child_pid) { record_exit(result, status); return true; }
        if (waited < 0) {
            if (errno == EINTR) continue;
            result.child_ownership_lost = errno == ECHILD;
            if (result.error == 0) result.error = errno;
            return false;
        }
        const auto now = monotonic_ms();
        if (now < 0 || now >= deadline) return false;
        const timespec pause{0, 2000000};
        nanosleep(&pause, nullptr);
    }
}

void cleanup_owned_child(MmapPrefixProbeResult& result, int pidfd) noexcept {
    if (!result.child_started || result.child_pid <= 0 || result.child_reaped || result.child_ownership_lost) return;
    int status = 0;
    pid_t waited;
    do { waited = waitpid(result.child_pid, &status, WNOHANG); } while (waited < 0 && errno == EINTR);
    if (waited == result.child_pid) { record_exit(result, status); return; }
    if (waited < 0) {
        result.child_ownership_lost = errno == ECHILD;
        if (result.error == 0) result.error = errno;
        return;
    }
    // Only the positive PID created by this call, and still our unreaped child,
    // is signalled. Never signal a PID after ECHILD or a completed reap.
    // The pidfd pins this process identity even if a concurrent SIGCHLD reaper
    // races our check. A numeric PID is never used for a cleanup signal.
    if (waited == 0 && pidfd >= 0 && raw_call(__NR_pidfd_send_signal, pidfd, SIGKILL, 0, 0) == 0)
        result.child_cleanup_requested = true;
    const auto now = monotonic_ms();
    if (now >= 0) wait_child(result, now + 1000);
}

void apply_wire(MmapPrefixProbeResult& result, const ChildWire& wire, uid_t expected_uid) noexcept {
    result.child_uid_matches = wire.uid == expected_uid;
    result.child_signal_setup_verified = wire.signal_setup_verified == 1;
    result.mmap_success = wire.mmap_success == 1;
    result.content_access_tested = wire.content_tested == 1;
    result.prefix_matches_pread = wire.prefix_matches == 1;
    result.munmap_success = wire.munmap_success == 1;
    result.child_fd_closed = wire.fd_closed == 1;
    result.bytes_compared = wire.bytes_compared;
    if (wire.error != 0) result.error = static_cast<int>(wire.error);
}

using BeforeRead = void (*)(void*, pid_t);

// Scope SIGPIPE to the calling parent thread, preserving a previously pending
// signal. No process-wide Unity/ART handler is replaced. On EPIPE, consume only
// the synchronous write signal when none was pending before this write.
bool send_go(int fd, MmapPrefixProbeResult& result, int& error) noexcept {
    sigset_t blocked, previous, pending;
    if (sigemptyset(&blocked) != 0 || sigaddset(&blocked, SIGPIPE) != 0) { error = errno; return false; }
    const int mask_error = pthread_sigmask(SIG_BLOCK, &blocked, &previous);
    if (mask_error != 0) { error = mask_error; return false; }
    result.parent_sigpipe_blocked = true;
    bool already_pending = true;
    bool sent_ok = false;
    if (sigpending(&pending) != 0) error = errno;
    else {
        already_pending = sigismember(&pending, SIGPIPE) == 1;
        const unsigned char go = 0xa5;
        ssize_t sent;
        do { sent = write(fd, &go, 1); } while (sent < 0 && errno == EINTR);
        const int write_error = sent < 0 ? errno : EIO;
        sent_ok = sent == 1;
        if (!sent_ok) error = write_error;
        if (sent < 0 && write_error == EPIPE && !already_pending) {
            const timespec immediate{0, 0};
            int signal;
            do { signal = sigtimedwait(&blocked, nullptr, &immediate); } while (signal < 0 && errno == EINTR);
            result.parent_sigpipe_consumed = signal == SIGPIPE;
            // If SIGPIPE is ignored, no signal is queued and EAGAIN is valid.
            if (signal < 0 && errno != EAGAIN && error == 0) error = errno;
        }
    }
    const int restore_error = pthread_sigmask(SIG_SETMASK, &previous, nullptr);
    if (restore_error != 0) { error = restore_error; sent_ok = false; }
    return sent_ok;
}

struct ProcessHandle {
    int fd = -1;
    ~ProcessHandle() { if (fd >= 0) close(fd); }
};
// A fixture may include this translation unit and use the private parent-only
// readiness barrier. Production exposes no bypass API and always passes NULL.
MmapPrefixProbeResult run_prefix_probe(int fd, const unsigned char* prefix,
    std::size_t prefix_size, std::size_t mapping_size, uid_t expected_uid, int timeout_ms,
    BeforeRead before_read, void* fixture_context) {
    MmapPrefixProbeResult result;
    if (fd < 0 || prefix == nullptr || prefix_size == 0 || prefix_size > 64 ||
        mapping_size < prefix_size || mapping_size > 65536 || timeout_ms <= 0 || timeout_ms > 10000) {
        result.error = EINVAL;
        return result;
    }
    const auto started = monotonic_ms();
    if (started < 0) { result.error = EIO; return result; }
    const auto deadline = started + timeout_ms;
    Pipes pipes;
    if (pipe2(pipes.result, O_CLOEXEC | O_NONBLOCK) != 0 || pipe2(pipes.control, O_CLOEXEC) != 0) {
        result.error = errno;
        return result;
    }
    const ChildInput input{fd, pipes.result[0], pipes.result[1], pipes.control[0], pipes.control[1],
        prefix, prefix_size, mapping_size, expected_uid};
    // Even if a child's first rt_sigprocmask fails, its inherited mask already
    // blocks SIGPIPE. A failed report write cannot enter an app signal handler.
    sigset_t clone_blocked, clone_previous;
    if (sigemptyset(&clone_blocked) != 0 || sigaddset(&clone_blocked, SIGPIPE) != 0) {
        result.error = errno;
        return result;
    }
    const int clone_mask_error = pthread_sigmask(SIG_BLOCK, &clone_blocked, &clone_previous);
    if (clone_mask_error != 0) { result.error = clone_mask_error; return result; }
    result.parent_sigpipe_blocked = true;
    const long child = raw_call(__NR_clone, SIGCHLD, 0, 0, 0, 0);
    if (child == 0) child_prefix_probe(input);
    const int clone_restore_error = pthread_sigmask(SIG_SETMASK, &clone_previous, nullptr);
    if (child < 0) { result.error = static_cast<int>(-child); return result; }
    result.child_started = true;
    result.child_pid = static_cast<pid_t>(child);
    close(pipes.result[1]); pipes.result[1] = -1;
    close(pipes.control[0]); pipes.control[0] = -1;
    ProcessHandle handle;
    const long process_fd = raw_call(__NR_pidfd_open, child, 0);
    if (process_fd >= 0) { handle.fd = static_cast<int>(process_fd); result.child_pidfd_opened = true; }
    else {
        result.error = static_cast<int>(-process_fd);
        // Closing the control pipe releases a child already waiting for GO.
        close(pipes.control[1]); pipes.control[1] = -1;
        if (!wait_child(result, deadline) && !result.child_ownership_lost) result.timed_out = true;
        return result;
    }
    if (clone_restore_error != 0) {
        result.error = clone_restore_error;
        cleanup_owned_child(result, handle.fd);
        return result;
    }
    ChildWire ready{};
    int read_error = 0;
    if (read_wire(pipes.result[0], ready, deadline, read_error) && ready.phase == 1) {
        apply_wire(result, ready, expected_uid);
        if (result.child_uid_matches && result.child_signal_setup_verified && result.mmap_success && result.error == 0) {
            if (before_read != nullptr) before_read(fixture_context, result.child_pid);
            const auto now = monotonic_ms();
            if (now < 0 || now >= deadline) read_error = now < 0 ? EIO : ETIMEDOUT;
            else {
                if (send_go(pipes.control[1], result, read_error)) {
                    result.content_access_attempted = true;
                    ChildWire complete{};
                    if (read_wire(pipes.result[0], complete, deadline, read_error) && complete.phase == 2)
                        apply_wire(result, complete, expected_uid);
                    else if (read_error == 0) read_error = EPROTO;
                }
            }
        }
    } else if (read_error == 0) read_error = EPROTO;
    if (result.error == 0 && read_error != 0) result.error = read_error;
    result.timed_out = result.error == ETIMEDOUT;
    if (!wait_child(result, deadline)) {
        if (!result.child_ownership_lost) {
            result.timed_out = true;
            if (result.error == 0) result.error = ETIMEDOUT;
            cleanup_owned_child(result, handle.fd);
        }
    }
    if (result.child_signal != 0 && !result.timed_out) result.error = EFAULT;
    if (result.child_exit_status > 0 && result.error == 0) result.error = EIO;
    return result;
}
} // namespace

MmapPrefixProbeResult probe_mmap_prefix_isolated(int fd, const unsigned char* prefix,
    std::size_t prefix_size, std::size_t mapping_size, uid_t expected_uid, int timeout_ms) {
    return run_prefix_probe(fd, prefix, prefix_size, mapping_size, expected_uid, timeout_ms, nullptr, nullptr);
}
} // namespace seraph
