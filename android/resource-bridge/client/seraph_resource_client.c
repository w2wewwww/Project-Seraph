#define _GNU_SOURCE
#include "seraph_resource_client.h"

#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <poll.h>
#include <stddef.h>
#include <stdint.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>

enum { REQUEST_HEADER_LEN = 16, RESPONSE_LEN = 32, MAX_PATH_LEN = 96, MAX_FDS = 16 };

static void put16(unsigned char *p, uint16_t value) {
    p[0] = (unsigned char)value;
    p[1] = (unsigned char)(value >> 8);
}

static void put32(unsigned char *p, uint32_t value) {
    for (unsigned i = 0; i < 4; ++i) p[i] = (unsigned char)(value >> (8 * i));
}

static uint16_t get16(const unsigned char *p) {
    return (uint16_t)((uint16_t)p[0] | (uint16_t)((uint16_t)p[1] << 8));
}

static uint32_t get32(const unsigned char *p) {
    uint32_t value = 0;
    for (unsigned i = 0; i < 4; ++i) value |= (uint32_t)p[i] << (8 * i);
    return value;
}

static uint64_t get64(const unsigned char *p) {
    uint64_t value = 0;
    for (unsigned i = 0; i < 8; ++i) value |= (uint64_t)p[i] << (8 * i);
    return value;
}

static int hex32(const char *p, int upper) {
    for (unsigned i = 0; i < 32; ++i) {
        const unsigned char c = (unsigned char)p[i];
        if (c >= '0' && c <= '9') continue;
        if (upper && c >= 'A' && c <= 'F') continue;
        if (!upper && c >= 'a' && c <= 'f') continue;
        return 0;
    }
    return 1;
}

static int valid_path(uint16_t kind, const char *path, size_t length) {
    if (kind == SERAPH_UNITY_BUNDLE) {
        return length == 72 && hex32(path, 0) && path[32] == '/' &&
               hex32(path + 33, 0) && path[65] == '/' &&
               memcmp(path + 66, "__data", 6) == 0;
    }
    return kind == SERAPH_SOUND && length == 32 && hex32(path, 1);
}

static int socket_address(const char *name, struct sockaddr_un *address, socklen_t *length) {
    size_t n = strnlen(name, 81);
    if (n < 2 || n > 80 || name[0] != '@') return -1;
    for (size_t i = 1; i < n; ++i) {
        const unsigned char c = (unsigned char)name[i];
        if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
            (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') continue;
        return -1;
    }
    memset(address, 0, sizeof(*address));
    address->sun_family = AF_UNIX;
    memcpy(address->sun_path + 1, name + 1, n - 1);
    *length = (socklen_t)(offsetof(struct sockaddr_un, sun_path) + n);
    return 0;
}

static int64_t monotonic_ms(void) {
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) return -1;
    return (int64_t)ts.tv_sec * 1000 + ts.tv_nsec / 1000000;
}

static int wait_ready(int fd, short events, int64_t deadline) {
    for (;;) {
        int64_t now = monotonic_ms();
        if (now < 0) return -1;
        if (now >= deadline) { errno = ETIMEDOUT; return -1; }
        int64_t remaining = deadline - now;
        struct pollfd item = { .fd = fd, .events = events, .revents = 0 };
        int rc = poll(&item, 1, remaining > INT_MAX ? INT_MAX : (int)remaining);
        if (rc < 0 && errno == EINTR) continue;
        if (rc < 0) return -1;
        if (rc == 0) { errno = ETIMEDOUT; return -1; }
        if (item.revents & events) return 0;
        if (item.revents & (POLLERR | POLLHUP | POLLNVAL)) { errno = ECONNRESET; return -1; }
    }
}

static int status_errno(uint16_t status) {
    switch (status) {
        case SERAPH_RESOURCE_INVALID_REQUEST: return EINVAL;
        case SERAPH_RESOURCE_UNAUTHORIZED: return EACCES;
        case SERAPH_RESOURCE_UNSUPPORTED_KIND: return ENOTSUP;
        case SERAPH_RESOURCE_NOT_FOUND: return ENOENT;
        case SERAPH_RESOURCE_INVALID_RESOURCE: return EBADMSG;
        case SERAPH_RESOURCE_IO_ERROR: return EIO;
        case SERAPH_RESOURCE_BUSY: return EBUSY;
        case SERAPH_RESOURCE_UNAVAILABLE: return EACCES;
        default: return EPROTO;
    }
}

int seraph_resource_open(const char *socket_name, uint32_t expected_daemon_uid,
                         uint16_t kind, const char *relative_path,
                         int timeout_ms, struct seraph_resource_result *result) {
    if (!result) { errno = EINVAL; return -1; }
    memset(result, 0, sizeof(*result));
    result->fd = -1;
    result->status = SERAPH_RESOURCE_UNAVAILABLE;
    if (!socket_name || !relative_path || timeout_ms < 1 || timeout_ms > 30000) {
        errno = EINVAL; return -1;
    }
    size_t path_length = strnlen(relative_path, MAX_PATH_LEN + 1);
    if (!valid_path(kind, relative_path, path_length)) { errno = EINVAL; return -1; }
    struct sockaddr_un address;
    socklen_t address_length;
    if (socket_address(socket_name, &address, &address_length) != 0) { errno = EINVAL; return -1; }
    int64_t start = monotonic_ms();
    if (start < 0) return -1;
    int64_t deadline = start + timeout_ms;
    int fd = socket(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
    if (fd < 0) return -1;
    int received[MAX_FDS];
    size_t received_count = 0;
    int failure_errno = EIO;

    if (connect(fd, (const struct sockaddr *)&address, address_length) != 0) {
        if (errno != EINPROGRESS) { failure_errno = errno; goto fail; }
        if (wait_ready(fd, POLLOUT, deadline) != 0) { failure_errno = errno; goto fail; }
        int pending_error = 0;
        socklen_t pending_size = sizeof(pending_error);
        if (getsockopt(fd, SOL_SOCKET, SO_ERROR, &pending_error, &pending_size) != 0) {
            failure_errno = errno; goto fail;
        }
        if (pending_error) { failure_errno = pending_error; goto fail; }
    }
    struct ucred credentials;
    socklen_t credential_size = sizeof(credentials);
    if (getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &credentials, &credential_size) != 0) {
        failure_errno = errno; goto fail;
    }
    if (credential_size != sizeof(credentials) || credentials.pid <= 0 ||
        (uint32_t)credentials.uid != expected_daemon_uid) {
        failure_errno = EACCES; goto fail;
    }

    unsigned char request[REQUEST_HEADER_LEN + MAX_PATH_LEN] = {0};
    memcpy(request, "SRB1", 4);
    put16(request + 4, 1);
    put16(request + 6, kind);
    put16(request + 8, (uint16_t)path_length);
    put32(request + 12, 1);
    memcpy(request + REQUEST_HEADER_LEN, relative_path, path_length);
    for (;;) {
        ssize_t sent = send(fd, request, REQUEST_HEADER_LEN + path_length, MSG_NOSIGNAL);
        if (sent < 0 && errno == EINTR) continue;
        if (sent < 0 && (errno == EAGAIN || errno == EWOULDBLOCK)) {
            if (wait_ready(fd, POLLOUT, deadline) != 0) { failure_errno = errno; goto fail; }
            continue;
        }
        if (sent < 0) { failure_errno = errno; goto fail; }
        if ((size_t)sent != REQUEST_HEADER_LEN + path_length) { failure_errno = EPROTO; goto fail; }
        break;
    }

    unsigned char response[RESPONSE_LEN];
    union {
        struct cmsghdr align;
        unsigned char bytes[CMSG_SPACE(sizeof(int) * MAX_FDS)];
    } control;
    struct iovec vector = { .iov_base = response, .iov_len = sizeof(response) };
    struct msghdr message;
    memset(&message, 0, sizeof(message));
    message.msg_iov = &vector;
    message.msg_iovlen = 1;
    message.msg_control = control.bytes;
    message.msg_controllen = sizeof(control.bytes);
    ssize_t received_bytes;
    for (;;) {
        if (wait_ready(fd, POLLIN, deadline) != 0) { failure_errno = errno; goto fail; }
        message.msg_controllen = sizeof(control.bytes);
        message.msg_flags = 0;
        received_bytes = recvmsg(fd, &message, MSG_CMSG_CLOEXEC);
        if (received_bytes < 0 && (errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK)) continue;
        if (received_bytes < 0) { failure_errno = errno; goto fail; }
        break;
    }
    int invalid_control = 0;
    for (struct cmsghdr *item = CMSG_FIRSTHDR(&message); item; item = CMSG_NXTHDR(&message, item)) {
        if (item->cmsg_level != SOL_SOCKET || item->cmsg_type != SCM_RIGHTS ||
            item->cmsg_len < CMSG_LEN(sizeof(int))) {
            invalid_control = 1;
            continue;
        }
        size_t data_bytes = item->cmsg_len - CMSG_LEN(0);
        if (data_bytes % sizeof(int)) invalid_control = 1;
        size_t count = data_bytes / sizeof(int);
        for (size_t i = 0; i < count; ++i) {
            int incoming;
            memcpy(&incoming, (unsigned char *)CMSG_DATA(item) + i * sizeof(int), sizeof(incoming));
            if (received_count < MAX_FDS) received[received_count++] = incoming;
            else { close(incoming); invalid_control = 1; }
        }
    }
    if (invalid_control || message.msg_flags & (MSG_TRUNC | MSG_CTRUNC) ||
        received_bytes != RESPONSE_LEN || memcmp(response, "SRB1", 4) != 0 || get32(response + 12) != 0) {
        failure_errno = EPROTO; goto fail;
    }
    uint16_t status = get16(response + 4);
    if (status > SERAPH_RESOURCE_UNAVAILABLE) { failure_errno = EPROTO; goto fail; }
    result->status = status;
    uint64_t size = get64(response + 16);
    uint64_t modified_bits = get64(response + 24);
    if (status != SERAPH_RESOURCE_OK) {
        if (received_count != 0 || size != 0 || modified_bits != 0) { failure_errno = EPROTO; goto fail; }
        failure_errno = status_errno(status); goto fail;
    }
    if (received_count != 1 || get16(response + 6) != kind || get32(response + 8) != 1 || size > INT64_MAX) {
        failure_errno = EPROTO; goto fail;
    }
    struct stat stat_buffer;
    int access_flags = fcntl(received[0], F_GETFL);
    if (access_flags < 0 || fstat(received[0], &stat_buffer) != 0) { failure_errno = errno; goto fail; }
    if ((access_flags & O_ACCMODE) != O_RDONLY || !S_ISREG(stat_buffer.st_mode) ||
        stat_buffer.st_size < 0 || (uint64_t)stat_buffer.st_size != size) {
        failure_errno = EPROTO; goto fail;
    }
    if (fcntl(received[0], F_SETFD, FD_CLOEXEC) != 0) { failure_errno = errno; goto fail; }
    result->fd = received[0];
    result->size = size;
    memcpy(&result->modified_ns, &modified_bits, sizeof(modified_bits));
    close(fd);
    return 0;

fail:
    for (size_t i = 0; i < received_count; ++i) close(received[i]);
    close(fd);
    errno = failure_errno;
    return -1;
}
