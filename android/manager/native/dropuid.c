#define _GNU_SOURCE
#include <errno.h>
#include <grp.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

static int parse_id(const char *text, unsigned long *value) {
    char *end = NULL;
    errno = 0;
    unsigned long parsed = strtoul(text, &end, 10);
    if (errno != 0 || end == text || *end != '\0' || parsed > UINT32_MAX) return -1;
    *value = parsed;
    return 0;
}

int main(int argc, char **argv) {
    unsigned long uid;
    unsigned long gid;
    if (geteuid() != 0 || argc < 4 || parse_id(argv[1], &uid) != 0 || parse_id(argv[2], &gid) != 0) {
        fprintf(stderr, "dropuid: expected root and UID GID COMMAND [ARGS...]\n");
        return 126;
    }
    if (setgroups(0, NULL) != 0 || setgid((gid_t)gid) != 0 || setuid((uid_t)uid) != 0) {
        perror("dropuid: set credentials");
        return 126;
    }
    execv(argv[3], &argv[3]);
    perror("dropuid: exec");
    return 127;
}
