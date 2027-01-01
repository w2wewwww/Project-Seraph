# Android diagnostic bootstrap

The manager 0.4.0 template uses the loaded ELF's actual IL2CPP exports and real
managed method declarations/entry pointers. Client versions, metadata versions,
Build IDs, saved tokens and saved RVAs do not select a release allowlist.
Initialization witnesses, module ownership, actual ABI checks, leases, signatures
and hook rollback remain required. See [runtime-gate/README.md](runtime-gate/README.md)
and [the current update contract](../docs/client-resource-updates.md).

Catalog and bundle URL recognition parses actual safe resource labels and catalog
identities. It does not compare requests with a compiled game version/catalog.
The online template keeps the optional legacy scoped Unity I/O integration off;
that feature retains its exact library/input and index ABI protections.

The following diagnostic implementation and acceptance notes describe earlier
builds. Their fixed profiles and runtime results are historical context.

This independent Android ARM64 library is the first client integration step.
The optional initialization observer watches the pinned IL2CPP init/shutdown
exports; the default build leaves it disabled. Default profiles still do not
redirect requests, change response signatures, import accounts, integrate shared
resources, or change saves, and retain the packaging layer's INTERNET removal.
The opt-in `SERAPH_GAME_API_REDIRECT` source path requires SDK mode, the clone UID
network boundary, a fixed local API origin, and a test RSA public key. It leaves
the game's response verifier active. Source, compilation, and runtime acceptance
are separate; this feature is not enabled by the default build.

## Java entry point

The packaging layer owns the launcher and internal game Activity. The launcher
validates coexistence/build inputs before opening the internal Activity that
extends `com.unity3d.player.UnityPlayerActivity`. Before its `super.onCreate`, load
`seraph_bootstrap` and call these declarations in
`org.seraph.offline.NativeBootstrap`:

```java
public static native int nativeStart(String packageName, String filesDir,
    String externalFilesRoot, String expectedIl2cppBuildId, int expectedAssemblyCount);
public static native String nativeStatus();
public static native String nativeProbeResource(String socketName, int kind,
    String relativePath);
```

In the explicit SDK-only profile, the launcher prepares the local SDK configuration
before entering Unity. It no longer hashes the installed SDK DEX or runs a separate
network probe as a startup requirement. `NativeBootstrap.networkBoundaryStatus()`
reports `startup_probe_skipped`. Asset-version reporting is attempted, but its
failure is diagnostic. The private SDK parser accepts the phone's actual instance
and consumer key and decodes standard printable JSON escapes; it does not bind
startup to the old PC test instance.
The separately compiled `SERAPH_GAME_API_REDIRECT` gate also requires an explicit
profile `redirectEnabled:true` and a matching RSA test-key profile. Its status
reports fixed hook installation, managed-object ABI checks, hidden metadata
pointer identity differences, URL rewrites, session-header
injection and public-key use without logging request URLs, session values or keys.
The hidden `MethodInfo` argument is forwarded unchanged; pointer identity alone
does not reject a call. Fixed entries, explicit managed object classes and
lifecycle permits still enforce the boundary. Getter, optional setter and send
each obtain a separate forward permit. The pinned Unity 6000 ARM64 exports use
pointer-width GC handles, represented by `std::uintptr_t` throughout the proxy.
The opt-in isolated r4 candidate has observed setter/send/getter calls on the
phone, while real official API rewrites, SDK initialization, signature
acceptance/rejection, login and saving remain pending. Keep normal profiles off
until those actual checks pass; see [device acceptance](../docs/device-acceptance.md).

Pass `getPackageName()`, `getFilesDir().getAbsolutePath()` and the exact
`Context.getExternalFilesDir(null)` absolute path, or null when storage is
unavailable. The 0.1.3 JNI descriptor has four String arguments followed by an
int; deploy it with the matching launcher. Native code verifies the resolved
external directory's clone suffix, directory type and app UID. This only
prepares an explicit path for resource integration. A missing or rejected
external root disables that future feature without failing internal bootstrap
diagnostics. The known Android
6.13.0 / 4696 inputs have GNU Build ID
`4618a298c531e54fcff819fbf369619749e3b3c5` and 191 metadata images/assemblies.
The packaging layer must derive these values from verified inputs for later
updates. No original Java namespace or JNI class names are renamed by this code.

`nativeStart` returns 0 when it starts, 1 for an identical repeated call, and a
negative value for rejection. Starting a worker is separate from runtime readiness;
read `nativeStatus()` for the actual outcome.

Only the real main process `com.heavenburnsred.seraph` is accepted. Logs use logcat
tag `SeraphNative` and `seraph-native.log` in that application's internal files
directory. The internal directory and log owner are checked, and `openat` with
`O_NOFOLLOW` is used for the log. The original external files tree is not opened.

The worker passively discovers an already-loaded `libil2cpp.so` using
`dl_iterate_phdr`; it never forces the game library to load. It checks the loaded
GNU Build ID, pins it with `RTLD_NOLOAD`, and verifies domain/corlib/assembly
export ownership without calling those exports. Library discovery is bounded to
60 seconds. A different build, missing symbols or discovery timeout is reported
as failure. No game object values are read, and MethodInfo is never dereferenced
as a native structure.

The first real startup revealed that `il2cpp_domain_get` in Unity 6000.0.65f1
can allocate/initialize its domain using corlib metadata. The early worker
called that path before VM initialization and caused a null-class SIGSEGV.
Loaded-library discovery and stable assembly-count polling are therefore not
safe initialization gates. The default bootstrap therefore ends at
`runtime_probe_deferred` with `runtime_initialization_observed:false`,
`runtime_ready:false`, and zero runtime API calls. It does not attempt an early
thread attachment.

`SERAPH_RUNTIME_INIT_OBSERVER` defaults OFF. When explicitly enabled, `nativeStart`
synchronously arms the [initialization observer](runtime-gate/README.md) before
Unity starts. It verifies the loaded fingerprint and original code, then observes
`il2cpp_init`, `il2cpp_init_utf16`, and `il2cpp_shutdown`. Only the original init's
witnessed successful return permits runtime target diagnostics. A timeout,
Activity lifecycle callback or non-null domain is insufficient. Late arming,
missed events, partial installation, false init returns and shutdown keep reads
closed; the resource JNI remains available independently.

Before any VM API, the worker revalidates the same module/base and acquires a
short initialized-VM read lease. Shutdown rejects new leases and waits for
existing readers before invoking the original shutdown. Every exit path detaches
only the worker's own thread attachment, releases its lease, then releases the
module pin. `nativeStatus().runtime_gate` records installed observer flags,
historical successful-init observation, current completion, shutdown and readers
separately from the game-integration flags.

## Selected target diagnostics

`SERAPH_TARGET_DIAGNOSTICS` defaults ON and can be disabled at CMake configure
time. Diagnostics become eligible after the verified initialization event and
read lease; builds without the observer record `deferred` without executing them.
The `src/il2cpp_bindings.cpp` implementation binds the selected read
APIs from the same verified module, attaches its native thread when necessary,
and resolves 29 selected fields/methods by exact assembly, namespace, class and
parameter count. An attachment created for the probe is detached on return.
Methods must be declared on the selected class, and field declaring classes are
checked. A missing concrete override cannot silently resolve to an abstract
parent method.

The selected scope covers UWRServerRequest/header preparation, UnityWebRequest,
the signature provider and concrete key override, new DeltaComm packet creation,
business/transport clock targets, and Android GameLib candidates. Nested
`DeltaCommController.Packet.time` is resolved via the nested-types API. Logs
record only selected target names, signatures, metadata tokens, declared flags
and field offsets;
they do not read values, invoke these methods, print whole assemblies, or log
requests, headers, accounts or key material. Generic/inflated/abstract/ambiguous
methods are explicitly annotated. This declaration pass does not by itself
verify native entry slots or callable managed ABI.

The audited 6.13.0 metadata contains no APIConnection or ApiClient type. Those
requested labels are separately annotated as unmapped static-profile evidence,
not fabricated runtime class resolutions. Update the target profile for later
client versions. The Android initialize config parameter is a dictionary,
not the Windows native UTF-16 JSON ABI. `addPushPackets` has six parameters and
the third is System.Int64; this probe never modifies new or existing packets.

`nativeStatus()` reports target diagnostic phase and resolved/missing counts
separately from `runtime_ready`. Recording target metadata does not establish
hook installation, real requests, save timing or platform initialization success.

## Fixed native entry diagnostics

`SERAPH_NATIVE_ENTRY_DIAGNOSTICS` defaults OFF and requires both the runtime
initialization observer and selected target diagnostics. The optional 0.1.3
pass runs on the already attached native thread, within the same initialized-VM
read lease. It resolves 26 method declarations through the verified module's
read APIs and checks declaring class, token/RID, flags, parameter count and
generic/inflated state before inspecting a fixed slot.

The profile was generated from the exact 6.13.0 ELF/metadata SHA256 pair and
Build ID. For eight unique CodeGenModules it compares the mapped module name,
method count, padding and pointer-array address to that profile. Each selected
RID-1 slot must hold the expected fixed RVA, or the expected null abstract slot.
Only a matching nonnull pointer inside the verified RX range is read for its
fixed 16-byte entry prefix. An unknown pointer is never dereferenced. Runtime
Build ID/module checks and selected bytes do not hash the complete live APK.

Expected success is eight modules, 26 declarations and slots, 25 code prefixes,
one abstract null slot, and four LotusSound resource targets. Signature/type
information is recorded for the four Sound targets. Success establishes entry
identity, not callable ABI: no selected game method, SDK initializer, network
detour or resource loader is invoked. `managed_entry_abi_verified` and resource
I/O/game-effect fields remain false.

`SERAPH_NATIVE_ENTRY_BUILD_FIXTURE` builds 32 synthetic boundary checks. It
tests lease/fingerprint rejection, module/slot/metadata boundaries and unknown
pointers without using a VM. The ordinary Android shell fixture result is
separate from a live game process's 26-entry result.

## Read-only resource FD probe

`nativeProbeResource` is an explicit diagnostic action after `nativeStart` passes
the coexistence main-process/internal-directory gate. It checks that startup
has not failed and that the caller is still the real coexistence main process;
it does not require IL2CPP runtime readiness. Calls before the gate return an
unauthorized JSON report without contacting the broker. Java allocation
exceptions stay pending, and C++ failures return a fixed-label failure report.

Pass an empty/null socket name for `@seraph.resources.v1`. The client verifies
the broker peer UID as 0; Java cannot select a different expected UID. `kind` is
1 for Unity bundles or 2 for sound. Paths are relative to the original app's
external `files` directory and accept only these exact forms:

- `UnityCache/Shared/<32 lowercase hex>/<32 lowercase hex>/__data`
- `Sound/<32 uppercase hex>`

The probe validates and strips the known prefix before using the existing
resource broker wire protocol. It checks the returned descriptor's regular-file,
read-only, close-on-exec and size contract. It then reads at most 64 bytes,
checks seek/read consistency, and attempts one bounded page of
`PROT_READ`/`MAP_PRIVATE` mapping in an isolated same-UID child before releasing
the mapping and descriptors. File contents and paths
are not logged or included in the JSON response. The probe does not write to
original resources or reopen `/proc/self/fd` paths.

The parent creates pipes and copies a pread prefix before raw ARM64
`clone(SIGCHLD)` without shared VM/thread flags or libc fork/atfork. The child
executes only audited direct syscalls and bounded byte comparisons; it never
calls JNI, the VM, libc helpers, logging or allocation. Before clone the calling
parent thread blocks SIGPIPE so even a failed child signal setup cannot invoke
an inherited app handler during a pipe write. The parent immediately restores
its mask. The child verifies the default BUS/SEGV handlers and its signal mask
before mapping and compares at most 64 mapped bytes with the inherited pread
prefix. A concurrent source truncate can terminate this child with SIGBUS and
is reported as a failed probe while the game parent survives.

The parent uses bounded pipe/poll/wait operations. Timeout cleanup uses a
pidfd for the exact owned child; ECHILD/already reaped state never triggers a
cleanup signal. GO writes block/consume only newly generated SIGPIPE on the
calling thread and preserve the prior mask and pending signal. JSON reports
content access, prefix match, child UID/signal/reap/cleanup, child FD close and
the actual parent broker-FD close before serialization. No production test
bypass or fixture callback is exported.

`SERAPH_MMAP_PREFIX_BUILD_FIXTURE` builds synthetic-only mmap and resource-FD
fixtures. They use newly created memfds/temp files to test a matching prefix,
mismatch, deterministic ready-then-truncate SIGBUS, timeout/pidfd cleanup,
ECHILD/SIGPIPE and closing success/failure paths. `tests/audit_mmap_child.py`
checks the emitted child call graph for external calls and TLS access; run it
against the final packaged native library. These checks do not establish the
app's seccomp/SELinux behavior. Read/seek/mapped-content/close results still
must be observed under the clone app's UID on the device. A successful prefix
probe does not guarantee future game mappings stay safe after source changes
and leaves `resource_shared:false`.

The `seraph_resource_integration.h` ABI and explicit Context root are prepared
for the scoped Unity/Cri I/O layer. That layer requires actual caller
package/signature/version/full-file SHA gates and its own module/import checks.
The 0.1.3 bootstrap does not call its installation/index APIs or claim those
caller gates passed; `resource_io_feature_enabled` and
`resource_io_hooks_installed` remain false until the layer's review, fixtures,
caller gates and actual loader behavior are separately verified.

## Build

Use the provisioned Android NDK, CMake and Ninja. Supply all paths explicitly;
keep build output in the external build cache:

```powershell
& $SeraphCmake -S $SeraphNativeSource -B $SeraphNativeBuild -G Ninja `
  "-DCMAKE_MAKE_PROGRAM=$SeraphNinja" `
  "-DCMAKE_TOOLCHAIN_FILE=$SeraphNdk/build/cmake/android.toolchain.cmake" `
  -DANDROID_ABI=arm64-v8a -DANDROID_PLATFORM=android-24 `
  -DANDROID_STL=c++_static -DCMAKE_BUILD_TYPE=Release
& $SeraphCmake --build $SeraphNativeBuild
```

For the observer profile, also pass
`-DSERAPH_RUNTIME_INIT_OBSERVER=ON` and the reviewed
`-DSERAPH_SHADOWHOOK_SOURCE_DIR=...` at configuration, then explicitly build
`seraph_bootstrap` and `shadowhook_nothing`. Package `libseraph_bootstrap.so`,
`libshadowhook.so`, and `libshadowhook_nothing.so` together with the complete
[third-party notices](runtime-gate/THIRD_PARTY_NOTICES.md). The packaging validator
checks the bootstrap's actual `DT_NEEDED` dependency against that paired payload.

For the optional live entry pass, add `-DSERAPH_NATIVE_ENTRY_DIAGNOSTICS=ON`
or use the orchestration script's `-NativeEntryDiagnostics` switch together
with `-RuntimeInitObserver`. A default build makes no VM API calls. A diagnostics
build leaves resource hooks disabled unless the separately gated resource-only
option below is explicitly selected; networking remains disabled.

## Optional fixed startup resource stage 0.1.7

`SERAPH_RESOURCE_IO_INTEGRATION` defaults OFF. The launcher profile's
`resourceIoEnabled` also defaults false. Both must be explicitly enabled for
the fixed 6.13.0/4696 observed startup stage. A build flag does not substitute for the actual
installed Context package/UID/version, single current certificate, all four
complete installed ZIP-member hashes and exact canonical origins. Native code
compares these results to its compiled fixed constants again. A rejection
disables resources for this process while bootstrap diagnostics remain usable.

The launcher does this work on a background thread, prepares the clone's 51
fixed observed startup `__info` entries through the authenticated UID-0 broker, then starts the
independent resource worker before entering the original Unity Activity. A
preserved clone index/data is reported explicitly and is not evidence that the
resource is valid. A direct Unity Activity restoration starts diagnostics with
resources disabled; it does not perform expensive verification on the UI thread.
Destroying the prelaunch Activity before a successful handoff interrupts its
thread and permanently cancels resources, including a still-running index call.
Normal configuration reconstruction therefore does not implicitly carry an
uncommitted resource installation across Activity instances. A finished game
Activity also disables resource forwarding; a clean process is needed to enable it.

The worker does not preload Unity or invoke its JNI/managed methods. It waits
for the original loader, checks a unique mapped `libunity.so`, requires its
complete `dlpi_name` to equal the verified `APK!/lib/arm64-v8a/libunity.so` origin,
pins it with NOLOAD and repeats origin/base/phdr/GNU Build ID checks. It then
passes only Unity to the once-per-process scoped installer. CRI, SDK forwarding,
network permissions, saves and managed game calls remain disabled.

Polling cannot atomically guarantee that the first title read is intercepted.
`resource_io` status and the `SeraphResourceGate` log separate index completion,
worker creation request, actual polling start, mapped-module observation and
installation timestamps. Changed game-read counters are logged for two minutes;
snapshots remain available afterwards. Probe/index reads never contribute to
these counters. Exact mapped origins are recorded for gate evidence, but file
contents and arbitrary Java exception messages are not logged. Fixed allowlist
failure reasons retain signer, hash, duplicate, missing, cancellation and index
failures. Installation, opens or successful mmap do not establish decoding or
title UI progress. Those acceptance flags remain false pending separate device
evidence. A first read that failed before installation makes that run ineligible
for title acceptance; no unverified managed call or download repairs the run.

The 0.1.5 diagnostics revision uses integration ABI 2. Its controlled 0.1.4
predecessor passed actual clone installed-file, title-index and mapped-origin
gates, then failed with EOVERFLOW at the old 2,048-entry maps bound. The resource
layer now has a 16,384-entry hard capacity and atomic progress fields. The caller
logs one `scoped_install_result` immediately at integration return, retaining
the original return/errno, fixed install/failure stages, map count/capacity/lines,
maps completion, prepared/installed/rolled-back/unknown slots, module and loader
counters. This saved report remains separate from later live status/cancellation.
All labels are fixed native strings; no resource contents, arbitrary exceptions,
SDK data or function-pointer values enter the report. It preserves the existing
resource rejection reason. Startup, expected profile and nativeStatus share one
CMake-provided version constant. Root's subsequent 0.1.5 clone run passed the
installed-file and mapped-origin gates, a complete 3,521-map observation and
twelve import slots with zero rollback, unknown-slot or protection failures.
Actual shared reads followed installation. Other observed bundles were missing,
so those reads did not establish completed title UI or gameplay.

The 0.1.6 revision freezes the existing title at entry zero plus forty bundles
uniquely matched from that run's sanitized resource failures. Fresh UID-0 source
observations verified expected size/mtime and UnityFS headers and recorded whole
SHA256 values for all 41 entries, totaling 23,987,448 bytes. Those hashes record
local source observations; they are not comparisons with official published
digests, runtime clone-FD whole hashes or proof of the complete dependency set.
The compiled [fixed profile](src/resource_index_profile.h) cannot be extended or
replaced by Java, arbitrary error URLs or the network.

The existing private `nativeResourcePrepareTitle` JNI method now makes one
41-entry ABI2 batch outside every VM lease. It records each bounded outcome and
an aggregate before the resource worker or original Unity handoff. The shared
[batch evaluator](src/index_batch_gate.h) rejects API failure, cancellation,
missing or unknown entries, nonzero errors, malformed creation flags and
per-entry/API count disagreement. Preserved clone index/data is reported with
its actual header flag, without inferring usability or durability. A created
index with successful file fsync and no-replace publication is logically ready
when error0/header1/created1 hold; an unsuccessful advisory directory fsync is
counted separately as durability unconfirmed. A failed mandatory entry prevents
resource installation, while already published clone indexes remain intact.

Legacy title status fields still reflect entry zero. `index_batch_report` and
the fixed `index_entries` expose the complete batch; original loader,
two-millisecond module polling, exact origin/pin/Build ID checks, cancellation,
and disabled SDK/network/CRI/managed game calls remain unchanged. See the
[0.1.6 caller contract](docs/resource-index-batch-0.1.6.md) for acceptance limits.
Passing host fixtures and Android compilation do not establish that the 41-item
stage reaches title UI; Root must record its actual clone-UID run separately.

Root's subsequent 0.1.6 run rendered the title, then displayed a connection
failure dialog with ten additional sanitized resource failures. Title rendering
does not establish the cause of that connection failure, SDK compatibility or
complete resource closure. The 0.1.7 data revision adds only those ten uniquely
matched public bundles. Fresh observations of all 51 confirmed headers, expected
size/mtime and stable whole hashes; the previous 41 and the original title index
were unchanged. The fixed profile now totals 25,886,362 bytes within the same
64-entry ABI2 bound. Its caller, helper, JNI descriptors and loader logic are
unchanged; the existing 53-case helper test evidence is retained. See the
[0.1.7 data revision](docs/resource-index-profile-0.1.7.md). The new 51-item batch,
subsequent reads and UI behavior still require a separate actual clone-UID run.

The 0.1.2 revision `r1` corrects the backend's exact C API version description:
`shadowhook_get_version()` returns `shadowhook version 2.0.1`. The earlier bare
`2.0.1` comparison rejected the real backend, and its old mock concealed that
interface difference. The updated standalone fixture has 33 cases with the
official description and negative version boundaries. Mock results and actual
client init observations are separate external evidence records.

The library uses 16 KiB ELF segment alignment. The packaging layer must also keep
native ZIP entries uncompressed and 16 KiB aligned before signing all splits.
Compilation and static ELF checks do not establish actual device startup or
gameplay compatibility. Log and status observations must be recorded separately.
