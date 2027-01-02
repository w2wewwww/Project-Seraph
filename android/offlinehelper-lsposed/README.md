# Seraph OfflineHelper LSPosed

Current source version: **0.2.6 / version code 50**.

OfflineHelper is an independent Android helper module for the Seraph coexistence client. It preserves the established native lifecycle/origin checks, in-game editor, and game-owned configuration. The original game package and its writable data stay separate.

## Opening the panel

**Quickly tap the bottom-left corner of the game's visible content three times to open OfflineHelper.**

- The gesture uses the same three-tap / **650 ms** timing as ShopFix.
- OfflineHelper uses the **bottom-left** corner; ShopFix remains at the **top-left** corner.
- The hit region extends **96 dp** from the safe visible corner and follows rotation, cutouts, system bars, and freeform window resizing.
- There is **no floating orb or permanent launcher button**.
- Touches are observed through the Activity's `dispatchTouchEvent`; its original result is not replaced, and no invisible touch-blocking view is added.
- If the panel is already open, the gesture does not close or reset it. Use the panel's **Close** button. Drag its title to reposition the panel.

The existing dark, nonmodal in-game editor, its scaling/scrolling behavior, drafts, selected teams, and panel position are retained. Old floating-orb position preferences are harmlessly ignored rather than deleting the user's settings.

## Features

- Team-specific DP/HP and stat editing with signed team identifiers and pointer-width style IDs.
- SP modes, ordinary-dungeon helpers, and technical battle stat helpers.
- Natural-game-callback capture, draft editing, explicit application, and disable/restore controls.
- A process-local lifecycle/origin bridge shared with ShopFix.

Feature availability depends on the actual IL2CPP declarations, live lifecycle, verified local service, and user switches. Installing a hook or opening an editor does not prove that every gameplay effect has been tested.

## Scope and configuration

- Module package: `org.seraph.offlinehelper`.
- Supported target: the `com.heavenburnsred.seraph` main process only.
- Enable the module in the user's installed LSPosed distribution and restrict its scope to the coexistence client.
- Settings remain in the game's private `seraph_offlinehelper` preferences; UI state remains in `seraph_offlinehelper_ui`.
- A module update preserves the same package, signing identity, configuration protocol, feature switches, and existing progress.

New installations keep helpers disabled by default. Showing the panel does not turn on features or apply drafts automatically. Only explicit editor actions save/apply configuration.

## Native boundaries

The module does not ship another hook engine or seize raw Unity request hooks. It uses the existing client backend and validated lifecycle proxies. ShopFix can share that provider even when OfflineHelper's gameplay switches are disabled.

All IL2CPP reads/writes and restoration stay inside proven live callbacks. Java UI/touch handling only reads published status and edits ordinary configuration. The lower-left entry change does not alter native feature behavior, save timestamps, account bindings, or purchases.

## Build and tests

Use the source-only project builder described in [building](../../docs/BUILDING.md). SDK/NDK/API dependencies and signing material must be outside the repository.

The pure Java `CornerTapGestureTest` covers timing, incorrect corners, out-of-region resets, cancellation, window geometry changes, insets, and invalid coordinates. Configuration and editor workflow fixtures remain separate from Android UI/gameplay verification.

An already loaded game process must be ended normally and fully restarted to load an updated LSPosed module; returning to a title screen or recreating an Activity alone is not a fresh injection.

This module contains no original game binaries, resources, accounts, or saves. Preserve your local backups, use an isolated test environment, and follow the [responsible-use notice](../../README.md).
