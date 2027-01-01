# Seraph Android local manager

Manager `0.5.0` / versionCode 73 provides **从官服同步共存客户端** on the
**客户端与资源更新** page. It reads the installed official application's complete
APK set, rebuilds its manifest and resource table, finds SDK edits by actual DEX
declarations, adds the manager-signed Seraph launcher/native template, signs with
Android Keystore and installs the coexistence client through the Root installer.
The local path needs no HTTPS update source or per-release binary adapter.

The same operation synchronizes public official master data, automatically
starts the local server and waits for a fresh command receipt plus live HTTP
health/readiness. Completion reports the catalog revision and the JSON master
fingerprint actually loaded by Lilypad. **仅同步官服 master 并启动私服** updates
data without rebuilding an already matching client. Finish the official app's
resource update first; the manager checks observed catalog revisions against
the public CDN, which does not provide a global latest-release pointer.

Master publication retains a previous directory and recoverable journal. A
failed startup restores that master and its resource configuration, then checks
the restored server. It preserves the current database, accounts and saves.
Unsupported nonempty legacy tables retain verified decrypted binary files and
are reported separately from the JSON tables loaded by Lilypad. Results remain
on the update page and are also sent through the result notification channel.

Program IDs and fingerprints describe the actual IL2CPP and metadata payloads.
Unknown release names, positive version codes, supported metadata descriptors
and new Build IDs do not need a registry entry. The historical registry supplies
signing trust and default descriptions. Native initialization uses the loaded
ELF exports; managed hooks use actual method declarations and executable entry
pointers rather than saved RVAs or tokens. Changes to DEX, APK, metadata or
method ABI structure still require compatible conversion/runtime code.

Before the first synchronization, import the existing Seraph PKCS#12 identity
using **首次设置：导入现有客户端签名**. Its certificate must match the manager and
coexistence app. Keystore retains the private key. Exit the coexistence game
before synchronizing. The operation preserves its UID, data and SDK credential
scope, and reads only the official APKs and permitted resource files.

Signed client/resource imports and resource rollback remain available. Resource
selection provenance does not bind a catalog to a program release. A client
update retains the active resource selection and rollback pointer. APK bytes,
complete split graphs, signatures, catalog checksums, safe paths and installation
transactions remain verified. Android's own signature and install policies apply.

The SDK gateway accepts structurally valid actual fingerprints and migrates the
same private instance in either version direction. It preserves device keys,
account aliases, replay state, clock state and consumer/secret identity. A stale
client descriptor in the instance marker does not block a client update and does
not relabel the server's master data.

The generic template uses direct official CDN resources and leaves legacy scoped
Unity resource I/O off. Its old index/import ABI and exact content protections
remain relevant only when that optional feature is explicitly built and enabled.
Program/resource release labels do not control entry to the generic SDK/CDN path.

Build inputs and the detailed audit are recorded in
[the version decoupling report](../../_updates/20261212-android-version-decoupling/REPORT.md).
Protocol and update invariants are described in
[client-resource-updates.md](../docs/client-resource-updates.md).
Decoder and master transaction details are in
[master-sync.md](../server-kit/docs/master-sync.md).

The following r65 notes are historical acceptance context. Manager r65
(`0.2.27`, versionCode 60) packages server bundle r11 and controls the
phone-local PostgreSQL, Lilypad, admin/SDK gateway and read-only resource broker
through the KernelSU boot host. The coexistence client remains r37, game 6.13.0.
Official app data and the PC production instance are outside this deployment.

The manager's `:native_service` is a finite command controller. START and STOP
both explicitly start it with an action. Stopping the Android Service alone is
not a backend STOP. Commands run outside the UI thread and serialize across
Service instances. Reclaiming or upgrading the controller does not claim that
the independent root services have stopped. A new controller can stop services
started by an earlier manager APK.

The UI waits for the current command ID in the atomic schema-2 result file,
including controller PID and timestamps. Older commands and delayed health or
clock callbacks cannot overwrite a newer result. STOP queued behind START has
a deadline including the current startup budget. Missing, interrupted or failed
results are displayed as unconfirmed. The finite controller is not sticky;
normal backend operation is owned by the boot host.

Each worker identity has six fields: PID, boot ID, start ticks, UID, original
executable and executable device:inode. Confined instance arguments are checked
against the live process. Android may rename both installation parents to
`==deleted==` names when removing an older APK. That case requires the actual
`(deleted)` suffix, exact two-parent layout, original package/role argv[0],
matching basename and unchanged recorded inode. Legacy five-field records are
upgraded only after validating the original identity. START is idempotent only when every component
is actually ready; it avoids overwriting a running broker binary. STOP verifies
supervisor, both HTTP children, PostgreSQL and broker exit, and verifies listener
release before acknowledging success. PostgreSQL uses fast shutdown and is never
forcibly killed. Failure preserves remaining records and is reported to the UI.

KernelSU starts the host outside the app freezer. PostgreSQL keeps the manager
UID and its private database ownership; HTTP services use UID0 and the PostgreSQL
Unix socket. No firewall or Hans rules change. Default endpoints are
`http://127.0.0.1:18443` and `http://127.0.0.1:18767`. The UI health check uses
live HTTP; historical manager/supervisor JSON alone is not readiness evidence.

For the current phone save, start the local services and wait for live readiness,
then tap **复制管理令牌** and **打开手机存档后台**. Paste the copied token into the
browser login form. The save page is `http://127.0.0.1:18767/save/` by default;
it shares the server administration origin and login session. The copy action
reads this phone instance's `adminToken` from its private configuration. If no
token exists yet, start the local services to prepare that configuration.

The `/save/` page exposes the complete PC save editor for this phone instance:
overview and platform gems, backups, rank/main-story and other shortcuts,
items, currencies, characters, accessories, weapons, all-table JSON editing,
master-data search/add, full JSON download/load and local name dictionaries.
One account can be selected automatically; if several exist, enter the target
account ID. Every subsequent archive and backup operation remains bound to it.

Loading a JSON file or backup only replaces the editor's in-memory contents.
Apply raw table edits with **应用到此表**, then use **保存并覆盖存档** and confirm
to write the complete save. The server creates a backup before applying a save.
Writes carry the version originally read by the editor; a changed server save
returns HTTP 409 and requires a separate conflict decision. It never forces an
overwrite automatically. Shortcut writes also use version checks and refuse
to proceed while full-save edits are pending. After a successful write, sign
in to the game again to read the updated save.

Root requests and boot publication share a stable `control.lockfile` flock.
Android mksh requires `flock -n 9 9>&9` so the external flock receives FD9.
The synchronous stop helper also receives `9>&9` and retains the lock if its
parent exits; the boot daemon closes FD9 before starting its request loop.
The root shell/helpers hold it until their descriptors close; timeout remains
an unconfirmed result. The host request loop does not take this lock. STOP does
not replace the module or native-directory record. Its APK-pinned one-shot
helper also verifies the old host's shutdown. Missing-host fallback requires
the lock, rejects an unrecorded live host and clears a stale request before
stopping confined services. APK asset reads support both existing Windows
backslash entry names and standard slash paths.

Replacing `host.sh` does not change a shell's already loaded code. START checks
the running fingerprint and reports `reboot-required` when a new host must be
loaded; STOP remains available before that restart. Normal backend START/STOP
keeps the boot controller alive. Official CDN resources download directly; the
backend is local and has no Termux dependency.

Build and verify with the locked toolchain:

```powershell
& .\android\manager\build.ps1 -ToolchainRoot E:\seraph-build-cache\android-toolchain -OutputRoot E:\seraph-build-cache\android-version-decoupling\20261212\manager-r3 -VersionCode 70 -VersionName 0.4.0 -ServerBundle E:\seraph-build-cache\android-version-decoupling\20261212\backend-r3 -ClientTemplateRoot E:\seraph-build-cache\android-version-decoupling\20261212\client-template-r3
& .\android\manager\verify-build.ps1 -Apk E:\seraph-build-cache\android-version-decoupling\20261212\manager-r3\seraph-manager.apk
```

Native lifecycle details are in `../server-kit/docs/native-manager.md`. The r65
save editor's synthetic browser checks are recorded in
`E:/seraph-build-cache/android-deployment-tests/mobile-save-editor-20261210/synthetic-ui-verification.json`.
They use synthetic account/archive data and do not establish device installation
or live phone acceptance. The existing r64 source and device reports are kept
as historical records:

- `E:/seraph-build-cache/android-deployment-tests/manager-lifecycle-20261209/native-lifecycle-validation.md`
- `E:/seraph-build-cache/android-deployment-tests/manager-start-stop-20261209/manager-start-stop-report.md`

Earlier account migration, client entry and save timestamp fixes are recorded
in `E:/seraph-build-cache/android-deployment-tests/pc-account-to-native-20261209/runtime-verification-report.md`.

The r65 device acceptance passed actual token copy/paste and login, 235-table
read-only loading, export/backup equality, and a complete stop/start cycle.
The existing save, sessions and private configuration bytes were preserved.
Device and isolated-write evidence are recorded separately in
`E:/seraph-build-cache/android-deployment-tests/manager-save-editor-20261210/manager-save-editor-report.md`.
