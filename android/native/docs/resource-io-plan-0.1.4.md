# Android resource I/O 0.1.4 plan

The verified 0.1.3 r2 diagnostic clone is the starting point. Its real PID 23310,
UID 10572 pass recorded eight modules, 26 declarations/slots, 25 code prefixes,
one abstract null entry and four Sound targets. Two authenticated readonly
broker FDs (8,041-byte Unity and 13,440-byte Sound samples) had matching 64-byte
pread/mapped prefixes and successful child/parent FD cleanup. The isolated
entry, mmap, FD and resource-integration fixtures passed separately. None of
these observations establishes decoded game resources or callable managed ABI.

## Default and ownership

The next resource integration remains OFF in both the CMake default and the
clone profile. An explicit resource-only build/profile opt-in does not grant
network access or enable any SDK, game-request, save or managed-method detour.
The official package and its account/save data remain untouched. Only the
broker's allowlisted Unity/Sound resource FDs are shared; all clone writes and
Unity indexes use the clone's exact Context external-files directory.

The client agent owns Java verification, native configuration/state and CMake
integration. The resource agent owns scoped import/index implementation and
the selected Unity index batch input. Root owns build/profile/packaging changes,
real device commands and acceptance. The SDK agent's work remains independent.

## Required caller evidence

The Java bootstrap verifies the actual installed Context, not a profile's claim:

1. Package `com.heavenburnsred.seraph`, current app UID, version 6.13.0/4696 and
   exactly one current APK signer. Its SHA256 must equal the already verified
   clone certificate `da8866de249c47be7d135516a6a33af42cca33f3dcf69829884bf76ceade669f`.
2. Explicit `Context.getExternalFilesDir(null)` must pass the native resolved
   clone suffix, directory-type and app-owner check. An unavailable/rejected
   directory closes the resource feature while internal diagnostics can run.
3. Full streaming SHA256 and exact sizes for the fixed current native modules
   and metadata are obtained from this installed app's APK/split paths. Each
   native ZIP member must have a unique occurrence, not a last-match lookup.
   A different client, missing/duplicate member or byte/hash mismatch rejects
   resource activation. Extracted-library support, if needed, must hash the
   actual Context native-library file rather than an unrelated APK member.
4. The hash result retains its concrete APK-member/file origin. Native code
   verifies that the uniquely loaded current module corresponds to that same
   origin, pins it and compares mapped GNU Build ID before giving the scoped
   API a caller-verified configuration. A `verified=true` input or a hash string
   alone is insufficient evidence.

Installed-file verification can run on a bootstrap worker so the UI remains
responsive. Raw paths, resource bytes, unrelated profile values and SDK secrets
are not included in status/log output. The status separates installed-file
gates, currently loaded module gates, index progress, hook slots and game reads.

## Resource stages

The first controlled stage targets only `libunity.so` and clone Unity indexes.
The source candidate list is verified one entry at a time through the broker,
using the existing bounded max-64 batch API and cancellation between entries.
Existing clone `__info` and `__data` are preserved. There is no original index,
Sound catalog, PlayerPrefs or account import. Index initialization stays outside
the VM read lease and is not counted as game reads.

Only after all caller/current-module gates pass does the bootstrap call the
once-per-process scoped integration. Its own Build ID/import-pointer checks
still apply. Loader discovery, index processing and installation run outside
loader callbacks and without invoking IL2CPP managed methods. A missing module
is observed before reserving the once-only installer; it must not consume the
installation attempt merely because the module has not loaded yet.

The second controlled stage adds the independently gated Cri module in a new
process. The current integration installs once and cannot append Cri after a
Unity-only start. A clean restart with the complete selected module set keeps
that contract explicit. Sound catalog discovery and actual playback are
separate acceptance work; the current readonly Sound FD prefix is insufficient.

## Acceptance

Record default-OFF behavior and negative package/signer/version/hash/origin/root
gates before an opt-in device pass. Rebuild the paired launcher/native payload
reproducibly with 16 KiB ELF/ZIP alignment and unchanged complete notices.

For Unity, keep actual scoped imported open/read/mmap/close counters separate
from index probes, then observe title-resource loading and UI progress. Index
creation, module pinning or hook installation alone does not establish shared
game resources. For Cri, collect its own imported-read evidence and actual
audible playback. Source modifications/truncation after validation remain a
separate limitation; the isolated mmap prefix pass is not a guarantee for later
game mappings. SDK login, game transport and saves stay unverified and disabled.
