#define _GNU_SOURCE
#include "seraph_resource_integration.h"
#include <dlfcn.h>
#include <elf.h>
#include <errno.h>
#include <fcntl.h>
#include <link.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>

/* Compile the exact production implementation into this isolated executable.
 * Only mprotect/rename/pread, controlled maps streams and the fixture broker vary.
 * No real game module, original package directory or daemon is accessed. */
static int fixture_mprotect(void *, size_t, int);
static long fixture_syscall(long, ...);
static ssize_t fixture_pread(int, void *, size_t, off_t);
#define mprotect fixture_mprotect
#include "memory_maps.c"
#include "scoped_imports.c"
#undef mprotect
#define syscall fixture_syscall
#define pread fixture_pread
#include "clone_unity_index.c"
#undef pread
#undef syscall
#define SERAPH_MAPS_TESTS_EMBEDDED 1
#include "memory_maps_tests.c"

static unsigned passed, failed;
static void check(int condition, const char *name) {
    if (condition) { passed++; printf("PASS %s\n", name); }
    else { failed++; printf("FAIL %s errno=%d\n", name, errno); }
}

static FILE *maps_installer_stream;
static unsigned maps_installer_opens, maps_installer_closes;
static int maps_installer_open_error, maps_installer_close_error;
static FILE *maps_installer_open(const char *path,const char *mode) {
    if(strcmp(path,"/proc/self/maps") || strcmp(mode,"re"))abort();
    ++maps_installer_opens;
    if(maps_installer_open_error) { errno=maps_installer_open_error;return NULL; }
    FILE *stream=maps_installer_stream;maps_installer_stream=NULL;return stream;
}
static int maps_installer_close(FILE *stream) {
    ++maps_installer_closes;
    int rc=fclose(stream);
    if(maps_installer_close_error) { errno=maps_installer_close_error;return EOF; }
    return rc;
}
static int maps_failed_read(void *cookie,char *buffer,int bytes) {
    (void)cookie;(void)buffer;(void)bytes;errno=EBADF;return -1;
}
static int maps_failed_read_close(void *cookie) { (void)cookie;return 0; }
static void test_maps_installer_reporting(void) {
    struct real_functions original=integration.real;
    integration.real.open_stream=maps_installer_open;integration.real.close_stream=maps_installer_close;
    maps_installer_opens=0;maps_installer_closes=0;
    maps_installer_stream=maps_sequence(4463);
    install_stage(SERAPH_INSTALL_READ_MAPS);
    int rc=read_memory_maps();
    struct seraph_resource_integration_report report;
    seraph_resource_integration_snapshot(&report);
    check(rc==0 && report.abi_version==2 && report.map_count==4463 && report.map_lines_seen==4463 &&
        report.map_capacity==16384 && report.maps_complete &&
        maps_installer_opens==1 && maps_installer_closes==1,
        "installer-report-complete-4463-maps-after-EOF-and-close");
    maps_installer_stream=maps_sequence(MAX_MAPS+1);
    rc=read_memory_maps();int saved=errno;
    if(rc!=0)record_install_failure(saved);
    seraph_resource_integration_disable();
    seraph_resource_integration_snapshot(&report);
    check(rc==-1 && saved==EOVERFLOW && report.failure_stage==SERAPH_INSTALL_READ_MAPS &&
        report.install_error==EOVERFLOW && report.map_count==MAX_MAPS && report.map_lines_seen==MAX_MAPS+1 &&
        !report.maps_complete && maps_installer_closes==2,
        "installer-hard-overflow-retains-READ-MAPS-stage-prefix-and-closes-stream");
    maps_installer_stream=maps_sequence(3);maps_installer_close_error=EBUSY;
    rc=read_memory_maps();saved=errno;
    seraph_resource_integration_snapshot(&report);
    check(rc==-1 && saved==EBUSY && report.map_count==3 && report.map_lines_seen==3 &&
        !report.maps_complete && maps_installer_closes==3,
        "installer-close-failure-refuses-complete-maps-publication");
    maps_installer_close_error=0;maps_installer_open_error=EACCES;
    rc=read_memory_maps();saved=errno;
    seraph_resource_integration_snapshot(&report);
    check(rc==-1 && saved==EACCES && !report.map_count && !report.map_lines_seen && !report.maps_complete &&
        maps_installer_opens==4 && maps_installer_closes==3,
        "installer-open-failure-resets-partial-map-metrics-without-close");
    maps_installer_open_error=0;maps_installer_stream=maps_text("1000-2000 r--p 0 00:00 0\nwrong\n");
    rc=read_memory_maps();saved=errno;
    seraph_resource_integration_snapshot(&report);
    check(rc==-1 && saved==EPROTO && report.map_count==1 && report.map_lines_seen==2 &&
        !report.maps_complete && maps_installer_closes==4,
        "installer-malformed-line-refuses-prefix-and-closes-stream");
    maps_installer_stream=funopen(NULL,maps_failed_read,NULL,NULL,maps_failed_read_close);
    if(!maps_installer_stream)abort();
    rc=read_memory_maps();saved=errno;
    if(rc!=0)record_install_failure(saved);
    seraph_resource_integration_snapshot(&report);
    check(rc==-1 && saved==EBADF && report.install_error==EBADF &&
        report.failure_stage==SERAPH_INSTALL_READ_MAPS && !report.map_count && !report.map_lines_seen &&
        !report.maps_complete && maps_installer_closes==5,
        "installer-read-error-keeps-primary-errno-stage-and-still-closes-stream");
    integration.real=original;
}

static unsigned protection_calls, fail_protection_call;
static uintptr_t *mutate_on_protection_failure;
static uintptr_t foreign_pointer = UINT64_C(0x123456789abcdef0);
static int fixture_mprotect(void *address, size_t length, int protection) {
    protection_calls++;
    if (fail_protection_call && protection_calls == fail_protection_call) {
        if (mutate_on_protection_failure) {
            uintptr_t page = (uintptr_t)mutate_on_protection_failure & ~(uintptr_t)(integration.page_size - 1);
            if (mprotect((void *)page, integration.page_size, PROT_READ | PROT_WRITE) != 0) abort();
            *mutate_on_protection_failure = foreign_pointer;
            if (mprotect((void *)page, integration.page_size, PROT_READ) != 0) abort();
        }
        errno = EPERM;
        return -1;
    }
    return mprotect(address, length, protection);
}

static int rename_injection;
static long fixture_syscall(long number, ...) {
    va_list arguments;
    va_start(arguments, number);
    int old_directory = va_arg(arguments, int);
    const char *old_name = va_arg(arguments, const char *);
    int new_directory = va_arg(arguments, int);
    const char *new_name = va_arg(arguments, const char *);
    int flags = va_arg(arguments, int);
    va_end(arguments);
    if (number != __NR_renameat2) abort();
    if (rename_injection == 1) {
        int fd = openat(new_directory, new_name, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0600);
        if (fd < 0 || write(fd, "concurrent-index", 16) != 16 || close(fd) != 0) abort();
    }
    if (rename_injection == 2) { errno = ENOSYS; return -1; }
    return syscall(number, old_directory, old_name, new_directory, new_name, flags);
}

static int mutate_during_header_read;
static ssize_t fixture_pread(int fd, void *buffer, size_t size, off_t offset) {
    ssize_t rc = pread(fd, buffer, size, offset);
    if (mutate_during_header_read && rc >= 0) {
        struct stat metadata;
        if (fstat(fd, &metadata) != 0) abort();
        struct timespec changed[2] = { metadata.st_atim, metadata.st_mtim };
        changed[1].tv_sec++;
        if (futimens(fd, changed) != 0) abort();
        mutate_during_header_read = 0;
    }
    return rc;
}

struct fake_elf {
    unsigned char *memory;
    size_t size;
    struct mapped_module module;
    Elf64_Dyn *dynamic;
    Elf64_Rela *relocations;
    Elf64_Sym *symbols;
    uintptr_t *slots;
};

static struct fake_elf make_elf(int absolute_pointers, size_t slots) {
    struct fake_elf fixture = {0};
    fixture.size = integration.page_size * 4;
    fixture.memory = mmap(NULL, fixture.size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    if (fixture.memory == MAP_FAILED) abort();
    Elf64_Ehdr *header = (Elf64_Ehdr *)fixture.memory;
    memcpy(header->e_ident, ELFMAG, SELFMAG);
    header->e_ident[EI_CLASS] = ELFCLASS64;
    header->e_ident[EI_DATA] = ELFDATA2LSB;
    header->e_ident[EI_VERSION] = EV_CURRENT;
    header->e_type = ET_DYN; header->e_machine = EM_AARCH64; header->e_version = EV_CURRENT;
    header->e_ehsize = sizeof(*header); header->e_phoff = sizeof(*header);
    header->e_phentsize = sizeof(Elf64_Phdr); header->e_phnum = 3;
    Elf64_Phdr *phdr = (Elf64_Phdr *)(fixture.memory + header->e_phoff);
    phdr[0] = (Elf64_Phdr) { .p_type=PT_LOAD, .p_flags=PF_R|PF_W,
        .p_filesz=fixture.size, .p_memsz=fixture.size, .p_align=16384 };
    phdr[1] = (Elf64_Phdr) { .p_type=PT_NOTE, .p_vaddr=0x200, .p_filesz=36, .p_memsz=36 };
    phdr[2] = (Elf64_Phdr) { .p_type=PT_DYNAMIC, .p_vaddr=0x300, .p_memsz=12*sizeof(Elf64_Dyn) };
    Elf64_Nhdr *note = (Elf64_Nhdr *)(fixture.memory + 0x200);
    *note = (Elf64_Nhdr) { .n_namesz=4, .n_descsz=20, .n_type=NT_GNU_BUILD_ID };
    memcpy(fixture.memory + 0x200 + sizeof(*note), "GNU\0", 4);
    memset(fixture.memory + 0x200 + sizeof(*note) + 4, 0xab, 20);
    fixture.symbols = (Elf64_Sym *)(fixture.memory + 0x600);
    fixture.symbols[1] = (Elf64_Sym) { .st_name=1, .st_info=ELF64_ST_INFO(STB_GLOBAL,STT_FUNC), .st_shndx=SHN_UNDEF };
    memcpy(fixture.memory + 0x900, "\0open\0", 6);
    fixture.relocations = (Elf64_Rela *)(fixture.memory + 0xc00);
    fixture.slots = (uintptr_t *)(fixture.memory + integration.page_size * 2);
    for (size_t i = 0; i < slots; ++i) {
        fixture.relocations[i] = (Elf64_Rela) { .r_offset=integration.page_size*2+i*sizeof(uintptr_t),
            .r_info=ELF64_R_INFO(1,R_AARCH64_JUMP_SLOT) };
        fixture.slots[i] = hooks[0].original;
    }
    fixture.dynamic = (Elf64_Dyn *)(fixture.memory + 0x300);
    uintptr_t bias = absolute_pointers ? (uintptr_t)fixture.memory : 0;
    fixture.dynamic[0] = (Elf64_Dyn) { .d_tag=DT_STRTAB, .d_un.d_ptr=bias+0x900 };
    fixture.dynamic[1] = (Elf64_Dyn) { .d_tag=DT_STRSZ, .d_un.d_val=6 };
    fixture.dynamic[2] = (Elf64_Dyn) { .d_tag=DT_SYMTAB, .d_un.d_ptr=bias+0x600 };
    fixture.dynamic[3] = (Elf64_Dyn) { .d_tag=DT_SYMENT, .d_un.d_val=sizeof(Elf64_Sym) };
    fixture.dynamic[4] = (Elf64_Dyn) { .d_tag=DT_RELA, .d_un.d_ptr=bias+0xc00 };
    fixture.dynamic[5] = (Elf64_Dyn) { .d_tag=DT_RELASZ, .d_un.d_val=slots*sizeof(Elf64_Rela) };
    fixture.dynamic[6] = (Elf64_Dyn) { .d_tag=DT_RELAENT, .d_un.d_val=sizeof(Elf64_Rela) };
    fixture.dynamic[7] = (Elf64_Dyn) { .d_tag=DT_JMPREL, .d_un.d_ptr=bias+0xc00 };
    fixture.dynamic[8] = (Elf64_Dyn) { .d_tag=DT_PLTRELSZ, .d_un.d_val=slots*sizeof(Elf64_Rela) };
    fixture.dynamic[9] = (Elf64_Dyn) { .d_tag=DT_PLTREL, .d_un.d_val=DT_RELA };
    fixture.dynamic[10] = (Elf64_Dyn) { .d_tag=DT_NULL };
    fixture.module = (struct mapped_module) { .bias=(uintptr_t)fixture.memory, .phdr=phdr, .phnum=3, .matches=1 };
    integration.maps[0] = (struct seraph_memory_map) { (uintptr_t)fixture.memory, (uintptr_t)fixture.memory+fixture.size, PROT_READ };
    integration.map_count = 1; integration.slot_count = 0;
    protection_calls = 0; fail_protection_call = 0; mutate_on_protection_failure = NULL;
    return fixture;
}

static void seal_elf(struct fake_elf *fixture) {
    if (mprotect(fixture->memory, fixture->size, PROT_READ) != 0) abort();
}
static void free_elf(struct fake_elf *fixture) {
    if (munmap(fixture->memory, fixture->size) != 0) abort();
    integration.slot_count = 0;
}

static void test_imports(void) {
    const char build_id[] = "abababababababababababababababababababab";
    struct fake_elf fixture = make_elf(0, 1);
    seal_elf(&fixture);
    check(verify_module(&fixture.module, build_id)==0 && prepare_module_slots(&fixture.module)==0 &&
        integration.slot_count==1, "ELF-RVA-dynamic-pointers-and-alias-slot-dedup");
    check(apply_slots()==0 && fixture.slots[0]==hooks[0].replacement, "GOT-only-atomic-pointer-patch");
    rollback_slots();
    check(fixture.slots[0]==hooks[0].original && !integration.slots[0].patched,
        "known-slot-rollback-restores-original");
    check(verify_module(&fixture.module,"0000000000000000000000000000000000000000")!=0 && errno==ESTALE,
        "mapped-BuildID-mismatch-rejected");
    free_elf(&fixture);
    fixture=make_elf(1,1); seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)==0 && integration.slot_count==1, "absolute-dynamic-pointers-accepted");
    free_elf(&fixture);
    fixture=make_elf(0,1); ((Elf64_Ehdr *)fixture.memory)->e_machine=EM_X86_64; seal_elf(&fixture);
    check(verify_module(&fixture.module,build_id)!=0 && errno==ENOEXEC, "non-ARM64-runtime-rejected"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.dynamic[0].d_un.d_ptr=fixture.size+16; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0, "dynamic-pointer-outside-readable-LOAD-rejected"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.dynamic[5].d_un.d_val=23; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0 && errno==EPROTO, "truncated-relocation-table-rejected"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.dynamic[1].d_un.d_val=0;
    fixture.dynamic[10]=(Elf64_Dyn){.d_tag=DT_STRSZ,.d_un.d_val=6};
    fixture.dynamic[11]=(Elf64_Dyn){.d_tag=DT_NULL}; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0 && errno==EPROTO,
        "duplicate-dynamic-tag-rejected-even-after-zero-value"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.relocations[0].r_info=ELF64_R_INFO(0,R_AARCH64_RELATIVE); seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)==0 && integration.slot_count==0 && fixture.slots[0]==hooks[0].original,
        "managed-relative-method-pointer-relocations-excluded"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.slots[0]=foreign_pointer; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0 && errno==ESTALE && fixture.slots[0]==foreign_pointer,
        "foreign-import-target-preserved"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.relocations[0].r_offset++; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0 && errno==EFAULT, "unaligned-import-slot-rejected"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.symbols[1].st_name=6; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0 && errno==EPROTO, "symbol-name-outside-dynstr-rejected"); free_elf(&fixture);
    fixture=make_elf(0,1); fixture.relocations[0].r_addend=1; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0 && errno==EPROTO, "nonzero-import-addend-has-explicit-error"); free_elf(&fixture);
    fixture=make_elf(0,1); integration.maps[0].protection|=PROT_EXEC; seal_elf(&fixture);
    check(prepare_module_slots(&fixture.module)!=0 && errno==EFAULT, "executable-page-is-never-made-writable"); free_elf(&fixture);
    fixture=make_elf(0,2); seal_elf(&fixture);
    if (prepare_module_slots(&fixture.module)!=0) abort();
    if (mprotect(fixture.memory,fixture.size,PROT_READ|PROT_WRITE)!=0) abort();
    fixture.slots[1]=foreign_pointer; seal_elf(&fixture);
    check(apply_slots()!=0 && fixture.slots[0]==hooks[0].original && fixture.slots[1]==foreign_pointer,
        "late-slot-change-rolls-back-only-this-attempt"); free_elf(&fixture);
    fixture=make_elf(0,2); seal_elf(&fixture);
    if (prepare_module_slots(&fixture.module)!=0) abort();
    fail_protection_call=3; mutate_on_protection_failure=&fixture.slots[0];
    uint64_t unknown_before=atomic_load(&integration.import_slots_preserved_unknown);
    check(apply_slots()!=0 && fixture.slots[0]==foreign_pointer && fixture.slots[1]==hooks[0].original &&
        atomic_load(&integration.import_slots_preserved_unknown)==unknown_before+1,
        "unknown-change-during-rollback-preserved"); free_elf(&fixture);
    fixture=make_elf(0,1); seal_elf(&fixture);
    if (prepare_module_slots(&fixture.module)!=0) abort();
    fail_protection_call=2;
    uint64_t restore_before=atomic_load(&integration.protection_restore_failures);
    check(apply_slots()!=0 && fixture.slots[0]==hooks[0].original &&
        atomic_load(&integration.protection_restore_failures)==restore_before+1,
        "protection-restore-failure-is-reported-and-slot-rolled-back"); free_elf(&fixture);
}

static char fixture_root[512], clone_root[512], source_file[512];
static int source_flags=O_RDONLY|O_CLOEXEC, broker_calls, last_fixture_fd=-1;
static int broker_error, race_clone_object;

static void mkdir_tree(const char *path) {
    char buffer[512];
    if (strlen(path)>=sizeof(buffer)) abort();
    strcpy(buffer,path);
    for (char *p=buffer+1; *p; ++p) if (*p=='/') {
        *p=0; if (mkdir(buffer,0700)!=0 && errno!=EEXIST) abort(); *p='/';
    }
    if (mkdir(buffer,0700)!=0 && errno!=EEXIST) abort();
}

static void source_payload(int valid_magic) {
    int fd=open(source_file,O_WRONLY|O_CREAT|O_TRUNC|O_CLOEXEC,0600);
    unsigned char payload[64]={0};
    memcpy(payload,valid_magic?"UnityFS\0":"bad-data",8);
    struct timespec times[2]={{.tv_sec=1790000000},{.tv_sec=1790000000}};
    if (fd<0 || write(fd,payload,sizeof(payload))!=(ssize_t)sizeof(payload) || futimens(fd,times)!=0 || close(fd)!=0) abort();
}

static struct seraph_resource_unity_index_entry entry_number(unsigned number) {
    struct seraph_resource_unity_index_entry entry={.expected_size=64,.expected_mtime_unix=1790000000};
    if (snprintf(entry.cache_key,sizeof(entry.cache_key),"%032x",number)!=32 ||
        snprintf(entry.version,sizeof(entry.version),"%032x",number+100)!=32) abort();
    return entry;
}

static void index_path(char *buffer,size_t size,
    const struct seraph_resource_unity_index_entry *entry,const char *name) {
    int rc=snprintf(buffer,size,"%s/UnityCache/Shared/%s/%s/%s",clone_root,entry->cache_key,entry->version,name);
    if (rc<=0 || (size_t)rc>=size) abort();
}

static void write_local(const struct seraph_resource_unity_index_entry *entry,const char *name,const char *content) {
    char directory[768],path[768];
    index_path(directory,sizeof(directory),entry,""); mkdir_tree(directory);
    index_path(path,sizeof(path),entry,name);
    int fd=open(path,O_WRONLY|O_CREAT|O_EXCL|O_CLOEXEC,0600);
    if (fd<0 || write(fd,content,strlen(content))!=(ssize_t)strlen(content) || close(fd)!=0) abort();
}

static int fixture_broker(void *context,const char *socket,uint32_t uid,uint16_t kind,
    const char *relative,int timeout,struct seraph_resource_result *result) {
    (void)context;(void)socket;(void)uid;(void)timeout;
    broker_calls++;
    if (broker_error) { errno=broker_error; return -1; }
    if (kind!=SERAPH_UNITY_BUNDLE || strlen(relative)!=72) abort();
    if (race_clone_object) {
        struct seraph_resource_unity_index_entry entry={0};
        memcpy(entry.cache_key,relative,32); memcpy(entry.version,relative+33,32);
        write_local(&entry,race_clone_object==1?"__info":"__data","concurrent-local");
    }
    int fd=open(source_file,source_flags);
    struct stat metadata;
    if (fd<0 || fstat(fd,&metadata)!=0) abort();
    result->fd=fd; result->status=SERAPH_RESOURCE_OK; result->size=(uint64_t)metadata.st_size;
    result->modified_ns=(int64_t)metadata.st_mtim.tv_sec*INT64_C(1000000000)+metadata.st_mtim.tv_nsec;
    last_fixture_fd=fd; last_broker_fd=fd;
    return 0;
}

static int cancel_calls;
static int cancel_after_one(void *context) { (void)context; return cancel_calls++>0; }

static struct seraph_resource_index_entry_result initialize_one(
    struct seraph_resource_index_config *config,struct seraph_resource_unity_index_entry entry) {
    struct seraph_resource_index_entry_result result;
    struct seraph_resource_index_batch_result batch;
    if (seraph_resource_index_initialize_batch(config,&entry,1,&result,&batch)!=0 || batch.processed!=1) abort();
    return result;
}

static int read_index(const struct seraph_resource_unity_index_entry *entry,char *buffer,size_t capacity) {
    char path[768]; index_path(path,sizeof(path),entry,"__info");
    int fd=open(path,O_RDONLY|O_CLOEXEC|O_NOFOLLOW);
    if (fd<0) return -1;
    ssize_t n=read(fd,buffer,capacity-1); int saved=errno; close(fd);
    if (n>=0) buffer[n]=0;
    errno=saved; return (int)n;
}

static int null_fileno_calls;
static int forbidden_null_fileno(FILE *stream) { (void)stream; null_fileno_calls++; return -1; }
static size_t forwarded_null_fread(void *buffer,size_t size,size_t count,FILE *stream) {
    (void)buffer;(void)size;(void)count;(void)stream; errno=EILSEQ; return 17;
}
static int forwarded_null_fclose(FILE *stream) { (void)stream; errno=EIO; return 23; }

static void test_indexes(void) {
    struct seraph_resource_io_broker broker={.open_resource=fixture_broker};
    struct seraph_resource_index_config config={.abi_version=SERAPH_RESOURCE_INTEGRATION_ABI,.clone_uid=(uint32_t)getuid(),
        .bootstrap_verified=1,.io={.clone_files_root=clone_root,.socket_name="@fixture",
        .expected_daemon_uid=0,.timeout_ms=100},.fixture_broker=&broker};
    struct seraph_resource_unity_index_entry entry=entry_number(1);
    struct seraph_resource_index_entry_result result;
    struct seraph_resource_index_batch_result batch;
    config.bootstrap_verified=0;
    check(seraph_resource_index_initialize_batch(&config,&entry,1,&result,&batch)!=0 && !broker_calls,
        "index-bootstrap-gate-required"); config.bootstrap_verified=1;
    config.clone_uid++;
    check(seraph_resource_index_initialize_batch(&config,&entry,1,&result,&batch)!=0 && !broker_calls,
        "index-current-clone-UID-required"); config.clone_uid--;
    check(seraph_resource_index_initialize_batch(&config,&entry,65,&result,&batch)!=0 && !broker_calls,
        "index-batch-limit-enforced-before-buffer-use");
    result=initialize_one(&config,entry);
    char contents[80]; long long timestamp; int consumed=0;
    int length=read_index(&entry,contents,sizeof(contents));
    check(result.outcome==SERAPH_INDEX_CREATED && result.source_header_verified && length>0 &&
        sscanf(contents,"-1\n%lld\n1\n__data\n%n",&timestamp,&consumed)==1 && consumed==length &&
        timestamp>=1790000000 && timestamp<=INT32_MAX && fcntl(last_fixture_fd,F_GETFD)==-1 && errno==EBADF,
        "validated-source-creates-own-format-index-and-closes-FD");
    int previous_calls=broker_calls;
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_PRESERVED_INFO && !result.source_header_verified && broker_calls==previous_calls,
        "existing-clone-index-preserved-without-source-read");
    entry=entry_number(2); write_local(&entry,"__data","local-delta");
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_PRESERVED_LOCAL_DATA && broker_calls==previous_calls,
        "existing-clone-delta-preserved-without-index-copy");
    entry=entry_number(3); entry.cache_key[0]='.';
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_REJECTED_ENTRY && broker_calls==previous_calls, "noncanonical-cache-key-rejected");
    entry=entry_number(3); entry.expected_mtime_unix=(int64_t)INT32_MAX+1;
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_REJECTED_ENTRY && broker_calls==previous_calls, "timestamp-overflow-rejected");
    entry=entry_number(4); entry.expected_size++;
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_SOURCE_FAILED && !result.source_header_verified && !result.index_created,
        "source-size-mismatch-never-publishes-index");
    entry=entry_number(5); entry.expected_mtime_unix++;
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_SOURCE_FAILED && result.error_number==ESTALE, "source-mtime-mismatch-rejected");
    entry=entry_number(6); source_payload(0);
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_SOURCE_FAILED && result.error_number==EILSEQ, "non-UnityFS-payload-rejected"); source_payload(1);
    entry=entry_number(7); source_flags=O_RDWR|O_CLOEXEC;
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_SOURCE_FAILED && result.error_number==EPROTO, "writable-broker-FD-rejected");
    source_flags=O_RDONLY; entry=entry_number(8); result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_SOURCE_FAILED && result.error_number==EPROTO, "non-CLOEXEC-broker-FD-rejected");
    source_flags=O_RDONLY|O_CLOEXEC; broker_error=ECONNREFUSED; entry=entry_number(9);
    result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_SOURCE_FAILED && result.error_number==ECONNREFUSED, "broker-failure-is-explicit"); broker_error=0;
    mutate_during_header_read=1; entry=entry_number(10); result=initialize_one(&config,entry);
    check(result.outcome==SERAPH_INDEX_SOURCE_FAILED && result.error_number==ESTALE,
        "source-changing-during-header-probe-rejected"); source_payload(1);
    race_clone_object=1; entry=entry_number(11); result=initialize_one(&config,entry); race_clone_object=0;
    check(result.outcome==SERAPH_INDEX_PRESERVED_INFO && result.source_header_verified &&
        read_index(&entry,contents,sizeof(contents))==16 && strcmp(contents,"concurrent-local")==0,
        "index-created-during-source-probe-preserved");
    race_clone_object=2; entry=entry_number(12); result=initialize_one(&config,entry); race_clone_object=0;
    check(result.outcome==SERAPH_INDEX_PRESERVED_LOCAL_DATA && !result.index_created,
        "delta-created-during-source-probe-preserved");
    rename_injection=1; entry=entry_number(13); result=initialize_one(&config,entry); rename_injection=0;
    check(result.outcome==SERAPH_INDEX_PRESERVED_INFO && read_index(&entry,contents,sizeof(contents))==16 &&
        strcmp(contents,"concurrent-index")==0, "atomic-no-replace-preserves-final-commit-race");
    rename_injection=2; entry=entry_number(14); result=initialize_one(&config,entry); rename_injection=0;
    check(result.outcome==SERAPH_INDEX_CLONE_FAILED && result.error_number==ENOSYS &&
        read_index(&entry,contents,sizeof(contents))<0, "no-unsafe-fallback-when-renameat2-unavailable");
    entry=entry_number(15); char temp_name[80];
    snprintf(temp_name,sizeof(temp_name),".seraph-info-%ld-%llu",(long)getpid(),
        (unsigned long long)atomic_load(&temporary_sequence));
    write_local(&entry,temp_name,"unknown-temporary"); result=initialize_one(&config,entry);
    char temp_path[768]; index_path(temp_path,sizeof(temp_path),&entry,temp_name);
    check(result.outcome==SERAPH_INDEX_CLONE_FAILED && result.error_number==EEXIST && access(temp_path,F_OK)==0,
        "unowned-temporary-collision-preserved");
    struct seraph_resource_unity_index_entry entries[3]={entry_number(16),entry_number(17),entry_number(18)};
    struct seraph_resource_index_entry_result results[3];
    config.is_cancelled=cancel_after_one; cancel_calls=0;
    check(seraph_resource_index_initialize_batch(&config,entries,3,results,&batch)==0 && batch.created==1 &&
        batch.cancelled==2 && results[1].outcome==SERAPH_INDEX_CANCELLED && results[2].outcome==SERAPH_INDEX_CANCELLED,
        "cancellation-keeps-completed-entry-and-stops-later-source-opens");
}

static void test_wrappers(void) {
    struct seraph_resource_io_config config={.clone_files_root=clone_root,.socket_name="@fixture",
        .expected_daemon_uid=0,.timeout_ms=100};
    struct seraph_resource_io_ops originals={.open_file=original_open,.open_stream=original_fopen,
        .fd_stream=original_fdopen,.stat_file=original_stat,.lstat_file=original_lstat,
        .access_file=original_access,.stat_fd=original_fstat,.fcntl_fd=original_fcntl,.close_fd=original_close};
    struct seraph_resource_io_broker broker={.open_resource=fixture_broker};
    if (seraph_resource_io_init(&integration.adapter,&config,&originals,&broker)!=0) abort();
    atomic_store(&integration.enabled,1);
    struct seraph_resource_unity_index_entry entry=entry_number(30);
    char path[768]; index_path(path,sizeof(path),&entry,"__data");
    int fd=hooked_open(path,O_RDONLY); unsigned char prefix[8];
    uint64_t read_before=atomic_load(&integration.loader_read_bytes);
    check(fd>=0 && hooked_pread(fd,prefix,sizeof(prefix),0)==8 && memcmp(prefix,"UnityFS\0",8)==0 &&
        atomic_load(&integration.loader_read_bytes)==read_before+8, "shared-FD-pread-counted-separately-from-index-probe");
    void *mapped=hooked_mmap(NULL,64,PROT_READ,MAP_PRIVATE,fd,0);
    check(mapped!=MAP_FAILED && munmap(mapped,64)==0, "shared-FD-readonly-mmap-observed-without-dereference");
    check(hooked_mmap(NULL,64,PROT_READ|PROT_WRITE,MAP_PRIVATE,fd,0)==MAP_FAILED && errno==EACCES,
        "shared-FD-writable-mapping-rejected");
    check(hooked_mmap(NULL,65,PROT_READ,MAP_PRIVATE,fd,0)==MAP_FAILED && errno==EINVAL,
        "shared-FD-mapping-beyond-size-rejected");
    struct stat metadata;
    if (fstat(fd,&metadata)!=0) abort();
    struct timespec changed[2]={metadata.st_atim,metadata.st_mtim}; changed[1].tv_sec++;
    if (futimens(fd,changed)!=0) abort();
    check(hooked_mmap(NULL,64,PROT_READ,MAP_PRIVATE,fd,0)==MAP_FAILED && errno==ESTALE,
        "changed-source-identity-is-never-downgraded-to-untracked-mmap");
    uint64_t close_before=atomic_load(&integration.loader_shared_closes);
    check(hooked_close(fd)==0 && atomic_load(&integration.loader_shared_closes)==close_before+1,
        "shared-FD-close-removes-tracking");
    source_payload(1);
    write_local(&entry,"__data","clone-delta"); int calls_before=broker_calls;
    fd=hooked_open(path,O_RDONLY);
    check(fd>=0 && read(fd,prefix,8)==8 && memcmp(prefix,"clone-de",8)==0 && broker_calls==calls_before,
        "local-clone-delta-wins-over-broker"); if (fd>=0) hooked_close(fd);
    entry=entry_number(31); index_path(path,sizeof(path),&entry,"__data");
    check(hooked_open(path,O_WRONLY)==-1 && errno==ENOENT && broker_calls==calls_before,
        "write-operation-forwards-without-broker");
    FILE *stream=hooked_fopen(path,"rb"); read_before=atomic_load(&integration.loader_read_bytes);
    check(stream && hooked_fread(prefix,1,8,stream)==8 &&
        atomic_load(&integration.loader_read_bytes)==read_before+8, "fdopen-backed-shared-stream-read-counted");
    if (stream) hooked_fclose(stream);
    pthread_mutex_lock(&integration.fd_lock);
    for (size_t i=0;i<MAX_TRACKED_FDS;++i) integration.fds[i]=(struct tracked_fd){.used=1,.fd=100000+(int)i};
    pthread_mutex_unlock(&integration.fd_lock);
    uint64_t overflow_before=atomic_load(&integration.fd_tracking_overflow);
    check(hooked_open(path,O_RDONLY)==-1 && errno==EMFILE &&
        fcntl(last_fixture_fd,F_GETFD)==-1 && errno==EBADF,
        "tracking-overflow-closes-open-FD-and-refuses-transfer");
    check(!hooked_fopen(path,"rb") && errno==EMFILE &&
        fcntl(last_fixture_fd,F_GETFD)==-1 && errno==EBADF &&
        atomic_load(&integration.fd_tracking_overflow)==overflow_before+2,
        "tracking-overflow-closes-stream-and-refuses-transfer");
    pthread_mutex_lock(&integration.fd_lock); memset(integration.fds,0,sizeof(integration.fds));
    pthread_mutex_unlock(&integration.fd_lock);
    seraph_resource_integration_disable(); calls_before=broker_calls;
    check(hooked_open(path,O_RDONLY)==-1 && errno==ENOENT && broker_calls==calls_before,
        "disable-restores-forward-only-behavior");
    atomic_store(&integration.enabled,1); /* Simulate late installer publication. */
    struct seraph_resource_integration_report report;
    seraph_resource_integration_snapshot(&report);
    check(!wrapper_enabled() && !report.enabled && hooked_open(path,O_RDONLY)==-1 &&
        broker_calls==calls_before, "sticky-disable-wins-over-late-installer-publication");
    struct seraph_resource_module_gate gate={.basename="libunity.so",
        .expected_build_id="abababababababababababababababababababab",
        .verified_file_sha256="0000000000000000000000000000000000000000000000000000000000000000"};
    struct seraph_resource_integration_config install_config={.abi_version=SERAPH_RESOURCE_INTEGRATION_ABI,
        .clone_uid=(uint32_t)getuid(),.bootstrap_verified=1,.io=config,.modules=&gate,.module_count=1};
    check(seraph_resource_integration_start(&install_config,&report)!=0 && errno==ECANCELED &&
        !report.initialized && !report.enabled, "disabled-process-refuses-new-installation-before-loader-I-O");
    atomic_store(&integration.install_reserved,1);
    check(seraph_resource_integration_start(&install_config,&report)!=0 && errno==EBUSY &&
        !report.initialized, "concurrent-installation-reservation-is-nonblocking");
    atomic_store(&integration.install_reserved,0);
    struct real_functions saved_real=integration.real;
    integration.real.stream_fd=forbidden_null_fileno;
    integration.real.read_stream=forwarded_null_fread;
    integration.real.close_stream=forwarded_null_fclose;
    check(hooked_fread(NULL,0,0,NULL)==17 && errno==EILSEQ && !null_fileno_calls,
        "NULL-fread-stream-forwards-to-original-without-fileno");
    check(hooked_fclose(NULL)==23 && errno==EIO && !null_fileno_calls,
        "NULL-fclose-stream-forwards-to-original-without-fileno");
    integration.real=saved_real;
}

int main(void) {
    printf("fixture_only=true game_module_hooks_installed=false original_package_accessed=false\n");
    if (resolve_originals()!=0) { printf("setup-failed errno=%d\n",errno); return 2; }
    long page_size=sysconf(_SC_PAGESIZE);
    if (page_size<=0) return 2;
    integration.page_size=(size_t)page_size;
    strcpy(fixture_root,"/data/local/tmp/seraph-integration-fixture-XXXXXX");
    if (!mkdtemp(fixture_root)) return 2;
    if (snprintf(clone_root,sizeof(clone_root),"%s/Android/data/com.heavenburnsred.seraph/files",fixture_root)<=0 ||
        snprintf(source_file,sizeof(source_file),"%s/fixture-payload",fixture_root)<=0) return 2;
    mkdir_tree(clone_root); source_payload(1);
    test_imports(); test_indexes(); test_wrappers();
    if(run_maps_parser_tests(NULL))return 1;
    passed+=maps_passed;
    test_maps_installer_reporting();
    printf("fixture_root=%s\n",fixture_root);
    printf("passed=%u failed=%u skipped=0 original_game_reads_observed=false\n",passed,failed);
    /* Retain the small isolated fixture tree for inspection. It contains only
     * synthetic bytes; the parent can remove this exact printed directory. */
    return failed?1:0;
}
