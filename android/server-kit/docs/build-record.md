# Development build record

The independent bridge's Go tests cover authentication, upstream credential
validation, 19 route mappings with retained queries, session expiration and
concurrent use, read-only sanitized clock samples, readiness, request-size
limits, browser origin restrictions and refused upstream redirects.

Python tests cover private empty instance preparation, preservation of existing
directories, refusal of official app paths, preflight input validation, explicit
master-only copying, independent port metadata and removal of inherited
production environment overrides.

`build.ps1` records actual vet/test and artifact results in the external bundle's
`manifest.json`, with source fingerprints, SHA-256 and Android ELF alignment.
It preserves source and environment configuration and includes dependency
licenses. PostgreSQL integration, Termux lifecycle, phone execution and actual
gameplay must be recorded separately after they are observed. The earlier
service `-help` smoke check does not validate a newly built bundle automatically.

The first isolated PC instance was subsequently initialized with PostgreSQL
16.12 and the Windows bundle on 15432/18443/18767. Actual readiness, bridge
health and public client-clock checks passed; a +90-second test calendar change
left real time unchanged and was restored. The instance had zero player
accounts and no imported save. Its exact PID/runtime and acceptance files stay
inside the external test instance. These are PC service checks, and do not
establish Android login, save synchronization or phone-local deployment.

The offline preparation and backup additions cover signed-index checksum
consistency, epoch filenames on NTFS, safe cache resumption, dependencies and
archive boundaries. Termux checks distinguish the ordinary app domain from
ADB/run-as and verify owned PostgreSQL command/data/port/UID before shutdown.
Logical restore parsing refuses damaged, linked, duplicate and out-of-scope
members before initialization, and preserves state timestamps byte-for-byte.
These tests do not run the Android package installer or PostgreSQL restore.

The dev.3 offline-installer change fixes Windows checksum newline translation
and restricts the local Packages target to the supplied gzip/uncompressed
indices without changing signed InRelease bytes. All 35 Python checks were run
on Windows: 33 passed and two actual-awk corpus checks were skipped because no
host awk was installed. The identical parser has a 19-record Termux corpus;
device results must be recorded separately. Native service binaries are reused
from the verified dev.2 build because no Go service source changed in dev.3.
The main device test subsequently passed all 19 checksum records and completed
the pinned dependency installation with APT InRelease and a second gpgv check
under Termux UID 10573 / untrusted_app_27 on the inspected 4 KiB phone. This
installed dependencies only; phone PostgreSQL/game/admin services were not
started. The installation report remains in the external device-test cache.

The current source revision, including the explicit Android SDK gateway opt-in
and `-validate-only` preflight, was rebuilt without deployment as
`E:\seraph-build-cache\android-server-kit\android-arm64-0.1.0-dev.10-sdk-optin-20261205`.
Its manifest records Go 1.26.6, passed admin vet/tests, AArch64/16 KiB ELF
checks, and separate SHA-256 fingerprints for the Android Lilypad and admin
binaries. Phone execution, PostgreSQL integration and gameplay are deliberately
marked unrun until a connected device is available.

The subsequent independent SDK gateway prototype adds default-disabled Android
fresh initialization, empty-body RSA authorization, a persistent public-key/UUID
and nonce registry, HMAC replies, root config/ETag and restricted isolated-shim
forwarding. Windows Go tests and vet passed; Android ARM64 compilation succeeded.
The full Python suite now has 46 checks: 44 passed and the two PC awk runtime
checks were skipped (the phone's separate 19-record corpus already passed).
The new gateway build is separate from the frozen dev.3 bundle and includes no
private configurations or accounts. SDK/appID/decryption behavior and actual
Android signed-response acceptance remain runtime work, not build evidence.

Peer review found and fixed a cross-device migration-alias reservation race.
The registry now rejects competing pending aliases and checks the established
owner before an upstream completion side effect. A two-device regression test
proves that a rejected competing device never reaches upstream completion.
Fresh Go tests, vet and Android/Windows builds passed after this repair. The
standalone gateway's frozen external manifest records exact test counts,
artifact SHA-256 and 16 KiB Android ELF segment checks. This is replacement
material only: preparing it neither deployed a service nor created a real XUID.
