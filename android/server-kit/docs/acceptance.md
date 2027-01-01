# Service acceptance

## Current Windows persistence checkpoint (2026-12-05)

The prepared instance `e5429433e44e468a85edf83d9cbd05e7` now runs under the
current-user logon task `SeraphAndroidIsolated-e5429433`. Its supervisor has
actually reused the existing PostgreSQL 16 cluster and the signed game/opt-in
SDK configuration. Game, SDK and transaction-safe PostgreSQL exits were each
automatically recovered; the other two services' identities and registry bytes
were preserved in each test. Measured recovery times were 12.41, 8.39 and 8.63
seconds. No initialization, account import or database replacement occurred.

The normal phone reverse targets are again direct game 18443 and SDK 18767.
Removing only the selected SDK reverse mapping and archiving the temporary
observer override was automatically repaired in 8.10 seconds. Repeated task
starts and an independent second supervisor produced no duplicate listener.
The verified old command-session keepalive is stopped. The registered task is
independent of the interactive command sessions; actual reboot/logon was not
performed during these checks.

The installed game and gateway remain fingerprinted at
`8740d42d3bb73cad1f77d5e0917b24de0251b451a46cfe7dcbb26456845391b0`
and `ecdfc10c55ec0e5e4622e6a9c1a71cb0a48d8d2d22cfd6d9ea55e7c1a008366d`.
The signed game/private SDK configuration was not rewritten, and the registry
is retained as mutable session/binding state. Windows PowerShell 5.1 passed 21
process-argument and USB boundary fixtures separately from live recovery tests.

[Autostart operation and evidence](windows-autostart.md) documents the precise
task, management commands, protected hash chain and acceptance files. Device
SDK authorization, keyword update and signed app-start were observed in the
[r19/r19c device record](../../docs/device-acceptance.md); actual gameplay,
save/pull and full phone-local lifecycle checks remain pending.

The final
[accepted snapshot](E:/seraph-build-cache/android-server-kit/pc-test-instance/acceptance/windows-autostart-20261205/manifest.json)
retains 23 hash-verified files on E:, including the frozen launch chain and live
recovery/device evidence. The actual diagnostic observer was then stopped with
verified ownership; direct game 18443 and SDK 18767 remained ready.

## Administration and clock contract

The backend reuses existing Lilypad admin APIs for pools, packs, events,
exchanges, gifts, save administration and subscriptions. Only explicit routes
are proxied. Browser sessions use separate random tokens and expire after eight
hours. Upstream credentials stay in the bridge, query parameters are retained,
cross-origin browser requests are refused, and upstream redirects are not
followed. `/api/health` checks upstream `/readyz`; process existence alone does
not establish readiness.

## Android clock contract

`GET /api/client/server-clock` is a loopback-only, read-only plain JSON API:

```json
{"ok":true,"schemaVersion":1,"mode":"adjusted","nowUnix":1700000090,"nowUnixMs":1700000090123,"realUnix":1700000000,"realUnixMs":1700000000123,"offsetSeconds":90,"revision":4}
```

Use `nowUnixMs` for the game calendar and `realUnixMs` for save-packet creation.
Refresh after login/pull and before creating new queued saves. Anchor samples to
Android monotonic time, account conservatively for sample age/network delay,
and freeze the result inside each newly created packet. Retrying or rebasing an
existing packet must not advance its original saved time. A clock error must
not silently fall back to adjusted time or an unsynchronized phone wall clock.
The bridge never makes save writes or changes existing session/barrier rules.
For USB connection tests, forward both game port 18443 and clock port 18767.

## Prepared instance

- `instance.json` identifies this test instance and its independent ports.
- `lilypad/config.android-test.yaml` contains new test credentials.
- `master/` contains only explicitly supplied decoded master JSON.
- `pgdata/`, `state/`, `backups/`, `private/` and logs stay inside the instance.
- Runtime launch removes inherited production `LILYPAD_*` overrides.
- Executable fingerprints are checked before launch. Process shutdown checks
  the recorded PID against the expected executable/configuration and UID.
- PostgreSQL keeps ordinary WAL, fsync and full-page protection. A small
  connection/buffer budget and Go soft memory limit are starting experiments,
  not evidence of a PSS ceiling.

## Minimum actual checks still required

1. Record successful empty-test-account login, pull and a real save from the
   Android coexistence client. Restart and verify a fresh process identity.
2. Check clock advance and rollback, queued-save retries and legitimate barriers
   against the unchanged server safeguards.
3. On the phone, disconnect USB/PC/network and verify login, battle, receipt of
   a reward and persisted saving through the local database.
4. Measure game, Go and all PostgreSQL processes using PSS in a loaded game and
   battle, alongside MemAvailable and memory pressure. Avoid summing shared RSS.
5. Lock the screen for 10–15 minutes, switch apps and reopen. Use only disposable
   test data to verify service interruption/restart, save/reward retries and
   database recovery. Verify schedule and clock changes reach the client.

The kit's synthetic tests and cross-build do not establish any of these actual
device/game checks. No original game resources or account databases are bundled.
