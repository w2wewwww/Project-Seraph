# Native manager path

Manager r67 (`0.2.29`, versionCode 62) packages the unified server-kit r13. The independent
`org.seraph.manager:native_service` sends finite START/STOP commands through the
APK-pinned KernelSU helper to the boot host. Android controller destruction or
APK replacement is not an acknowledged backend shutdown.

Both Windows and Android backend binaries now come from the canonical shared
Lilypad source and record the same source fingerprint. Android retains its SDK
gateway, native supervisor and independent instance. Bundle packaging rejects
historical source copies, stale shared fingerprints and modified artifacts.
The manager embeds `backend-build.json` and dependency licenses, and derives
its asset refresh marker from the package version and actual build inputs.
Existing instance master data, configuration and database are preserved on upgrade.

KernelSU starts `/data/adb/modules/seraph_native_host/service.sh` during boot.
The host accepts unified cgroup `/` or `/system/uid_0`, outside the app freezer.
The manager must not create a long-lived host in its own app cgroup.

| Component | Runtime UID | Executable location |
| --- | --- | --- |
| Manager UI/controller | Manager app UID | Installed APK |
| Boot host/resource broker | 0 | Module/root-private broker runtime |
| PostgreSQL | Manager app UID | Installed APK native directory |
| Supervisor/Lilypad/admin SDK | 0 | Installed APK native directory |

ColorOS Hans can filter app-UID TCP independently of cgroup freezing. Go HTTP
services therefore use UID0 and connect to manager-owned PostgreSQL through its
private Unix socket. Existing database ownership, SDK credentials, instance
identity, signing key and registry remain in the manager-private directory.
No firewall/Hans configuration changes.

```text
FILES=/data/user/0/org.seraph.manager/files
SERVER=$FILES/seraph-server
STATE=/data/adb/seraph/native-host
EXEC=<current ApplicationInfo.nativeLibraryDir>
CONFIG=$SERVER/instance/lilypad/config.android-test.yaml
```

The controller validates current APK executable files/hashes and publishes
root-owned mode-0600 `native-bin-dir` only on START. STOP uses captured process
identities and confined instance arguments, including original executable paths
from an older APK or `/proc` paths marked `(deleted)`. It does not require the
old APK files to remain installed. PostgreSQL keeps `$SERVER/pg/data` and uses
`$SERVER/run/.s.PGSQL.15432`; no physical data directory is copied or recreated.

## Commands and identity

Requests are `numericRequestId|start`, `|stop` or `|status`; responses are
`numericRequestId|ready/stopped/failed|safeMessage`. The Java controller serializes
root requests with a stable `control.lockfile` flock. Boot publication takes the
same lock and closes inherited FD9 in the daemon before releasing it. The host
request loop does not take the lock, avoiding a command/response deadlock.
Android mksh marks the opened FD9 close-on-exec, so both controller and bootstrap
use `flock -n 9 9>&9`. The synchronous stop helper also receives explicit `9>&9`
and retains that same open file description if its parent exits.

The root host records its PID, script SHA-256, boot ID, start ticks, UID and
executable. Each worker ledger has six fields: PID, boot ID, start ticks, UID,
original executable and executable device:inode. Confined arguments are checked
against the live process. UID, cgroup, arguments, listener ownership and live identity are
checked before adopting or signaling processes; PID reuse or ambiguous identity
fails without signaling an unrelated process. Lost PID markers cannot create a
second boot host.

Android can rename both APK installation parents to `==deleted==` names while
an executable remains running, removing the package name from `/proc/PID/exe`.
The deletion branch requires the precise two-parent layout, actual `(deleted)`
suffix, original package/role argv[0] and matching basename. A six-field record
also requires unchanged device:inode before accepting a directory rename.
An inode mismatch remains unsafe and cannot be overwritten by adoption. Normal
legacy five-field identities upgrade during discovery; renamed legacy records
additionally require unchanged boot/start/UID and argv[0] exactly matching the
stored executable. `--verify-stopped` neither upgrades nor writes records.

START first checks actual workers, database listener and HTTP readiness. A fully
healthy repeated START reuses existing processes. Partial startup is cleaned
only after STOP proof, then started again. Broker replacement uses atomic rename
and is skipped for a verified healthy existing broker. Historical JSON and log
text cannot satisfy readiness. The supervisor writes ready only after game and
admin HTTP health return a complete 200 response.

STOP concurrently signals supervisor and both HTTP children and waits for exit,
then gives PostgreSQL SIGINT fast shutdown, then stops broker. Host deadlines
use monotonic `/proc/uptime`: HTTP 8 seconds plus 2 seconds kill confirmation,
PostgreSQL 15 seconds without KILL, broker 3 seconds plus 2 seconds confirmation.
Remaining identities are preserved on failure. The supervisor uses a single
Wait per child and parallel 5-second TERM / 2-second KILL confirmation; final
status-file write errors propagate. STOP is acknowledged only after no confined
workers or listeners remain.

APK-pinned `--stop-once` and read-only `--verify-stopped` do not create a daemon
or replace host PID/identity/response. After a recognized older host acknowledges
STOP, the controller invokes the new helper for cleanup and proof. Missing-host
fallback holds the lock, rejects unrecorded live hosts and removes stale pending
requests before one-shot stop. A pending request otherwise blocks that proof.

An atomically replaced host file does not update the shell's loaded code. START
compares the running fingerprint to the APK script and returns reboot-required
when they differ. STOP can still stop the old generation. Normal START/STOP
keeps the boot host alive; replacing the host itself needs a verified reload
outside the app cgroup or a device reboot.

## Phone save editor

After local services report live readiness, **复制管理令牌** copies the current
phone instance's private `adminToken`, and **打开手机存档后台** opens the configured
administration origin at `/save/` (default `http://127.0.0.1:18767/save/`). Paste
the token into the browser login form. The editor uses the same origin and
authenticated session as the server administration page. It operates on the
current isolated phone database and does not select the PC production instance.

The embedded editor provides the complete PC editor views: overview/platform
gems, backups, rank/main-story and other shortcuts, items, currencies,
characters, accessories, weapons, all-table raw JSON editing, master-data
search/add, full JSON export/load and local name dictionaries. An omitted
account ID is accepted only when exactly one account exists. Multiple accounts
require an explicit target; archive, shortcut and backup requests stay scoped
to that selected account. A local archive or backup with a different account
ID is rejected.

JSON-file and backup loading only populate the editor. Raw JSON drafts must
first be applied to their table with **应用到此表**. Writing requires
**保存并覆盖存档** and explicit confirmation; the server backs up the current
save before changing it. The full archive import carries the original
`editorRevision`, checked in the player transaction. A stale version returns
HTTP 409. The page offers a fresh read or a separately confirmed override and
never sends a forced overwrite automatically. Shortcut changes also carry a
revision and require confirmation; pending archive/raw edits must be resolved
before using them. A successful write invalidates the online game session,
so the game must sign in again to load the changed save.

## UI and acceptance

The manager writes atomic schema-2 `manager-status.json` with current command
ID, action, controller PID and timestamps. Static execution/publication locks
and generation checks prevent destroyed Service instances from publishing or
launching later work; the UI also rejects stale health/clock callbacks. Every
explicit STOP is dispatched even with no previous live controller. Root failure,
interruption or timeout is shown as unconfirmed, never as stopped.

Live acceptance records package/version, process identities, endpoint status,
actual UI command results and unchanged private database snapshots across
upgrade and stop/start. Standard HTTP clients are used for health. A raw netcat
probe must keep its input alive until the response: premature EOF can cancel
`readyz`'s request-context database ping and produce a false 503.

- r65 synthetic save-editor browser checks: `E:/seraph-build-cache/android-deployment-tests/mobile-save-editor-20261210/synthetic-ui-verification.json`
- r65 installation, live read-only save editor and isolated-write report: `E:/seraph-build-cache/android-deployment-tests/manager-save-editor-20261210/manager-save-editor-report.md`
- Historical r64 source checks: `E:/seraph-build-cache/android-deployment-tests/manager-lifecycle-20261209/native-lifecycle-validation.md`
- Historical r64 device report: `E:/seraph-build-cache/android-deployment-tests/manager-start-stop-20261209/manager-start-stop-report.md`
- Earlier account/save acceptance: `E:/seraph-build-cache/android-deployment-tests/pc-account-to-native-20261209/runtime-verification-report.md`

The r65 browser checks use only synthetic data and intercepted HTTP fixtures.
They do not record APK installation or live phone save writes; those need
separate device acceptance evidence.

r65 device acceptance passed token copy/paste and login, all 235 current save
tables, available editor views, automatic backup/export byte equality, and an
actual stop/start cycle. Exported tables, opaque tokens and gems matched the
phone database in a read-only transaction. Save content/metadata, persistent
storage rows, sessions, triggers and five configuration/key files were unchanged.
Full import and conflict/rollback paths were tested against a disposable database;
the real phone account was not used for test writes.

Official `com.heavenburnsred` data, original resources/account/save state and PC
production services remain separate. Official CDN downloads still require
network access; local backend acceptance does not establish fully offline assets.
