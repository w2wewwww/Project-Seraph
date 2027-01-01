#ifndef SERAPH_NATIVE_INDEX_BATCH_GATE_H
#define SERAPH_NATIVE_INDEX_BATCH_GATE_H

#include "seraph_resource_integration.h"
#include <limits.h>
#include <stdint.h>
#include <string.h>

#ifdef __cplusplus
#define SERAPH_INDEX_PROFILE_FN static constexpr
#else
#define SERAPH_INDEX_PROFILE_FN static inline
#endif

struct seraph_fixed_index_profile {
    const char *cache_key;
    const char *version;
    uint64_t expected_size;
    int64_t expected_mtime_unix;
    /* Root UID-0 source observation, not a published digest or runtime FD hash. */
    const char *root_observed_sha256;
};

SERAPH_INDEX_PROFILE_FN int seraph_fixed_index_hex(const char *value, size_t digits) {
    if (!value) return 0;
    for (size_t i = 0; i < digits; ++i)
        if (!((value[i] >= '0' && value[i] <= '9') || (value[i] >= 'a' && value[i] <= 'f')))
            return 0;
    return value[digits] == 0;
}

SERAPH_INDEX_PROFILE_FN int seraph_fixed_index_same_hex(const char *a, const char *b, size_t digits) {
    for (size_t i = 0; i < digits; ++i) if (a[i] != b[i]) return 0;
    return 1;
}

SERAPH_INDEX_PROFILE_FN int seraph_fixed_index_profiles_valid(
    const struct seraph_fixed_index_profile *profiles, size_t count) {
    if (!profiles || !count || count > SERAPH_RESOURCE_INDEX_MAX_BATCH) return 0;
    uint64_t total = 0;
    for (size_t i = 0; i < count; ++i) {
        const struct seraph_fixed_index_profile *p = &profiles[i];
        if (!seraph_fixed_index_hex(p->cache_key, 32) || !seraph_fixed_index_hex(p->version, 32) ||
            !seraph_fixed_index_hex(p->root_observed_sha256, 64) ||
            p->expected_size < 8 || p->expected_size > INT64_MAX ||
            p->expected_mtime_unix < 0 || p->expected_mtime_unix > INT32_MAX ||
            p->expected_size > UINT64_MAX - total) return 0;
        total += p->expected_size;
        for (size_t j = 0; j < i; ++j)
            if (seraph_fixed_index_same_hex(p->cache_key, profiles[j].cache_key, 32) &&
                seraph_fixed_index_same_hex(p->version, profiles[j].version, 32)) return 0;
    }
    return 1;
}

SERAPH_INDEX_PROFILE_FN uint64_t seraph_fixed_index_total_bytes(
    const struct seraph_fixed_index_profile *profiles, size_t count) {
    uint64_t total = 0;
    for (size_t i = 0; i < count; ++i) total += profiles[i].expected_size;
    return total;
}
#undef SERAPH_INDEX_PROFILE_FN

struct seraph_index_batch_summary {
    size_t expected, processed, unprocessed;
    size_t created, preserved_info, preserved_local_data, source_verified;
    size_t rejected, source_failed, clone_failed, cancelled, unknown_outcomes;
    size_t directory_sync_unconfirmed, semantic_errors;
    int arguments_valid, counts_match_api, logical_ready;
};

/* Evaluates the actual API results without resource I/O or a VM lease. Unknown,
 * failed, cancelled, malformed or incomplete results cannot start a worker.
 * Directory fsync is advisory for these reconstructible clone-only indexes:
 * CREATED/error0/header1/index1 remains logically ready with durability unknown.
 * Preserved results may have header0 or header1 (a publication race), but their
 * existing clone contents and directory durability are never inferred. */
static inline struct seraph_index_batch_summary seraph_index_batch_evaluate(
    const struct seraph_resource_index_entry_result *entries, size_t expected,
    const struct seraph_resource_index_batch_result *api, int start_rc, int cancelled_at_return) {
    struct seraph_index_batch_summary s;
    memset(&s, 0, sizeof(s));
    s.expected = expected;
    if (!entries || !api || !expected || expected > SERAPH_RESOURCE_INDEX_MAX_BATCH) return s;
    s.arguments_valid = 1;
    s.processed = api->processed;
    s.unprocessed = expected > s.processed ? expected - s.processed : 0;
    const size_t count = s.processed < expected ? s.processed : expected;
    for (size_t i = 0; i < count; ++i) {
        const struct seraph_resource_index_entry_result *r = &entries[i];
        int bad = r->error_number < 0 ||
            (r->source_header_verified != 0 && r->source_header_verified != 1) ||
            (r->index_created != 0 && r->index_created != 1) ||
            (r->directory_sync_succeeded != 0 && r->directory_sync_succeeded != 1);
        s.source_verified += r->source_header_verified == 1;
        switch (r->outcome) {
        case SERAPH_INDEX_CREATED:
            ++s.created;
            bad |= r->error_number != 0 || r->source_header_verified != 1 || r->index_created != 1;
            s.directory_sync_unconfirmed += r->directory_sync_succeeded == 0;
            break;
        case SERAPH_INDEX_PRESERVED_INFO:
            ++s.preserved_info;
            bad |= r->error_number != 0 || r->index_created != 0 || r->directory_sync_succeeded != 0;
            break;
        case SERAPH_INDEX_PRESERVED_LOCAL_DATA:
            ++s.preserved_local_data;
            bad |= r->error_number != 0 || r->index_created != 0 || r->directory_sync_succeeded != 0;
            break;
        case SERAPH_INDEX_REJECTED_ENTRY: ++s.rejected; break;
        case SERAPH_INDEX_SOURCE_FAILED: ++s.source_failed; break;
        case SERAPH_INDEX_CLONE_FAILED: ++s.clone_failed; break;
        case SERAPH_INDEX_CANCELLED: ++s.cancelled; break;
        default: ++s.unknown_outcomes; bad = 1; break;
        }
        s.semantic_errors += bad ? 1 : 0;
    }
    s.counts_match_api = s.processed == count &&
        s.created == api->created && s.preserved_info == api->preserved_info &&
        s.preserved_local_data == api->preserved_local_data && s.source_verified == api->source_verified &&
        s.rejected == api->rejected && s.source_failed == api->source_failed &&
        s.clone_failed == api->clone_failed && s.cancelled == api->cancelled;
    s.logical_ready = start_rc == 0 && !cancelled_at_return && s.counts_match_api &&
        s.processed == expected && !s.semantic_errors && !s.unknown_outcomes &&
        !s.rejected && !s.source_failed && !s.clone_failed && !s.cancelled &&
        s.created + s.preserved_info + s.preserved_local_data == expected;
    return s;
}

#endif
