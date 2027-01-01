# Android bootstrap 0.1.8: isolated SDK initializer trial

The default SDK build option is OFF. The positive test package enables INTERNET
and an independent `sdkMode:true`, while `redirectEnabled:false` keeps the game
transport, RSA, login, saves and auxiliary helpers disabled. The original app,
original SDK initializer strings/options, account state and source resources
are not inspected or changed by this SDK feature. Resource r3 / ABI2 remains
unchanged; the 51-entry resource profile is still 0.1.7's exact profile.

This is a controlled SDK test build, not a standalone network-safe release.
Root must verify the clone UID destination boundary before starting Unity. The
current tested deployment boundary permits IPv4 loopback ports 18443 and 18767
and rejects IPv6; this feature's SDK origin is only 18767. Do not describe the
actual firewall as permitting only 18767. The game redirect remains disabled.
Cleartext manifest settings do not establish the destination boundary.

The 0.1.9 launcher now performs a six-check socket probe after private SDK
configuration acceptance and before Unity: it connects to IPv4 loopback TCP
18443/18767, verifies that same-process listeners on another IPv4 TCP port and
IPv6 TCP are unreachable, and verifies that local IPv4/IPv6 UDP listeners
receive no datagrams. A failure cancels the SDK and prevents Unity startup.
The probe uses no external destination and sends no game request. It passed on
the installed clone UID 10572; the signed acceptance record is
[network-boundary-acceptance-2026-12-01.json](../../docs/network-boundary-acceptance-2026-12-01.json).

## Startup and private configuration

The launcher verifies actual INTERNET permission against `networkEnabled`,
requires SDK mode/network mode to agree and rejects any game redirect. Positive
mode also requires actual clone manifest application metadata
`skip_decryption=true`, SDK compilation, ordinary installed package/signer/all
four APK input hashes and origins, ready clone indexes/early resource worker,
and successful preUnity observer registration. Invalid positive profiles stop
before Unity; they never enter the ordinary resource diagnostic fallback.
Once a validated positive auxiliary observer is registered, a target ELF
rejection, runtime observer hook/original-pointer/rollback failure, SDK
protection failure or callback exception terminates only the clone with exit
code 70 before target ELF constructors. It cannot continue to an unprotected
original SDK body. Default-OFF observer failures retain diagnostic behavior.

The JNI publisher reads only Context.filesDir / `seraph-sdk-client.json` on the
existing background prelaunch thread. It uses a verified clone directory, a
relative openat name, O_NOFOLLOW, actual UID, regular file, mode 0600, link count
1, length 1..4096 and stable fstat metadata before/after the bounded read. It
accepts only the exact nine-field private schema and exact six-field current
client fingerprint. Duplicate/unknown/missing fields, escapes, non-ASCII,
coerced booleans/numbers, trailing data, wrong instance/consumer/origin and wrong
secret format are rejected. A default-OFF publish ignores the file entirely.

The currently isolated instance is `e5429433e44e468a85edf83d9cbd05e7`, consumer
`seraph-android-test`, SDK origin `http://127.0.0.1:18767`, client 6.13.0 / 4696,
metadata31 and IL2CPP Build ID `4618a298c531e54fcff819fbf369619749e3b3c5`.
The newly generated secret consists of 64 lowercase ASCII hexadecimal
characters interpreted as 64 UTF-8 HMAC bytes. Never hex-decode or append an
OAuth ampersand. It remains in private native/managed clone storage and is not
an asset, a Java String publisher argument, a command-line argument or a log.

The independent Activity restoration repair is not included. Positive mode
rejects a fresh direct Unity Activity restoration without the prelaunch path.
The connected test must use a clean force-stop followed by the clone launcher.

## Narrow fixed target and actual invocation

Only PaymentImplAndroid.initialize in WFS.Gamelib.Payment.dll is hooked:
token 0x060002a4, instance flags 0xc6, nongeneric/noninflated, RVA 0x8ba0620,
three reference arguments and Boolean return. The existing pinned module table,
RID slot and pristine 16-byte entry prefix are checked before the detour. The
hidden ARM64 MethodInfo in x4 and instance in x0 pass through unchanged. All
three original argument values are opaque unused; their chars, lengths, map
keys, comparer, content, hashes and exception text are never queried.

The pre-ELF-constructor callback installs a dormant protected entry without
dlsym/dlopen/metadata/VM API calls. The actual original successful VM init
witness calls the SDK setup after releasing its lifecycle/status locks. Setup
re-pins the module, binds each public C API by module ownership, attaches only
if necessary, and resolves exact runtime declarations under a short read lease.

The closed Dictionary<String,String> class is obtained through the target's
third parameter C API, with exact full type, core image, generic=false and
inflated=true. Exact owner/signature/uniqueness checks select its inflated
.ctor(), set_Item(String,String), get_Item(String) and public static
String.Concat(String,String). No MethodInfo native pointer is read or guessed.

The genuine C dispatcher first receives only newly created PUBLIC
`seraph-sdk-` and `public` references in a direct void* arguments[] array. A
String-class/UTF-16 readback must equal `seraph-sdk-public`. Only then is a fresh
local dictionary created and set/get of `serverUrl` required to equal the
public local origin. An exception is only tested for null. Framework operations
do not call exception ToString/get_Message. Only after both public checks pass
are the isolated local key/secret Strings created. Every allocation is rooted
immediately before another managed allocation. Strong handles and module pins
are retained for process lifetime and are never released by shutdown callbacks.

An actual SDK entry uses a nonblocking VM read lease to retrieve the three
local GC-handle targets and establish a separate forward-call permit. The read
lease ends before the original trampoline; the trampoline runs exactly once
per admitted game entry and preserves its Boolean and original exception
propagation. No worker calls the SDK initializer. Early/not-ready, recursive,
cancelled, unattached or unleased entries return false without forwarding the
original credentials. There is no forced success or automatic retry.

## Lifecycle and existing native diagnostics

The SDK forward permit holds no metadata mutex across SDK/Java code. Shutdown
closes new admission before draining permits, so the final cancel check / call
gap cannot overlap destruction of the VM. Ordinary shutdown runs its original
implementation after the permits drain. A same-thread shutdown reentry from
inside the SDK call cannot wait on itself: it is refused, new calls remain
closed, the VM/objects are retained, and status is terminal. A 30-second drain
timeout also retains the VM instead of destroying objects still in use. Those
exceptional positive-mode states require a clean process exit/restart; they do
not claim a completed original shutdown. Default-OFF/normal shutdown behavior
does not enter the special refusal paths.

The 26-entry diagnostics now distinguish this one owned SDK hook. They require
the prior pristine check, same exact module/RID slot, retained original/stub
and exact owned post-hook prefix snapshot. The other 25 targets keep their
original code-byte checks. A successful owned SDK check logs
`code_bytes_match=owned_sdk_hook`; it never claims that detoured bytes are the
pristine ELF bytes.

## JNI/status and validation boundaries

New JNI methods on NativeBootstrap are:

- `nativeSdkExpectedProfile() -> String`
- `nativeSdkPublish(String filesDir, boolean sdkMode, boolean networkEnabled,
  boolean redirectEnabled) -> int`
- `nativeSdkCancel() -> void`

`nativeStatus().sdk` reports compiled/requested/config/protection/owned-prefix
flags, PUBLIC dispatcher/dictionary readback flags, local-args readiness,
cancellation, fixed error and entry/original Boolean/exception-presence counts.
It contains no secret or raw request/response data. Runtime status also reports
active forward calls. Fixed errors are: 1 mode, 2 file, 3 schema, 4 installed
inputs, 5 observer, 6 ELF, 7 backend, 8 exports, 9 lease, 10 declaration,
11 PUBLIC dispatcher, 12 dictionary, 13 managed objects, 14 cancelled,
15 early entry, 16 recursion, 17 thread and 18 unexpected native failure.

The host fixtures execute the actual exact parser/private metadata validator
and actual VM lease/forward-permit code, without any game/Java VM. The separate
ARM64 fixture includes the real proxy with synthetic unreadable opaque
sentinels, local fake handle targets/original, actual native Boolean/exception
propagation, recursion/cancel/early behavior and shutdown cross-thread drain.
Its dispatcher is deliberately fake. Compilation and synthetic fixtures do
not establish genuine IL2CPP reference marshalling or SDK compatibility.

The positive device test must observe protected entry, successful genuine
PUBLIC String.Concat readback, fresh Dictionary set/get readback, local args
readiness, an actual SDK entry, expected local consumer/HMAC on the isolated
gateway and a signed accepted response. An observed SDK initialization is
distinct from hook installation. These results still do not prove complete
resource decoding, title UI, downstream game identity, login or save behavior.
