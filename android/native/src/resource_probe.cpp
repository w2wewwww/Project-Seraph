#include "resource_probe.h"
#include "mmap_prefix_probe.h"
#include "seraph_resource_client.h"

#include <cerrno>
#include <cstdint>
#include <cstring>
#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <array>
#include <string>

namespace seraph {
namespace {
struct Report {
    std::uint16_t status = SERAPH_RESOURCE_UNAVAILABLE;
    std::uint16_t broker_status = SERAPH_RESOURCE_UNAVAILABLE;
    std::uint64_t size = 0;
    int error = 0;
    std::string stage = "input";
    std::string reason;
    bool ok = false;
    bool gate_passed = true;
    bool peer_verified = false;
    bool fd_received = false;
    bool readonly = false;
    bool regular = false;
    bool cloexec = false;
    bool read_success = false;
    bool seek_success = false;
    bool broker_fd_close_attempted = false;
    bool broker_fd_closed = false;
    int broker_fd_close_error = 0;
    MmapPrefixProbeResult mmap;
};

const char* status_name(std::uint16_t status) {
    switch (status) {
        case SERAPH_RESOURCE_OK: return "ok";
        case SERAPH_RESOURCE_INVALID_REQUEST: return "invalid_request";
        case SERAPH_RESOURCE_UNAUTHORIZED: return "unauthorized";
        case SERAPH_RESOURCE_UNSUPPORTED_KIND: return "unsupported_kind";
        case SERAPH_RESOURCE_NOT_FOUND: return "not_found";
        case SERAPH_RESOURCE_INVALID_RESOURCE: return "invalid_resource";
        case SERAPH_RESOURCE_IO_ERROR: return "io_error";
        case SERAPH_RESOURCE_BUSY: return "busy";
        default: return "unavailable";
    }
}

std::string json(const Report& result) {
    const auto boolean = [](bool value) { return value ? "true" : "false"; };
    // Stage/reason are fixed native labels, never untrusted paths or file bytes.
    return std::string("{\"mode\":\"readonly_resource_probe\",\"ok\":") + boolean(result.ok) +
        ",\"status\":" + std::to_string(result.status) + ",\"status_name\":\"" + status_name(result.status) +
        "\",\"broker_status\":" + std::to_string(result.broker_status) +
        ",\"stage\":\"" + result.stage + "\",\"reason\":\"" + result.reason +
        "\",\"errno\":" + std::to_string(result.error) + ",\"size\":" + std::to_string(result.size) +
        ",\"app_uid\":" + std::to_string(getuid()) + ",\"expected_daemon_uid\":0" +
        ",\"gate_passed\":" + boolean(result.gate_passed) +
        ",\"daemon_identity_verified\":" + boolean(result.peer_verified) +
        ",\"fd_received\":" + boolean(result.fd_received) +
        ",\"readonly\":" + boolean(result.readonly) + ",\"regular\":" + boolean(result.regular) +
        ",\"cloexec\":" + boolean(result.cloexec) + ",\"read_success\":" + boolean(result.read_success) +
        ",\"seek_success\":" + boolean(result.seek_success) + ",\"mmap_success\":" + boolean(result.mmap.mmap_success) +
        ",\"munmap_success\":" + boolean(result.mmap.munmap_success) +
        ",\"mmap_content_access_attempted\":" + boolean(result.mmap.content_access_attempted) +
        ",\"mmap_content_access_tested\":" + boolean(result.mmap.content_access_tested) +
        ",\"mmap_prefix_matches_pread\":" + boolean(result.mmap.prefix_matches_pread) +
        ",\"mmap_bytes_compared\":" + std::to_string(result.mmap.bytes_compared) +
        ",\"probe_child_started\":" + boolean(result.mmap.child_started) +
        ",\"probe_child_uid_matches\":" + boolean(result.mmap.child_uid_matches) +
        ",\"probe_child_signal_setup_verified\":" + boolean(result.mmap.child_signal_setup_verified) +
        ",\"probe_child_pidfd_opened\":" + boolean(result.mmap.child_pidfd_opened) +
        ",\"probe_child_fd_closed\":" + boolean(result.mmap.child_fd_closed) +
        ",\"probe_child_reaped\":" + boolean(result.mmap.child_reaped) +
        ",\"probe_child_cleanup_requested\":" + boolean(result.mmap.child_cleanup_requested) +
        ",\"probe_child_ownership_lost\":" + boolean(result.mmap.child_ownership_lost) +
        ",\"probe_child_signal\":" + std::to_string(result.mmap.child_signal) +
        ",\"probe_child_exit_status\":" + std::to_string(result.mmap.child_exit_status) +
        ",\"probe_timed_out\":" + boolean(result.mmap.timed_out) +
        ",\"parent_sigpipe_blocked\":" + boolean(result.mmap.parent_sigpipe_blocked) +
        ",\"parent_sigpipe_consumed\":" + boolean(result.mmap.parent_sigpipe_consumed) +
        ",\"broker_fd_close_attempted\":" + boolean(result.broker_fd_close_attempted) +
        ",\"broker_fd_closed\":" + boolean(result.broker_fd_closed) +
        ",\"broker_fd_close_errno\":" + std::to_string(result.broker_fd_close_error) +
        ",\"write_attempted\":false,\"resource_shared\":false}";
}

std::string fail(Report& report, std::uint16_t status, const char* stage,
    const char* reason, int error) {
    report.status = status;
    report.stage = stage;
    report.reason = reason;
    report.error = error;
    return json(report);
}

bool hex32(const std::string& path, std::size_t start, bool upper) {
    if (start > path.size() || path.size() - start < 32) return false;
    for (std::size_t index = start; index < start + 32; ++index) {
        const char value = path[index];
        if (value >= '0' && value <= '9') continue;
        if (upper && value >= 'A' && value <= 'F') continue;
        if (!upper && value >= 'a' && value <= 'f') continue;
        return false;
    }
    return true;
}

bool wire_path(int kind, const std::string& input, std::string& output) {
    const std::string prefix = kind == SERAPH_UNITY_BUNDLE ? "UnityCache/Shared/" : "Sound/";
    if (input.rfind(prefix, 0) != 0) return false;
    const auto tail = input.substr(prefix.size());
    if (kind == SERAPH_UNITY_BUNDLE) {
        if (tail.size() != 72 || !hex32(tail, 0, false) || tail[32] != '/' ||
            !hex32(tail, 33, false) || tail.compare(65, 7, "/__data") != 0) return false;
    } else if (tail.size() != 32 || !hex32(tail, 0, true)) return false;
    output = tail;
    return true;
}

struct Descriptor {
    int fd;
    ~Descriptor() { if (fd >= 0) close(fd); }
    void finish(Report& report) noexcept {
        if (fd < 0) return;
        const int owned = fd;
        fd = -1;
        report.broker_fd_close_attempted = true;
        report.broker_fd_closed = close(owned) == 0;
        report.broker_fd_close_error = report.broker_fd_closed ? 0 : errno;
        // Android close releases the descriptor even on EINTR. Never retry a
        // numeric FD that another thread may already have reused.
        if (!report.broker_fd_closed && report.ok) {
            report.ok = false;
            report.status = SERAPH_RESOURCE_IO_ERROR;
            report.stage = "close";
            report.reason = "broker_fd_close_failed";
            report.error = report.broker_fd_close_error;
        }
    }
};
} // namespace

std::string rejected_resource_probe(const char* reason) {
    Report report;
    report.gate_passed = false;
    return fail(report, SERAPH_RESOURCE_UNAUTHORIZED, "gate", reason, EACCES);
}

std::string invalid_resource_probe(const char* reason) {
    Report report;
    return fail(report, SERAPH_RESOURCE_INVALID_REQUEST, "input", reason, EINVAL);
}

std::string probe_readonly_resource(const std::string& socket_name, int kind,
    const std::string& files_relative_path) {
    Report report;
    if (kind != SERAPH_UNITY_BUNDLE && kind != SERAPH_SOUND)
        return fail(report, SERAPH_RESOURCE_UNSUPPORTED_KIND, "input", "unsupported_resource_kind", EINVAL);
    std::string relative;
    if (!wire_path(kind, files_relative_path, relative))
        return fail(report, SERAPH_RESOURCE_INVALID_REQUEST, "input", "invalid_files_relative_resource_path", EINVAL);
    const auto socket = socket_name.empty() ? "@seraph.resources.v1" : socket_name;
    seraph_resource_result result{};
    result.fd = -1;
    result.status = SERAPH_RESOURCE_UNAVAILABLE;
    // Production peer identity is fixed here; Java cannot request another UID.
    const int opened = seraph_resource_open(socket.c_str(), 0, static_cast<std::uint16_t>(kind),
        relative.c_str(), 3000, &result);
    const int open_error = errno;
    Descriptor descriptor{result.fd};
    const auto finish = [&]() {
        descriptor.finish(report);
        return json(report);
    };
    const auto fail_fd = [&](std::uint16_t status, const char* stage, const char* reason, int error) {
        report.status = status;
        report.stage = stage;
        report.reason = reason;
        report.error = error;
        return finish();
    };
    report.broker_status = result.status;
    report.fd_received = result.fd >= 0;
    if (opened != 0) {
        const std::uint16_t status = result.status == SERAPH_RESOURCE_OK
            ? static_cast<std::uint16_t>(SERAPH_RESOURCE_IO_ERROR) : result.status;
        return fail_fd(status, "broker_open", "resource_client_open_failed", open_error);
    }
    report.peer_verified = true;
    report.fd_received = true;
    report.size = result.size;
    struct stat information{};
    const int access = fcntl(descriptor.fd, F_GETFL);
    const int descriptor_flags = fcntl(descriptor.fd, F_GETFD);
    if (access < 0 || descriptor_flags < 0 || fstat(descriptor.fd, &information) != 0)
        return fail_fd(SERAPH_RESOURCE_IO_ERROR, "fd_check", "fd_metadata_query_failed", errno);
    report.readonly = (access & O_ACCMODE) == O_RDONLY;
    report.regular = S_ISREG(information.st_mode);
    report.cloexec = (descriptor_flags & FD_CLOEXEC) != 0;
    if (!report.readonly || !report.regular || !report.cloexec)
        return fail_fd(SERAPH_RESOURCE_INVALID_RESOURCE, "fd_check", "fd_contract_mismatch", EPROTO);
    if (information.st_size <= 0 || static_cast<std::uint64_t>(information.st_size) != report.size)
        return fail_fd(SERAPH_RESOURCE_INVALID_RESOURCE, "fd_check", "resource_size_changed_or_empty", EPROTO);

    std::array<unsigned char, 64> first{};
    std::array<unsigned char, 64> second{};
    const auto amount = static_cast<std::size_t>(std::min<std::uint64_t>(report.size, first.size()));
    ssize_t count;
    do { count = pread(descriptor.fd, first.data(), amount, 0); } while (count < 0 && errno == EINTR);
    if (count != static_cast<ssize_t>(amount))
        return fail_fd(SERAPH_RESOURCE_IO_ERROR, "read", "resource_pread_failed_or_short", count < 0 ? errno : EIO);
    report.read_success = true;
    if (lseek(descriptor.fd, 0, SEEK_SET) != 0)
        return fail_fd(SERAPH_RESOURCE_IO_ERROR, "seek", "resource_seek_to_start_failed", errno);
    do { count = read(descriptor.fd, second.data(), amount); } while (count < 0 && errno == EINTR);
    if (count != static_cast<ssize_t>(amount))
        return fail_fd(SERAPH_RESOURCE_IO_ERROR, "seek", "resource_read_after_seek_failed_or_short", count < 0 ? errno : EIO);
    if (std::memcmp(first.data(), second.data(), amount) != 0 ||
        lseek(descriptor.fd, 0, SEEK_CUR) != static_cast<off_t>(amount))
        return fail_fd(SERAPH_RESOURCE_IO_ERROR, "seek", "resource_seek_or_snapshot_mismatch", EIO);
    report.seek_success = true;

    const long page_size = sysconf(_SC_PAGESIZE);
    if (page_size <= 0 || page_size > 65536)
        return fail_fd(SERAPH_RESOURCE_IO_ERROR, "mmap", "page_size_unavailable_or_unsupported", EIO);
    const auto mapping_size = static_cast<std::size_t>(std::min<std::uint64_t>(report.size,
        static_cast<std::uint64_t>(page_size)));
    report.mmap = probe_mmap_prefix_isolated(descriptor.fd, first.data(), amount, mapping_size, getuid(), 3000);
    if (report.mmap.error != 0 || !report.mmap.child_reaped || !report.mmap.child_uid_matches ||
        !report.mmap.child_signal_setup_verified || !report.mmap.content_access_tested ||
        !report.mmap.prefix_matches_pread || !report.mmap.munmap_success || !report.mmap.child_fd_closed)
        return fail_fd(SERAPH_RESOURCE_IO_ERROR, "mmap_prefix", "isolated_readonly_prefix_probe_failed",
            report.mmap.error != 0 ? report.mmap.error : EIO);
    report.ok = true;
    report.status = SERAPH_RESOURCE_OK;
    report.stage = "complete";
    report.reason = "readonly_fd_probe_complete_game_integration_unverified";
    return finish();
}
} // namespace seraph
