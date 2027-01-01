#define _GNU_SOURCE
#include "seraph_resource_integration.h"

#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdatomic.h>
#include <stdio.h>
#include <string.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>

#ifndef RENAME_NOREPLACE
#define RENAME_NOREPLACE 1
#endif

static atomic_uint_fast64_t temporary_sequence = ATOMIC_VAR_INIT(0);

static int hex_key(const char key[33]) {
    if (key[32] != 0) return 0;
    for (size_t i = 0; i < 32; ++i) {
        if ((key[i] >= '0' && key[i] <= '9') ||
            (key[i] >= 'a' && key[i] <= 'f')) continue;
        return 0;
    }
    return 1;
}

static int valid_entry(const struct seraph_resource_unity_index_entry *entry) {
    return hex_key(entry->cache_key) && hex_key(entry->version) &&
        entry->expected_size >= 8 && entry->expected_size <= INT64_MAX &&
        entry->expected_mtime_unix >= 0 && entry->expected_mtime_unix <= INT32_MAX;
}

static int open_child_directory(int parent, const char *name, int create) {
    if (create && mkdirat(parent, name, 0700) != 0 && errno != EEXIST) return -1;
    return openat(parent, name, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
}

static int open_version_directory(int root,
    const struct seraph_resource_unity_index_entry *entry, int create) {
    const char *components[] = { "UnityCache", "Shared", entry->cache_key, entry->version };
    int current = root;
    for (size_t i = 0; i < sizeof(components) / sizeof(components[0]); ++i) {
        int next = open_child_directory(current, components[i], create);
        int saved = errno;
        if (current != root) close(current);
        if (next < 0) { errno = saved; return -1; }
        current = next;
    }
    return current;
}

/* An existing object is preserved without opening its contents or following
 * it. This includes a local delta, a directory and a symlink. */
static int existing_clone_object(int directory,
    struct seraph_resource_index_entry_result *result) {
    struct stat metadata;
    if (fstatat(directory, "__info", &metadata, AT_SYMLINK_NOFOLLOW) == 0) {
        result->outcome = SERAPH_INDEX_PRESERVED_INFO;
        return 1;
    }
    if (errno != ENOENT) return -1;
    if (fstatat(directory, "__data", &metadata, AT_SYMLINK_NOFOLLOW) == 0) {
        result->outcome = SERAPH_INDEX_PRESERVED_LOCAL_DATA;
        return 1;
    }
    return errno == ENOENT ? 0 : -1;
}

static int broker_open(const struct seraph_resource_io_adapter *adapter,
    const char *relative, struct seraph_resource_result *result) {
    return adapter->broker.open_resource(adapter->broker.context,
        adapter->socket_name, adapter->expected_daemon_uid,
        SERAPH_UNITY_BUNDLE, relative, adapter->timeout_ms, result);
}

static int readonly_regular_fd(int fd, const struct stat *metadata) {
    int flags = fcntl(fd, F_GETFL);
    int descriptor_flags = fcntl(fd, F_GETFD);
    if (flags < 0 || descriptor_flags < 0) return -1;
    int invalid = (flags & O_ACCMODE) != O_RDONLY ||
        !(descriptor_flags & FD_CLOEXEC) || !S_ISREG(metadata->st_mode);
#ifdef O_PATH
    invalid |= (flags & O_PATH) != 0;
#endif
    if (invalid) { errno = EPROTO; return -1; }
    return 0;
}

static int same_metadata(const struct stat *a, const struct stat *b) {
    return a->st_dev == b->st_dev && a->st_ino == b->st_ino &&
        a->st_mode == b->st_mode && a->st_size == b->st_size &&
        a->st_mtim.tv_sec == b->st_mtim.tv_sec &&
        a->st_mtim.tv_nsec == b->st_mtim.tv_nsec &&
        a->st_ctim.tv_sec == b->st_ctim.tv_sec &&
        a->st_ctim.tv_nsec == b->st_ctim.tv_nsec;
}

static int validate_source(const struct seraph_resource_io_adapter *adapter,
    const struct seraph_resource_unity_index_entry *entry) {
    char relative[73];
    int length = snprintf(relative, sizeof(relative), "%s/%s/__data",
        entry->cache_key, entry->version);
    if (length != 72) { errno = EINVAL; return -1; }
    struct seraph_resource_result resource = { .fd = -1 };
    int rc = broker_open(adapter, relative, &resource);
    int saved = errno;
    if (rc != 0) {
        if (resource.fd >= 0) close(resource.fd);
        errno = saved ? saved : EIO;
        return -1;
    }
    int fd = resource.fd;
    struct stat before, after;
    unsigned char header[8];
    if (fd < 0 || resource.status != SERAPH_RESOURCE_OK ||
        resource.size != entry->expected_size) { saved = EPROTO; goto done; }
    if (fstat(fd, &before) != 0 || readonly_regular_fd(fd, &before) != 0) {
        saved = errno; goto done;
    }
    if (before.st_size < 0 || (uint64_t)before.st_size != entry->expected_size ||
        before.st_mtim.tv_sec != entry->expected_mtime_unix ||
        before.st_mtim.tv_nsec < 0 || before.st_mtim.tv_nsec >= 1000000000L ||
        resource.modified_ns != entry->expected_mtime_unix * INT64_C(1000000000) +
                                before.st_mtim.tv_nsec) { saved = ESTALE; goto done; }
    ssize_t received;
    do { received = pread(fd, header, sizeof(header), 0); }
    while (received < 0 && errno == EINTR);
    if (received < 0) { saved = errno; goto done; }
    if (received != (ssize_t)sizeof(header) || memcmp(header, "UnityFS\0", 8) != 0) {
        saved = EILSEQ; goto done;
    }
    if (fstat(fd, &after) != 0) { saved = errno; goto done; }
    if (!same_metadata(&before, &after)) { saved = ESTALE; goto done; }
    saved = 0;
done:
    /* Closing a FD must not be retried on EINTR: it may have been released. */
    if (fd >= 0) close(fd);
    errno = saved;
    return saved ? -1 : 0;
}

static void remove_owned_temporary(int directory, const char *name,
                                   const struct stat *identity) {
    struct stat current;
    if (fstatat(directory, name, &current, AT_SYMLINK_NOFOLLOW) == 0 &&
        S_ISREG(current.st_mode) && current.st_dev == identity->st_dev &&
        current.st_ino == identity->st_ino) unlinkat(directory, name, 0);
}

static int publish_no_replace(int directory, const char *temporary) {
#ifdef __NR_renameat2
    return (int)syscall(__NR_renameat2, directory, temporary, directory,
                       "__info", RENAME_NOREPLACE);
#else
    (void)directory; (void)temporary;
    errno = ENOTSUP;
    return -1;
#endif
}

static int write_clone_index(int directory,
    struct seraph_resource_index_entry_result *result) {
    int preserved = existing_clone_object(directory, result);
    if (preserved != 0) return preserved > 0 ? 0 : -1;
    time_t now = time(NULL);
    if (now < 0 || (uint64_t)now > INT32_MAX) { errno = ERANGE; return -1; }
    char contents[64];
    int length = snprintf(contents, sizeof(contents), "-1\n%lld\n1\n__data\n", (long long)now);
    if (length <= 0 || (size_t)length >= sizeof(contents)) { errno = EOVERFLOW; return -1; }
    char temporary[80];
    uint64_t sequence = atomic_fetch_add_explicit(&temporary_sequence, 1, memory_order_relaxed);
    int name_length = snprintf(temporary, sizeof(temporary), ".seraph-info-%ld-%llu",
        (long)getpid(), (unsigned long long)sequence);
    if (name_length <= 0 || (size_t)name_length >= sizeof(temporary)) { errno = EOVERFLOW; return -1; }
    int fd = openat(directory, temporary,
        O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0600);
    if (fd < 0) return -1;
    struct stat identity;
    if (fstat(fd, &identity) != 0) {
        int saved = errno;
        close(fd);
        /* Identity was not acquired; keep the unknown object. */
        errno = saved;
        return -1;
    }
    int saved = 0;
    size_t written = 0;
    while (written < (size_t)length) {
        ssize_t bytes = write(fd, contents + written, (size_t)length - written);
        if (bytes < 0 && errno == EINTR) continue;
        if (bytes <= 0) { saved = bytes == 0 ? EIO : errno; break; }
        written += (size_t)bytes;
    }
    if (!saved && fsync(fd) != 0) saved = errno;
    if (close(fd) != 0 && !saved) saved = errno;
    if (saved) goto fail;

    /* The game may have created an index or local delta during validation. */
    preserved = existing_clone_object(directory, result);
    if (preserved != 0) {
        saved = preserved < 0 ? errno : 0;
        remove_owned_temporary(directory, temporary, &identity);
        errno = saved;
        return preserved < 0 ? -1 : 0;
    }
    if (publish_no_replace(directory, temporary) != 0) {
        saved = errno;
        if (saved == EEXIST) {
            result->outcome = SERAPH_INDEX_PRESERVED_INFO;
            remove_owned_temporary(directory, temporary, &identity);
            errno = 0;
            return 0;
        }
        goto fail;
    }
    result->outcome = SERAPH_INDEX_CREATED;
    result->index_created = 1;
    result->directory_sync_succeeded = fsync(directory) == 0;
    errno = 0;
    return 0;
fail:
    remove_owned_temporary(directory, temporary, &identity);
    errno = saved;
    return -1;
}

static void process_entry(const struct seraph_resource_io_adapter *adapter, int root,
    const struct seraph_resource_unity_index_entry *entry,
    struct seraph_resource_index_entry_result *result) {
    if (!valid_entry(entry)) {
        result->outcome = SERAPH_INDEX_REJECTED_ENTRY;
        result->error_number = EINVAL;
        return;
    }
    int directory = open_version_directory(root, entry, 0);
    if (directory >= 0) {
        int preserved = existing_clone_object(directory, result);
        int saved = errno;
        close(directory);
        if (preserved > 0) return;
        if (preserved < 0) {
            result->outcome = SERAPH_INDEX_CLONE_FAILED;
            result->error_number = saved;
            return;
        }
    } else if (errno != ENOENT) {
        result->outcome = SERAPH_INDEX_CLONE_FAILED;
        result->error_number = errno;
        return;
    }
    if (validate_source(adapter, entry) != 0) {
        result->outcome = SERAPH_INDEX_SOURCE_FAILED;
        result->error_number = errno;
        return;
    }
    result->source_header_verified = 1;
    directory = open_version_directory(root, entry, 1);
    if (directory < 0) {
        result->outcome = SERAPH_INDEX_CLONE_FAILED;
        result->error_number = errno;
        return;
    }
    if (write_clone_index(directory, result) != 0) {
        result->outcome = SERAPH_INDEX_CLONE_FAILED;
        result->error_number = errno;
    }
    close(directory);
}

int seraph_resource_index_initialize_batch(
    const struct seraph_resource_index_config *config,
    const struct seraph_resource_unity_index_entry *entries, size_t count,
    struct seraph_resource_index_entry_result *entry_results,
    struct seraph_resource_index_batch_result *batch_result) {
    if (!batch_result) { errno = EINVAL; return -1; }
    memset(batch_result, 0, sizeof(*batch_result));
    if (!config || config->abi_version != SERAPH_RESOURCE_INTEGRATION_ABI ||
        config->bootstrap_verified != 1 || config->clone_uid != (uint32_t)getuid() ||
        count > SERAPH_RESOURCE_INDEX_MAX_BATCH || (count && (!entries || !entry_results))) {
        errno = EINVAL; return -1;
    }
#ifndef SERAPH_RESOURCE_INTEGRATION_FIXTURE
    if (config->fixture_broker) { errno = EPERM; return -1; }
#endif
    struct seraph_resource_io_adapter adapter;
    if (seraph_resource_io_init(&adapter, &config->io, NULL, config->fixture_broker) != 0) return -1;
    int root = open(config->io.clone_files_root, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (root < 0) return -1;
    for (size_t i = 0; i < count; ++i) {
        struct seraph_resource_index_entry_result *result = &entry_results[i];
        memset(result, 0, sizeof(*result));
        if (config->is_cancelled && config->is_cancelled(config->cancel_context)) {
            result->outcome = SERAPH_INDEX_CANCELLED;
            result->error_number = ECANCELED;
        } else process_entry(&adapter, root, &entries[i], result);
        batch_result->processed++;
        batch_result->source_verified += result->source_header_verified ? 1 : 0;
        switch (result->outcome) {
        case SERAPH_INDEX_CREATED: batch_result->created++; break;
        case SERAPH_INDEX_PRESERVED_INFO: batch_result->preserved_info++; break;
        case SERAPH_INDEX_PRESERVED_LOCAL_DATA: batch_result->preserved_local_data++; break;
        case SERAPH_INDEX_REJECTED_ENTRY: batch_result->rejected++; break;
        case SERAPH_INDEX_SOURCE_FAILED: batch_result->source_failed++; break;
        case SERAPH_INDEX_CLONE_FAILED: batch_result->clone_failed++; break;
        case SERAPH_INDEX_CANCELLED: batch_result->cancelled++; break;
        }
    }
    close(root);
    errno = 0;
    return 0;
}
