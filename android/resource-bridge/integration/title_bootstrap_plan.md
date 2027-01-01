# 0.1.4 title resource bootstrap

The fixed data is in `verified-resource-profile.json`. It is a disabled profile,
not proof that the current installed app passed a gate. The 0.1.4 caller must
compare actual values to this profile before writing a clone index or starting
a worker. Native source/library code from the r2 integration remains frozen.

## Gate and launch order

1. From the clone Context, read current package name, versionName/versionCode,
   PackageManager UID and SigningInfo. Require the exact clone, version
   6.13.0/4696, UID equal to native `getuid()`, and exactly one current signer
   whose certificate SHA256 is the pinned value. A historical signer alone is
   insufficient. A profile flag, a client-reported boolean, a matching BuildID,
   or a hash string alone cannot make the app eligible.
2. Obtain the actual installed base/split paths from ApplicationInfo. Count
   central-directory members across the whole unique installed APK set. Each
   of the four fixed input members must occur exactly once, have the specified
   uncompressed size, and pass complete streaming SHA256. Native members must
   be STORED. Metadata may be compressed; hash its full decompressed member.
   No file extraction, native loading or resource hook is necessary for this
   stage. Record exact `canonicalApkPath!/member` origins with hashes.
3. Publish the actual gate results and origins to native code, which compares
   every fixed value again. Resolve only Context's exact externalFilesDir and
   inspect that clone root. Do not infer `/sdcard` or use an official-app path.
   Keep both build and packaged resource flags disabled by default. An explicit
   test build/profile enables eligibility only after the checks above. SDK
   forwarding, INTERNET, new managed ABI calls and CRI hooks stay disabled.
4. Before starting the original Unity Activity, run the single title-index
   batch below outside any VM read lease. Record its outcome and close all
   broker FDs. Cancellation can finish the already started entry because the
   existing API checks between entries; the caller checks its own cancellation
   state again before launch/installation. A source/clone/rejected/cancelled
   failure must remain an explicit failure and must not be reported as ready.
5. Start a native resource worker before launching the original Unity Activity.
   As soon as the unique mapped `libunity.so` appears, verify its exact origin
   equals the already hashed installed APK member origin and its GNU BuildID
   equals the profile. Do not accept an extracted library or another pathname
   on basename/BuildID alone. An extracted-library path would require a separate
   full-file verification and explicit origin contract, which this stage does
   not permit. Then call `seraph_resource_integration_start` with only the Unity
   module. It checks the mapped ELF and existing libc targets itself.
6. Let the game perform its normal asset reads. Record shared opens, read bytes,
   mmap successes/denials, errors, close counts and title UI progress separately.
   Hash verification, index pread and hook installation are not game loading.
   Observe lifecycle shutdown/cancellation and call the sticky disable API;
   restart the app to enable a disabled integration again.

Polling a DSO cannot provide an atomic guarantee that a fast first asset read
will not win the race. The worker must start before Activity launch, and runtime
timestamps/import read evidence must establish actual ordering. If the first
read already failed, preserve its diagnostics, stop using that run as acceptance
and investigate an earlier verified loading boundary. Do not repair timing by
calling an unverified managed loader or silently downloading an asset.

The first stage deliberately passes only Unity to the one-shot installer. The
current API does not add modules after `start`; a second call returns EALREADY.
CRI playback needs a later explicit module/lifecycle plan and separate actual
playback evidence, while retaining the source and account isolation rules.

## Single candidate and existing API

The missing game URL's filename hash is
`c73a468f9f8031e3be5a8f83838b485a`. The 13,583-entry source stat inventory has
exactly one matching version, with cache key
`c6485904757726fe6a6478ccf9d7ede1`. A later UID-0 observation confirmed the
834,832-byte UnityFS payload and recorded a complete file SHA256. Neither the
inventory nor that Root observation is a clone game-load test.

The fixed call uses the existing header and library target:

```c
static const struct seraph_resource_unity_index_entry title_entry = {
    .cache_key = "c6485904757726fe6a6478ccf9d7ede1",
    .version = "c73a468f9f8031e3be5a8f83838b485a",
    .expected_size = 834832,
    .expected_mtime_unix = 1786774828
};

struct seraph_resource_index_config config = {
    .abi_version = SERAPH_RESOURCE_INTEGRATION_ABI,
    .clone_uid = actual_native_uid,
    .bootstrap_verified = all_actual_fixed_static_gates_passed ? 1 : 0,
    .io = {
        .clone_files_root = exact_context_external_files_root,
        .socket_name = "@seraph.resources.v1",
        .expected_daemon_uid = 0,
        .timeout_ms = 1000
    },
    .fixture_broker = NULL,
    .cancel_context = caller_cancel_state,
    .is_cancelled = caller_is_cancelled
};
struct seraph_resource_index_entry_result entry_result;
struct seraph_resource_index_batch_result batch_result;
int rc = seraph_resource_index_initialize_batch(
    &config, &title_entry, 1, &entry_result, &batch_result);
```

This is illustrative caller code, not an instruction to substitute an unknown
boolean for real comparisons. The production API fetches a fresh readonly,
regular, CLOEXEC FD from UID-0 broker, checks size/exact mtime metadata and
UnityFS header with pread, checks metadata again and closes it. It does not use
the Root-observed SHA as a claim that it freshly hashed the complete clone FD.

Expose `processed`, `outcome`, `error_number`, `source_header_verified`,
`index_created`, `directory_sync_succeeded` and cancellation state. `CREATED`
with failed directory sync means published but directory durability unknown.
`PRESERVED_INFO` / `PRESERVED_LOCAL_DATA` means the existing clone object was
retained without reading it; source_header_verified is normally false and does
not prove cache usability. Never overwrite such an object or copy official
`__info` as an automatic recovery. The game can still be observed under scoped
I/O, but preserved state must remain explicit and title success unconfirmed
until actual resource/UI evidence.

## Acceptance record

Keep these rows separate in the device record: installed package/signature and
whole-entry hashes; static index preparation; mapped Unity origin/BuildID and
slot installation; actual title bundle FD/read/mmap/close events; title UI
progress; later CRI playback. Include current clone UID and explicit timestamps.
The original package, account state, saves and resource bytes stay unchanged.

The independent r2 fixture has actually passed 56/56 as Android shell UID2000.
Its fake ELF and local payload never accessed the original package. The
separate 0.1.3 clone-UID probes exercised two original resource FDs and matched
64-byte mmap and pread prefixes; they did not invoke the title game loader.
