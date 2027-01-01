/*
 * Small SysV shared-memory compatibility layer for the Android PostgreSQL
 * build used by the Seraph manager.
 *
 * Android does not expose the SysV IPC calls to ordinary application UIDs.
 * Termux's libandroid-shmem normally emulates them with ashmem file
 * descriptors and a UNIX socket.  That socket cannot be created reliably in
 * a standalone APK: the old implementation retried readlink/symlink while
 * trying to find its fixed Termux path.  PostgreSQL only needs a small,
 * process-local segment for its bootstrap checks, so a regular app-private
 * file mapped with MAP_SHARED is sufficient and also works after fork/exec.
 *
 * The directory is supplied by SERAPH_SHMEM_DIR.  It is intentionally an
 * explicit environment value so this library never guesses /tmp, /dev/shm,
 * a Termux path, or a path belonging to another application.
 */

#define _GNU_SOURCE

#include <errno.h>
#include <fcntl.h>
#include <linux/ipc.h>
#include <linux/shm.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <unistd.h>

#ifndef IPC_RMID
#define IPC_RMID 0
#endif
#ifndef IPC_SET
#define IPC_SET 1
#endif
#ifndef IPC_STAT
#define IPC_STAT 2
#endif
#ifndef IPC_CREAT
#define IPC_CREAT 01000
#endif
#ifndef IPC_EXCL
#define IPC_EXCL 02000
#endif
#ifndef SHM_RDONLY
#define SHM_RDONLY 010000
#endif

#define SHMEM_MAX_SEGMENTS 64
#define SHMEM_PATH_MAX 512
#define SHMEM_ID_PREFIX 0x40000000

typedef struct {
    int used;
    int id;
    key_t key;
    size_t size;
    int fd;
    unsigned long attach_count;
    unsigned long mode;
    uid_t uid;
    gid_t gid;
    pid_t cpid;
    pid_t lpid;
    time_t ctime;
    time_t atime;
    time_t dtime;
    int removed;
    char path[SHMEM_PATH_MAX];
} shmem_segment;

typedef struct {
    void *address;
    size_t size;
    int id;
    shmem_segment *segment;
} shmem_mapping;

static pthread_mutex_t shmem_lock = PTHREAD_MUTEX_INITIALIZER;
static shmem_segment shmem_segments[SHMEM_MAX_SEGMENTS];
static shmem_mapping shmem_mappings[SHMEM_MAX_SEGMENTS * 2];
static unsigned int shmem_next_id;

static const char *shmem_directory(void) {
    const char *value = getenv("SERAPH_SHMEM_DIR");
    if (value == NULL || value[0] == '\0') {
        errno = EINVAL;
        return NULL;
    }
    return value;
}

static int shmem_make_directory(const char *directory) {
    struct stat st;
    if (stat(directory, &st) == 0) {
        if (!S_ISDIR(st.st_mode)) {
            errno = ENOTDIR;
            return -1;
        }
        return 0;
    }
    if (errno != ENOENT) return -1;
    if (mkdir(directory, 0700) == 0 || errno == EEXIST) return 0;
    return -1;
}

static int shmem_make_path(char *path, size_t path_size, int id) {
    const char *directory = shmem_directory();
    if (directory == NULL) return -1;
    if (shmem_make_directory(directory) != 0) return -1;
    int n = snprintf(path, path_size, "%s/shm-%08x", directory,
                     (unsigned int)id);
    if (n < 0 || (size_t)n >= path_size) {
        errno = ENAMETOOLONG;
        return -1;
    }
    return 0;
}

static int shmem_allocate_id(void) {
    if (shmem_next_id == 0) {
        /* Include the PID so two app processes do not reuse a pathname. */
        shmem_next_id = ((unsigned int)getpid() & 0x1fffU) << 12;
        if (shmem_next_id == 0) shmem_next_id = 1;
    }
    shmem_next_id = (shmem_next_id + 1U) & 0x3fffffffU;
    if (shmem_next_id == 0) shmem_next_id = 1;
    return SHMEM_ID_PREFIX | (int)shmem_next_id;
}

static shmem_segment *shmem_find_locked(int id) {
    for (size_t i = 0; i < SHMEM_MAX_SEGMENTS; ++i) {
        if (shmem_segments[i].used && shmem_segments[i].id == id) {
            return &shmem_segments[i];
        }
    }
    return NULL;
}

static shmem_segment *shmem_find_key_locked(key_t key) {
    if (key == IPC_PRIVATE) return NULL;
    for (size_t i = 0; i < SHMEM_MAX_SEGMENTS; ++i) {
        if (shmem_segments[i].used && !shmem_segments[i].removed &&
            shmem_segments[i].key == key) {
            return &shmem_segments[i];
        }
    }
    return NULL;
}

static shmem_segment *shmem_new_slot_locked(void) {
    for (size_t i = 0; i < SHMEM_MAX_SEGMENTS; ++i) {
        if (!shmem_segments[i].used) {
            memset(&shmem_segments[i], 0, sizeof(shmem_segments[i]));
            shmem_segments[i].used = 1;
            shmem_segments[i].fd = -1;
            return &shmem_segments[i];
        }
    }
    errno = ENOSPC;
    return NULL;
}

static void shmem_release_slot_locked(shmem_segment *segment) {
    if (segment == NULL || !segment->used) return;
    if (segment->fd >= 0) close(segment->fd);
    if (segment->removed && segment->path[0] != '\0') unlink(segment->path);
    memset(segment, 0, sizeof(*segment));
}

static int shmem_open_for_id_locked(int id, shmem_segment **out) {
    shmem_segment *segment = shmem_find_locked(id);
    if (segment != NULL) {
        *out = segment;
        return 0;
    }

    char path[SHMEM_PATH_MAX];
    if (shmem_make_path(path, sizeof(path), id) != 0) return -1;
    int fd = open(path, O_RDWR | O_CLOEXEC);
    if (fd < 0) return -1;
    struct stat st;
    if (fstat(fd, &st) != 0 || st.st_size <= 0) {
        int saved = errno == 0 ? EINVAL : errno;
        close(fd);
        errno = saved;
        return -1;
    }
    segment = shmem_new_slot_locked();
    if (segment == NULL) {
        close(fd);
        return -1;
    }
    segment->id = id;
    segment->key = IPC_PRIVATE;
    segment->size = (size_t)st.st_size;
    segment->fd = fd;
    segment->mode = 0600;
    segment->uid = geteuid();
    segment->gid = getegid();
    segment->cpid = getpid();
    segment->lpid = getpid();
    segment->ctime = time(NULL);
    strncpy(segment->path, path, sizeof(segment->path) - 1);
    segment->path[sizeof(segment->path) - 1] = '\0';
    *out = segment;
    return 0;
}

static int shmem_add_mapping_locked(void *address, size_t size, int id,
                                    shmem_segment *segment) {
    for (size_t i = 0; i < sizeof(shmem_mappings) / sizeof(shmem_mappings[0]); ++i) {
        if (shmem_mappings[i].address == NULL) {
            shmem_mappings[i].address = address;
            shmem_mappings[i].size = size;
            shmem_mappings[i].id = id;
            shmem_mappings[i].segment = segment;
            segment->attach_count++;
            segment->atime = time(NULL);
            segment->lpid = getpid();
            return 0;
        }
    }
    errno = ENOSPC;
    return -1;
}

static shmem_mapping *shmem_find_mapping_locked(const void *address) {
    for (size_t i = 0; i < sizeof(shmem_mappings) / sizeof(shmem_mappings[0]); ++i) {
        if (shmem_mappings[i].address == address) return &shmem_mappings[i];
    }
    return NULL;
}

int libandroid_shmget(key_t key, size_t size, int flags) {
    if (size == 0) size = 1;
    if (size > (size_t)SSIZE_MAX) {
        errno = EINVAL;
        return -1;
    }

    pthread_mutex_lock(&shmem_lock);
    shmem_segment *existing = shmem_find_key_locked(key);
    if (existing != NULL) {
        if ((flags & IPC_CREAT) && (flags & IPC_EXCL)) {
            pthread_mutex_unlock(&shmem_lock);
            errno = EEXIST;
            return -1;
        }
        if (size > existing->size) {
            pthread_mutex_unlock(&shmem_lock);
            errno = EINVAL;
            return -1;
        }
        int id = existing->id;
        pthread_mutex_unlock(&shmem_lock);
        return id;
    }
    if (key != IPC_PRIVATE && !(flags & IPC_CREAT)) {
        pthread_mutex_unlock(&shmem_lock);
        errno = ENOENT;
        return -1;
    }

    shmem_segment *segment = shmem_new_slot_locked();
    if (segment == NULL) {
        pthread_mutex_unlock(&shmem_lock);
        return -1;
    }
    segment->id = shmem_allocate_id();
    segment->key = key;
    segment->size = size;
    segment->mode = (unsigned long)(flags & 0777);
    if (segment->mode == 0) segment->mode = 0600;
    segment->uid = geteuid();
    segment->gid = getegid();
    segment->cpid = getpid();
    segment->lpid = getpid();
    segment->ctime = time(NULL);
    if (shmem_make_path(segment->path, sizeof(segment->path), segment->id) != 0) {
        shmem_release_slot_locked(segment);
        pthread_mutex_unlock(&shmem_lock);
        return -1;
    }
    segment->fd = open(segment->path, O_CREAT | O_EXCL | O_RDWR | O_CLOEXEC,
                       (mode_t)segment->mode);
    if (segment->fd < 0 || ftruncate(segment->fd, (off_t)size) != 0) {
        int saved = errno;
        shmem_release_slot_locked(segment);
        unlink(segment->path);
        pthread_mutex_unlock(&shmem_lock);
        errno = saved;
        return -1;
    }
    pthread_mutex_unlock(&shmem_lock);
    return segment->id;
}

void *libandroid_shmat(int id, const void *address, int flags) {
    (void)flags;
    pthread_mutex_lock(&shmem_lock);
    shmem_segment *segment = NULL;
    if (shmem_open_for_id_locked(id, &segment) != 0) {
        pthread_mutex_unlock(&shmem_lock);
        return MAP_FAILED;
    }
    int protection = PROT_READ | ((flags & SHM_RDONLY) ? 0 : PROT_WRITE);
    int map_flags = MAP_SHARED;
    void *mapped = mmap((void *)address, segment->size, protection, map_flags,
                        segment->fd, 0);
    if (mapped == MAP_FAILED || shmem_add_mapping_locked(mapped, segment->size,
                                                         id, segment) != 0) {
        int saved = errno;
        if (mapped != MAP_FAILED) munmap(mapped, segment->size);
        pthread_mutex_unlock(&shmem_lock);
        errno = saved;
        return MAP_FAILED;
    }
    pthread_mutex_unlock(&shmem_lock);
    return mapped;
}

int libandroid_shmdt(const void *address) {
    pthread_mutex_lock(&shmem_lock);
    shmem_mapping *mapping = shmem_find_mapping_locked(address);
    if (mapping == NULL) {
        pthread_mutex_unlock(&shmem_lock);
        errno = EINVAL;
        return -1;
    }
    int result = munmap(mapping->address, mapping->size);
    int saved = errno;
    shmem_segment *segment = mapping->segment;
    if (segment != NULL && segment->attach_count > 0) segment->attach_count--;
    if (segment != NULL && segment->removed && segment->attach_count == 0) {
        shmem_release_slot_locked(segment);
    }
    memset(mapping, 0, sizeof(*mapping));
    pthread_mutex_unlock(&shmem_lock);
    if (result != 0) errno = saved;
    return result;
}

static int shmem_fill_stat(const shmem_segment *segment, struct shmid64_ds *out) {
    if (out == NULL) {
        errno = EFAULT;
        return -1;
    }
    memset(out, 0, sizeof(*out));
    out->shm_perm.key = segment->key;
    out->shm_perm.uid = segment->uid;
    out->shm_perm.gid = segment->gid;
    out->shm_perm.cuid = segment->uid;
    out->shm_perm.cgid = segment->gid;
    out->shm_perm.mode = (unsigned short)segment->mode;
    out->shm_segsz = segment->size;
    out->shm_atime = segment->atime;
    out->shm_dtime = segment->dtime;
    out->shm_ctime = segment->ctime;
    out->shm_cpid = segment->cpid;
    out->shm_lpid = segment->lpid;
    out->shm_nattch = segment->attach_count;
    return 0;
}

int libandroid_shmctl(int id, int command, struct shmid64_ds *buffer) {
    pthread_mutex_lock(&shmem_lock);
    shmem_segment *segment = NULL;
    if (shmem_open_for_id_locked(id, &segment) != 0) {
        pthread_mutex_unlock(&shmem_lock);
        errno = EINVAL;
        return -1;
    }
    int result = 0;
    if (command == IPC_STAT) {
        result = shmem_fill_stat(segment, buffer);
    } else if (command == IPC_RMID) {
        segment->removed = 1;
        segment->dtime = time(NULL);
        if (segment->attach_count == 0) shmem_release_slot_locked(segment);
    } else if (command == IPC_SET) {
        if (buffer == NULL) {
            result = -1;
            errno = EFAULT;
        } else {
            segment->mode = buffer->shm_perm.mode & 0777;
        }
    } else {
        result = -1;
        errno = EINVAL;
    }
    pthread_mutex_unlock(&shmem_lock);
    return result;
}

int libandroid_shmat_fd(int id, size_t *out_size) {
    pthread_mutex_lock(&shmem_lock);
    shmem_segment *segment = NULL;
    if (shmem_open_for_id_locked(id, &segment) != 0) {
        pthread_mutex_unlock(&shmem_lock);
        return -1;
    }
    int result = dup(segment->fd);
    if (result >= 0 && out_size != NULL) *out_size = segment->size;
    pthread_mutex_unlock(&shmem_lock);
    return result;
}

int libandroid_shmdt_fd(int fd) {
    return close(fd);
}

/* Export the conventional names as well; a few PostgreSQL helper objects
 * refer to these symbols directly when built against <sys/shm.h>. */
int shmget(key_t key, size_t size, int flags) {
    return libandroid_shmget(key, size, flags);
}
void *shmat(int id, const void *address, int flags) {
    return libandroid_shmat(id, address, flags);
}
int shmdt(const void *address) {
    return libandroid_shmdt(address);
}
int shmctl(int id, int command, struct shmid64_ds *buffer) {
    return libandroid_shmctl(id, command, buffer);
}
