# Source provenance

This publication consolidates the user's Project Seraph source archive and the final repaired local source trees into one repository. It is not an upload of the backup directory.

## Reconciled components

| Component | Source policy |
| --- | --- |
| Android base | Existing launcher, manager, native, packaging, resource bridge, helper, and service-management source. |
| Android manager | Final durable-recovery manager and update-core changes overlay the older base. |
| Android bootstrap | The actual production lifecycle/routing implementation overlays stale diagnostic candidates. |
| Android helpers | Final `2026.12.31-r3` native and Java source, including the separate real-clock new-save boundary. |
| Administration bridge | Complete final server-kit source, including migration/signature and master-sync changes. |
| Lilypad | Repaired production source overlays the archived upstream snapshot; original MIT license retained. |
| Windows | Authored C# tools, clientpatch integration, and PowerShell orchestration recovered from the source archive. |
| Recovery | Final reference scripts only; runtime/binary/private checkpoint inputs remain local. |

## Exclusions

Original game assets and binaries, extracted metadata, runtime state, private signing material, account exports, raw captures/logs, checkpoints, generated executables, and cached toolchains are deliberately excluded.

The root MIT license covers original project contributions. It does not replace original upstream or embedded dependency licenses. See `THIRD_PARTY_NOTICES.md`.

## Build identities

`project-version.json` records the source baseline and nonsecret reference versions. Historical artifact hashes are useful provenance, not a promise that a fresh build is byte-identical or uses the same private signing identity.

A new manager/runtime distribution must produce a consistent set of binary manifests, templates, signatures, and recovery identities. Do not reuse an unrelated local installation's private archive.

## Historical recipes

Some component scripts preserve earlier explicit Windows/Alpine build-cache conventions. The project-wide `tools/build_server.py` and `tools/build_android_plugins.py` are the portable entry points for this source publication. Historical recipes are not CI deployment instructions and must not be used to read a private backup automatically.
