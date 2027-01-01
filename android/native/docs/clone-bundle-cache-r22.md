# Verified clone bundle reads, r22

The installed Android coexistence client uses pinned 6.13.0 catalog metadata
and selected files from its own cache. The game response RSA, SDK RSA/HMAC,
session protection, method/fingerprint and ARM64 ABI checks remain enabled.
The Windows autostart deployment is unchanged and retains its accepted snapshot.

The build is
`E:\seraph-build-cache\android-builds\bootstrap-0.1.11-redirect-rsa-20261205-r22`.
Native SHA-256 is
`22e2fe48f7ad335ebfa06b567ebfe4c172d27273069fe9a2f9baf8447131007c`.
The complete signed set was verified before updating only the clone's ARM64
split, with 16 KiB native ELF/APK alignment and the retained signer
`da8866de249c47be7d135516a6a33af42cca33f3dcf69829884bf76ceade669f`.
No data clear, migration retry or SDK-key regeneration was requested.

| Artifact | SHA-256 |
| --- | --- |
| ARM64 split | `f039d8c161405d1231b53c7978e68ff5f3a1a20cfa998715436b0af82e538b7c` |
| Retained base | `fc6cd1e85e3c6aad9b55d2e54fdc83aaa58ab01f79dfb8aa8b23bc1c20e02cc7` |
| Retained assetpack | `e24ef9c248f82b6297c418286b612514a8b75820093be9367327ef60483d4d25` |
| Compiled bundle profile | `e39ec201baa67eafce8e70d0e2d36dd690f84861da0f446fce3e782f2db3ee3b` |
| Pinned catalog binary | `b02300143e9d9d18bc2661e838edafdd30f646ee0b96f54c33ac3ba5231269d7` |
| Pinned catalog hash member | `ac1080594b6b7afe732f51edf30f2e4c26c34effd238e015b06082528948272c` |

## Resource selection and file checks

`prepare_clone_bundle_profile.py` reads only the host's pinned catalog graph
and historical resource-copy observations. It maps the catalog's bundle name
to the Unity cache key and verifies that the catalog version is the hash field.
The generated profile contains 13,532 unique versions and their observed byte
sizes and whole-file SHA-256. It does not prove that the current phone file
exists or has those bytes.

The runtime accepts only the fixed global HTTPS CDN, 6.13.0 Android path and
32 lowercase hex bundle version present in that compiled profile. It requires
the resource bootstrap, clone root, installed-input, index, worker and
cancellation gates. The canonical root must end in
`/Android/data/com.heavenburnsred.seraph/files` and belong to the current UID.
It opens each cache directory with `openat` and `O_NOFOLLOW`; each directory
must belong to that UID. The `__data` file must be a regular, single-link,
owned file of the observed size.

The first successful read hashes the entire file. Later reads reuse that
witness only while device, inode, owner/group, mode/link count, size, mtime and
ctime match. Changes trigger a fresh hash. Named-file/FD identity, cancellation
and close results are checked before returning a `file://` URL to the original
Unity provider. File rejection retains the original request and network boundary.
The helper performs no cache, index, original-app or account writes.

The fixed remote catalog metadata is redirected to `jar:file://` ZIP members
of the current installed clone APK after all six resource-input checks.
Literal installation-path `=` characters are preserved. Catalog text and
the remote filename are separate identities.

## Actual evidence and remaining work

The build directory retains source snapshots, profile inputs, fixture results,
signed-set verification and candidate manifest. The separate checkpoint is
[android-r22-resource-checkpoint-20261205](E:/seraph-build-cache/android-server-kit/pc-test-instance/acceptance/android-r22-resource-checkpoint-20261205/manifest.json).
The earlier [Windows autostart acceptance](../../server-kit/docs/windows-autostart.md)
and its 23-file snapshot remain intact.

The cold game process PID 11334 / ticks 9742015 rendered the title with 34
verified cache rewrites and no cache rejection or selected Provider exception.
Original SDK/moderation returns and actual RSA requests passed; the game Verify
observed two true responses and no false response. The bulk update later
reported failure at 6.9 / 2135.7 MB. The observed 512 distinct failed bundle
versions had no candidate in the historical copy profile. Both the native URL
table and the earlier fixed-event capture overflowed; neither establishes full
coverage of the requested update.

A later retry kept a complete separate map of 2,574 failed remote versions.
All are pinned catalog entries without an accepted copied candidate. Their
declared size is 2,239,459,583 bytes / 2135.715 MiB, matching the update prompt.
No selected local-file failure occurred in that capture. The fixed-event list
dropped 8,244 records; its independent version map remained complete.

Only the cache FD synthetic fixture used root to exercise hardlink/owner
boundaries; its 85 checks use its own temporary fixtures. The SDK/API/preinit
fixtures used shell UID 2000 and retain 800 checks and 14 cases. No SELinux
policy, real VM, network or game data was used by those synthetic fixtures.

A fixed public host download probe succeeded at the declared byte size, but
the independent CRC parser did not recognize the stripped version/flag
semantics. That is an unknown CRC result. It has not established runtime
loading and has not been written into the phone's cache. Missing resources,
the real title-to-game login request and save/pull remain required acceptance.
Do not replace `__info`, repeat the full cache copy, reopen external client
destinations or mark a download complete based on this checkpoint.
