#define _GNU_SOURCE
#include "seraph_resource_integration.h"
#include "memory_maps.h"

#include <dlfcn.h>
#include <elf.h>
#include <errno.h>
#include <fcntl.h>
#include <link.h>
#include <limits.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

enum { MAX_MAPS = SERAPH_RESOURCE_MAP_CAPACITY, MAX_SLOTS = 128, MAX_TRACKED_FDS = 256, MAX_PHDRS = 64 };
_Static_assert(SERAPH_MAP_READ == PROT_READ && SERAPH_MAP_WRITE == PROT_WRITE &&
               SERAPH_MAP_EXEC == PROT_EXEC, "maps parser protection bits must match Linux");
_Static_assert(MAX_MAPS == SERAPH_MAP_STORAGE_CAPACITY, "public maps capacity must match parser fixtures");

#define REPORT_COUNTERS(X) \
    X(modules_verified) X(import_slots_installed) X(import_slots_rolled_back) \
    X(import_slots_preserved_unknown) X(protection_restore_failures) \
    X(loader_broker_requests) X(loader_broker_failures) X(loader_shared_opens) \
    X(loader_shared_stats) X(loader_read_calls) X(loader_read_bytes) \
    X(loader_mmap_calls) X(loader_mmap_successes) X(loader_mmap_denied) \
    X(loader_shared_closes) X(fd_tracking_overflow)

struct import_slot {
    uintptr_t *address;
    uintptr_t original, replacement;
    int protection, patched;
};
struct mapped_module {
    uintptr_t bias;
    const Elf64_Phdr *phdr;
    size_t phnum;
    char name[1024];
    size_t matches;
};
struct tracked_fd { int used, fd; struct stat metadata; };

struct real_functions {
    int (*open_file)(const char *, int, ...);
    FILE *(*open_stream)(const char *, const char *);
    FILE *(*fd_stream)(int, const char *);
    int (*stat_file)(const char *, struct stat *);
    int (*lstat_file)(const char *, struct stat *);
    int (*access_file)(const char *, int);
    int (*stat_fd)(int, struct stat *);
    int (*fcntl_fd)(int, int, ...);
    int (*close_fd)(int);
    int (*close_stream)(FILE *);
    int (*stream_fd)(FILE *);
    ssize_t (*read_fd)(int, void *, size_t);
    ssize_t (*pread_fd)(int, void *, size_t, off_t);
    size_t (*read_stream)(void *, size_t, size_t, FILE *);
    void *(*map_fd)(void *, size_t, int, int, int, off_t);
};

static struct {
    pthread_mutex_t fd_lock;
    atomic_int initialized, enabled, install_error, install_reserved, disable_requested;
    atomic_int install_stage, failure_stage, maps_complete;
    atomic_uint_fast64_t map_count_report, map_lines_seen, slots_prepared;
#define DECLARE_COUNTER(name) atomic_uint_fast64_t name;
    REPORT_COUNTERS(DECLARE_COUNTER)
#undef DECLARE_COUNTER
    struct real_functions real;
    struct seraph_resource_io_adapter adapter;
    struct seraph_memory_map maps[MAX_MAPS];
    size_t map_count, page_size;
    struct import_slot slots[MAX_SLOTS];
    size_t slot_count;
    struct tracked_fd fds[MAX_TRACKED_FDS];
    void *libc_handle;
    void *module_handles[SERAPH_RESOURCE_MAX_MODULES];
} integration = {
    .fd_lock = PTHREAD_MUTEX_INITIALIZER
};

static _Thread_local unsigned wrapper_depth;
static _Thread_local int last_broker_fd = -1;

#define INCREMENT(name) atomic_fetch_add_explicit(&integration.name, 1, memory_order_relaxed)
#define ADD_COUNTER(name, value) atomic_fetch_add_explicit(&integration.name, (value), memory_order_relaxed)

static void install_stage(enum seraph_resource_install_stage stage) {
    atomic_store_explicit(&integration.install_stage, stage, memory_order_release);
}

static void record_install_failure(int failure) {
    atomic_store_explicit(&integration.failure_stage,
        atomic_load_explicit(&integration.install_stage, memory_order_acquire), memory_order_release);
    atomic_store_explicit(&integration.install_error, failure, memory_order_release);
}

static int original_open(void *context, const char *path, int flags, mode_t mode) {
    (void)context; return integration.real.open_file(path, flags, mode);
}
static FILE *original_fopen(void *context, const char *path, const char *mode) {
    (void)context; return integration.real.open_stream(path, mode);
}
static FILE *original_fdopen(void *context, int fd, const char *mode) {
    (void)context; return integration.real.fd_stream(fd, mode);
}
static int original_stat(void *context, const char *path, struct stat *metadata) {
    (void)context; return integration.real.stat_file(path, metadata);
}
static int original_lstat(void *context, const char *path, struct stat *metadata) {
    (void)context; return integration.real.lstat_file(path, metadata);
}
static int original_access(void *context, const char *path, int mode) {
    (void)context; return integration.real.access_file(path, mode);
}
static int original_fstat(void *context, int fd, struct stat *metadata) {
    (void)context; return integration.real.stat_fd(fd, metadata);
}
static int original_fcntl(void *context, int fd, int command, int argument) {
    (void)context; return integration.real.fcntl_fd(fd, command, argument);
}
static int original_close(void *context, int fd) {
    (void)context; return integration.real.close_fd(fd);
}

static int observed_broker(void *context, const char *socket_name, uint32_t uid,
    uint16_t kind, const char *relative, int timeout,
    struct seraph_resource_result *result) {
    (void)context;
    INCREMENT(loader_broker_requests);
    int rc = seraph_resource_open(socket_name, uid, kind, relative, timeout, result);
    int saved = errno;
    if (rc != 0) INCREMENT(loader_broker_failures);
    else last_broker_fd = result->fd;
    errno = saved;
    return rc;
}

static int wrapper_enabled(void) {
    return wrapper_depth == 0 &&
        !atomic_load_explicit(&integration.disable_requested, memory_order_acquire) &&
        atomic_load_explicit(&integration.enabled, memory_order_acquire);
}

static void acquire_originals(void) {
    /* Wrappers can run while only some slots have been installed or after a
     * failed rollback. initialized is released before the first slot patch;
     * acquire it even when enabled is still false before reading originals. */
    (void)atomic_load_explicit(&integration.initialized, memory_order_acquire);
}

static int same_fd_identity(const struct stat *a, const struct stat *b) {
    return S_ISREG(b->st_mode) && a->st_dev == b->st_dev && a->st_ino == b->st_ino &&
        a->st_size == b->st_size && a->st_mtim.tv_sec == b->st_mtim.tv_sec &&
        a->st_mtim.tv_nsec == b->st_mtim.tv_nsec;
}

static int track_fd(int fd) {
    struct stat metadata;
    if (integration.real.stat_fd(fd, &metadata) != 0) return -1;
    pthread_mutex_lock(&integration.fd_lock);
    size_t free_index = MAX_TRACKED_FDS;
    for (size_t i = 0; i < MAX_TRACKED_FDS; ++i) {
        if (integration.fds[i].used && integration.fds[i].fd == fd) {
            free_index = i; break;
        }
        if (!integration.fds[i].used && free_index == MAX_TRACKED_FDS) free_index = i;
    }
    if (free_index < MAX_TRACKED_FDS) integration.fds[free_index] =
        (struct tracked_fd) { .used = 1, .fd = fd, .metadata = metadata };
    else INCREMENT(fd_tracking_overflow);
    pthread_mutex_unlock(&integration.fd_lock);
    if (free_index == MAX_TRACKED_FDS) { errno = EMFILE; return -1; }
    return 0;
}

enum tracked_fd_state { FD_UNTRACKED = 0, FD_TRACKED_MATCH = 1, FD_TRACKED_STALE = 2 };
static enum tracked_fd_state tracked_identity(int fd, struct stat *current) {
    struct stat previous;
    int found = 0;
    pthread_mutex_lock(&integration.fd_lock);
    for (size_t i = 0; i < MAX_TRACKED_FDS; ++i) {
        if (integration.fds[i].used && integration.fds[i].fd == fd) {
            previous = integration.fds[i].metadata; found = 1; break;
        }
    }
    pthread_mutex_unlock(&integration.fd_lock);
    if (!found) return FD_UNTRACKED;
    if (integration.real.stat_fd(fd, current) != 0) return FD_TRACKED_STALE;
    if (!S_ISREG(current->st_mode) || previous.st_dev != current->st_dev || previous.st_ino != current->st_ino)
        return FD_UNTRACKED; /* Reused numeric FD for a different object. */
    int flags = integration.real.fcntl_fd(fd, F_GETFL);
    return flags >= 0 && (flags & O_ACCMODE) == O_RDONLY && same_fd_identity(&previous, current)
        ? FD_TRACKED_MATCH : FD_TRACKED_STALE;
}

static int untrack_fd(int fd) {
    int found = 0;
    pthread_mutex_lock(&integration.fd_lock);
    for (size_t i = 0; i < MAX_TRACKED_FDS; ++i) {
        if (integration.fds[i].used && integration.fds[i].fd == fd) {
            integration.fds[i].used = 0; found = 1; break;
        }
    }
    pthread_mutex_unlock(&integration.fd_lock);
    return found;
}

static int hooked_open(const char *path, int flags, ...) {
    acquire_originals();
    mode_t mode = 0;
    int needs_mode = (flags & O_CREAT) != 0;
#ifdef O_TMPFILE
    needs_mode |= (flags & O_TMPFILE) == O_TMPFILE;
#endif
    if (needs_mode) {
        va_list arguments;
        va_start(arguments, flags);
        mode = (mode_t)va_arg(arguments, int);
        va_end(arguments);
    }
    if (!path || !wrapper_enabled()) return integration.real.open_file(path, flags, mode);
    wrapper_depth++;
    last_broker_fd = -1;
    int fd = seraph_resource_io_open(&integration.adapter, path, flags, mode);
    int saved = errno;
    if (fd >= 0 && fd == last_broker_fd) {
        if (track_fd(fd) != 0) { saved = errno; integration.real.close_fd(fd); fd = -1; }
        else INCREMENT(loader_shared_opens);
    }
    wrapper_depth--;
    errno = saved;
    return fd;
}

static FILE *hooked_fopen(const char *path, const char *mode) {
    acquire_originals();
    if (!path || !mode || !wrapper_enabled()) return integration.real.open_stream(path, mode);
    wrapper_depth++;
    last_broker_fd = -1;
    FILE *stream = seraph_resource_io_fopen(&integration.adapter, path, mode);
    int saved = errno;
    if (stream && last_broker_fd >= 0 && integration.real.stream_fd(stream) == last_broker_fd) {
        if (track_fd(last_broker_fd) != 0) { saved = errno; integration.real.close_stream(stream); stream = NULL; }
        else INCREMENT(loader_shared_opens);
    }
    wrapper_depth--;
    errno = saved;
    return stream;
}

static int hooked_stat(const char *path, struct stat *metadata) {
    acquire_originals();
    if (!path || !metadata || !wrapper_enabled()) return integration.real.stat_file(path, metadata);
    wrapper_depth++;
    last_broker_fd = -1;
    int rc = seraph_resource_io_stat(&integration.adapter, path, metadata);
    int saved = errno;
    if (rc == 0 && last_broker_fd >= 0) INCREMENT(loader_shared_stats);
    wrapper_depth--;
    errno = saved;
    return rc;
}

static int hooked_lstat(const char *path, struct stat *metadata) {
    acquire_originals();
    if (!path || !metadata || !wrapper_enabled()) return integration.real.lstat_file(path, metadata);
    wrapper_depth++;
    last_broker_fd = -1;
    int rc = seraph_resource_io_lstat(&integration.adapter, path, metadata);
    int saved = errno;
    if (rc == 0 && last_broker_fd >= 0) INCREMENT(loader_shared_stats);
    wrapper_depth--;
    errno = saved;
    return rc;
}

static int hooked_access(const char *path, int mode) {
    acquire_originals();
    if (!path || !wrapper_enabled()) return integration.real.access_file(path, mode);
    wrapper_depth++;
    last_broker_fd = -1;
    int rc = seraph_resource_io_access(&integration.adapter, path, mode);
    int saved = errno;
    if (rc == 0 && last_broker_fd >= 0) INCREMENT(loader_shared_stats);
    wrapper_depth--;
    errno = saved;
    return rc;
}

static ssize_t hooked_read(int fd, void *buffer, size_t bytes) {
    acquire_originals();
    int incoming = errno;
    struct stat metadata;
    int observed = wrapper_enabled() && tracked_identity(fd, &metadata) == FD_TRACKED_MATCH;
    errno = incoming;
    ssize_t rc = integration.real.read_fd(fd, buffer, bytes);
    int saved = errno;
    if (observed && rc > 0) { INCREMENT(loader_read_calls); ADD_COUNTER(loader_read_bytes, (uint64_t)rc); }
    errno = saved;
    return rc;
}

static ssize_t hooked_pread(int fd, void *buffer, size_t bytes, off_t offset) {
    acquire_originals();
    int incoming = errno;
    struct stat metadata;
    int observed = wrapper_enabled() && tracked_identity(fd, &metadata) == FD_TRACKED_MATCH;
    errno = incoming;
    ssize_t rc = integration.real.pread_fd(fd, buffer, bytes, offset);
    int saved = errno;
    if (observed && rc > 0) { INCREMENT(loader_read_calls); ADD_COUNTER(loader_read_bytes, (uint64_t)rc); }
    errno = saved;
    return rc;
}

static size_t hooked_fread(void *buffer, size_t size, size_t count, FILE *stream) {
    acquire_originals();
    if (!stream) return integration.real.read_stream(buffer, size, count, stream);
    int incoming = errno;
    struct stat metadata;
    int observed = wrapper_enabled() &&
        tracked_identity(integration.real.stream_fd(stream), &metadata) == FD_TRACKED_MATCH;
    errno = incoming;
    size_t rc = integration.real.read_stream(buffer, size, count, stream);
    int saved = errno;
    if (observed && rc > 0 && size && rc <= UINT64_MAX / size) {
        INCREMENT(loader_read_calls); ADD_COUNTER(loader_read_bytes, (uint64_t)rc * size);
    }
    errno = saved;
    return rc;
}

static void *hooked_mmap(void *address, size_t length, int protection, int flags,
    int fd, off_t offset) {
    acquire_originals();
    int incoming = errno;
    struct stat metadata;
    enum tracked_fd_state state = FD_UNTRACKED;
    if (wrapper_enabled() && !(flags & MAP_ANONYMOUS)) state = tracked_identity(fd, &metadata);
    int observed = state != FD_UNTRACKED;
    if (observed) {
        INCREMENT(loader_mmap_calls);
        if (state == FD_TRACKED_STALE) {
            INCREMENT(loader_mmap_denied);
            errno = ESTALE;
            return MAP_FAILED;
        }
        if ((protection & (PROT_WRITE | PROT_EXEC)) || offset < 0 || length == 0 ||
            metadata.st_size < 0 || (uint64_t)offset > (uint64_t)metadata.st_size ||
            (uint64_t)length > (uint64_t)metadata.st_size - (uint64_t)offset) {
            INCREMENT(loader_mmap_denied);
            errno = protection & (PROT_WRITE | PROT_EXEC) ? EACCES : EINVAL;
            return MAP_FAILED;
        }
    }
    errno = incoming;
    void *mapped = integration.real.map_fd(address, length, protection, flags, fd, offset);
    int saved = errno;
    if (observed && mapped != MAP_FAILED) INCREMENT(loader_mmap_successes);
    errno = saved;
    return mapped;
}

static int hooked_close(int fd) {
    acquire_originals();
    int incoming = errno;
    int observed = untrack_fd(fd);
    errno = incoming;
    int rc = integration.real.close_fd(fd);
    int saved = errno;
    if (observed && rc == 0) INCREMENT(loader_shared_closes);
    errno = saved;
    return rc;
}

static int hooked_fclose(FILE *stream) {
    acquire_originals();
    if (!stream) return integration.real.close_stream(stream);
    int incoming = errno;
    int observed = untrack_fd(integration.real.stream_fd(stream));
    errno = incoming;
    int rc = integration.real.close_stream(stream);
    int saved = errno;
    if (observed && rc == 0) INCREMENT(loader_shared_closes);
    errno = saved;
    return rc;
}

struct symbol_hook { const char *name; uintptr_t original, replacement; };
static struct symbol_hook hooks[11];

static int resolve_originals(void) {
    integration.libc_handle = dlopen("libc.so", RTLD_NOW | RTLD_LOCAL);
    if (!integration.libc_handle) { errno = ENOENT; return -1; }
#define RESOLVE(field, symbol) do { \
    void *pointer = dlsym(integration.libc_handle, symbol); \
    if (!pointer || sizeof(integration.real.field) != sizeof(pointer)) { errno = ENOSYS; return -1; } \
    memcpy(&integration.real.field, &pointer, sizeof(pointer)); \
} while (0)
    RESOLVE(open_file, "open"); RESOLVE(open_stream, "fopen"); RESOLVE(fd_stream, "fdopen");
    RESOLVE(stat_file, "stat"); RESOLVE(lstat_file, "lstat"); RESOLVE(access_file, "access");
    RESOLVE(stat_fd, "fstat"); RESOLVE(fcntl_fd, "fcntl"); RESOLVE(close_fd, "close");
    RESOLVE(close_stream, "fclose"); RESOLVE(stream_fd, "fileno"); RESOLVE(read_fd, "read");
    RESOLVE(pread_fd, "pread"); RESOLVE(read_stream, "fread"); RESOLVE(map_fd, "mmap");
#undef RESOLVE
#define SYMBOL(index, symbol, original_field, replacement_function) do { \
    hooks[index].name = symbol; \
    memcpy(&hooks[index].original, &integration.real.original_field, sizeof(uintptr_t)); \
    __typeof__(&replacement_function) replacement = &replacement_function; \
    memcpy(&hooks[index].replacement, &replacement, sizeof(uintptr_t)); \
} while (0)
    SYMBOL(0, "open", open_file, hooked_open);
    SYMBOL(1, "fopen", open_stream, hooked_fopen);
    SYMBOL(2, "stat", stat_file, hooked_stat);
    SYMBOL(3, "lstat", lstat_file, hooked_lstat);
    SYMBOL(4, "access", access_file, hooked_access);
    SYMBOL(5, "read", read_fd, hooked_read);
    SYMBOL(6, "pread", pread_fd, hooked_pread);
    SYMBOL(7, "fread", read_stream, hooked_fread);
    SYMBOL(8, "mmap", map_fd, hooked_mmap);
    SYMBOL(9, "close", close_fd, hooked_close);
    SYMBOL(10, "fclose", close_stream, hooked_fclose);
#undef SYMBOL
    return 0;
}

static int checked_add(uintptr_t a, uintptr_t b, uintptr_t *result) {
    if (b > UINTPTR_MAX - a) return 0;
    *result = a + b;
    return 1;
}

static int mapped_span(uintptr_t begin, size_t size, int required, int *protection) {
    uintptr_t end;
    if (!size || !checked_add(begin, size, &end)) return 0;
    uintptr_t cursor = begin;
    int original = -1;
    for (size_t i = 0; i < integration.map_count && cursor < end; ++i) {
        const struct seraph_memory_map *map = &integration.maps[i];
        if (map->end <= cursor) continue;
        if (map->begin > cursor || (map->protection & required) != required) return 0;
        if (original == -1) original = map->protection;
        else if (protection && original != map->protection) return 0;
        cursor = map->end < end ? map->end : end;
    }
    if (cursor != end) return 0;
    if (protection) *protection = original;
    return 1;
}

static int module_span(const struct mapped_module *module, uintptr_t address,
    size_t size, uint32_t required_flags) {
    uintptr_t end;
    if (!size || !checked_add(address, size, &end) ||
        !mapped_span(address, size, PROT_READ, NULL)) return 0;
    for (size_t i = 0; i < module->phnum; ++i) {
        const Elf64_Phdr *header = &module->phdr[i];
        uintptr_t begin, finish;
        if (header->p_type != PT_LOAD || (header->p_flags & required_flags) != required_flags ||
            !checked_add(module->bias, header->p_vaddr, &begin) ||
            !checked_add(begin, header->p_memsz, &finish)) continue;
        if (address >= begin && end <= finish) return 1;
    }
    return 0;
}

static int dynamic_pointer(const struct mapped_module *module, uintptr_t value,
    size_t size, uintptr_t *resolved) {
    uintptr_t adjusted = 0;
    int absolute_valid = module_span(module, value, size, PF_R);
    int relative_valid = checked_add(module->bias, value, &adjusted) &&
        module_span(module, adjusted, size, PF_R);
    if ((absolute_valid && relative_valid && value != adjusted) ||
        (!absolute_valid && !relative_valid)) return 0;
    *resolved = absolute_valid ? value : adjusted;
    return 1;
}

static int read_memory_maps(void) {
    integration.map_count = 0;
    atomic_store_explicit(&integration.map_count_report, 0, memory_order_release);
    atomic_store_explicit(&integration.map_lines_seen, 0, memory_order_release);
    atomic_store_explicit(&integration.maps_complete, 0, memory_order_release);
    FILE *stream = integration.real.open_stream("/proc/self/maps", "re");
    if (!stream) return -1;
    struct seraph_maps_parse_result parsed;
    int rc = seraph_parse_memory_maps(stream, integration.maps, MAX_MAPS, &parsed);
    int error = 0;
    if (rc != 0) {
        switch (parsed.error) {
        case SERAPH_MAPS_OVERFLOW: error = EOVERFLOW; break;
        case SERAPH_MAPS_READ_ERROR: error = parsed.read_errno ? parsed.read_errno : EIO; break;
        case SERAPH_MAPS_INVALID_ARGUMENT: error = EINVAL; break;
        default: error = EPROTO; break;
        }
    }
    integration.map_count = parsed.count;
    atomic_store_explicit(&integration.map_count_report, parsed.count, memory_order_release);
    atomic_store_explicit(&integration.map_lines_seen, parsed.lines_seen, memory_order_release);
    if (integration.real.close_stream(stream) != 0 && !error) error = errno ? errno : EIO;
    if (error) { errno = error; return -1; }
    atomic_store_explicit(&integration.maps_complete, 1, memory_order_release);
    return 0;
}

struct find_request { const char *basename; struct mapped_module module; };
static int find_module(struct dl_phdr_info *info, size_t size, void *opaque) {
    (void)size;
    struct find_request *request = opaque;
    if (!info->dlpi_name) return 0;
    const char *name = strrchr(info->dlpi_name, '/');
    name = name ? name + 1 : info->dlpi_name;
    if (strcmp(name, request->basename) != 0) return 0;
    request->module.matches++;
    if (request->module.matches != 1) return 0;
    size_t length = strnlen(info->dlpi_name, sizeof(request->module.name));
    if (length == sizeof(request->module.name) || !info->dlpi_phdr ||
        !info->dlpi_phnum || info->dlpi_phnum > MAX_PHDRS) return 0;
    memcpy(request->module.name, info->dlpi_name, length + 1);
    request->module.bias = info->dlpi_addr;
    request->module.phdr = info->dlpi_phdr;
    request->module.phnum = info->dlpi_phnum;
    return 0;
}

static int hex_string(const char *value, size_t minimum, size_t maximum) {
    if (!value) return 0;
    size_t length = strnlen(value, maximum + 1);
    if (length < minimum || length > maximum || (length & 1)) return 0;
    for (size_t i = 0; i < length; ++i) {
        if ((value[i] >= '0' && value[i] <= '9') || (value[i] >= 'a' && value[i] <= 'f')) continue;
        return 0;
    }
    return 1;
}

static unsigned hex_digit(char digit) { return digit <= '9' ? (unsigned)(digit - '0') : (unsigned)(digit - 'a' + 10); }

static int verify_module(const struct mapped_module *module, const char *build_id) {
    if (!module->phnum || module->phnum > MAX_PHDRS ||
        !mapped_span((uintptr_t)module->phdr, module->phnum * sizeof(Elf64_Phdr), PROT_READ, NULL) ||
        !module_span(module, module->bias, sizeof(Elf64_Ehdr), PF_R)) { errno = EFAULT; return -1; }
    const Elf64_Ehdr *header = (const Elf64_Ehdr *)module->bias;
    uintptr_t phdr_address;
    if (memcmp(header->e_ident, ELFMAG, SELFMAG) != 0 || header->e_ident[EI_CLASS] != ELFCLASS64 ||
        header->e_ident[EI_DATA] != ELFDATA2LSB || header->e_ident[EI_VERSION] != EV_CURRENT ||
        header->e_type != ET_DYN || header->e_machine != EM_AARCH64 || header->e_version != EV_CURRENT ||
        header->e_ehsize != sizeof(Elf64_Ehdr) || header->e_phentsize != sizeof(Elf64_Phdr) ||
        header->e_phnum != module->phnum || !checked_add(module->bias, header->e_phoff, &phdr_address) ||
        phdr_address != (uintptr_t)module->phdr) { errno = ENOEXEC; return -1; }
    size_t expected_size = strlen(build_id) / 2;
    size_t matched_notes = 0;
    for (size_t i = 0; i < module->phnum; ++i) {
        const Elf64_Phdr *segment = &module->phdr[i];
        if (segment->p_type != PT_NOTE) continue;
        uintptr_t begin;
        if (segment->p_filesz > SIZE_MAX || !checked_add(module->bias, segment->p_vaddr, &begin) ||
            !module_span(module, begin, (size_t)segment->p_filesz, PF_R)) { errno = EFAULT; return -1; }
        size_t cursor = 0, bytes = (size_t)segment->p_filesz;
        while (cursor < bytes) {
            if (bytes - cursor < sizeof(Elf64_Nhdr)) { errno = EPROTO; return -1; }
            Elf64_Nhdr note;
            memcpy(&note, (const void *)(begin + cursor), sizeof(note));
            cursor += sizeof(note);
            size_t name_bytes = ((size_t)note.n_namesz + 3) & ~(size_t)3;
            size_t desc_bytes = ((size_t)note.n_descsz + 3) & ~(size_t)3;
            if (name_bytes > bytes - cursor || desc_bytes > bytes - cursor - name_bytes) { errno = EPROTO; return -1; }
            const unsigned char *name = (const unsigned char *)(begin + cursor);
            const unsigned char *descriptor = name + name_bytes;
            if (note.n_type == NT_GNU_BUILD_ID && note.n_namesz == 4 && memcmp(name, "GNU\0", 4) == 0) {
                if (note.n_descsz != expected_size) { errno = ESTALE; return -1; }
                for (size_t byte = 0; byte < expected_size; ++byte) {
                    if (descriptor[byte] != (hex_digit(build_id[byte * 2]) << 4 | hex_digit(build_id[byte * 2 + 1]))) {
                        errno = ESTALE; return -1;
                    }
                }
                matched_notes++;
            }
            cursor += name_bytes + desc_bytes;
        }
    }
    if (matched_notes != 1) { errno = ESTALE; return -1; }
    return 0;
}

struct dynamic_tables {
    uintptr_t strings, symbols, rela, plt;
    size_t string_size, rela_size, plt_size;
};

static int read_dynamic(const struct mapped_module *module, struct dynamic_tables *tables) {
    const Elf64_Phdr *segment = NULL;
    for (size_t i = 0; i < module->phnum; ++i) {
        if (module->phdr[i].p_type == PT_DYNAMIC) {
            if (segment) { errno = EPROTO; return -1; }
            segment = &module->phdr[i];
        }
    }
    uintptr_t begin;
    if (!segment || !segment->p_memsz || segment->p_memsz / sizeof(Elf64_Dyn) > 512 ||
        !checked_add(module->bias, segment->p_vaddr, &begin) ||
        !module_span(module, begin, segment->p_memsz, PF_R)) { errno = EPROTO; return -1; }
    uintptr_t strings = 0, symbols = 0, rela = 0, plt = 0;
    size_t string_size = 0, rela_size = 0, plt_size = 0, symbol_entry = 0, rela_entry = 0;
    Elf64_Sxword plt_kind = 0;
    int terminated = 0;
    unsigned seen = 0;
#define SET_DYNAMIC(bit, destination, value) do { \
    if (seen & (1u << (bit))) goto duplicate; \
    seen |= 1u << (bit); \
    destination = value; \
} while (0)
    for (size_t i = 0; i < segment->p_memsz / sizeof(Elf64_Dyn); ++i) {
        Elf64_Dyn item;
        memcpy(&item, (const void *)(begin + i * sizeof(item)), sizeof(item));
        if (item.d_tag == DT_NULL) { terminated = 1; break; }
        switch (item.d_tag) {
        case DT_STRTAB: SET_DYNAMIC(0, strings, item.d_un.d_ptr); break;
        case DT_SYMTAB: SET_DYNAMIC(1, symbols, item.d_un.d_ptr); break;
        case DT_RELA: SET_DYNAMIC(2, rela, item.d_un.d_ptr); break;
        case DT_JMPREL: SET_DYNAMIC(3, plt, item.d_un.d_ptr); break;
        case DT_STRSZ: SET_DYNAMIC(4, string_size, item.d_un.d_val); break;
        case DT_RELASZ: SET_DYNAMIC(5, rela_size, item.d_un.d_val); break;
        case DT_PLTRELSZ: SET_DYNAMIC(6, plt_size, item.d_un.d_val); break;
        case DT_SYMENT: SET_DYNAMIC(7, symbol_entry, item.d_un.d_val); break;
        case DT_RELAENT: SET_DYNAMIC(8, rela_entry, item.d_un.d_val); break;
        case DT_PLTREL: SET_DYNAMIC(9, plt_kind, item.d_un.d_val); break;
        default: break;
        }
    }
#undef SET_DYNAMIC
    if (!terminated || !strings || !symbols || !string_size || symbol_entry != sizeof(Elf64_Sym) ||
        rela_size % sizeof(Elf64_Rela) || plt_size % sizeof(Elf64_Rela) ||
        (rela_size && (rela_entry != sizeof(Elf64_Rela) || !rela)) ||
        (plt_size && (plt_kind != DT_RELA || !plt)) ||
        !dynamic_pointer(module, strings, string_size, &tables->strings) ||
        !dynamic_pointer(module, symbols, sizeof(Elf64_Sym), &tables->symbols) ||
        (rela_size && !dynamic_pointer(module, rela, rela_size, &tables->rela)) ||
        (plt_size && !dynamic_pointer(module, plt, plt_size, &tables->plt))) {
        errno = EPROTO; return -1;
    }
    tables->string_size = string_size;
    tables->rela_size = rela_size;
    tables->plt_size = plt_size;
    return 0;
duplicate:
    errno = EPROTO;
    return -1;
}

static int add_slot(const struct mapped_module *module, uintptr_t address,
    const struct symbol_hook *hook) {
    int protection;
    if (address % sizeof(uintptr_t) || !module_span(module, address, sizeof(uintptr_t), PF_R | PF_W) ||
        !mapped_span(address, sizeof(uintptr_t), PROT_READ, &protection) || (protection & PROT_EXEC)) {
        errno = EFAULT; return -1;
    }
    for (size_t i = 0; i < integration.slot_count; ++i) {
        struct import_slot *slot = &integration.slots[i];
        if ((uintptr_t)slot->address != address) continue;
        if (slot->original == hook->original && slot->replacement == hook->replacement) return 0;
        errno = EPROTO; return -1;
    }
    if (integration.slot_count == MAX_SLOTS) { errno = E2BIG; return -1; }
    uintptr_t original = __atomic_load_n((uintptr_t *)address, __ATOMIC_ACQUIRE);
    if (original != hook->original) { errno = ESTALE; return -1; }
    integration.slots[integration.slot_count++] =
        (struct import_slot) { (uintptr_t *)address, original, hook->replacement, protection, 0 };
    atomic_store_explicit(&integration.slots_prepared, integration.slot_count, memory_order_release);
    return 0;
}

static int collect_relocations(const struct mapped_module *module,
    const struct dynamic_tables *tables, uintptr_t begin, size_t bytes) {
    for (size_t i = 0; i < bytes / sizeof(Elf64_Rela); ++i) {
        Elf64_Rela relocation;
        memcpy(&relocation, (const void *)(begin + i * sizeof(relocation)), sizeof(relocation));
        uint32_t type = ELF64_R_TYPE(relocation.r_info);
        /* R_AARCH64_RELATIVE (1027), including managed method pointer arrays,
         * is deliberately excluded. Only named external libc imports apply. */
        if (type != R_AARCH64_GLOB_DAT && type != R_AARCH64_JUMP_SLOT) continue;
        uint64_t index = ELF64_R_SYM(relocation.r_info);
        uintptr_t symbol_address;
        if (index > SIZE_MAX / sizeof(Elf64_Sym) ||
            !checked_add(tables->symbols, index * sizeof(Elf64_Sym), &symbol_address) ||
            !module_span(module, symbol_address, sizeof(Elf64_Sym), PF_R)) { errno = EPROTO; return -1; }
        Elf64_Sym symbol;
        memcpy(&symbol, (const void *)symbol_address, sizeof(symbol));
        if (symbol.st_name >= tables->string_size) { errno = EPROTO; return -1; }
        if (symbol.st_shndx != SHN_UNDEF ||
            (ELF64_ST_TYPE(symbol.st_info) != STT_FUNC && ELF64_ST_TYPE(symbol.st_info) != STT_NOTYPE)) continue;
        const char *name = (const char *)(tables->strings + symbol.st_name);
        for (size_t j = 0; j < sizeof(hooks) / sizeof(hooks[0]); ++j) {
            size_t length = strlen(hooks[j].name) + 1;
            if (length > tables->string_size - symbol.st_name || memcmp(name, hooks[j].name, length) != 0) continue;
            uintptr_t slot;
            if (relocation.r_addend != 0 || !checked_add(module->bias, relocation.r_offset, &slot)) {
                errno = EPROTO; return -1;
            }
            if (add_slot(module, slot, &hooks[j]) != 0) return -1;
            break;
        }
    }
    return 0;
}

static int prepare_module_slots(const struct mapped_module *module) {
    struct dynamic_tables tables = {0};
    install_stage(SERAPH_INSTALL_READ_DYNAMIC);
    if (read_dynamic(module, &tables) != 0) return -1;
    install_stage(SERAPH_INSTALL_COLLECT_RELOCATIONS);
    if (collect_relocations(module, &tables, tables.rela, tables.rela_size) != 0 ||
        collect_relocations(module, &tables, tables.plt, tables.plt_size) != 0) return -1;
    return 0;
}

/* Data slots only: no executable instruction patch or inline-hook alias.
 * Each compare/exchange is pointer-aligned and preserves an unexpected value. */
static int replace_slot(struct import_slot *slot, uintptr_t expected,
    uintptr_t replacement, int *changed) {
    *changed = 0;
    uintptr_t page = (uintptr_t)slot->address & ~(uintptr_t)(integration.page_size - 1);
    int protection;
    if (!mapped_span(page, integration.page_size, PROT_READ, &protection) ||
        protection != slot->protection || (protection & PROT_EXEC)) { errno = EFAULT; return -1; }
    if (__atomic_load_n(slot->address, __ATOMIC_ACQUIRE) != expected) { errno = ESTALE; return -1; }
    if (mprotect((void *)page, integration.page_size, protection | PROT_WRITE) != 0) return -1;
    uintptr_t observed = expected;
    int exchanged = __atomic_compare_exchange_n(slot->address, &observed, replacement, 0,
                                                __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE);
    *changed = exchanged;
    int saved = exchanged ? 0 : ESTALE;
    if (mprotect((void *)page, integration.page_size, protection) != 0) {
        INCREMENT(protection_restore_failures);
        if (!saved) saved = errno;
    }
    if (saved) { errno = saved; return -1; }
    return 0;
}

static void rollback_slots(void) {
    for (size_t i = integration.slot_count; i > 0; --i) {
        struct import_slot *slot = &integration.slots[i - 1];
        if (!slot->patched) continue;
        int changed = 0;
        int rc = replace_slot(slot, slot->replacement, slot->original, &changed);
        if (changed) { slot->patched = 0; INCREMENT(import_slots_rolled_back); }
        if (rc != 0 && !changed) INCREMENT(import_slots_preserved_unknown);
    }
}

static int apply_slots(void) {
    for (size_t i = 0; i < integration.slot_count; ++i) {
        struct import_slot *slot = &integration.slots[i];
        int changed = 0;
        int rc = replace_slot(slot, slot->original, slot->replacement, &changed);
        if (changed) { slot->patched = 1; INCREMENT(import_slots_installed); }
        if (rc != 0) {
            int saved = errno;
            rollback_slots();
            errno = saved;
            return -1;
        }
    }
    return 0;
}

static int valid_config(const struct seraph_resource_integration_config *config) {
    if (!config || config->abi_version != SERAPH_RESOURCE_INTEGRATION_ABI ||
        config->bootstrap_verified != 1 || config->clone_uid != (uint32_t)getuid() ||
        config->io.expected_daemon_uid != 0 || !config->modules || !config->module_count ||
        config->module_count > SERAPH_RESOURCE_MAX_MODULES) return 0;
    for (size_t i = 0; i < config->module_count; ++i) {
        const struct seraph_resource_module_gate *gate = &config->modules[i];
        if (!gate->basename ||
            (strcmp(gate->basename, "libunity.so") && strcmp(gate->basename, "libcri_ware_unity.so") &&
             strcmp(gate->basename, "libil2cpp.so")) ||
            !hex_string(gate->expected_build_id, 2, 128) || !hex_string(gate->verified_file_sha256, 64, 64)) return 0;
        for (size_t j = 0; j < i; ++j) if (strcmp(config->modules[j].basename, gate->basename) == 0) return 0;
    }
    return 1;
}

void seraph_resource_integration_snapshot(struct seraph_resource_integration_report *report) {
    if (!report) return;
    memset(report, 0, sizeof(*report));
    report->abi_version = SERAPH_RESOURCE_INTEGRATION_ABI;
    report->initialized = atomic_load_explicit(&integration.initialized, memory_order_acquire);
    report->enabled = !atomic_load_explicit(&integration.disable_requested, memory_order_acquire) &&
        atomic_load_explicit(&integration.enabled, memory_order_acquire);
    report->install_error = atomic_load_explicit(&integration.install_error, memory_order_acquire);
    report->install_stage = atomic_load_explicit(&integration.install_stage, memory_order_acquire);
    report->failure_stage = atomic_load_explicit(&integration.failure_stage, memory_order_acquire);
    /* Acquire completeness first: a true value publishes both count fields
     * and proves this one installation finished EOF and stream close. */
    report->maps_complete = atomic_load_explicit(&integration.maps_complete, memory_order_acquire);
    report->map_count = atomic_load_explicit(&integration.map_count_report, memory_order_acquire);
    report->map_capacity = MAX_MAPS;
    report->map_lines_seen = atomic_load_explicit(&integration.map_lines_seen, memory_order_acquire);
    report->slots_prepared = atomic_load_explicit(&integration.slots_prepared, memory_order_acquire);
#define COPY_COUNTER(name) report->name = atomic_load_explicit(&integration.name, memory_order_relaxed);
    REPORT_COUNTERS(COPY_COUNTER)
#undef COPY_COUNTER
}

void seraph_resource_integration_disable(void) {
    /* Sticky for this process: an installer finishing concurrently cannot
     * re-enable fallback after shutdown/disable has been requested. */
    atomic_store_explicit(&integration.disable_requested, 1, memory_order_release);
    atomic_store_explicit(&integration.enabled, 0, memory_order_release);
}

int seraph_resource_integration_start(const struct seraph_resource_integration_config *config,
    struct seraph_resource_integration_report *report) {
    /* One caller reserves installation; readers and a competing installer do
     * not wait on a mutex while /proc or the dynamic loader performs I/O. */
    int unreserved = 0;
    if (!atomic_compare_exchange_strong_explicit(&integration.install_reserved, &unreserved, 1,
                                                 memory_order_acq_rel, memory_order_acquire)) {
        seraph_resource_integration_snapshot(report);
        errno = EBUSY;
        return -1;
    }
    int failure = 0;
    if (atomic_load_explicit(&integration.initialized, memory_order_acquire)) { failure = EALREADY; goto done; }
    atomic_store_explicit(&integration.failure_stage, SERAPH_INSTALL_NONE, memory_order_release);
    atomic_store_explicit(&integration.install_error, 0, memory_order_release);
    install_stage(SERAPH_INSTALL_VALIDATE_CONFIG);
    if (!valid_config(config)) { failure = EINVAL; goto done; }
    if (atomic_load_explicit(&integration.disable_requested, memory_order_acquire)) { failure = ECANCELED; goto done; }
    /* These APIs run before dl_iterate_phdr; none is called from its callback. */
    install_stage(SERAPH_INSTALL_RESOLVE_ORIGINALS);
    if (resolve_originals() != 0) { failure = errno; goto done; }
    struct seraph_resource_io_ops originals = {
        .open_file = original_open, .open_stream = original_fopen, .fd_stream = original_fdopen,
        .stat_file = original_stat, .lstat_file = original_lstat, .access_file = original_access,
        .stat_fd = original_fstat, .fcntl_fd = original_fcntl, .close_fd = original_close
    };
    struct seraph_resource_io_broker broker = { .open_resource = observed_broker };
    install_stage(SERAPH_INSTALL_ADAPTER_INIT);
    if (seraph_resource_io_init(&integration.adapter, &config->io, &originals, &broker) != 0) { failure = errno; goto done; }
    install_stage(SERAPH_INSTALL_PAGE_SIZE);
    long page_size = sysconf(_SC_PAGESIZE);
    if (page_size <= 0 || (page_size & (page_size - 1)) || page_size > 65536) { failure = ENOTSUP; goto done; }
    integration.page_size = (size_t)page_size;
    atomic_store_explicit(&integration.initialized, 1, memory_order_release);
    struct mapped_module modules[SERAPH_RESOURCE_MAX_MODULES];
    memset(modules, 0, sizeof(modules));
    install_stage(SERAPH_INSTALL_PIN_MODULES);
    for (size_t i = 0; i < config->module_count; ++i) {
        struct find_request request = { .basename = config->modules[i].basename };
        dl_iterate_phdr(find_module, &request);
        if (request.module.matches != 1 || !request.module.phnum) { failure = ENOENT; goto done; }
        integration.module_handles[i] = dlopen(request.module.name, RTLD_NOW | RTLD_LOCAL | RTLD_NOLOAD);
        if (!integration.module_handles[i]) { failure = ENOENT; goto done; }
        struct find_request pinned = { .basename = config->modules[i].basename };
        dl_iterate_phdr(find_module, &pinned);
        if (pinned.module.matches != 1 || pinned.module.bias != request.module.bias ||
            pinned.module.phdr != request.module.phdr) { failure = ESTALE; goto done; }
        modules[i] = pinned.module;
    }
    install_stage(SERAPH_INSTALL_READ_MAPS);
    if (read_memory_maps() != 0) { failure = errno; goto done; }
    for (size_t i = 0; i < config->module_count; ++i) {
        install_stage(SERAPH_INSTALL_VERIFY_MODULE);
        if (verify_module(&modules[i], config->modules[i].expected_build_id) != 0 ||
            prepare_module_slots(&modules[i]) != 0) { failure = errno; goto done; }
        INCREMENT(modules_verified);
    }
    if (!integration.slot_count) { failure = ENOENT; goto done; }
    if (atomic_load_explicit(&integration.disable_requested, memory_order_acquire)) { failure = ECANCELED; goto done; }
    install_stage(SERAPH_INSTALL_APPLY_SLOTS);
    if (apply_slots() != 0) { failure = errno; goto done; }
    install_stage(SERAPH_INSTALL_FINALIZE);
    if (atomic_load_explicit(&integration.disable_requested, memory_order_acquire)) {
        failure = ECANCELED; rollback_slots(); goto done;
    }
    atomic_store_explicit(&integration.enabled, 1, memory_order_release);
    install_stage(SERAPH_INSTALL_COMPLETE);
done:
    if (failure && failure != EALREADY) {
        record_install_failure(failure);
    }
    seraph_resource_integration_snapshot(report);
    atomic_store_explicit(&integration.install_reserved, 0, memory_order_release);
    errno = failure;
    return failure ? -1 : 0;
}
