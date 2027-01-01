# Seraph Android server kit

The save editor links to `/save-sync/` for explicitly paired PC/phone saves.
Compatible transfers preserve both initial copies and require a direction when
they differ. The local USB coordinator synchronizes later single-sided changes
only while both games are stopped; data and conflict checks run on both servers.

Independent local service and administration kit. Default test ports are game
18443, PostgreSQL 15432, and administration/client clock 18767. It does not use
the PC production configuration or import official accounts.

Build with Go 1.26.6 and explicit external output/cache paths:

```powershell
.\build.ps1 -GoPath <go.exe> -LilypadSource <lilypad-source> -OutputDir <build-output> -GoCache <go-build-cache> -GoModCache <go-module-cache>
```

The build verifies the independent Go bridge and produces Android ARM64 ELF
binaries with 16 KiB load alignment, fingerprints and dependency licenses.
The bundle includes `seraph-master-android-arm64` for the manager's public master
synchronization. See [master synchronization](docs/master-sync.md).
`-Target windows-amd64` produces a separate bundle for an isolated PC test.
Builds contain no master data, database, accounts or generated credentials.

To prepare an empty PC test directory without starting anything:

```text
python scripts/prepare_instance.py --root <new-test-directory> --asset-version 6.13.0 --master-source <complete-decoded-master-directory> --bundle <matching-build-output> --target windows-amd64
```

New PC-only acceptance instances can opt into signed game responses with
`--signing-mode rsa`. This requires a fingerprinted `windows-amd64` bundle
containing its matching `lilypad-keygen-windows-amd64.exe`; preparation creates
a fresh RSA-1024 key only inside that isolated instance. The private key stays
under `private/signing/`, and the matching public PEM is exported to
`client-config/game-server-public-key.pem` with its SHA-256 in `instance.json`.
Keep the client's signature verification enabled and pin that public key in the
separate test client build. Existing instances and the default `noop` mode are
not converted. This setup does not alter or use the PC production key/config.

Start and inspect that instance with the existing PostgreSQL 16 tools:

```powershell
.\scripts\start_pc_test.ps1 -Instance <pc-test-directory> -PostgresBin <postgresql-16-bin>
.\scripts\verify_pc_test.ps1 -Instance <pc-test-directory>
.\scripts\status_pc_test.ps1 -Instance <pc-test-directory>
.\scripts\stop_pc_test.ps1 -Instance <pc-test-directory>
```

The PC launcher creates a new cluster/database inside the instance and refuses
ports owned by other processes. Workers start in hidden windows. Its runtime
PID record is `run/pc-processes.json`; actual health/clock results are written
to `pc-service-acceptance.json`. Verification shifts only this test calendar
by 90 seconds and restores realtime. Stop the test client first, then use the
stop script; it verifies executable/configuration ownership before stopping
these Windows workers and uses PostgreSQL fast stop for the test cluster.

For phone-local testing, transfer the Android bundle and complete decoded server
master data separately. In an ordinary Termux session:

```sh
sh termux/init.sh --instance "$HOME/.local/share/seraph-android-test" --asset-version 6.13.0 --master-source /path/to/server-master
sh termux/start.sh --instance "$HOME/.local/share/seraph-android-test"
# From another Termux session:
sh termux/status.sh --instance "$HOME/.local/share/seraph-android-test"
sh termux/stop.sh --instance "$HOME/.local/share/seraph-android-test"
```

The Android SDK gateway remains disabled by default. After preparing its
instance-private configuration with `scripts/prepare_sdk_gateway.py`, pass
`--enable-android-sdk` only to `termux/start.sh` to opt that foreground start in.
See [SDK gateway](docs/sdk-gateway.md) for validation and stop-ownership details.

Use `--offline-repo <offline-materials-directory>` with `init.sh` to install the
pinned official dependency snapshot from local files. Termux APT verifies its
original InRelease signature with the installed official keyring. The offline
option never calls a network package source. See [offline preparation](docs/termux-offline.md).

`init.sh` creates only a new test cluster in Termux's private home. Existing paths
are refused; `--resume-initialization` can resume a completed initdb stage.
`start.sh` remains a foreground supervisor in the ordinary Termux app SELinux
domain. Keep the terminal available, configure Termux battery settings and use
`termux-wake-lock` for experiments. [Logical backup/recovery](docs/recovery.md)
creates a new restored instance with new credentials. Actual phone lifecycle,
database recovery and game checks remain acceptance work.

Open `http://127.0.0.1:18767/` on the host running this instance. Its newly
generated login token is in the instance's `private/admin-token`; the original
server token is not used. The existing scheduling/time UI is embedded in the
Go administration executable. See [acceptance](docs/acceptance.md) for health,
client clock and device validation boundaries.

Native manager r65 (`0.2.27`, versionCode 60), with server bundle r11, adds the
complete phone save editor at `http://127.0.0.1:18767/save/`. After starting the
local services, use **复制管理令牌** and **打开手机存档后台** in the manager, then
paste the copied token into the browser login form. This native-manager token
comes from the phone instance's private `adminToken` configuration and is shared
with its server administration page.

The save page includes the PC editor's overview/gems, backups, rank/story
shortcuts, items, currencies, characters, accessories, weapons, all-table JSON,
master-data search/add, full JSON download/load and local name dictionaries.
JSON-file and backup loading only change the editor; apply raw table drafts and
explicitly confirm **保存并覆盖存档** to write. The server creates a backup before
each save and checks the originally read revision. HTTP 409 means that the
server save changed during editing; the page requires a separate conflict
decision and never forces an overwrite automatically. See
[native manager](docs/native-manager.md) for account scoping, lifecycle and
separate source/device acceptance records.

r65 phone installation and a real stop/start cycle passed. The phone editor
loaded all 235 current save tables with the copied management token; its export
and automatic backup matched, and the existing player data and private
configuration were preserved. Full writes were verified in a disposable database.
The combined report is
`E:/seraph-build-cache/android-deployment-tests/manager-save-editor-20261210/manager-save-editor-report.md`.

Prepare a separate RSA identity and signed reply fixtures with the PC-only
[signature test tool](docs/signature-tests.md) before validating Android import
and signature checks. Its preview configuration remains private and inactive.

The optional [Android SDK gateway](docs/sdk-gateway.md) supplies fresh device
initialization, signed empty-body authorization, root client config/ETag and a
restricted bridge to the isolated platform shim. It requires both an explicit
enable flag and a separate clone-owned private configuration. Existing launchers
keep it disabled. Its SDK HMAC and device registry remain independent of game
wire RSA, administrator sessions and the original application account state.

The current signed Android PC-test instance now uses a
[Windows logon task and automatic supervisor](docs/windows-autostart.md). It
starts the existing isolated database, RSA game service and enabled SDK gateway
in the background and restores the selected phone's USB ports. This managed
startup retains the successful private configuration and bindings and has no
database initialization path. Use `manage_pc_test_autostart.ps1 -Action Status`
for inspection; ordinary use needs no manual launch. Legacy PC start/status
scripts delegate to that manager when an installed autostart record exists.
