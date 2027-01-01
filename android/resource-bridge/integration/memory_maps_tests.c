#include "memory_maps.h"

#include <limits.h>
#include <stdlib.h>
#include <string.h>

/* Host/device fixture for the exact production parser, no Android APIs. */
static unsigned maps_passed, maps_failed;
static struct seraph_memory_map maps_fixture[SERAPH_MAP_STORAGE_CAPACITY + 1];
static FILE *maps_temporary_stream(void) {
#ifdef _WIN32
    /* MSVCRT tmpfile can target the drive root. Host runs use a dedicated
     * external build directory and this fixed fixture-only temporary file. */
    return fopen("seraph-maps-fixture.tmp","w+b");
#else
    return tmpfile();
#endif
}
static void maps_check(int pass, const char *name) {
    if (pass) { ++maps_passed; printf("PASS %s\n", name); }
    else { ++maps_failed; printf("FAIL %s\n", name); }
}
static FILE *maps_text(const char *text) {
    FILE *stream = maps_temporary_stream();
    if (!stream || fputs(text, stream) == EOF || fflush(stream) || fseek(stream, 0, SEEK_SET)) abort();
    return stream;
}
static FILE *maps_sequence(size_t count) {
    FILE *stream = maps_temporary_stream();
    if (!stream) abort();
    for (size_t i = 0; i < count; ++i) {
        unsigned long begin = (unsigned long)(0x10000 + i * 0x2000);
        if (fprintf(stream, "%08lx-%08lx r--p 00000000 00:00 0 /synthetic/only\n", begin, begin + 0x1000) < 0) abort();
    }
    if (fflush(stream) || fseek(stream, 0, SEEK_SET)) abort();
    return stream;
}
static void maps_reject(const char *text, enum seraph_maps_error expected, const char *name) {
    FILE *stream = maps_text(text);
    struct seraph_maps_parse_result result;
    maps_check(seraph_parse_memory_maps(stream, maps_fixture, SERAPH_MAP_STORAGE_CAPACITY, &result) == -1 &&
        result.error == expected && result.count == 0, name);
    if (fclose(stream)) abort();
}
static int run_maps_parser_tests(const char *real_sample) {
    maps_passed = 0; maps_failed = 0;
    const size_t counts[] = {2049, 4463, SERAPH_MAP_STORAGE_CAPACITY};
    const char *names[] = {"maps-more-than-old-2048-capacity-complete",
        "maps-observed-4463-count-complete", "maps-exact-hard-capacity-complete"};
    for (size_t i = 0; i < sizeof(counts) / sizeof(counts[0]); ++i) {
        FILE *stream = maps_sequence(counts[i]);
        struct seraph_maps_parse_result result;
        maps_check(seraph_parse_memory_maps(stream, maps_fixture, SERAPH_MAP_STORAGE_CAPACITY, &result) == 0 &&
            result.count == counts[i] && result.lines_seen == counts[i] && result.error == SERAPH_MAPS_OK &&
            maps_fixture[counts[i]-1].begin == 0x10000 + (counts[i]-1)*0x2000,
            names[i]);
        if (fclose(stream)) abort();
    }
    FILE *stream = maps_sequence(SERAPH_MAP_STORAGE_CAPACITY + 1);
    struct seraph_maps_parse_result result;
    maps_fixture[SERAPH_MAP_STORAGE_CAPACITY] = (struct seraph_memory_map){123,456,7};
    maps_check(seraph_parse_memory_maps(stream, maps_fixture, SERAPH_MAP_STORAGE_CAPACITY, &result) == -1 &&
        result.error == SERAPH_MAPS_OVERFLOW && result.count == SERAPH_MAP_STORAGE_CAPACITY &&
        result.lines_seen == SERAPH_MAP_STORAGE_CAPACITY + 1 &&
        maps_fixture[SERAPH_MAP_STORAGE_CAPACITY].begin == 123,
        "maps-hard-capacity-plus-one-refused-with-prefix-and-no-overwrite");
    if (fclose(stream)) abort();
    stream = maps_sequence(3);
    maps_check(seraph_parse_memory_maps(stream, maps_fixture, 2, &result) == -1 &&
        result.count == 2 && result.lines_seen == 3 && result.error == SERAPH_MAPS_OVERFLOW,
        "maps-custom-smaller-capacity-remains-bounded");
    if (fclose(stream)) abort();
    stream = maps_text("1000-2000 ---p 00000000 00:00 0\n2000-3000 rw-s 00000000 00:00 0 /a path (deleted)\n3000-4000 r-xp 00000000 00:00 0\n");
    maps_check(seraph_parse_memory_maps(stream,maps_fixture,SERAPH_MAP_STORAGE_CAPACITY,&result)==0 &&
        result.count==3 && maps_fixture[0].protection==0 &&
        maps_fixture[1].protection==(SERAPH_MAP_READ|SERAPH_MAP_WRITE) &&
        maps_fixture[2].protection==(SERAPH_MAP_READ|SERAPH_MAP_EXEC),
        "maps-adjacent-ranges-and-exact-private-shared-protection-bits");
    if (fclose(stream)) abort();
    stream=maps_text("1000-2000 r--p 0 00:00 0\n1800-3000 r--p 0 00:00 0\n");
    maps_check(seraph_parse_memory_maps(stream,maps_fixture,SERAPH_MAP_STORAGE_CAPACITY,&result)==-1 &&
        result.error==SERAPH_MAPS_FORMAT && result.count==1 && result.lines_seen==2,
        "maps-overlap-refused-with-failing-line-visible");
    if(fclose(stream))abort();
    stream=maps_text("3000-4000 r--p 0 00:00 0\n1000-2000 r--p 0 00:00 0\n");
    maps_check(seraph_parse_memory_maps(stream,maps_fixture,SERAPH_MAP_STORAGE_CAPACITY,&result)==-1 &&
        result.error==SERAPH_MAPS_FORMAT && result.count==1,"maps-unsorted-ranges-refused");
    if(fclose(stream))abort();
    maps_reject("1000-1000 r--p 0 00:00 0\n",SERAPH_MAPS_FORMAT,"maps-empty-address-range-refused");
    maps_reject("2000-1000 r--p 0 00:00 0\n",SERAPH_MAPS_FORMAT,"maps-reversed-address-range-refused");
    maps_reject("1000-2000 q--p 0 00:00 0\n",SERAPH_MAPS_FORMAT,"maps-invalid-read-permission-refused");
    maps_reject("1000-2000 r-q 0 00:00 0\n",SERAPH_MAPS_FORMAT,"maps-short-permissions-refused");
    maps_reject("1000-2000 r--q 0 00:00 0\n",SERAPH_MAPS_FORMAT,"maps-invalid-sharing-permission-refused");
    maps_reject("1000-2000 r--pjunk 0 00:00 0\n",SERAPH_MAPS_FORMAT,"maps-overlong-permissions-refused");
    maps_reject("1000-2000 r--p nothex 00:00 0\n",SERAPH_MAPS_FORMAT,"maps-malformed-offset-refused");
    maps_reject("1000-2000 r--p 0 00-00 0\n",SERAPH_MAPS_FORMAT,"maps-malformed-device-refused");
    maps_reject("1000-2000 r--p 0 00:00 nope\n",SERAPH_MAPS_FORMAT,"maps-malformed-inode-refused");
    maps_reject("100000000000000000000-200000000000000000000 r--p 0 00:00 0\n",SERAPH_MAPS_OVERFLOW,"maps-address-overflow-refused");
    maps_reject("1000-2000 r--p 100000000000000000000 00:00 0\n",SERAPH_MAPS_OVERFLOW,"maps-offset-overflow-refused");
    maps_reject("1000-2000 r--p 0 00:00 18446744073709551616\n",SERAPH_MAPS_OVERFLOW,"maps-inode-overflow-refused");
    maps_reject("1000-2000 r--p 0 00:00 0",SERAPH_MAPS_OVERFLOW,"maps-final-line-without-newline-refused");
    maps_reject("",SERAPH_MAPS_FORMAT,"maps-empty-snapshot-refused");
    char long_line[SERAPH_MAP_LINE_CAPACITY+64];
    memset(long_line,'a',sizeof(long_line));
    memcpy(long_line,"1000-2000 r--p 0 00:00 0 ",strlen("1000-2000 r--p 0 00:00 0 "));
    long_line[sizeof(long_line)-2]='\n';long_line[sizeof(long_line)-1]=0;
    maps_reject(long_line,SERAPH_MAPS_OVERFLOW,"maps-overlong-line-refused-without-truncation");
    char boundary_line[SERAPH_MAP_LINE_CAPACITY];
    memset(boundary_line,'a',sizeof(boundary_line));
    memcpy(boundary_line,"1000-2000 r--p 0 00:00 0 ",strlen("1000-2000 r--p 0 00:00 0 "));
    boundary_line[sizeof(boundary_line)-2]='\n';boundary_line[sizeof(boundary_line)-1]=0;
    stream=maps_text(boundary_line);
    maps_check(seraph_parse_memory_maps(stream,maps_fixture,SERAPH_MAP_STORAGE_CAPACITY,&result)==0 &&
        result.count==1,"maps-exact-line-buffer-boundary-accepted");
    if(fclose(stream))abort();
    if(real_sample) {
        stream=fopen(real_sample,"rb");
        if(!stream)abort();
        int rc=seraph_parse_memory_maps(stream,maps_fixture,SERAPH_MAP_STORAGE_CAPACITY,&result);
        maps_check(rc==0 && result.count==4463 && result.lines_seen==4463,
            "readonly-real-Bionic-maps-format-sample-all-4463-parsed");
        printf("real_sample_count=%lu real_sample_lines_seen=%lu real_sample_error=%d\n",
            (unsigned long)result.count,(unsigned long)result.lines_seen,result.error);
        if(fclose(stream))abort();
    }
    printf("maps_passed=%u maps_failed=%u map_capacity=%d parser_fixture_only=true\n",
        maps_passed,maps_failed,SERAPH_MAP_STORAGE_CAPACITY);
#ifdef _WIN32
    if(remove("seraph-maps-fixture.tmp"))abort();
#endif
    return maps_failed?1:0;
}

#ifndef SERAPH_MAPS_TESTS_EMBEDDED
int main(int argc,char **argv) { return run_maps_parser_tests(argc>1?argv[1]:NULL); }
#endif
