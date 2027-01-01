# Android setup

## Supported baseline and prerequisites

The reconciled source was exercised locally on Android 16/ARM64 with KernelSU and LSPosed. Other devices and ROMs require their own validation. The original game and the Seraph coexistence client must remain separate packages with independent writable state.

The coexistence target is `com.heavenburnsred.seraph`; the original application is `com.heavenburnsred`. Helper modules are `org.seraph.offlinehelper` and `org.seraph.shopfix`, and the manager is `org.seraph.manager`.

## Local setup sequence

1. Back up your own application data and private signing material securely.
2. Build local server/admin components and provide your authorized master/resource inputs.
3. Prepare a compatible Android runtime and PostgreSQL instance in an explicitly configured private location.
4. Build a complete signed coexistence client/template using your own original APK inputs. Preserve all required splits and the correct signing identity for updates.
5. Start the local services and verify readiness and authenticated administration independently.
6. Install the helper modules with their scope restricted to the coexistence client and restart the game normally when necessary.
7. Configure the loopback origin and current local administration credential inside your own installation.

Do not automatically copy the original account's databases or clear a client to repair a version mismatch. A clean lifecycle, a successful native load, and a real local request are different checks.

## Clock behavior

The game calendar may be adjusted by the local administration service. New save packets still use real time. ShopFix prefetches authenticated clock samples independently of schedule polling and applies them only inside validated live game callbacks.

Do not fix a save-epoch error by disabling server validation, changing a queued packet's timestamp, forcing a downgrade, or restoring an older account snapshot.

## Maintenance

The reference scripts under `recovery/android/` require a locally prepared matching artifact suite. They are not directly installable from this source-only checkout. Keep private checkpoints outside the Git repository; never publish the repair vault or a working server directory.

No script in the CI workflow installs or restarts the game. Device validation must be deliberate and should preserve existing progress.
