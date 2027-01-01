# Scoped Android resource I/O integration

`seraph_resource_io_integration` is an independent, opt-in native library. It
does not change the official app, grant INTERNET, enable a server redirect, call
game managed methods, or share the official `__info`, account, PlayerPrefs or
save files. The existing adapter and SCM_RIGHTS protocol are unchanged.

The bootstrap passes the exact `Context.getExternalFilesDir(null)` path and the
current clone UID after its package, signature, version and complete APK-entry
SHA256 gates. The integration checks the path syntax and current UID again. A
configuration boolean or SHA string alone is not a fingerprint verification;
the bootstrap must actually verify those files before setting the gate.

## Installation and lifetime

Include `seraph_resource_integration.h` and link CMake target
`seraph_resource_io_integration`. The `start` API installs once per process.
Concurrent installation returns `EBUSY`; a second initialized call returns
`EALREADY`. A partial failure disables forwarding, preserves live originals and
module pins, and reports rollback/protection failures. Restart the clone to
remove the integration. `disable` is sticky for this process and disables future
broker fallback even if an installer publishes concurrently. It does not close
FDs already transferred to callers.

ABI 2 appends installation diagnostics; all callers and the independent index
config must be rebuilt with `SERAPH_RESOURCE_INTEGRATION_ABI`. `install_stage`
and `failure_stage` use the fixed `SERAPH_INSTALL_*` enum (0 through 12).
`install_error` retains the primary POSIX errno and `failure_stage` retains its
stage even when rollback or later sticky disable occurs. Concurrent `EBUSY`
and repeated initialized `EALREADY` calls do not replace the existing report.

The maps snapshot has a fixed hard bound of 16,384 entries (384 KiB of map
storage on ARM64), rather than the old 2,048 entries that rejected the observed
4,463-entry Android process. `memory_maps.c` parses the exact production input
without heap allocation. Every line must fit the 2,048-byte line buffer and
include a newline. Address, permission, offset, device and inode fields must
be valid; ranges must be sorted and non-overlapping. No line is skipped and a
16,385th entry is an explicit `EOVERFLOW`, not truncated success.

`map_count` is the validated stored prefix; `map_lines_seen` includes the first
rejected line and does not claim to count unread remaining lines. `map_capacity`
is the fixed hard bound. `maps_complete` becomes true only after all lines reach
EOF and closing the stream succeeds. The snapshot acquires this publication
before reading its count fields. `slots_prepared` reports deduplicated slots
before patching. These fields are atomic observations, not a transaction over
every live counter; the report returned from `start` is stable for that attempt.

Only explicit `libunity.so`, `libcri_ware_unity.so`, and optionally
`libil2cpp.so` consumers are permitted. Each named loaded module must be unique
and already loaded; `RTLD_NOLOAD` pins it before inspecting its mapped ELF64
ARM64 GNU BuildID. Known 6.13.0 inputs are:

| Module | BuildID | SHA256 verified by the bootstrap |
| --- | --- | --- |
| libunity.so | 3986f6be6d750cd450e923b8a143d9ecaa347e36 | ceb7801f4437e8aedc8a490b364bb1ae91d5e5d4a0c10f6a9339d62aa60a125e |
| libcri_ware_unity.so | 277d14d5c9ddcebb4618a556c0b92bd76cf42687 | f35c9684478c9f4773e0ed7ff8e40bba241e06de010b387a30caf67472666c57 |
| libil2cpp.so | 4618a298c531e54fcff819fbf369619749e3b3c5 | 14d89ac076291a0457ad1ba1b622bc7e884070137db4b8bf37b99349f9d2e950 |

The current import allowlist is `open`, `fopen`, `stat`, `lstat`, `access`,
`read`, `pread`, `fread`, `mmap`, `close`, and `fclose`. These are the canonical
imports in the pinned files; unlisted aliases, relative `openat`, direct
syscalls and other modules are left alone. This is scoped PLT/GOT replacement,
not a libc inline hook. R_AARCH64_GLOB_DAT / JUMP_SLOT are accepted, while
R_AARCH64_RELATIVE and managed pointer arrays are excluded. An address repeated
between RELA and JMPREL is deduplicated. All existing targets must equal saved
`dlsym` libc originals; another hook or lazy/unexpected target is refused.

ELF tables, symbols, strings and slots must lie in readable mapped LOAD ranges.
Pointers can be unique absolute addresses or bias-relative values. Only aligned
non-executable data slots are made temporarily writable. Each exchange checks
the expected pointer, restores original page protection, and on failure rolls
back only this attempt's slots that still equal its replacement. Unknown
changes are retained and reported. This is not a transaction over all import
slots or an atomic guarantee against another thread changing page permissions.

Original callbacks are immutable libc pointers. TLS prevents adapter reentry.
Every wrapper acquires the initialization publication before using originals,
including the interval when only part of installation has completed and
forwarding remains disabled.
Non-resource paths and writes call the original operation. Existing clone data
wins; only allowlisted absolute pure-read ENOENT paths reach the broker. `fopen`
uses received FD ownership through `fdopen`, never a `/proc/self/fd` reopen.

## Clone Unity index initialization

The independent `seraph_resource_index_initialize_batch` accepts at most 64
fixed records per call. Keep this work outside a VM read lease. Each record is:

```json
{
  "cacheKey": "ba687a6539ab3b57da129f293979ba2f",
  "version": "cdc9ad78f8f104a6ae0355ae437bdac2",
  "expectedSize": 8041,
  "expectedMtimeUnix": 1786774826
}
```

The original stat inventory is a candidate list, not evidence that contents
were validated. For every new clone index, the API requests a fresh broker FD,
checks readonly/regular/CLOEXEC, size and exact mtime metadata, probes
`UnityFS\0` with 8-byte `pread`, and checks metadata again. The source FD closes
before creating clone directories. This confirms a resource header and stable
observed metadata; it does not validate all compressed bundle contents or their
hash. A source file can change after validation.

Existing clone `__info` or `__data`, including unusual objects, is preserved
without opening it. New descendants use descriptor-relative O_NOFOLLOW walks.
The root comes from Context; Android's system-owned ancestors may be aliases,
while the final clone root and every new relative component may not be a
symlink. The API does not replace the Context path with an inferred `/sdcard`
path or map the official tree.

New indexes use the statically verified Unity writer format:

```text
-1
<current time(NULL), limited to INT32_MAX>
1
__data
```

The second line is a new clone access timestamp; it is not copied from the
official index or set to an old resource modification time. A fully written and
fsynced private temporary is published using `renameat2(RENAME_NOREPLACE)`.
Unsupported rename semantics fail without an overwrite fallback. A newly
appearing index is preserved. Failed cleanup only removes the matching temporary
device/inode and keeps an unknown replacement. Newly created directories are
retained. `directory_sync_succeeded=false` means the index was published but
directory durability was not confirmed; do not equate `CREATED` with durable.

Cancellation is checked between entries. Every outcome/error/header probe is
reported per entry; initialization does not increment any game-read counter.
`fixture_broker` is rejected in the production build.

## Evidence boundaries

Hook slot installation, broker requests, shared opens, metadata probes, actual
imported `read`/`pread`/`fread` bytes, readonly mmap success, and FD closes have
separate counters. The wrapper never dereferences a mapping or invokes a game
loader. Read counters cover tracked FDs in the named modules; FD duplication or
closing outside those imports can make this incomplete. Metadata matching is a
diagnostic check, not proof of immutable file descriptions against arbitrary
external FD reuse. `fd_tracking_overflow` exposes bounded tracking exhaustion;
an exhausted table closes the newly received FD/stream and refuses its transfer
with `EMFILE`.

Shared mappings reject write/execute protection and ranges beyond the current
observed file size. Successful PROT_READ mmap does not prove decoded game
assets. An already tracked same-inode resource with changed metadata fails its
next mapping with `ESTALE`, instead of being treated as an ordinary clone FD.
A concurrently truncated original resource can still cause SIGBUS
on later dereference. The separate isolated clone-UID mmap prefix probe must
not be presented as a guarantee for future mappings.

`tests.c` includes the exact integration implementations in an isolated Android
executable with injected mprotect/rename/header-read failures and a synthetic
broker. Its fake ELF data is never a game DSO. Its small synthetic directory is
retained at the exact printed `fixture_root` for inspection. It does not use ADB,
the real daemon, the original app directory, or any managed method. The fixture
output and binary hash must be recorded before claiming a pass. Real game
acceptance remains separate and pending until actual import reads, resource
loading and UI progress are observed in the clone.

`memory_maps_tests.c` separately compiles with the exact `memory_maps.c` on the
host. It tests 2,049 and 4,463 entries, exact 16,384 capacity, the first entry
beyond the bound, ordering, protection and mandatory fields, integer overflow,
and both line-buffer boundaries. An optional command-line file is a read-only
saved Bionic maps format sample expected to contain 4,463 entries. This sample
parsing result does not prove import installation in the game. The same 24
synthetic parser checks run inside the Android fixture, together with installer
EOF/close, open/parse/read failure and primary failure-stage checks.
