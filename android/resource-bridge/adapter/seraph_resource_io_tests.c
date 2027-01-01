#define _GNU_SOURCE
#include "seraph_resource_io_adapter.h"

#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

static const char sound_key[] = "0123456789ABCDEF0123456789ABCDEF";
static const char bundle_relative[] =
    "0123456789abcdef0123456789abcdef/fedcba9876543210fedcba9876543210/__data";
static const unsigned char sound_bytes[] = "@UTFfixture-sound";
static const unsigned char bundle_bytes[] = "UnityFS\0fixture-bundle";

enum broker_behavior {
    BROKER_NORMAL, BROKER_ERROR, BROKER_ERROR_WITH_FD, BROKER_WRITABLE,
    BROKER_PIPE, BROKER_BAD_SIZE, BROKER_BAD_STATUS, BROKER_NO_FD, BROKER_OVERSIZED,
    BROKER_PATH
};

struct fixture {
    char base[384], root[513], sound[640], bundle[640];
    char source_sound[448], source_bundle[448], directories[9][640];
    unsigned directory_count;
    struct seraph_resource_io_adapter adapter;
    struct seraph_resource_io_ops ops;
    struct seraph_resource_io_broker broker;
    unsigned open_calls, stream_calls, fd_stream_calls, stat_calls, lstat_calls;
    unsigned access_calls, stat_fd_calls, close_calls, broker_calls;
    int local_error, fdopen_error, stat_fd_fail_call, fcntl_fail_command;
    int last_flags, last_access_mode, last_fd;
    mode_t last_mode;
    uint16_t last_kind, broker_status;
    int broker_error;
    enum broker_behavior behavior;
    char last_path[768], last_relative[97];
};

#define CHECK(condition) do { \
    if (!(condition)) { \
        fprintf(stderr, "FAIL %s:%d: %s (errno=%d)\n", __func__, __LINE__, #condition, errno); \
        return -1; \
    } \
} while (0)

static void remember_path(struct fixture *f, const char *path) {
    snprintf(f->last_path, sizeof(f->last_path), "%s", path);
}

static int fixture_open(void *context, const char *path, int flags, mode_t mode) {
    struct fixture *f = context;
    ++f->open_calls;
    f->last_flags = flags;
    f->last_mode = mode;
    remember_path(f, path);
    if (f->local_error) { errno = f->local_error; return -1; }
    return open(path, flags, mode);
}

static FILE *fixture_fopen(void *context, const char *path, const char *mode) {
    struct fixture *f = context;
    ++f->stream_calls;
    remember_path(f, path);
    if (f->local_error) { errno = f->local_error; return NULL; }
    return fopen(path, mode);
}

static FILE *fixture_fdopen(void *context, int fd, const char *mode) {
    struct fixture *f = context;
    ++f->fd_stream_calls;
    if (f->fdopen_error) { errno = f->fdopen_error; return NULL; }
    return fdopen(fd, mode);
}

static int fixture_stat(void *context, const char *path, struct stat *buffer) {
    struct fixture *f = context;
    ++f->stat_calls;
    remember_path(f, path);
    if (f->local_error) { errno = f->local_error; return -1; }
    return stat(path, buffer);
}

static int fixture_lstat(void *context, const char *path, struct stat *buffer) {
    struct fixture *f = context;
    ++f->lstat_calls;
    remember_path(f, path);
    if (f->local_error) { errno = f->local_error; return -1; }
    return lstat(path, buffer);
}

static int fixture_access(void *context, const char *path, int mode) {
    struct fixture *f = context;
    ++f->access_calls;
    f->last_access_mode = mode;
    remember_path(f, path);
    if (f->local_error) { errno = f->local_error; return -1; }
    return access(path, mode);
}

static int fixture_fstat(void *context, int fd, struct stat *buffer) {
    struct fixture *f = context;
    ++f->stat_fd_calls;
    if (f->stat_fd_fail_call == (int)f->stat_fd_calls) { errno = EIO; return -1; }
    return fstat(fd, buffer);
}

static int fixture_fcntl(void *context, int fd, int command, int argument) {
    struct fixture *f = context;
    if (f->fcntl_fail_command == command) { errno = EMFILE; return -1; }
    return fcntl(fd, command, argument);
}

static int fixture_close(void *context, int fd) {
    struct fixture *f = context;
    ++f->close_calls;
    int rc = close(fd);
    /* An original callback's side effects must not overwrite a useful error. */
    if (rc == 0) errno = EINTR;
    return rc;
}

static int fixture_broker(void *context, const char *socket_name, uint32_t uid,
                          uint16_t kind, const char *relative_path, int timeout,
                          struct seraph_resource_result *result) {
    struct fixture *f = context;
    ++f->broker_calls;
    f->last_kind = kind;
    snprintf(f->last_relative, sizeof(f->last_relative), "%s", relative_path);
    *result = (struct seraph_resource_result) { .fd = -1, .status = SERAPH_RESOURCE_UNAVAILABLE };
    if (strcmp(socket_name, "@seraph.resources.fixture") != 0 || uid != 0 || timeout != 2000) {
        errno = EINVAL; return -1;
    }
    const char *source;
    if (kind == SERAPH_SOUND && strcmp(relative_path, sound_key) == 0) source = f->source_sound;
    else if (kind == SERAPH_UNITY_BUNDLE && strcmp(relative_path, bundle_relative) == 0) source = f->source_bundle;
    else { result->status = SERAPH_RESOURCE_NOT_FOUND; errno = ENOENT; return -1; }
    if (f->behavior == BROKER_ERROR) {
        result->status = f->broker_status;
        errno = f->broker_error;
        return -1;
    }
    if (f->behavior == BROKER_NO_FD) { result->status = SERAPH_RESOURCE_OK; return 0; }
    int fd;
    if (f->behavior == BROKER_PIPE) {
        int ends[2];
        if (pipe(ends) != 0) return -1;
        fd = ends[0];
        close(ends[1]);
    } else {
        int flags = f->behavior == BROKER_WRITABLE ? O_RDWR : O_RDONLY;
#ifdef O_PATH
        if (f->behavior == BROKER_PATH) flags = O_PATH;
#endif
        fd = open(source, flags);
        if (fd < 0) return -1;
    }
    struct stat buffer;
    if (fstat(fd, &buffer) != 0) { int error = errno; close(fd); errno = error; return -1; }
    f->last_fd = fd;
    result->fd = fd;
    result->status = SERAPH_RESOURCE_OK;
    result->size = (uint64_t)buffer.st_size;
    if (f->behavior == BROKER_ERROR_WITH_FD) {
        result->status = SERAPH_RESOURCE_UNAVAILABLE;
        errno = ETIMEDOUT;
        return -1;
    }
    if (f->behavior == BROKER_BAD_SIZE) ++result->size;
    if (f->behavior == BROKER_BAD_STATUS) result->status = SERAPH_RESOURCE_NOT_FOUND;
    if (f->behavior == BROKER_OVERSIZED) result->size = UINT64_MAX;
    return 0;
}

static int write_new_file(const char *path, const unsigned char *bytes, size_t length) {
    int fd = open(path, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0600);
    if (fd < 0) return -1;
    size_t offset = 0;
    while (offset < length) {
        ssize_t written = write(fd, bytes + offset, length - offset);
        if (written < 0 && errno == EINTR) continue;
        if (written <= 0) { int error = errno; close(fd); errno = error; return -1; }
        offset += (size_t)written;
    }
    return close(fd);
}

static int read_equals(int fd, const unsigned char *bytes, size_t length) {
    unsigned char buffer[64];
    if (length > sizeof(buffer)) return 0;
    return pread(fd, buffer, length, 0) == (ssize_t)length && memcmp(buffer, bytes, length) == 0;
}

static int source_unchanged(struct fixture *f) {
    int fd = open(f->source_sound, O_RDONLY | O_CLOEXEC);
    if (fd < 0) return 0;
    int okay = read_equals(fd, sound_bytes, sizeof(sound_bytes) - 1);
    close(fd);
    fd = open(f->source_bundle, O_RDONLY | O_CLOEXEC);
    if (fd < 0) return 0;
    okay = okay && read_equals(fd, bundle_bytes, sizeof(bundle_bytes) - 1);
    close(fd);
    return okay;
}

static int fixture_init(struct fixture *f) {
    memset(f, 0, sizeof(*f));
    f->last_fd = -1;
    f->fcntl_fail_command = -1;
    const char *tmp = getenv("TMPDIR");
#ifdef __ANDROID__
    if (!tmp) tmp = "/data/local/tmp";
#else
    if (!tmp) tmp = "/tmp";
#endif
    /* All writes belong to a newly-created fixture, never an application's
     * existing resource or save tree. No test contacts a production daemon. */
    if (tmp[0] != '/' || strlen(tmp) > 240 || strstr(tmp, "/Android/data/")) { errno = EINVAL; return -1; }
    snprintf(f->base, sizeof(f->base), "%s/seraph-io-fixture-XXXXXX", tmp);
    if (!mkdtemp(f->base)) return -1;
    snprintf(f->root, sizeof(f->root), "%s/Android/data/com.heavenburnsred.seraph/files", f->base);
    snprintf(f->sound, sizeof(f->sound), "%s/Sound/%s", f->root, sound_key);
    snprintf(f->bundle, sizeof(f->bundle), "%s/UnityCache/Shared/%s", f->root, bundle_relative);
    snprintf(f->source_sound, sizeof(f->source_sound), "%s/source-sound", f->base);
    snprintf(f->source_bundle, sizeof(f->source_bundle), "%s/source-bundle", f->base);
    const char *suffixes[] = {
        "/Android", "/Android/data", "/Android/data/com.heavenburnsred.seraph",
        "/Android/data/com.heavenburnsred.seraph/files",
        "/Android/data/com.heavenburnsred.seraph/files/Sound",
        "/Android/data/com.heavenburnsred.seraph/files/UnityCache",
        "/Android/data/com.heavenburnsred.seraph/files/UnityCache/Shared",
        "/Android/data/com.heavenburnsred.seraph/files/UnityCache/Shared/0123456789abcdef0123456789abcdef",
        "/Android/data/com.heavenburnsred.seraph/files/UnityCache/Shared/0123456789abcdef0123456789abcdef/fedcba9876543210fedcba9876543210"
    };
    for (size_t i = 0; i < sizeof(suffixes) / sizeof(suffixes[0]); ++i) {
        snprintf(f->directories[i], sizeof(f->directories[i]), "%s%s", f->base, suffixes[i]);
        if (mkdir(f->directories[i], 0700) != 0) return -1;
        ++f->directory_count;
    }
    if (write_new_file(f->source_sound, sound_bytes, sizeof(sound_bytes) - 1) != 0 ||
        write_new_file(f->source_bundle, bundle_bytes, sizeof(bundle_bytes) - 1) != 0) return -1;
    f->ops = (struct seraph_resource_io_ops) {
        .context = f, .open_file = fixture_open, .open_stream = fixture_fopen,
        .fd_stream = fixture_fdopen, .stat_file = fixture_stat, .lstat_file = fixture_lstat,
        .access_file = fixture_access, .stat_fd = fixture_fstat,
        .fcntl_fd = fixture_fcntl, .close_fd = fixture_close
    };
    f->broker = (struct seraph_resource_io_broker) { .context = f, .open_resource = fixture_broker };
    struct seraph_resource_io_config config = {
        .clone_files_root = f->root, .socket_name = "@seraph.resources.fixture",
        .expected_daemon_uid = 0, .timeout_ms = 2000
    };
    return seraph_resource_io_init(&f->adapter, &config, &f->ops, &f->broker);
}

static int fixture_destroy(struct fixture *f) {
    if (f->last_fd >= 0 && fcntl(f->last_fd, F_GETFD) >= 0) close(f->last_fd);
    if (f->sound[0]) unlink(f->sound);
    if (f->bundle[0]) unlink(f->bundle);
    if (f->source_sound[0]) unlink(f->source_sound);
    if (f->source_bundle[0]) unlink(f->source_bundle);
    while (f->directory_count) {
        --f->directory_count;
        if (rmdir(f->directories[f->directory_count]) != 0) return -1;
    }
    return f->base[0] ? rmdir(f->base) : 0;
}

static int fd_closed(int fd) {
    errno = 0;
    return fd >= 0 && fcntl(fd, F_GETFD) == -1 && errno == EBADF;
}

static int test_configuration_and_arguments(struct fixture *f) {
    struct seraph_resource_io_adapter adapter;
    char root[513], socket_name[81];
    snprintf(root, sizeof(root), "%s", f->root);
    snprintf(socket_name, sizeof(socket_name), "@seraph.resources.fixture");
    struct seraph_resource_io_config config = { root, socket_name, 0, 2000 };
    CHECK(seraph_resource_io_init(&adapter, &config, &f->ops, &f->broker) == 0);
    root[1] = 'X'; socket_name[1] = 'X';
    CHECK(strcmp(adapter.clone_files_root, f->root) == 0);
    CHECK(strcmp(adapter.socket_name, "@seraph.resources.fixture") == 0);
    const char *bad_roots[] = {
        "/storage/emulated/0/Android/data/com.heavenburnsred/files",
        "storage/emulated/0/Android/data/com.heavenburnsred.seraph/files",
        "/storage/emulated/0/Android/data/com.heavenburnsred.seraph/files/",
        "/storage//emulated/0/Android/data/com.heavenburnsred.seraph/files",
        "/storage/../emulated/0/Android/data/com.heavenburnsred.seraph/files",
        "/storage/./emulated/0/Android/data/com.heavenburnsred.seraph/files",
        "/storage\\emulated/0/Android/data/com.heavenburnsred.seraph/files"
    };
    config.socket_name = "@seraph.resources.fixture";
    for (size_t i = 0; i < sizeof(bad_roots) / sizeof(bad_roots[0]); ++i) {
        config.clone_files_root = bad_roots[i];
        CHECK(seraph_resource_io_init(&adapter, &config, &f->ops, &f->broker) == -1 && errno == EINVAL);
        CHECK(adapter.initialized == 0);
    }
    config.clone_files_root = f->root;
    config.expected_daemon_uid = 2000;
    CHECK(seraph_resource_io_init(&adapter, &config, &f->ops, NULL) == -1 && errno == EINVAL);
    config.expected_daemon_uid = 0;
    CHECK(seraph_resource_io_init(&adapter, &config, NULL, NULL) == 0);
    config.timeout_ms = 0;
    CHECK(seraph_resource_io_init(&adapter, &config, &f->ops, &f->broker) == -1 && errno == EINVAL);
    config.timeout_ms = 30001;
    CHECK(seraph_resource_io_init(&adapter, &config, &f->ops, &f->broker) == -1 && errno == EINVAL);
    config.timeout_ms = 2000;
    config.socket_name = "@seraph/resources";
    CHECK(seraph_resource_io_init(&adapter, &config, &f->ops, &f->broker) == -1 && errno == EINVAL);
    config.socket_name = "@seraph.resources.fixture";
    struct seraph_resource_io_ops incomplete = f->ops;
    incomplete.close_fd = NULL;
    CHECK(seraph_resource_io_init(&adapter, &config, &incomplete, &f->broker) == -1 && errno == EINVAL);
    struct seraph_resource_io_broker invalid_broker = {0};
    CHECK(seraph_resource_io_init(&adapter, &config, &f->ops, &invalid_broker) == -1 && errno == EINVAL);
    CHECK(seraph_resource_io_init(NULL, &config, NULL, NULL) == -1 && errno == EINVAL);
    struct stat buffer;
    struct seraph_resource_io_path match;
    CHECK(seraph_resource_io_open(&adapter, f->sound, O_RDONLY, 0) == -1 && errno == EINVAL);
    CHECK(seraph_resource_io_open(NULL, f->sound, O_RDONLY, 0) == -1 && errno == EINVAL);
    CHECK(seraph_resource_io_open(&f->adapter, NULL, O_RDONLY, 0) == -1 && errno == EINVAL);
    CHECK(!seraph_resource_io_fopen(&f->adapter, f->sound, NULL) && errno == EINVAL);
    CHECK(!seraph_resource_io_fopen(NULL, f->sound, "rb") && errno == EINVAL);
    CHECK(seraph_resource_io_stat(&f->adapter, f->sound, NULL) == -1 && errno == EINVAL);
    CHECK(seraph_resource_io_lstat(NULL, f->sound, &buffer) == -1 && errno == EINVAL);
    CHECK(seraph_resource_io_access(NULL, f->sound, R_OK) == -1 && errno == EINVAL);
    CHECK(seraph_resource_io_classify(&f->adapter, NULL, &match) == -1 && errno == EINVAL);
    CHECK(seraph_resource_io_classify(&f->adapter, f->sound, NULL) == -1 && errno == EINVAL);
    CHECK(f->broker_calls == 0 && f->open_calls == 0 && f->stream_calls == 0);
    return 0;
}

static int test_path_allowlist(struct fixture *f) {
    struct seraph_resource_io_path match;
    CHECK(seraph_resource_io_classify(&f->adapter, f->sound, &match) == 1);
    CHECK(match.kind == SERAPH_SOUND && strcmp(match.relative_path, sound_key) == 0);
    CHECK(seraph_resource_io_classify(&f->adapter, f->bundle, &match) == 1);
    CHECK(match.kind == SERAPH_UNITY_BUNDLE && strcmp(match.relative_path, bundle_relative) == 0);
    const char *excluded[] = {
        "/Sound/0123456789abcdef0123456789abcdef", "/Sound/0123456789ABCDEf0123456789ABCDEF",
        "/Sound/0123456789ABCDEF0123456789ABCDEF.extra", "/Sound//0123456789ABCDEF0123456789ABCDEF",
        "/Sound/../Sound/0123456789ABCDEF0123456789ABCDEF", "/Sound/%2e%2e/0123456789ABCDEF0123456789ABCDEF",
        "/Sound\\0123456789ABCDEF0123456789ABCDEF", "/Sound/0123456789ABCDEF0123456789ABCDEF/",
        "/UnityCache/Shared/0123456789ABCDEF0123456789ABCDEF/fedcba9876543210fedcba9876543210/__data",
        "/UnityCache/Shared/0123456789abcdef0123456789abcdef/fedcba9876543210fedcba9876543210/__info",
        "/UnityCache/Shared/0123456789abcdef0123456789abcdef/fedcba9876543210fedcba9876543210/__data/child",
        "/UnityCache/Shared/0123456789abcdef0123456789abcdef/fedcba9876543210fedcba9876543210/catalog",
        "/catalog.json", "/_bcdb0000", "/DeltaComm/account.db", "/Sound", ""
    };
    f->local_error = ENOENT;
    for (size_t i = 0; i < sizeof(excluded) / sizeof(excluded[0]); ++i) {
        char path[768];
        snprintf(path, sizeof(path), "%s%s", f->root, excluded[i]);
        CHECK(seraph_resource_io_classify(&f->adapter, path, &match) == 0);
        CHECK(match.kind == 0 && !match.relative_path);
        struct stat buffer;
        CHECK(seraph_resource_io_open(&f->adapter, path, O_RDONLY, 0) == -1 && errno == ENOENT);
        CHECK(strcmp(f->last_path, path) == 0);
        CHECK(!seraph_resource_io_fopen(&f->adapter, path, "rb") && errno == ENOENT);
        CHECK(seraph_resource_io_stat(&f->adapter, path, &buffer) == -1 && errno == ENOENT);
        CHECK(seraph_resource_io_lstat(&f->adapter, path, &buffer) == -1 && errno == ENOENT);
        CHECK(seraph_resource_io_access(&f->adapter, path, R_OK) == -1 && errno == ENOENT);
    }
    const char *outside = "/storage/emulated/0/Android/data/com.heavenburnsred/files/Sound/0123456789ABCDEF0123456789ABCDEF";
    CHECK(seraph_resource_io_classify(&f->adapter, outside, &match) == 0);
    /* Forced original callback error: this does not read the official path. */
    CHECK(seraph_resource_io_open(&f->adapter, outside, O_RDONLY, 0) == -1 && errno == ENOENT);
    char sibling[768];
    snprintf(sibling, sizeof(sibling), "%s.extra/Sound/%s", f->root, sound_key);
    CHECK(seraph_resource_io_classify(&f->adapter, sibling, &match) == 0);
    CHECK(seraph_resource_io_classify(&f->adapter, "Sound/0123456789ABCDEF0123456789ABCDEF", &match) == 0);
    CHECK(f->broker_calls == 0);
    return 0;
}

static int test_sound_fd_and_write_guard(struct fixture *f) {
    int fd = seraph_resource_io_open(&f->adapter, f->sound,
        O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK, 0);
    CHECK(fd >= 0 && fd == f->last_fd && f->broker_calls == 1 && f->open_calls == 1);
    CHECK(f->last_kind == SERAPH_SOUND && strcmp(f->last_relative, sound_key) == 0);
    CHECK((fcntl(fd, F_GETFL) & O_ACCMODE) == O_RDONLY);
    CHECK(fcntl(fd, F_GETFD) & FD_CLOEXEC);
    CHECK(read_equals(fd, sound_bytes, sizeof(sound_bytes) - 1));
    CHECK(lseek(fd, 4, SEEK_SET) == 4);
    unsigned char bytes[8];
    CHECK(read(fd, bytes, 7) == 7 && memcmp(bytes, "fixture", 7) == 0);
    CHECK(write(fd, "X", 1) == -1 && errno == EBADF);
    size_t length = sizeof(sound_bytes) - 1;
    void *shared = mmap(NULL, length, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    CHECK(shared == MAP_FAILED && (errno == EACCES || errno == EPERM));
    unsigned char *private = mmap(NULL, length, PROT_READ | PROT_WRITE, MAP_PRIVATE, fd, 0);
    CHECK(private != MAP_FAILED && memcmp(private, sound_bytes, length) == 0);
    private[0] = 'X';
    CHECK(read_equals(fd, sound_bytes, length));
    CHECK(munmap(private, length) == 0);
    CHECK(close(fd) == 0 && fd_closed(fd));
    CHECK(source_unchanged(f));
    return 0;
}

static int test_unity_fd(struct fixture *f) {
    int fd = seraph_resource_io_open(&f->adapter, f->bundle, O_RDONLY, 0);
    CHECK(fd >= 0 && f->last_kind == SERAPH_UNITY_BUNDLE);
    CHECK(strcmp(f->last_relative, bundle_relative) == 0);
    CHECK(read_equals(fd, bundle_bytes, sizeof(bundle_bytes) - 1));
    CHECK(close(fd) == 0 && fd_closed(fd));
    return 0;
}

static int test_readonly_stdio(struct fixture *f) {
    const char *modes[] = { "r", "rb", "re", "rbe", "reb" };
    for (size_t i = 0; i < sizeof(modes) / sizeof(modes[0]); ++i) {
        FILE *stream = seraph_resource_io_fopen(&f->adapter, f->sound, modes[i]);
        CHECK(stream && fileno(stream) == f->last_fd);
        CHECK(fcntl(fileno(stream), F_GETFD) & FD_CLOEXEC);
        unsigned char buffer[64];
        CHECK(fread(buffer, 1, sizeof(sound_bytes) - 1, stream) == sizeof(sound_bytes) - 1);
        CHECK(memcmp(buffer, sound_bytes, sizeof(sound_bytes) - 1) == 0);
        CHECK(fseek(stream, 4, SEEK_SET) == 0 && ftell(stream) == 4);
        int fd = fileno(stream);
        CHECK(fclose(stream) == 0 && fd_closed(fd));
    }
    CHECK(f->stream_calls == 5 && f->fd_stream_calls == 5 && f->broker_calls == 5 && f->close_calls == 0);
    CHECK(source_unchanged(f));
    return 0;
}

static int test_local_resources_take_priority(struct fixture *f) {
    static const unsigned char local[] = "CLONE-new-resource";
    CHECK(write_new_file(f->sound, local, sizeof(local) - 1) == 0);
    CHECK(write_new_file(f->bundle, local, sizeof(local) - 1) == 0);
    int fd = seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0);
    CHECK(fd >= 0 && read_equals(fd, local, sizeof(local) - 1));
    CHECK(close(fd) == 0);
    fd = seraph_resource_io_open(&f->adapter, f->bundle, O_RDONLY, 0);
    CHECK(fd >= 0 && read_equals(fd, local, sizeof(local) - 1));
    CHECK(close(fd) == 0);
    FILE *stream = seraph_resource_io_fopen(&f->adapter, f->sound, "rb");
    CHECK(stream);
    unsigned char bytes[64];
    CHECK(fread(bytes, 1, sizeof(local) - 1, stream) == sizeof(local) - 1);
    CHECK(memcmp(bytes, local, sizeof(local) - 1) == 0 && fclose(stream) == 0);
    struct stat buffer;
    CHECK(seraph_resource_io_stat(&f->adapter, f->sound, &buffer) == 0 && buffer.st_size == (off_t)(sizeof(local) - 1));
    CHECK(seraph_resource_io_lstat(&f->adapter, f->bundle, &buffer) == 0 && S_ISREG(buffer.st_mode));
    CHECK(seraph_resource_io_access(&f->adapter, f->sound, R_OK | W_OK) == 0);
    fd = seraph_resource_io_open(&f->adapter, f->sound, O_RDWR, 0);
    CHECK(fd >= 0 && pwrite(fd, "LOCAL", 5, 0) == 5 && close(fd) == 0);
    CHECK(f->broker_calls == 0 && f->fd_stream_calls == 0 && source_unchanged(f));
    return 0;
}

static int test_writes_and_unsupported_modes(struct fixture *f) {
    f->local_error = ENOENT;
    const int flags[] = {
        O_WRONLY, O_RDWR, O_RDONLY | O_CREAT, O_RDONLY | O_TRUNC,
        O_RDONLY | O_APPEND, O_RDONLY | O_EXCL, O_RDONLY | O_DIRECTORY,
#ifdef O_PATH
        O_PATH,
#endif
#ifdef O_TMPFILE
        O_TMPFILE | O_RDONLY,
#endif
        O_RDONLY | O_SYNC
    };
    for (size_t i = 0; i < sizeof(flags) / sizeof(flags[0]); ++i) {
        CHECK(seraph_resource_io_open(&f->adapter, f->sound, flags[i], 0640) == -1 && errno == ENOENT);
        CHECK(f->last_flags == flags[i] && f->last_mode == 0640 && strcmp(f->last_path, f->sound) == 0);
    }
    const char *modes[] = { "r+", "rb+", "r+b", "w", "wb", "w+", "a", "ab", "a+", "rx", "rm", "rt", "rbb", "" };
    for (size_t i = 0; i < sizeof(modes) / sizeof(modes[0]); ++i)
        CHECK(!seraph_resource_io_fopen(&f->adapter, f->sound, modes[i]) && errno == ENOENT);
    CHECK(f->broker_calls == 0 && f->fd_stream_calls == 0 && source_unchanged(f));
    return 0;
}

static int test_access_permission_scope(struct fixture *f) {
    f->local_error = ENOENT;
    const int modes[] = { W_OK, X_OK, R_OK | W_OK, R_OK | X_OK, W_OK | X_OK, 8, -1 };
    for (size_t i = 0; i < sizeof(modes) / sizeof(modes[0]); ++i) {
        CHECK(seraph_resource_io_access(&f->adapter, f->sound, modes[i]) == -1 && errno == ENOENT);
        CHECK(f->last_access_mode == modes[i]);
    }
    CHECK(f->broker_calls == 0);
    return 0;
}

static int test_local_errors_are_preserved(struct fixture *f) {
    const int errors[] = { EACCES, EPERM, ELOOP, ENOTDIR, EMFILE, EIO };
    for (size_t i = 0; i < sizeof(errors) / sizeof(errors[0]); ++i) {
        f->local_error = errors[i];
        struct stat buffer;
        CHECK(seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0) == -1 && errno == errors[i]);
        CHECK(!seraph_resource_io_fopen(&f->adapter, f->sound, "rb") && errno == errors[i]);
        CHECK(seraph_resource_io_stat(&f->adapter, f->sound, &buffer) == -1 && errno == errors[i]);
        CHECK(seraph_resource_io_lstat(&f->adapter, f->sound, &buffer) == -1 && errno == errors[i]);
        CHECK(seraph_resource_io_access(&f->adapter, f->sound, R_OK) == -1 && errno == errors[i]);
    }
    CHECK(f->broker_calls == 0);
    return 0;
}

static int test_metadata_and_access_close_fd(struct fixture *f) {
    struct stat buffer;
    CHECK(seraph_resource_io_stat(&f->adapter, f->sound, &buffer) == 0);
    CHECK(S_ISREG(buffer.st_mode) && buffer.st_size == (off_t)(sizeof(sound_bytes) - 1) && fd_closed(f->last_fd));
    CHECK(seraph_resource_io_lstat(&f->adapter, f->bundle, &buffer) == 0);
    CHECK(S_ISREG(buffer.st_mode) && buffer.st_size == (off_t)(sizeof(bundle_bytes) - 1) && fd_closed(f->last_fd));
    CHECK(seraph_resource_io_access(&f->adapter, f->sound, F_OK) == 0 && fd_closed(f->last_fd));
    CHECK(seraph_resource_io_access(&f->adapter, f->sound, R_OK) == 0 && fd_closed(f->last_fd));
    CHECK(f->broker_calls == 4 && f->close_calls == 4 && f->stat_fd_calls == 6);
    return 0;
}

static int test_broker_errors_are_preserved(struct fixture *f) {
    const struct { uint16_t status; int error; } errors[] = {
        { SERAPH_RESOURCE_UNAUTHORIZED, EACCES }, { SERAPH_RESOURCE_NOT_FOUND, ENOENT },
        { SERAPH_RESOURCE_IO_ERROR, EIO }, { SERAPH_RESOURCE_BUSY, EBUSY },
        { SERAPH_RESOURCE_UNAVAILABLE, EACCES }
    };
    f->behavior = BROKER_ERROR;
    for (size_t i = 0; i < sizeof(errors) / sizeof(errors[0]); ++i) {
        f->broker_status = errors[i].status; f->broker_error = errors[i].error;
        struct stat buffer;
        CHECK(seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0) == -1 && errno == errors[i].error);
        CHECK(!seraph_resource_io_fopen(&f->adapter, f->sound, "rb") && errno == errors[i].error);
        CHECK(seraph_resource_io_stat(&f->adapter, f->sound, &buffer) == -1 && errno == errors[i].error);
        CHECK(seraph_resource_io_lstat(&f->adapter, f->sound, &buffer) == -1 && errno == errors[i].error);
        CHECK(seraph_resource_io_access(&f->adapter, f->sound, R_OK) == -1 && errno == errors[i].error);
    }
    CHECK(f->close_calls == 0 && f->last_fd == -1);
    return 0;
}

static int test_invalid_broker_fds_are_closed(struct fixture *f) {
    const enum broker_behavior cases[] = {
        BROKER_WRITABLE, BROKER_PIPE, BROKER_BAD_SIZE, BROKER_BAD_STATUS, BROKER_OVERSIZED,
#ifdef O_PATH
        BROKER_PATH,
#endif
        BROKER_NO_FD
    };
    for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); ++i) {
        f->behavior = cases[i];
        f->last_fd = -1;
        unsigned closed_before = f->close_calls;
        CHECK(seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0) == -1 && errno == EPROTO);
        if (cases[i] == BROKER_NO_FD) CHECK(f->close_calls == closed_before);
        else CHECK(f->close_calls == closed_before + 1 && fd_closed(f->last_fd));
    }
    CHECK(source_unchanged(f));
    return 0;
}

static int test_error_with_fd_is_closed(struct fixture *f) {
    f->behavior = BROKER_ERROR_WITH_FD;
    CHECK(seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0) == -1 && errno == ETIMEDOUT);
    CHECK(f->close_calls == 1 && fd_closed(f->last_fd));
    return 0;
}

static int test_fdopen_failure_closes_fd(struct fixture *f) {
    f->fdopen_error = ENOMEM;
    CHECK(!seraph_resource_io_fopen(&f->adapter, f->sound, "rb") && errno == ENOMEM);
    CHECK(f->close_calls == 1 && f->fd_stream_calls == 1 && fd_closed(f->last_fd));
    return 0;
}

static int test_fd_operation_failures_close_fd(struct fixture *f) {
    const int commands[] = { F_GETFL, F_GETFD, F_SETFD };
    for (size_t i = 0; i < sizeof(commands) / sizeof(commands[0]); ++i) {
        f->fcntl_fail_command = commands[i];
        unsigned closed_before = f->close_calls;
        CHECK(seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0) == -1 && errno == EMFILE);
        CHECK(f->close_calls == closed_before + 1 && fd_closed(f->last_fd));
    }
    f->fcntl_fail_command = -1;
    f->stat_fd_fail_call = (int)f->stat_fd_calls + 1;
    unsigned closed_before = f->close_calls;
    CHECK(seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0) == -1 && errno == EIO);
    CHECK(f->close_calls == closed_before + 1 && fd_closed(f->last_fd));
    return 0;
}

static int test_late_metadata_failure_closes_fd(struct fixture *f) {
    struct stat buffer, sentinel;
    memset(&buffer, 0x53, sizeof(buffer)); sentinel = buffer;
    f->local_error = ENOENT;
    f->stat_fd_fail_call = 2;
    CHECK(seraph_resource_io_stat(&f->adapter, f->sound, &buffer) == -1 && errno == EIO);
    CHECK(memcmp(&buffer, &sentinel, sizeof(buffer)) == 0);
    CHECK(f->close_calls == 1 && fd_closed(f->last_fd));
    return 0;
}

static int test_repeated_fd_ownership(struct fixture *f) {
    int first_fd = -1;
    for (unsigned i = 0; i < 64; ++i) {
        int fd = seraph_resource_io_open(&f->adapter, f->sound, O_RDONLY, 0);
        CHECK(fd >= 0);
        if (first_fd < 0) first_fd = fd;
        CHECK(fd == first_fd && close(fd) == 0 && fd_closed(fd));
        struct stat buffer;
        CHECK(seraph_resource_io_stat(&f->adapter, f->bundle, &buffer) == 0 && fd_closed(f->last_fd));
        FILE *stream = seraph_resource_io_fopen(&f->adapter, f->sound, "rb");
        CHECK(stream && fileno(stream) == first_fd);
        fd = fileno(stream);
        CHECK(fclose(stream) == 0 && fd_closed(fd));
    }
    CHECK(f->broker_calls == 192 && f->close_calls == 64 && source_unchanged(f));
    return 0;
}

int main(void) {
    const struct { const char *name; int (*run)(struct fixture *); } tests[] = {
        { "configuration_and_arguments", test_configuration_and_arguments },
        { "path_allowlist", test_path_allowlist },
        { "sound_fd_and_write_guard", test_sound_fd_and_write_guard },
        { "unity_fd", test_unity_fd },
        { "readonly_stdio", test_readonly_stdio },
        { "local_resources_take_priority", test_local_resources_take_priority },
        { "writes_and_unsupported_modes", test_writes_and_unsupported_modes },
        { "access_permission_scope", test_access_permission_scope },
        { "local_errors_are_preserved", test_local_errors_are_preserved },
        { "metadata_and_access_close_fd", test_metadata_and_access_close_fd },
        { "broker_errors_are_preserved", test_broker_errors_are_preserved },
        { "invalid_broker_fds_are_closed", test_invalid_broker_fds_are_closed },
        { "error_with_fd_is_closed", test_error_with_fd_is_closed },
        { "fdopen_failure_closes_fd", test_fdopen_failure_closes_fd },
        { "fd_operation_failures_close_fd", test_fd_operation_failures_close_fd },
        { "late_metadata_failure_closes_fd", test_late_metadata_failure_closes_fd },
        { "repeated_fd_ownership", test_repeated_fd_ownership }
    };
    unsigned passed = 0, failed = 0;
    for (size_t i = 0; i < sizeof(tests) / sizeof(tests[0]); ++i) {
        struct fixture f;
        if (fixture_init(&f) != 0) {
            fprintf(stderr, "FAIL %s: isolated fixture creation (errno=%d)\n", tests[i].name, errno);
            ++failed;
            fixture_destroy(&f);
            continue;
        }
        int rc = tests[i].run(&f);
        if (rc == 0 && !source_unchanged(&f)) {
            fprintf(stderr, "FAIL %s: synthetic source changed\n", tests[i].name); rc = -1;
        }
        if (fixture_destroy(&f) != 0) {
            fprintf(stderr, "FAIL %s: fixture cleanup (errno=%d)\n", tests[i].name, errno); rc = -1;
        }
        if (rc == 0) { ++passed; printf("PASS %s\n", tests[i].name); }
        else ++failed;
    }
    printf("{\"suite\":\"readonly_resource_io_adapter\",\"passed\":%u,\"failed\":%u,"
           "\"production_daemon_contacted\":false,\"original_game_resource_io_tested\":false}\n", passed, failed);
    return failed ? 1 : 0;
}
