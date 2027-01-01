#include "memory_maps.h"

#include <errno.h>
#include <limits.h>
#include <string.h>

static int maps_hex(const char **cursor, unsigned long long maximum,
    unsigned long long *value) {
    const char *p = *cursor;
    unsigned long long number = 0;
    size_t digits = 0;
    for (;;) {
        unsigned digit;
        if (*p >= '0' && *p <= '9') digit = (unsigned)(*p - '0');
        else if (*p >= 'a' && *p <= 'f') digit = (unsigned)(*p - 'a' + 10);
        else if (*p >= 'A' && *p <= 'F') digit = (unsigned)(*p - 'A' + 10);
        else break;
        if (number > (maximum - digit) / 16) return -1;
        number = number * 16 + digit;
        ++p; ++digits;
    }
    if (!digits) return 0;
    *cursor = p; *value = number;
    return 1;
}

static int maps_space(const char **cursor) {
    if (**cursor != ' ' && **cursor != '\t') return 0;
    do { ++*cursor; } while (**cursor == ' ' || **cursor == '\t');
    return 1;
}

static enum seraph_maps_error maps_line(const char *line, struct seraph_memory_map *map) {
    const char *p = line;
    unsigned long long begin, end, ignored;
    int a = maps_hex(&p, UINTPTR_MAX, &begin);
    if (a < 0) return SERAPH_MAPS_OVERFLOW;
    if (!a || *p++ != '-') return SERAPH_MAPS_FORMAT;
    a = maps_hex(&p, UINTPTR_MAX, &end);
    if (a < 0) return SERAPH_MAPS_OVERFLOW;
    if (!a || begin >= end || !maps_space(&p)) return SERAPH_MAPS_FORMAT;
    int protection = 0;
    if (*p == 'r') protection |= SERAPH_MAP_READ; else if (*p != '-') return SERAPH_MAPS_FORMAT;
    ++p;
    if (*p == 'w') protection |= SERAPH_MAP_WRITE; else if (*p != '-') return SERAPH_MAPS_FORMAT;
    ++p;
    if (*p == 'x') protection |= SERAPH_MAP_EXEC; else if (*p != '-') return SERAPH_MAPS_FORMAT;
    ++p;
    if (*p != 'p' && *p != 's') return SERAPH_MAPS_FORMAT;
    ++p;
    if (!maps_space(&p)) return SERAPH_MAPS_FORMAT;
    a = maps_hex(&p, ULLONG_MAX, &ignored); /* file offset */
    if (a < 0) return SERAPH_MAPS_OVERFLOW;
    if (!a || !maps_space(&p)) return SERAPH_MAPS_FORMAT;
    a = maps_hex(&p, ULLONG_MAX, &ignored); /* device major */
    if (a < 0) return SERAPH_MAPS_OVERFLOW;
    if (!a || *p++ != ':') return SERAPH_MAPS_FORMAT;
    a = maps_hex(&p, ULLONG_MAX, &ignored); /* device minor */
    if (a < 0) return SERAPH_MAPS_OVERFLOW;
    if (!a || !maps_space(&p)) return SERAPH_MAPS_FORMAT;
    unsigned long long inode = 0;
    size_t digits = 0;
    while (*p >= '0' && *p <= '9') {
        unsigned digit = (unsigned)(*p - '0');
        if (inode > (ULLONG_MAX - digit) / 10) return SERAPH_MAPS_OVERFLOW;
        inode = inode * 10 + digit; ++p; ++digits;
    }
    if (!digits || (*p != '\n' && *p != ' ' && *p != '\t')) return SERAPH_MAPS_FORMAT;
    /* The optional pathname is not used for identity or access decisions. */
    *map = (struct seraph_memory_map) {(uintptr_t)begin, (uintptr_t)end, protection};
    return SERAPH_MAPS_OK;
}

int seraph_parse_memory_maps(FILE *stream, struct seraph_memory_map *maps,
    size_t capacity, struct seraph_maps_parse_result *result) {
    if (!result) return -1;
    memset(result, 0, sizeof(*result));
    if (!stream || !maps || !capacity) { result->error = SERAPH_MAPS_INVALID_ARGUMENT; return -1; }
    char line[SERAPH_MAP_LINE_CAPACITY];
    while (fgets(line, sizeof(line), stream)) {
        ++result->lines_seen;
        if (!strchr(line, '\n')) { result->error = SERAPH_MAPS_OVERFLOW; return -1; }
        struct seraph_memory_map map;
        result->error = maps_line(line, &map);
        if (result->error != SERAPH_MAPS_OK) return -1;
        if (result->count && maps[result->count - 1].end > map.begin) {
            result->error = SERAPH_MAPS_FORMAT; return -1;
        }
        if (result->count == capacity) { result->error = SERAPH_MAPS_OVERFLOW; return -1; }
        maps[result->count++] = map;
    }
    if (ferror(stream)) {
        result->error = SERAPH_MAPS_READ_ERROR; result->read_errno = errno ? errno : EIO; return -1;
    }
    if (!result->count) { result->error = SERAPH_MAPS_FORMAT; return -1; }
    return 0;
}
