#ifndef SERAPH_RESOURCE_IO_ADAPTER_H
#define SERAPH_RESOURCE_IO_ADAPTER_H

#include "seraph_resource_client.h"

#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <sys/stat.h>
#include <sys/types.h>

#ifdef __cplusplus
extern "C" {
#endif

enum {
    SERAPH_RESOURCE_IO_ROOT_LIMIT = 512,
    SERAPH_RESOURCE_IO_SOCKET_LIMIT = 80
};

struct seraph_resource_io_config {
    /* Obtain this exact absolute path from the coexistence application's
     * Android Context. It must end in
     * /Android/data/com.heavenburnsred.seraph/files, without a trailing slash. */
    const char *clone_files_root;
    const char *socket_name;
    uint32_t expected_daemon_uid;
    int timeout_ms;
};

/* These callbacks call the original, unmodified clone I/O implementation.
 * A future scoped PLT/GOT integration must supply its saved originals rather
 * than callbacks that re-enter the hook. All callbacks are mandatory when an
 * override is supplied. Context and callbacks must outlive the adapter and be
 * safe for concurrent calls. The adapter never modifies this table. */
struct seraph_resource_io_ops {
    void *context;
    int (*open_file)(void *, const char *, int, mode_t);
    FILE *(*open_stream)(void *, const char *, const char *);
    FILE *(*fd_stream)(void *, int, const char *);
    int (*stat_file)(void *, const char *, struct stat *);
    int (*lstat_file)(void *, const char *, struct stat *);
    int (*access_file)(void *, const char *, int);
    int (*stat_fd)(void *, int, struct stat *);
    int (*fcntl_fd)(void *, int, int, int);
    int (*close_fd)(void *, int);
};

/* NULL selects the verified SCM_RIGHTS client. A replacement is intended for
 * isolated fixtures or for recording per-resource diagnostics around that
 * client. It must preserve the client's FD ownership and errno contract. */
struct seraph_resource_io_broker {
    void *context;
    int (*open_resource)(void *, const char *, uint32_t, uint16_t,
                         const char *, int, struct seraph_resource_result *);
};

/* Treat fields as private after initialization. No heap allocation or global
 * hook state is used; one immutable adapter can serve concurrent callers. */
struct seraph_resource_io_adapter {
    uint32_t initialized;
    char clone_files_root[SERAPH_RESOURCE_IO_ROOT_LIMIT + 1];
    char socket_name[SERAPH_RESOURCE_IO_SOCKET_LIMIT + 1];
    size_t root_length;
    uint32_t expected_daemon_uid;
    int timeout_ms;
    struct seraph_resource_io_ops real;
    struct seraph_resource_io_broker broker;
};

struct seraph_resource_io_path {
    uint16_t kind;
    /* Borrowed from the input path; valid only while that input remains valid. */
    const char *relative_path;
};

void seraph_resource_io_default_ops(struct seraph_resource_io_ops *ops);

/* Call only after the application's package, signature, version and library
 * fingerprint gates have passed. This function validates configuration, not
 * those runtime gates. NULL real_ops selects normal libc calls; NULL broker
 * requires expected_daemon_uid=0. Success returns 0, failure -1 with errno. */
int seraph_resource_io_init(struct seraph_resource_io_adapter *adapter,
                           const struct seraph_resource_io_config *config,
                           const struct seraph_resource_io_ops *real_ops,
                           const struct seraph_resource_io_broker *broker);

/* Returns 1 for an allowlisted resource, 0 for any other path, or -1/EINVAL
 * for an invalid API argument. It does not normalize paths or touch the disk. */
int seraph_resource_io_classify(const struct seraph_resource_io_adapter *adapter,
                               const char *path,
                               struct seraph_resource_io_path *resource);

/* Each operation calls original clone I/O first. Only ENOENT, an exact
 * allowlisted path and a supported pure-read operation can request a broker
 * FD. Other failures, all writes, __info, catalogs and saves use clone I/O.
 * The caller passes mode=0 when open's flags do not require a creation mode.
 * A fallback open transfers a readonly, regular, CLOEXEC FD to the caller.
 * A fallback fopen transfers it directly through fdopen; fclose owns cleanup.
 * No /proc/self/fd path is reopened, and no hook is installed by this library. */
int seraph_resource_io_open(const struct seraph_resource_io_adapter *adapter,
                           const char *path, int flags, mode_t mode);
FILE *seraph_resource_io_fopen(const struct seraph_resource_io_adapter *adapter,
                              const char *path, const char *mode);
int seraph_resource_io_stat(const struct seraph_resource_io_adapter *adapter,
                           const char *path, struct stat *buffer);
int seraph_resource_io_lstat(const struct seraph_resource_io_adapter *adapter,
                            const char *path, struct stat *buffer);
int seraph_resource_io_access(const struct seraph_resource_io_adapter *adapter,
                             const char *path, int mode);

#ifdef __cplusplus
}
#endif

#endif
