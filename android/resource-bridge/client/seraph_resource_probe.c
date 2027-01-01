#include "seraph_resource_client.h"

#include <errno.h>
#include <inttypes.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

int main(int argc, char **argv) {
    if (argc != 5 || (strcmp(argv[3], "unity") != 0 && strcmp(argv[3], "sound") != 0)) {
        fprintf(stderr, "Usage: %s @socket expected_daemon_uid unity|sound relative_payload_path\n", argv[0]);
        return 2;
    }
    char *end = NULL;
    errno = 0;
    unsigned long uid = strtoul(argv[2], &end, 10);
    if (errno || !end || *end || uid > UINT32_MAX) {
        fprintf(stderr, "expected_daemon_uid must be a Linux UID\n");
        return 2;
    }
    uint16_t kind = strcmp(argv[3], "unity") == 0 ? SERAPH_UNITY_BUNDLE : SERAPH_SOUND;
    struct seraph_resource_result resource;
    if (seraph_resource_open(argv[1], (uint32_t)uid, kind, argv[4], 3000, &resource) != 0) {
        fprintf(stderr, "resource open failed: status=%u errno=%d (%s)\n", resource.status, errno, strerror(errno));
        return 1;
    }
    unsigned char head[16];
    ssize_t n = pread(resource.fd, head, sizeof(head), 0);
    if (n < 0) {
        fprintf(stderr, "resource read failed: %s\n", strerror(errno));
        close(resource.fd);
        return 1;
    }
    printf("readonly fd received: size=%" PRIu64 " modified_ns=%" PRId64 " header=", resource.size, resource.modified_ns);
    for (ssize_t i = 0; i < n; ++i) printf("%02x", head[i]);
    putchar('\n');
    close(resource.fd);
    return 0;
}
