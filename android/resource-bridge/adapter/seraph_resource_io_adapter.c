#define _GNU_SOURCE
#include "seraph_resource_io_adapter.h"

#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <string.h>
#include <unistd.h>

#define ADAPTER_INITIALIZED UINT32_C(0x53494f31)

static int system_open(void *context, const char *path, int flags, mode_t mode) {
    (void)context;
    return open(path, flags, mode);
}

static FILE *system_fopen(void *context, const char *path, const char *mode) {
    (void)context;
    return fopen(path, mode);
}

static FILE *system_fdopen(void *context, int fd, const char *mode) {
    (void)context;
    return fdopen(fd, mode);
}

static int system_stat(void *context, const char *path, struct stat *buffer) {
    (void)context;
    return stat(path, buffer);
}

static int system_lstat(void *context, const char *path, struct stat *buffer) {
    (void)context;
    return lstat(path, buffer);
}

static int system_access(void *context, const char *path, int mode) {
    (void)context;
    return access(path, mode);
}

static int system_fstat(void *context, int fd, struct stat *buffer) {
    (void)context;
    return fstat(fd, buffer);
}

static int system_fcntl(void *context, int fd, int command, int argument) {
    (void)context;
    return fcntl(fd, command, argument);
}

static int system_close(void *context, int fd) {
    (void)context;
    return close(fd);
}

static int default_broker(void *context, const char *socket_name, uint32_t uid,
                          uint16_t kind, const char *relative_path, int timeout,
                          struct seraph_resource_result *result) {
    (void)context;
    return seraph_resource_open(socket_name, uid, kind, relative_path, timeout, result);
}

void seraph_resource_io_default_ops(struct seraph_resource_io_ops *ops) {
    if (!ops) return;
    *ops = (struct seraph_resource_io_ops) {
        .context = NULL,
        .open_file = system_open,
        .open_stream = system_fopen,
        .fd_stream = system_fdopen,
        .stat_file = system_stat,
        .lstat_file = system_lstat,
        .access_file = system_access,
        .stat_fd = system_fstat,
        .fcntl_fd = system_fcntl,
        .close_fd = system_close
    };
}

static int canonical_root(const char *root, size_t *length) {
    static const char suffix[] = "/Android/data/com.heavenburnsred.seraph/files";
    if (!root) return 0;
    size_t n = strnlen(root, SERAPH_RESOURCE_IO_ROOT_LIMIT + 1);
    if (n < sizeof(suffix) - 1 || n > SERAPH_RESOURCE_IO_ROOT_LIMIT || root[0] != '/') return 0;
    if (memcmp(root + n - (sizeof(suffix) - 1), suffix, sizeof(suffix) - 1) != 0) return 0;
    size_t segment = 1;
    for (size_t i = 1; i <= n; ++i) {
        unsigned char c = (unsigned char)root[i];
        if (c == '\\' || (c != 0 && c < 0x20) || c == 0x7f) return 0;
        if (c != '/' && c != 0) continue;
        size_t segment_length = i - segment;
        if (segment_length == 0 ||
            (segment_length == 1 && root[segment] == '.') ||
            (segment_length == 2 && root[segment] == '.' && root[segment + 1] == '.')) return 0;
        segment = i + 1;
    }
    *length = n;
    return 1;
}

static int valid_socket(const char *name, size_t *length) {
    if (!name) return 0;
    size_t n = strnlen(name, SERAPH_RESOURCE_IO_SOCKET_LIMIT + 1);
    if (n < 2 || n > SERAPH_RESOURCE_IO_SOCKET_LIMIT || name[0] != '@') return 0;
    for (size_t i = 1; i < n; ++i) {
        unsigned char c = (unsigned char)name[i];
        if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
            (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') continue;
        return 0;
    }
    *length = n;
    return 1;
}

static int valid_ops(const struct seraph_resource_io_ops *ops) {
    return ops->open_file && ops->open_stream && ops->fd_stream && ops->stat_file &&
           ops->lstat_file && ops->access_file && ops->stat_fd && ops->fcntl_fd && ops->close_fd;
}

int seraph_resource_io_init(struct seraph_resource_io_adapter *adapter,
                           const struct seraph_resource_io_config *config,
                           const struct seraph_resource_io_ops *real_ops,
                           const struct seraph_resource_io_broker *broker) {
    if (!adapter) { errno = EINVAL; return -1; }
    memset(adapter, 0, sizeof(*adapter));
    size_t root_length, socket_length;
    if (!config || !canonical_root(config->clone_files_root, &root_length) ||
        !valid_socket(config->socket_name, &socket_length) ||
        config->timeout_ms < 1 || config->timeout_ms > 30000 ||
        (broker && !broker->open_resource) || (!broker && config->expected_daemon_uid != 0)) {
        errno = EINVAL; return -1;
    }
    struct seraph_resource_io_ops originals;
    if (real_ops) originals = *real_ops;
    else seraph_resource_io_default_ops(&originals);
    if (!valid_ops(&originals)) { errno = EINVAL; return -1; }
    memcpy(adapter->clone_files_root, config->clone_files_root, root_length + 1);
    memcpy(adapter->socket_name, config->socket_name, socket_length + 1);
    adapter->root_length = root_length;
    adapter->expected_daemon_uid = config->expected_daemon_uid;
    adapter->timeout_ms = config->timeout_ms;
    adapter->real = originals;
    if (broker) adapter->broker = *broker;
    else adapter->broker = (struct seraph_resource_io_broker) { .open_resource = default_broker };
    adapter->initialized = ADAPTER_INITIALIZED;
    return 0;
}

static int valid_adapter(const struct seraph_resource_io_adapter *adapter) {
    return adapter && adapter->initialized == ADAPTER_INITIALIZED;
}

static int hex32(const char *text, int uppercase) {
    for (size_t i = 0; i < 32; ++i) {
        unsigned char c = (unsigned char)text[i];
        if (c >= '0' && c <= '9') continue;
        if (uppercase && c >= 'A' && c <= 'F') continue;
        if (!uppercase && c >= 'a' && c <= 'f') continue;
        return 0;
    }
    return 1;
}

int seraph_resource_io_classify(const struct seraph_resource_io_adapter *adapter,
                               const char *path, struct seraph_resource_io_path *resource) {
    if (!resource) { errno = EINVAL; return -1; }
    *resource = (struct seraph_resource_io_path) {0};
    if (!valid_adapter(adapter) || !path) { errno = EINVAL; return -1; }
    size_t length = strnlen(path, SERAPH_RESOURCE_IO_ROOT_LIMIT + 97);
    if (length > SERAPH_RESOURCE_IO_ROOT_LIMIT + 96 || length <= adapter->root_length ||
        memcmp(path, adapter->clone_files_root, adapter->root_length) != 0) return 0;
    const char *tail = path + adapter->root_length;
    size_t tail_length = length - adapter->root_length;
    static const char sound_prefix[] = "/Sound/";
    static const char bundle_prefix[] = "/UnityCache/Shared/";
    if (tail_length == (sizeof(sound_prefix) - 1) + 32 &&
        memcmp(tail, sound_prefix, sizeof(sound_prefix) - 1) == 0 &&
        hex32(tail + sizeof(sound_prefix) - 1, 1)) {
        resource->kind = SERAPH_SOUND;
        resource->relative_path = tail + sizeof(sound_prefix) - 1;
        return 1;
    }
    if (tail_length == (sizeof(bundle_prefix) - 1) + 72 &&
        memcmp(tail, bundle_prefix, sizeof(bundle_prefix) - 1) == 0) {
        const char *relative = tail + sizeof(bundle_prefix) - 1;
        if (hex32(relative, 0) && relative[32] == '/' && hex32(relative + 33, 0) &&
            relative[65] == '/' && memcmp(relative + 66, "__data", 6) == 0) {
            resource->kind = SERAPH_UNITY_BUNDLE;
            resource->relative_path = relative;
            return 1;
        }
    }
    return 0;
}

static int readonly_flags(int flags) {
    int supported = O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK | O_NOCTTY;
#ifdef O_LARGEFILE
    supported |= O_LARGEFILE;
#endif
    return (flags & O_ACCMODE) == O_RDONLY && (flags & ~supported) == 0;
}

static int readonly_mode(const char *mode) {
    if (!mode) return 0;
    size_t n = strnlen(mode, 4);
    if (n < 1 || n > 3 || mode[0] != 'r') return 0;
    unsigned seen = 0;
    for (size_t i = 1; i < n; ++i) {
        unsigned bit;
        if (mode[i] == 'b') bit = 1;
        else if (mode[i] == 'e') bit = 2;
        else return 0;
        if (seen & bit) return 0;
        seen |= bit;
    }
    return 1;
}

static void close_preserving_errno(const struct seraph_resource_io_adapter *adapter,
                                   int fd, int error) {
    if (fd >= 0) adapter->real.close_fd(adapter->real.context, fd);
    errno = error;
}

static int checked_resource_fd(const struct seraph_resource_io_adapter *adapter,
                               const struct seraph_resource_io_path *resource) {
    struct seraph_resource_result result = { .fd = -1, .status = SERAPH_RESOURCE_UNAVAILABLE };
    int rc = adapter->broker.open_resource(adapter->broker.context, adapter->socket_name,
        adapter->expected_daemon_uid, resource->kind, resource->relative_path,
        adapter->timeout_ms, &result);
    if (rc != 0) {
        int failure = errno ? errno : EIO;
        close_preserving_errno(adapter, result.fd, failure);
        return -1;
    }
    if (result.fd < 0 || result.status != SERAPH_RESOURCE_OK || result.size > INT64_MAX) {
        close_preserving_errno(adapter, result.fd, EPROTO);
        return -1;
    }
    int flags = adapter->real.fcntl_fd(adapter->real.context, result.fd, F_GETFL, 0);
    struct stat buffer;
    if (flags < 0 || adapter->real.stat_fd(adapter->real.context, result.fd, &buffer) != 0) {
        int failure = errno;
        close_preserving_errno(adapter, result.fd, failure);
        return -1;
    }
    int invalid_flags = (flags & O_ACCMODE) != O_RDONLY;
#ifdef O_PATH
    invalid_flags |= (flags & O_PATH) != 0;
#endif
    if (invalid_flags || !S_ISREG(buffer.st_mode) || buffer.st_size < 0 ||
        (uint64_t)buffer.st_size != result.size) {
        close_preserving_errno(adapter, result.fd, EPROTO);
        return -1;
    }
    int descriptor_flags = adapter->real.fcntl_fd(adapter->real.context, result.fd, F_GETFD, 0);
    if (descriptor_flags < 0 || (!(descriptor_flags & FD_CLOEXEC) &&
        adapter->real.fcntl_fd(adapter->real.context, result.fd, F_SETFD,
                               descriptor_flags | FD_CLOEXEC) != 0)) {
        int failure = errno;
        close_preserving_errno(adapter, result.fd, failure);
        return -1;
    }
    return result.fd;
}

int seraph_resource_io_open(const struct seraph_resource_io_adapter *adapter,
                           const char *path, int flags, mode_t mode) {
    if (!valid_adapter(adapter) || !path) { errno = EINVAL; return -1; }
    int fd = adapter->real.open_file(adapter->real.context, path, flags, mode);
    if (fd >= 0) return fd;
    int original_errno = errno;
    struct seraph_resource_io_path resource;
    if (original_errno != ENOENT || !readonly_flags(flags) ||
        seraph_resource_io_classify(adapter, path, &resource) != 1) {
        errno = original_errno;
        return -1;
    }
    return checked_resource_fd(adapter, &resource);
}

FILE *seraph_resource_io_fopen(const struct seraph_resource_io_adapter *adapter,
                              const char *path, const char *mode) {
    if (!valid_adapter(adapter) || !path || !mode) { errno = EINVAL; return NULL; }
    FILE *stream = adapter->real.open_stream(adapter->real.context, path, mode);
    if (stream) return stream;
    int original_errno = errno;
    struct seraph_resource_io_path resource;
    if (original_errno != ENOENT || !readonly_mode(mode) ||
        seraph_resource_io_classify(adapter, path, &resource) != 1) {
        errno = original_errno;
        return NULL;
    }
    int fd = checked_resource_fd(adapter, &resource);
    if (fd < 0) return NULL;
    stream = adapter->real.fd_stream(adapter->real.context, fd, mode);
    if (!stream) {
        int failure = errno;
        close_preserving_errno(adapter, fd, failure);
    }
    return stream;
}

static int stat_fallback(const struct seraph_resource_io_adapter *adapter,
                         const char *path, struct stat *buffer, int nofollow) {
    if (!valid_adapter(adapter) || !path || !buffer) { errno = EINVAL; return -1; }
    int rc = nofollow ? adapter->real.lstat_file(adapter->real.context, path, buffer) :
                       adapter->real.stat_file(adapter->real.context, path, buffer);
    if (rc == 0) return 0;
    int original_errno = errno;
    struct seraph_resource_io_path resource;
    if (original_errno != ENOENT || seraph_resource_io_classify(adapter, path, &resource) != 1) {
        errno = original_errno;
        return -1;
    }
    int fd = checked_resource_fd(adapter, &resource);
    if (fd < 0) return -1;
    struct stat source_metadata;
    rc = adapter->real.stat_fd(adapter->real.context, fd, &source_metadata);
    int failure = errno;
    close_preserving_errno(adapter, fd, failure);
    if (rc != 0) return -1;
    *buffer = source_metadata;
    return 0;
}

int seraph_resource_io_stat(const struct seraph_resource_io_adapter *adapter,
                           const char *path, struct stat *buffer) {
    return stat_fallback(adapter, path, buffer, 0);
}

int seraph_resource_io_lstat(const struct seraph_resource_io_adapter *adapter,
                            const char *path, struct stat *buffer) {
    return stat_fallback(adapter, path, buffer, 1);
}

int seraph_resource_io_access(const struct seraph_resource_io_adapter *adapter,
                             const char *path, int mode) {
    if (!valid_adapter(adapter) || !path) { errno = EINVAL; return -1; }
    int rc = adapter->real.access_file(adapter->real.context, path, mode);
    if (rc == 0) return 0;
    int original_errno = errno;
    struct seraph_resource_io_path resource;
    if (original_errno != ENOENT || (mode & ~R_OK) != 0 ||
        seraph_resource_io_classify(adapter, path, &resource) != 1) {
        errno = original_errno;
        return -1;
    }
    int fd = checked_resource_fd(adapter, &resource);
    if (fd < 0) return -1;
    int saved_errno = errno;
    close_preserving_errno(adapter, fd, saved_errno);
    return 0;
}
