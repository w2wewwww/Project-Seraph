# Validation and limitations

## Historical local baseline

The `2026.12.31-r3` source baseline was used in a local Android installation. Successful game entry after the clock/save fix was confirmed by the user.

Recorded historical checks included:

- Both helper VM lifetimes ready and the coexistence-only LSPosed scopes enabled.
- Actual local game request-origin observations.
- Five required clock/new-save hooks present in ShopFix.
- New synchronization calls corrected to the real-clock timestamp while the game calendar remained advanced by one day.
- Six isolated native fixture groups and Java parser checks: **1,286 checks** in total.
- Server-side future-save/write-barrier tests passing without relaxing their validation.
- Native eager-load/export checks, original signature preservation, and 16 KiB ELF/ZIP alignment.

No account IDs, saved progress, raw requests, or private diagnostic dumps are included here.

## What those checks do not prove

- Every battle/helper feature has been exercised.
- Purchases have been initiated or tested.
- All ROMs, Android versions, or root engines are supported.
- A fresh complete Windows build has passed.
- Every CI run for this new repository has passed.
- Newly built binaries match historical hashes or can update an existing installation without its signing key.

## Repository validation

Initial publication checks should verify source completeness, privacy exclusions, English README, licenses, Python checks, Go unit tests, and source consistency. CI status is the authoritative result for an individual run.

PostgreSQL integration tests must use disposable data. Synthetic/native fixtures are not equivalent to touching the real game. A build must not start services, modify a phone, or import an account as a side effect.
