# Fixed observed startup indexes, native 0.1.6

The current 6.13.0 / 4696 coexistence client uses a compiled 41-entry resource
index profile. Entry zero is the existing title bundle. Forty additional entries
were uniquely matched from sanitized resource failures in Root's 0.1.5 run.
Their total expected size is 23,987,448 bytes. This observed startup set is not
proof of the full game's dependency closure.

The source profile is `src/resource_index_profile.h`. Its cache key, version,
size, mtime and Root-observed whole SHA256 are taken in exact order from the
fresh observation whose SHA256 is
`fa14266fb47ad907c45a8b530564b4ef3c346bb42991c3dd3010f059242900ee`.
Fresh observations verified regular files, expected metadata, stable metadata
across whole hashing and UnityFS headers. The recorded whole hashes describe
Root UID-0 source observations, not official published digest comparisons,
runtime clone-FD whole hashes or game decoding. Mixed source owners are not a
new gate and source permissions are not changed.

The profile validates at compile time and before materialization: exactly 41
entries within the ABI2 maximum of 64, unique cache-key/version pairs, lowercase
hex path components, bounded size/mtime, whole-hash syntax and bounded total.
Java profile data, network responses and arbitrary failure URLs cannot supply
extra entries or replacement metadata.

The private `nativeResourcePrepareTitle` JNI descriptor is unchanged. After the
actual installed package/version/runtime clone UID/current signer/four complete
APK-member hashes/canonical origins and Context root gates pass, the existing
prelaunch background thread invokes exactly one ABI2 batch with 41 entries.
No VM lease, Unity preload, new SDK/network/CRI forwarding or managed game call
is introduced. The broker and frozen r3 integration API remain unchanged.

Each runtime entry preserves existing clone `__info` or `__data` without reading
or replacing it. For a new index the resource API validates a fresh scoped
read-only broker FD, exact metadata and UnityFS magic, closes it, then writes
only the clone's no-replace `__info`. Original `__info`, Sound indexes, account
state, PlayerPrefs and original resource contents are not shared as writable
files, copied or modified by this caller.

The actual API result array has a fixed capacity of 41. The same evaluator is
used in production and host fixtures; it reads at most min(processed, expected)
entries and checks its derived counts against the API aggregate. All mandatory
entries must be processed. API failure, cancellation, failures, unknown outcomes,
nonzero errors, invalid flag values, missing creation flags and count mismatch
prevent resource-worker startup. A preserved result permits header0 or header1
because publication can race source validation, but requires created0 and
directory-sync0 and makes no usability or durability claim.

CREATED with error0/header1/created1 is logically ready after the API's successful
file fsync and no-replace rename. Directory fsync is advisory for reconstructible
clone indexes; directory-sync0 counts as durability unconfirmed and does not
independently block startup. This logical readiness is not decoding, complete
resource readability or durable-storage acceptance. Published clone-only indexes
are not rolled back on a later mandatory failure.

Return code, errno and cancellation are saved immediately after the batch.
Forty-one fixed per-entry log records and one aggregate are emitted before the
caller can start the resource worker or hand off to original Unity. Native status
retains the original title fields as entry zero, plus `index_batch_report` and
bounded `index_entries`. Unprocessed entries explicitly use `processed:false`
and `outcome_name:not_processed`; no zero record is counted as success. Saved
batch readiness reports cancellation at API return, while subsequent worker
startup and the existing Java interruption checks enforce later cancellation.

Resource installation still waits for the original loader's unique Unity mapping
using the existing two-millisecond worker. It requires exact verified APK origin,
GNU Build ID and NOLOAD-pin revalidation before installing once. Batch failure
returns nonzero so the existing launcher rejects resources and can continue
diagnostic Unity startup. Clone account/saves remain independent from the
official app. Default resource opt-in remains disabled.

Required evidence separates host helper boundaries, ON/OFF Android compilation,
16 KiB LOAD alignment, emitted mmap-child audit, frozen r3/source/Java identity
and actual clone-UID behavior. Root owns independent double builds, packaging,
installation and device commands. A real acceptance run must observe all 41
results before Unity handoff, complete map/module/slot installation, subsequent
shared game reads and title UI. New resource failures require a separately
validated fixed candidate set; they do not justify copying the full cache or
enabling download/SDK paths.
