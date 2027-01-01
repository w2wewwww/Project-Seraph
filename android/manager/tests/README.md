# Native host lifecycle fixtures

`build-update-tests.ps1` builds a separate same-signer instrumentation APK.
`prepare-local` uses the production local APK builder. `stage-root-open` creates
a real unsealed Root install session, persists its identity and verifies that
the client installation marker survives an SDK transaction. It deliberately
leaves the session pending for a subsequent cancel or resume check.
`reject-cancel-installed` verifies that an already installed complete target
must be finalized. `resume` then exercises actual APK matching and stale open
session cleanup. Run each instrumentation invocation separately, with the game
normally exited and no local synchronization service running. These device
checks do not access official account data or start a backend.

`adapter-current` checks the actual complete installed split set against the
bundled adaptation's target entry hashes. Pass `expected=false` before applying
a same-game-version native fix and `expected=true` after synchronization. The
positive case also rejects an altered native target hash and an incomplete
split plan without modifying any installed APK.

`MasterSyncInstrumentation` runs synthetic master directory transactions in a
separate cache folder of the manager UID. It invokes the packaged decoder for
candidate verification and substitutes a recording service lifecycle. It checks
crashes after either directory rename, repeated rollback after a consumed backup,
ambiguous directories, external config changes and fresh/stale command receipts.
It does not start or stop real services, read official data or modify the database.
Actual CDN synchronization and live master health headers require separate device acceptance.

`native_host_test.py` exercises the functions in `ksu-host/host.sh` against
synthetic process, socket and private-record files in an explicit external work
folder. It never invokes ADB, Android services, real process signals or a live
PostgreSQL instance. A POSIX shell with standard applets is required; BusyBox's
`sh` works on Windows. The runner accepts its executable via `--shell`.

```text
python native_host_test.py --shell /path/to/busybox --work-root /external/build-cache/native-host-fixtures
```

The fixture replaces `/proc`, UID ownership operations, signals and nc inside a
copied test script. It shortens grace-period arguments and advances a synthetic
monotonic clock while running the production polling function, identity checks
and failure branches. Real Android nc EOF behavior and elapsed stop time require
separate device acceptance. The production HTTP input stays open for one second
and uses `nc -w 2 -W 2 -q 2`; these parameters must not be confused with the stub
HTTP status parsing checks.

Coverage includes idempotent start before broker copying, atomic executable
replacement, old/deleted APK paths, orphan and duplicate HTTP children, PID reuse,
UID and argument identity boundaries, cgroups, strict HTTP 200 checks, owned socket
inodes, stale status/logs, bounded stop escalation, PostgreSQL fast-stop timeout,
read-only stopped verification and the three-field response protocol.

The host records each service's PID, boot ID, start ticks, UID, original
executable and `/proc/PID/exe` device:inode in six-field root-private mode-0600
files under `processes/`. Stop uses these
records and exact package/config arguments, without requiring the current APK,
keys or app data to remain installed. PostgreSQL receives SIGINT for fast shutdown;
an unconfirmed database exit returns failure and preserves the record rather
than using SIGKILL. Only fully absent owned processes and listeners produce a
`stopped` result.

For manager upgrades, the transient root entry points are:

```text
host.sh MODULE STATE --stop-once
host.sh MODULE STATE --verify-stopped
```

They do not create a daemon or overwrite `host.pid`, `host.identity`,
`host.process` or the control response. `--verify-stopped` performs no writes.
The controller holds the stable root-private `control.lockfile` flock, serializes
against a live old host's START, submits STOP and waits for acknowledgement before
using one-shot cleanup. For a missing host, it first rejects any unrecorded live
host and removes the stale request while still holding the lock. Pending commands
make the helper return failure. The boot script takes the same flock through PID
and complete identity publication; the daemon closes inherited FD 9 before launch
and the daemon request loop does not take this lock. Exit 0 prints `0|stopped|services stopped`; exit 1
prints a safe `0|failed|...` response. Persistent startup still requires a boot
host in the root cgroup or `/system/uid_0`.
Android mksh marks an `exec 9>...` descriptor close-on-exec by default. External
flock must receive it through an explicit command redirection:
`flock -n 9 9>&9`. A plain `flock -n 9` can see `Bad file descriptor` even while
the parent shell's FD 9 is valid. The controller and bootstrap use the explicit
self-dup; the boot daemon still closes FD 9 before exec. The fixture's flock
function checks contention sequencing and daemon FD closure, but does not model
mksh's external-exec inheritance. Native mksh acceptance must compare the plain
call, `flock -n 9 9>&9`, and optionally `flock -n 3 3>&9` on a disposable lock.
Android can rename both APK installation parents to `==deleted==` names while
an old executable remains running. This erases the package name from `/proc/exe`.
The deletion branch requires that precise two-parent layout and the `(deleted)`
suffix, then verifies the original package/role path in argv[0], the actual role
basename, UID and exact confined arguments. Six-field records additionally bind
the unchanged device:inode before accepting this rename; inode changes fail
closed without adopting a replacement process. A normal old five-field record
is upgraded during discovery. A renamed five-field record requires unchanged
boot/start ticks/UID and argv[0] exactly equal to its stored original executable
before discovery may capture its inode. `record_state` and `--verify-stopped`
remain read-only and never perform this upgrade.
