# Recovery and update policy

## Source publication versus runtime backup

This GitHub repository is a source monorepo. It does not contain your account, database cluster, private checkpoint, signing material, or a complete game/repair binary bundle.

The scripts in `recovery/android/` preserve the final repair logic as reference source. They expect a complete locally prepared suite with the matching APKs, helper binaries, manifests, and checksums. Do not run them from this checkout and assume that missing runtime assets will be supplied automatically.

## Invariants

- Never clear a client or manager by default.
- Never import an old save or change an account binding as a side effect of installing a helper.
- Default maintenance targets plugins only; full restoration is a separate explicit operation.
- Keep matching signing keys and checkpoint identities in private storage outside application data and outside Git.
- Preserve healthy newer databases instead of overwriting them with a historical checkpoint.
- Verify complete client split sets, signatures, package identities, artifact hashes, and post-install versions.
- Refuse older artifacts and unknown same-version binaries; do not force `pm install -d`.
- Do not disable response signatures, OAuth/HMAC checks, save barriers, baseline hashes, or resource integrity checks to hide a failure.

## Clock-related failures

A future-dated saved packet may be rejected even when the local game calendar has legitimately been advanced. Keep the game calendar and real save-creation clock distinct. Existing queued packet timestamps are immutable; recovery must not silently re-date them or discard unsaved progress.

The r3 helpers cover the actual new-packet caller boundaries and preserve server-side protection. Installation and test fixtures are not permission to replay a private account's rejected requests.

## Historical baseline identities

Reference hashes and the old manager recovery kit identity describe the tested local baseline. A new distribution must generate its own complete, consistent build identity and checkpoints. Do not mix newly compiled binaries with an unrelated historical identity or private key pair.

Keep your operational `latest` pointer, binary manifests, recovery mirror, and version/hash policy synchronized when publishing a local release. A new source commit does not automatically replace those private runtime artifacts.
