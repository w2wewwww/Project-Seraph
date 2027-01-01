#ifndef SERAPH_MEMORY_MAPS_H
#define SERAPH_MEMORY_MAPS_H

#include <stddef.h>
#include <stdint.h>
#include <stdio.h>

/* Linux mmap protection bits, checked against sys/mman.h by the installer. */
enum { SERAPH_MAP_READ = 1, SERAPH_MAP_WRITE = 2, SERAPH_MAP_EXEC = 4,
       SERAPH_MAP_LINE_CAPACITY = 2048, SERAPH_MAP_STORAGE_CAPACITY = 16384 };

struct seraph_memory_map { uintptr_t begin, end; int protection; };
enum seraph_maps_error {
    SERAPH_MAPS_OK = 0, SERAPH_MAPS_INVALID_ARGUMENT, SERAPH_MAPS_FORMAT,
    SERAPH_MAPS_OVERFLOW, SERAPH_MAPS_READ_ERROR
};
struct seraph_maps_parse_result {
    size_t count, lines_seen;
    enum seraph_maps_error error;
    int read_errno;
};

/* Owns no stream/heap/OS handle. Reads every line to EOF or a reported error.
 * On failure the validated prefix remains observable but is never usable as
 * a complete maps snapshot. The caller must also check stream close success. */
int seraph_parse_memory_maps(FILE *stream, struct seraph_memory_map *maps,
    size_t capacity, struct seraph_maps_parse_result *result);

#endif
