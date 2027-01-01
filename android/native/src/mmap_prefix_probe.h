#pragma once

#include <cstddef>
#include <sys/types.h>

namespace seraph {
struct MmapPrefixProbeResult {
    bool child_started = false;
    bool child_uid_matches = false;
    bool child_signal_setup_verified = false;
    bool child_pidfd_opened = false;
    bool mmap_success = false;
    bool content_access_attempted = false;
    bool content_access_tested = false;
    bool prefix_matches_pread = false;
    bool munmap_success = false;
    bool child_fd_closed = false;
    bool child_reaped = false;
    bool child_cleanup_requested = false;
    bool child_ownership_lost = false;
    bool timed_out = false;
    bool parent_sigpipe_blocked = false;
    bool parent_sigpipe_consumed = false;
    std::size_t bytes_compared = 0;
    pid_t child_pid = -1;
    int child_signal = 0;
    int child_exit_status = -1;
    int error = 0;
};

// The caller has already authenticated its broker FD and read a bounded pread
// prefix. The child shares the caller's UID, never calls VM/JNI/library helpers,
// and reads only that PROT_READ mapping prefix. Parent JSON/FD ownership stays
// outside this helper. A failed child does not prove future game mmap safety.
MmapPrefixProbeResult probe_mmap_prefix_isolated(int fd, const unsigned char* prefix,
    std::size_t prefix_size, std::size_t mapping_size, uid_t expected_uid, int timeout_ms);
} // namespace seraph
