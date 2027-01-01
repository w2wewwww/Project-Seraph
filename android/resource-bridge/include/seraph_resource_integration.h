#ifndef SERAPH_RESOURCE_INTEGRATION_H
#define SERAPH_RESOURCE_INTEGRATION_H

#include "seraph_resource_io_adapter.h"

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

enum {
    SERAPH_RESOURCE_INTEGRATION_ABI = 2,
    SERAPH_RESOURCE_MAX_MODULES = 3,
    SERAPH_RESOURCE_INDEX_MAX_BATCH = 64,
    SERAPH_RESOURCE_MAP_CAPACITY = 16384
};

enum seraph_resource_install_stage {
    SERAPH_INSTALL_NONE = 0,
    SERAPH_INSTALL_VALIDATE_CONFIG = 1,
    SERAPH_INSTALL_RESOLVE_ORIGINALS = 2,
    SERAPH_INSTALL_ADAPTER_INIT = 3,
    SERAPH_INSTALL_PAGE_SIZE = 4,
    SERAPH_INSTALL_PIN_MODULES = 5,
    SERAPH_INSTALL_READ_MAPS = 6,
    SERAPH_INSTALL_VERIFY_MODULE = 7,
    SERAPH_INSTALL_READ_DYNAMIC = 8,
    SERAPH_INSTALL_COLLECT_RELOCATIONS = 9,
    SERAPH_INSTALL_APPLY_SLOTS = 10,
    SERAPH_INSTALL_FINALIZE = 11,
    SERAPH_INSTALL_COMPLETE = 12
};

/* The bootstrap verifies the APK/package/signature/version and complete file
 * SHA256 before calling this API. This layer checks the mapped GNU BuildID,
 * ELF layout and existing import targets again. A fingerprint string records
 * the bootstrap's verified file; it is not a claim that this library hashes
 * an APK entry. Only the three named game resource consumers are permitted. */
struct seraph_resource_module_gate {
    const char *basename;            /* libunity.so, libcri_ware_unity.so,
                                     * or explicitly gated libil2cpp.so. */
    const char *expected_build_id;   /* 2..128 lowercase hex characters. */
    const char *verified_file_sha256;/* Exactly 64 lowercase hex characters. */
};

struct seraph_resource_integration_config {
    uint32_t abi_version;
    uint32_t clone_uid;              /* Must equal getuid(). */
    int bootstrap_verified;          /* All caller gates above passed. */
    struct seraph_resource_io_config io; /* Exact Context externalFilesDir. */
    const struct seraph_resource_module_gate *modules;
    size_t module_count;
};

struct seraph_resource_integration_report {
    uint32_t abi_version;
    int initialized;
    int enabled;
    int install_error;
    uint64_t modules_verified;
    uint64_t import_slots_installed;
    uint64_t import_slots_rolled_back;
    uint64_t import_slots_preserved_unknown;
    uint64_t protection_restore_failures;
    uint64_t loader_broker_requests;
    uint64_t loader_broker_failures;
    uint64_t loader_shared_opens;
    uint64_t loader_shared_stats;
    uint64_t loader_read_calls;
    uint64_t loader_read_bytes;
    uint64_t loader_mmap_calls;
    uint64_t loader_mmap_successes;    /* A mapped range, not content decoded. */
    uint64_t loader_mmap_denied;
    uint64_t loader_shared_closes;
    uint64_t fd_tracking_overflow;
    int install_stage;               /* enum seraph_resource_install_stage. */
    int failure_stage;               /* Primary failure; rollback cannot replace it. */
    uint64_t map_count;              /* Validated entries stored, including partial failure. */
    uint64_t map_capacity;           /* Fixed hard bound, never a truncated success. */
    uint64_t map_lines_seen;         /* Includes the first rejected line; not total after failure. */
    uint64_t slots_prepared;         /* Partial count before installation if a gate fails. */
    int maps_complete;              /* Only true after full EOF and successful close. */
};

/* Install once after caller fingerprint gates. Pins verified modules for the
 * process lifetime, replaces only their allowlisted PLT/GOT import slots, and
 * keeps libc and the original app untouched. Failure disables all wrappers;
 * only this attempt's unchanged slots are rolled back. State/originals remain
 * alive even after a partial failure. No Unity/IL2CPP managed method is called.
 * No networking permission or server redirect is added by this API. */
int seraph_resource_integration_start(
    const struct seraph_resource_integration_config *config,
    struct seraph_resource_integration_report *report);

/* Permanently disable forwarding for this process, including concurrent
 * installation, without unpatching/freeing live state.
 * Existing source FDs remain readonly. Restart the app to remove all hooks. */
void seraph_resource_integration_disable(void);
void seraph_resource_integration_snapshot(
    struct seraph_resource_integration_report *report);

struct seraph_resource_unity_index_entry {
    char cache_key[33];              /* 32 lowercase hex + NUL. */
    char version[33];                /* 32 lowercase hex + NUL. */
    uint64_t expected_size;
    int64_t expected_mtime_unix;     /* Seconds, 0..INT32_MAX. */
};

enum seraph_resource_index_outcome {
    SERAPH_INDEX_CREATED = 1,
    SERAPH_INDEX_PRESERVED_INFO = 2,
    SERAPH_INDEX_PRESERVED_LOCAL_DATA = 3,
    SERAPH_INDEX_REJECTED_ENTRY = 4,
    SERAPH_INDEX_SOURCE_FAILED = 5,
    SERAPH_INDEX_CLONE_FAILED = 6,
    SERAPH_INDEX_CANCELLED = 7
};

struct seraph_resource_index_entry_result {
    enum seraph_resource_index_outcome outcome;
    int error_number;
    int source_header_verified;
    int index_created;
    int directory_sync_succeeded;
};

struct seraph_resource_index_batch_result {
    size_t processed;
    size_t created;
    size_t preserved_info;
    size_t preserved_local_data;
    size_t source_verified;
    size_t rejected;
    size_t source_failed;
    size_t clone_failed;
    size_t cancelled;
};

struct seraph_resource_index_config {
    uint32_t abi_version;
    uint32_t clone_uid;
    int bootstrap_verified;
    struct seraph_resource_io_config io;
    /* NULL uses the production UID-0 SCM_RIGHTS broker. An override is solely
     * for an isolated fixture and must preserve its FD ownership contract. */
    const struct seraph_resource_io_broker *fixture_broker;
    void *cancel_context;
    int (*is_cancelled)(void *);      /* Checked between entries. */
};

/* Independent of the VM read lease and hook installation. At most 64 entries
 * per call; the caller can queue another batch/cancel without monopolizing VM
 * readiness. Before writing an entry it checks the broker FD's readonly mode,
 * regular type, CLOEXEC, size, exact metadata and UnityFS\0 header with pread.
 * It writes only clone UnityCache/Shared/key/version/__info using
 * -1\n<current_time>\n1\n__data\n and atomic no-replace publication. Existing __info or
 * __data (including unusual objects) are preserved without reading them.
 * Neither original __info nor Sound indexes/PlayerPrefs are shared or copied.
 * All source FDs close before return; index probes never count as game reads.
 * Returns -1 only for invalid config/API or inability to open the clone root;
 * per-entry failures are explicit results and the batch continues. */
int seraph_resource_index_initialize_batch(
    const struct seraph_resource_index_config *config,
    const struct seraph_resource_unity_index_entry *entries,
    size_t count,
    struct seraph_resource_index_entry_result *entry_results,
    struct seraph_resource_index_batch_result *batch_result);

#ifdef __cplusplus
}
#endif

#endif
