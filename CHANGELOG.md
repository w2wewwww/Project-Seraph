# Changelog

## Shop display and physical corner repair — 2027-01-03

- Fix OfflineHelper's entry to use physical decor-window raw coordinates instead of system-bar/cutout insets; actual game logs confirmed triple-tap opening.
- Preserve total purchase caps and carry ledger counts plus explicit Android SDK product labels through ShopFix scopes; correct the SDK remaining-allowance field without double subtraction.
- Invalidate stale pack scope after successful local-order handoff and request a fresh snapshot; preserve existing payment confirmations, signatures and origin/lifecycle checks.
- Support an optional, bounded offline original-JPY-price snapshot independent of quartz grants. No historical wallet, account, save or ledger data is rewritten.
- Update manager to `0.5.20/94`, OfflineHelper to `0.2.7/51` and ShopFix to `0.1.35/49`; retain original signing identity and 16 KiB alignment.
- Complete Java/native and shared-backend regressions, Bionic eager-load checks, and a user-authorized main-screen display check. No purchase was initiated by the agent.
- Update the local r5 recovery policy while keeping original game assets, catalog snapshots and private evidence out of this repository.

## OfflineHelper corner entry — 2027-01-02

- Replace the floating orb with a rapid three-tap gesture in the bottom-left safe visible corner, using ShopFix's 650 ms timing and 96 dp region.
- Keep ShopFix's top-left entry unchanged, preserve original touch dispatch, and avoid adding invisible touch-blocking views.
- Retain the existing OfflineHelper editor, drafts, panel dragging, settings, native lifecycle/origin checks, account state, and save-clock boundaries.
- Raise OfflineHelper to `0.2.6`, version code `50`, and add isolated gesture regression checks.

## Initial source publication — 2027-01-01

- Publish Project Seraph as a source-only Android/Windows monorepo with an English README and an MIT license for project-authored code.
- Reconcile the final production Lilypad/admin bridge, Android durable manager, native bootstrap, and helper source rather than uploading a private runtime backup.
- Import the `2026.12.31-r3` helper baseline: OfflineHelper `0.2.5/49` and ShopFix `0.1.34/48`.
- Preserve the real-clock new-save boundary, separate calendar adjustment, lifecycle/origin checks, and explicit recovery version/hash policy.
- Add portable build entry points, source validation, CI, contribution/security documentation, and dependency attribution.
- Make recovery checkpoint publication compile on Linux AMD64 as well as Android ARM64 using the maintained atomic no-replace system wrapper; keep existing-target refusal tests.
- Complete the container build source, exclude local secrets from its context, and bind the example host port to loopback.
- Exclude original game payloads, accounts, saves, private keys, raw logs/captures, generated binaries, and toolchain caches.

## Historical local repair baseline — 2026.12.31-r3

- Cover actual `Sync`/`sync` new-packet creation paths, not only an `addPushPackets` leaf that may be inlined.
- Prefetch an authenticated clock independently of slower schedule requests; retain VM and actual-origin gates at use time.
- Use the real clock for new save creation while preserving adjusted game calendar behavior and existing queued timestamps.
- Keep Bionic mathematical dependencies, eager relocation checks, original signing identity, and 16 KiB native alignment.

These are source-history notes. Detailed private diagnostics and account-specific repair artifacts are intentionally not published.
