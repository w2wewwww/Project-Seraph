#ifndef SERAPH_RESOURCE_CLIENT_H
#define SERAPH_RESOURCE_CLIENT_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

enum seraph_resource_kind {
    SERAPH_UNITY_BUNDLE = 1,
    SERAPH_SOUND = 2
};

enum seraph_resource_status {
    SERAPH_RESOURCE_OK = 0,
    SERAPH_RESOURCE_INVALID_REQUEST = 1,
    SERAPH_RESOURCE_UNAUTHORIZED = 2,
    SERAPH_RESOURCE_UNSUPPORTED_KIND = 3,
    SERAPH_RESOURCE_NOT_FOUND = 4,
    SERAPH_RESOURCE_INVALID_RESOURCE = 5,
    SERAPH_RESOURCE_IO_ERROR = 6,
    SERAPH_RESOURCE_BUSY = 7,
    SERAPH_RESOURCE_UNAVAILABLE = 8
};

struct seraph_resource_result {
    int fd;
    uint16_t status;
    uint64_t size;
    int64_t modified_ns;
};

/* On success returns 0 and transfers ownership of one O_RDONLY, CLOEXEC fd to
 * result. The caller must close it after its resource loader has finished.
 * On failure returns -1, sets errno, and leaves result->fd=-1. A server error
 * also populates result->status. This function never creates a writable file.
 * expected_daemon_uid must be 0 in production; another value is for an isolated
 * fixture daemon. Relative paths follow the protocol's immutable allowlist. */
int seraph_resource_open(const char *socket_name, uint32_t expected_daemon_uid,
                         uint16_t kind, const char *relative_path,
                         int timeout_ms, struct seraph_resource_result *result);

#ifdef __cplusplus
}
#endif

#endif
