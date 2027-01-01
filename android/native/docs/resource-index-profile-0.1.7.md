# Fixed startup resource data revision 0.1.7

This revision changes the fixed resource profile, build version and documentation
only. The ABI2 caller, shared result evaluator, JNI descriptors, original Unity
loader, two-millisecond worker and package/signer/fingerprint gates are unchanged
from 0.1.6. The existing [batch contract](resource-index-batch-0.1.6.md), including
logical readiness and advisory directory-fsync semantics, still applies.

Root's 0.1.6 run rendered the title and then displayed a connection failure dialog.
Its sanitized resource errors identified ten more public bundles, each uniquely
matched to the original resource inventory with no overlap with the fixed 41.
The dialog does not establish SDK causality or server/network compatibility. The
51-entry profile is an observed set and does not prove full dependency closure.

The candidate plan SHA256 is
`63c85569c87e6ce7320ca27bd43a0a96d836c04914e3d2cb90d7cab2667ac519`.
The fresh 51-entry observation SHA256 is
`be84e4ee0b31ae64f770cd361823014f0be7927b0f56edfa882e958f29b631c3`.
The profile preserves the original 41 entries in order, with title at index zero,
and appends ten new entries. Total expected size is 25,886,362 bytes, within the
unchanged maximum batch of 64. Compile-time/runtime table validation, exact
lowercase-hex paths, unique key/version pairs and metadata bounds remain active.

Fresh UID-0 observations checked all 51 source files' UnityFS headers, expected
size/mtime and metadata stability across whole hashing. Every prior entry's
metadata and whole SHA, plus the previously baselined original title `__info`,
were unchanged. The observed source owner mix is 20 UID-0 and 31 original-app
UID files; it does not introduce an owner allowlist or permissions adjustment.
Whole SHA values are local Root observations, not comparisons with official
published digests, runtime clone-FD whole hashing or decoding proof.

The caller still makes one fixed prelaunch batch outside every VM lease, creates
only clone no-replace indexes and preserves existing clone objects. Mandatory
failure/cancel/missing/unknown/invalid/error/count mismatch prevents the resource
worker. CREATED/error0/header1/index1 remains logically ready when directory
fsync is unconfirmed, reported separately; preserved results imply no usability
or durability. Per-entry and aggregate records still precede Unity handoff.

The unchanged helper retains its actual-ABI 53-case host evidence; a data-only
table expansion does not require replaying unrelated helper fixtures. New
verification checks the 51-by-five profile fields, unchanged first 41, unchanged
caller/helper/Java/r3 inputs, ON/OFF ARM64 compilation, 16 KiB ELF alignment and
the emitted child audit. Root performs independent double builds, packaging and
actual device validation of all 51 outcomes, shared reads, UI and source
preservation. SDK, network permission/redirect, CRI, login/save integration and
managed game calls remain disabled.
