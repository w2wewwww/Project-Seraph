# Explicit Android SDK gateway

The independent administration bridge can serve a separate Android SDK
namespace on its existing 18767 listener. The game wire origin remains 18443,
with its existing RSA signature chain. Ordinary launches leave the SDK handler
disabled. Neither configuration preparation nor compilation starts a service.
Manager `0.4.0` packages the SDK gateway with structurally valid actual client
fingerprints, without a release allowlist. The same private instance can move in
either version direction while retaining its device keys, aliases, replay state,
clock state and consumer/secret identity. A stale or absent marker descriptor does
not bind client startup to the server's master-resource version. The manager's KernelSU deployment
explicitly opts in; its process and database layout is described in
`native-manager.md`.

## Private configuration

Use an empty instance made by `prepare_instance.py`. Default SDK preparation
uses the historical default program description. Pass `--client-fingerprint`
with the six-field actual APK fingerprint JSON for an unregistered client, or
`--program-id` to select an existing description. An explicit fingerprint does not
query the release registry. Preparation writes that descriptor into `instance.json`
independently of the existing master-resource version.
Supply the final public SDK app/consumer ID explicitly; do not extract the
original SDK secret. Preparation generates a new 256-bit random local secret:

```text
python scripts/prepare_sdk_gateway.py --root <isolated-instance> --consumer-key <final-public-app-id> --enable-gateway
```

This exclusively creates `private/sdk-gateway.json` and `private/sdk-client.json`.
Existing files are preserved. The result prints paths and status only. Both
private documents bind the same instance ID, clone package and verified native
fingerprint. The local consumer secret is exactly 64 lowercase ASCII hex
characters. Its **64 UTF-8 bytes** are the HMAC key, without hex-decoding them or
appending an OAuth `&`. Preparation retains the legacy client `enabled:false`
field; explicit `sdkMode` and the native runtime/ABI/fingerprint checks govern
client activation. Never print either private document or a signed
request header in logs. Android/Linux private files are owner-only; Windows
directory privacy depends on the user's ACL, not Unix chmod bits.

The client JSON schema has `schemaVersion:1`, `kind:seraph-android-sdk-client`,
`enabled:false`, `instanceId`, `packageName:com.heavenburnsred.seraph`,
`clientFingerprint`, `serverUrl`, `consumerKey` and `consumerSecret`.
`clientFingerprint` contains `versionName`, `versionCode`, `metadataVersion`,
`il2cppBuildId`, `il2cppSha256` and `metadataSha256` for an exact assessed program.
The server file additionally has `lilypadOrigin`, `enableMigration`
and a root `config` object. Standalone preparation defaults migration to false;
r58's native manager sets it true during preparation of new and existing
configuration. Instance identity, local secret and registry are preserved.
When the program changes between the two assessed fingerprints, the gateway
retains its writer lock and atomically updates only the registry fingerprint.
Device public keys, account aliases, nonce history and clock state remain.
Unknown fingerprints, downgrades and changes to the instance, consumer or local
secret are rejected while preserving the existing registry file.
Scalars and typed `rate_bps/salt/value` rollout
objects are supported.

The SDK's internal identity constructor may decrypt the initializer strings.
Its manifest boolean `skip_decryption` switches that behavior for both app ID
and secret. The historical original/clone assessment had no such node and used
the default-false decoding branch. Current SDK-enabled r35 packaging explicitly
sets `skip_decryption:true`; the launcher requires that metadata before starting
Unity so the configured final consumer ID and secret reach the plaintext branch.
Final signer acceptance is recorded in the root task's separate device report.

## Explicit launch

The updated bridge requires two independent command-line choices:

```text
seraph-admin-windows-amd64.exe -config <instance>/lilypad/config.android-test.yaml -listen 127.0.0.1:18767 -enable-android-sdk -sdk-config <instance>/private/sdk-gateway.json
```

The Android ARM64 executable supports the native KernelSU path and the existing
Termux path. The main command validates the prepared marker, absence of
imported accounts, exact instance/config paths, package/fingerprint and matching
loopback game/admin ports. A config path by itself does not enable the handler.
Termux launcher defaults keep SDK mode disabled. Any bridge
replacement/start remains an explicit deployment action managed by the main task.

For the Termux foreground supervisor, first prepare the instance's private SDK
configuration with the final public consumer/app ID, then opt in only for that
start:

```sh
python scripts/prepare_sdk_gateway.py --root "$HOME/.local/share/seraph-android-test" --consumer-key <final-public-app-id> --enable-gateway
sh termux/start.sh --instance "$HOME/.local/share/seraph-android-test" --enable-android-sdk
```

Omitting `--enable-android-sdk` keeps the gateway off, even when a private SDK
configuration exists. The Termux supervisor asks the fingerprint-verified
Android admin binary to validate the configuration through the same Go loader
before starting PostgreSQL, Lilypad or the admin listener. Validation output is
discarded; only a fixed success flag is shown. The admin PID record stores the
mode bit so status and shutdown can verify the exact argument vector, including
the private config path. A changed PID mode or process command is refused. This
option does not establish Android SDK acceptance or game login.

## Implemented boundary

* POST `/v1.0/auth/initialize` and `/v1.0/migration/auth/initialize` validate fresh
  HMAC OAuth headers, SHA-1 request-body hashes and one X.509 RSA public-key token.
  The token emitted by the inspected SDK uses LF PEM frames and 63-character
  base64 wrapping. The parser also accepts conventional public-key line wrapping
  up to 76 columns. RSA keys are constrained to 1024–4096 bits and exponent 65537
  for this isolated legacy SDK profile. Initialization persists a stable UUID
  and public key, and creates no player or XUID. New installation identities
  frame consumer ID, device ID and public-key DER before hashing. A new key on
  the same physical device selects a separate unbound identity; it cannot
  replace an existing pinned key or inherit its account. Legacy raw-device
  records remain usable only with their exact existing public key.
* POST `/v1.0/auth/authorize` requires an empty body and a registered device or
  completed migration alias. It verifies RSA-SHA1 request context, empty-body
  hash and the independent RSA `xoauth_as_hash` over secret plus real timestamp.
* GET `/v1.0/client/app/config?platform=...` uses the SDK consumer HMAC branch and
  returns root `result/config`, its own ETag and empty 304 bodies. Scalar/rollout
  config is frozen at launch. Configuration reads grant no management session.
* Registered RSA requests can reach existing XUID, balance, history and
  product-list reads on the explicit isolated Lilypad origin. The payment and
  subscription purchase/commit routes are recognized so the Android SDK gets a
  signed failure callback, but they stop after request validation and nonce
  consumption. The gateway has no Google Play verifier, so it never forwards a
  client order to the Steam style local settlement path and never creates a
  successful order or reward. Alert settings and subscription status/history
  reads are forwarded with typed response checks; subscription history is a
  valid empty page when the local save has no notification log. A minimal
  verified requestor header reaches the legacy shim. SDK/browser/admin secrets,
  cookies and upstream response headers are stripped. Redirects,
  malformed/duplicate JSON and oversized bodies fail. Missing account binding
  remains the upstream NG response.
* Migration requires an additional `enableMigration` flag. Its standalone
  default is false; r58 enables it for the local Portal's credential-verified
  takeover flow. HMAC/RSA, pinned-key, AS-hash, nonce and clock checks remain
  unchanged. The
  inspected fresh SDK uses consumer HMAC while its auth storage is temporary.
  Code/password verification retains only the returned alias, token digest and
  a five-minute real-clock expiry; it grants no requestor or account access.
  Its HMAC completion must supply exactly `src_uuid`, `migration_token`,
  `device_id` and public-key `token`, with no destination UUID. The verified
  token must match before the installation key is pinned, and only a successful
  upstream completion promotes the alias. Subsequent account requests require
  RSA with that pinned key. Used tokens and packet nonces cannot be replayed.
* Existing RSA migration retains its device-scoped pending correlation.
  Android completion's `device_id` and public-key `token`, when present, must
  be supplied together and match the authenticated installation. They cannot
  replace its pinned key or transfer a pending alias to another installation.
  Existing RSA completions without these two fields remain supported. Consumer
  and device reservations cannot claim the same alias, and arbitrary
  `lilypad-<xuid>` strings are never trusted.

All accepted replies carry SDK `X-GREE-Authorization` HMAC for the client-facing
method/origin/raw path/query. This signature is distinct from the game's wire
RSA. The inspected SDK compares response context/header parameters; this method
does not independently compare the response body with `oauth_body_hash`. The
gateway emits the matching body hash, but does not claim wider SDK body-integrity
verification from that fact.

The request canonicalizer preserves the SDK's raw-query double escaping and
last-duplicate behavior. The HTTP boundary refuses duplicate fields and reserved
OAuth query names to avoid overriding header verification parameters. Auth uses
the real clock with a ±300-second window. Nonce digests persist across restarts;
aliases share one replay domain. The ledger retains an extra window for small
real-clock corrections and rejects larger clock rollback. Game time adjustment
does not enter these checks.

Registry state lives only in `state/sdk-gateway/registry.json`, bound to instance,
package, fingerprint, consumer ID and a local-secret digest. A platform file
lease allows one writer. Commits check the previously verified inode and flush
before same-directory replacement; failures disable later success on that
handle. Symlinks, foreign inodes and unknown transaction files are preserved and
rejected. Linux/Android fsync the containing directory; Windows flushes file
content and retains NTFS's platform-specific rename/power-loss guarantees.
The optional `consumerMigrations` records extend the existing schema without
changing device identities or nonce records. Older binaries refuse this field
while pending consumer records exist; recovery must preserve the newer state.

## Limited authentication diagnostics

Manager r58/server bundle r6 observes authentication failures with a finite
local vocabulary. The reasons distinguish OAuth header/parameter parsing,
required-field shape, version/consumer/body-hash checks, real-clock
format/window, signature encoding, algorithm policy, unknown requestor, invalid
pinned key, AS-hash encoding/verification and request-signature verification.
Examples are `auth-requestor-unknown`, `auth-as-hash-mismatch` and
`auth-rsa-signature-mismatch`. The algorithm field is limited to validated
`HMAC-SHA1` and `RSA-SHA1`; unknown errors retain the generic
`signature-or-identity-rejected` reason and no algorithm.

These diagnostics never include header contents, keys, consumer IDs, device
IDs, tokens or signature values. Authentication failures still return HTTP 401
and the original P17220 JSON, without a diagnostic in the response. RSA key
pinning, HMAC verification, AS-hash checks, nonce replay protection, clock
windows and registry isolation remain in force.

## Client authorization storage isolation

The inspected SDK uses the fixed `gl-payment_gamelib` SharedPreferences name.
On the device, r57 diagnosed `auth-requestor-unknown` while its gateway device
registry was empty and the coexistence client retained old SDK authorization
fields. Those fields selected authorize instead of fresh initialize.

r35 prepares a non-secret namespace before Unity/SDK initialization through
`nativeSdkAuthScope()`, only after the native SDK configuration is accepted.
SHA-256 receives the domain `seraph-android-sdk-auth-scope-v1`, followed by each
of instance ID, SDK origin and consumer ID with a 32-bit big-endian byte-length
prefix. This framing separates the fields. The local secret is neither part of
the hash nor read by Java; the returned scope is exactly 64 lowercase hex
characters.

The verified Activity call path maps only the exact SDK preference name to
`seraph_sdk_<scope>_gamelib`, preserving its requested mode. Other names pass
through unchanged, and existing authorization files are preserved. The same
instance/origin/consumer tuple reuses the same namespace; a changed tuple
selects its own namespace. Fresh storage permits the SDK's normal initialize
flow, after which the gateway registers its UUID and pinned RSA key. The
namespace grants no account access or migration authority.

## Evidence and remaining acceptance

Synthetic Go tests cover independent Python HMAC vectors, body/context/key
changes, separate AS-hash verification, malformed OAuth/JSON, stable UUID and
replay across restart, root config/304, credential isolation, NG preservation,
unsupported purchase/admin routes, migration correlation, registry inode/key
replacement, writer leases and configuration gates. Python tests cover private
configuration generation, defaults and exclusive creation. Diagnostic tests
also verify unchanged HTTP failures, untouched registry state and absence of
input values in observer events. The r35 scope/mapping fixtures cover an
independent SHA-256 vector, field framing, input bounds and preservation of
unrelated preference names. The compiled Android bridge retains 16 KiB ELF load
alignment.

Device observation confirmed r35's HMAC initialize and subsequent RSA request
authentication. `/auth/x_uid` returned the upstream NG because no player was
bound to the installation. The root task is completing new isolated Portal
registration and game takeover with its valid local credentials. Player
binding, game login, second authorization and game-wire handshake remain
separate device acceptance work; this document does not establish their success.
The root task generates the runtime acceptance report.
The root task will write its report to
`E:/seraph-build-cache/android-deployment-tests/sdk-auth-17220-r57-20261209/verification-report.md`.
The native manager and client builds remain outside source under
`E:/seraph-build-cache/android-builds/seraph-manager-native-r58-0.2.20/signed/seraph-manager.apk` and
`E:/seraph-build-cache/android-builds/bootstrap-0.1.11-online-cdn-20261209-r35/signed-set/signed`.
The r6 server bundle is under
`E:/seraph-build-cache/android-server-kit/android-arm64-native-supervisor-r6-20261209`.
PC isolated-bridge deployment is managed separately by the main task.
