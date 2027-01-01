# Isolated Windows runtime autostart

The current prepared Android test instance is managed by the current user's
logon task `SeraphAndroidIsolated-e5429433`. After Windows sign-in it starts a
hidden PowerShell supervisor outside the command session. The supervisor reuses
the existing PostgreSQL 16 cluster and starts only missing, verified game and
SDK gateway processes. It restores the two selected phone USB reverse mappings
when that phone is available. Ordinary use requires no service launch command.

The installed instance is
`E:\seraph-build-cache\android-server-kit\pc-test-instance`. Its normal ports are
PostgreSQL `127.0.0.1:15432`, game `127.0.0.1:18443`, and SDK/admin/clock
`127.0.0.1:18767`. The selected phone is `791d8258`. USB debugging must already be
authorized by the phone. A disconnected or unauthorized phone is reported
separately from server health; its absence does not shut down the services.
Offline reconnect attempts are limited to the selected device and at most once
per 30 seconds. The supervisor never restarts the whole adb server.

The task runs as the current user with limited privileges, starts on that user's
logon, has no execution time limit, and ignores overlapping task starts. A named
mutex also refuses a second supervisor. A fresh Windows reboot/sign-in was not
performed during acceptance; starting the exact registered task and independent
service recovery were tested in the active Windows session.

## Preserved configuration

The launcher verifies the installed supervisor and plan SHA-256 before running.
The plan pins the game/gateway/tool binaries and the existing RSA game, SDK and
PostgreSQL configuration. Services are identified by executable, complete native
argument vector, loopback listener, PID and recorded process creation time.
Windows slash variations in absolute paths are normalized. Extra or unrelated
process arguments are refused. Unknown listeners and unrelated USB mappings are
preserved.

The cluster must already exist with `PG_VERSION` 16. This supervisor has no
database initialization, account import or database replacement path. Registry
nonces and binding updates remain ordinary runtime state rather than a frozen
registry snapshot. Inherited production `LILYPAD_*` settings are removed only
from newly started isolated child services. The official Android package,
Steam client and PC production configuration are outside this deployment.

The game response RSA, SDK RSA/HMAC and client session checks remain enabled.
The shared-resource network boundary still permits only the two local ports.
No external resource destination is enabled by autostart.

## Management

From the repository root, use the following only for inspection or maintenance:

```powershell
$testInstance = 'E:\seraph-build-cache\android-server-kit\pc-test-instance'
.\android\server-kit\scripts\manage_pc_test_autostart.ps1 -Instance $testInstance -Action Status
.\android\server-kit\scripts\manage_pc_test_autostart.ps1 -Instance $testInstance -Action Disable
.\android\server-kit\scripts\manage_pc_test_autostart.ps1 -Instance $testInstance -Action Enable
```

`Status` verifies frozen installation hashes and the precise registered task,
then reports server readiness and USB state separately. `Start` requests the
same enabled task and safely reuses an active supervisor. `Disable` disables
future logon starts and requests a graceful supervisor exit; it does not stop
the running services. `Enable` removes the matching disabled marker by archiving
it and enables/starts the task again. Legacy `start_pc_test.ps1` and
`status_pc_test.ps1` delegate to this manager for an installed managed instance.
The legacy stop/verification scripts are for their original test lifecycle;
they do not replace this supervisor's management.

After an authorized source repair, update the frozen supervisor with:

```powershell
.\android\server-kit\scripts\manage_pc_test_autostart.ps1 -Instance $testInstance -Action Update
```

Update first verifies the current installation, task, protected configuration
and artifacts. It stages the new script and plan, retains fingerprint-checked
backups under `bin\autostart-backup-*`, then replaces the runtime/plan/launcher
hash chain and restarts that exact task. Existing bindings, registry, database
and private configuration are retained. An unchanged supervisor is a no-op.
Initial installation uses `install_pc_test_autostart.ps1` with explicit existing
instance, PostgreSQL tools, gateway/client builds, adb path and device serial.
Its `-Update` option supports the same supervisor-only managed update when those
runtime inputs are unchanged.

`run\autostart-installation.json` identifies the installed mechanism and hashes.
`run\autostart-supervisor.json` records the current supervisor identity;
`run\autostart-health.json` records fresh health and USB state. Service and
fixed-field supervisor logs live under `log\autostart`. Health is written
through a temporary file and rename. Public supervisor failures contain fixed
error identifiers, without raw configuration, HTTP headers or account data.

An optional `run\observer-override.json` can temporarily target a verified
diagnostic observer on 18444 during device capture. Normal operation uses 18443
directly. The accepted deployment has archived that override and does not need
the observer or any old command-session keepalive.

## Actual acceptance, 2026-12-04/05

Windows PowerShell 5.1 passed 21 isolated command/USB boundary fixtures, including
extra cluster options, neighbor paths, foreign mappings, wrong package UIDs and
connection loss between adb operations. Those fixtures did not call adb or
change a live service. Actual service and USB recovery were then measured:

| Check | Actual result |
| --- | --- |
| Game process exit | Automatically restored in 12.41 s; database and gateway identities preserved |
| SDK gateway process exit | Automatically restored in 8.39 s; database and game identities preserved |
| PostgreSQL transaction-safe fast stop | Existing cluster automatically restarted in 8.63 s; game and gateway identities preserved |
| Removed SDK USB mapping and restored direct game mapping | Automatically restored in 8.10 s, with no other mappings operated |
| Repeated scheduled-task start and independent second supervisor | Existing supervisor reused; no duplicate service listener |
| Registry preservation during each service recovery | Byte-for-byte unchanged |
| Legacy command-session keepalive | Verified old keepalive stopped after services were independently managed |

The first PostgreSQL test exposed a PowerShell 5.1 null-exit-code issue despite
successful stop/start. Retaining the process handle fixed it; a read-only
`pg_ctl status` and the later successful recovery test confirmed exit code 0.
Earlier health checks also rejected PostgreSQL's equivalent `/` path spelling.
These were supervisor checks, and no cluster was initialized or replaced.

Evidence is retained in the instance's `run\autostart-acceptance-*-20261204.json`,
`run\autostart-usb-acceptance-20261205.json`,
`run\autostart-legacy-cleanup.json` and the linked
[service acceptance](acceptance.md). Phone gameplay and resource-load acceptance
remain separate checks in the [device record](../../docs/device-acceptance.md).

The complete accepted snapshot, including 23 fingerprinted files, is retained
under `acceptance\windows-autostart-20261205` in the isolated instance. Its
[manifest](E:/seraph-build-cache/android-server-kit/pc-test-instance/acceptance/windows-autostart-20261205/manifest.json)
binds the frozen supervisor/plan/launcher, source scripts, recovery tests,
original APK integrity, masked game screen and actual device diagnostics.
The diagnostic observer was verified and stopped after switching to direct
18443; base services and phone forwarding remained healthy. This snapshot
contains neither a registry export nor private configuration values.
