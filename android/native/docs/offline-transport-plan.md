# Android offline transport integration

This is the implementation plan for the verified Android 6.13.0 / 4696 client.
It is separate from the currently built diagnostic library. The optional
diagnostic init/shutdown observer is the startup gate; the transport hooks,
network permissions, platform adapters and calendar changes below remain disabled.

## Input and target evidence

The audited inputs have metadata v31, 191 images and 36,790 type definitions.
The IL2CPP GNU Build ID is `4618a298c531e54fcff819fbf369619749e3b3c5`;
metadata SHA-256 is
`f7e4d9b58112d6d37db9cde11535ca0f6478d11d4ee5e95af94b3a5e0658804c`.
The declaration-only reader is [inspect_metadata.py](../tools/inspect_metadata.py).
Its selected results match the existing 16 target records and five full class
records. These are static declarations, not verified callable native entries.

| Role | Exact Android declaration | Static findings |
| --- | --- | --- |
| Request funnel | `HTTPCommGenerated / HTTPComm.UWRServerRequest.PrepareHeaders(1)` | Instance, nongeneric, flags `0x81`, token `0x600000e`; input and return metadata type 12193 need runtime type naming. |
| API config | `UWRServerRequest.BaseUri`, `BaseRequestHeaders`, `BaseUriForRouting`, `m_uri`, `m_unityWebRequest` | Field types, static flags and storage access must come from runtime APIs. |
| URL guard | `UnityEngine.UnityWebRequestModule / UnityEngine.Networking.UnityWebRequest.InternalSetUrl(1)`, `SendWebRequest(0)`, `GetUrl(0)` | Nongeneric; setter has a string parameter, getter returns string. |
| Response verifier | `HTTPComm / HTTPComm.SignatureProvider.Verify(2)` | Instance, nongeneric, bool return, flags `0x1e6`; headers and byte-array names require runtime confirmation. |
| Concrete game key | `Assembly-CSharp / Lily.SignatureProvider.ServerPublicKey(0)` | Instance, nongeneric, string return, flags `0xc4`, token `0x600845a`. |
| Abstract game key | `HTTPComm / HTTPComm.SignatureProvider.ServerPublicKey(0)` | Abstract `0x5c4`; never use this as a fallback hook target. |
| Android platform init | `WFS.Gamelib.Payment / GreeGameLib.PaymentImplAndroid.initialize(3)` | Instance virtual method, bool return, flags `0xc6`, token `0x60002a4`; two strings and config metadata type 12193. |
| Android platform config | `PaymentImplAndroid.setConfig(2)`, `getConfig(1)`, `isInitialized(0)` | Instance virtual methods; string/string→void, string→string, and →bool. |
| Platform facade | `GreeGameLib.Payment.initialize/getConfig/setConfig/isInitialized` | Static, flags `0x96`; do not use the instance ABI for this facade. |
| New save packet | `DeltaComm / DeltaComm.DeltaCommController.addPushPackets(6)` | Instance; third parameter is Int64. Other value/reference parameter ABIs still need runtime typing. |

`UWRServerRequest.Get`, `Post` and `Proceed` are generic definitions. The private
Android helper `PaymentImplAndroid.callInstanceMethod(3)` is also generic; its
arguments include a default return value, method name and argument array. These
are unsuitable for a generic-definition detour. `callInstanceVoidMethod(2)` is
nongeneric but covers many unrelated platform actions and is not the first
integration point.

## Isolation and activation order

Use only `com.heavenburnsred.seraph`, its real main process and its own internal
data. Preserve the current package, directory-owner, loaded-library Build ID,
observed init-completion/read-lease and declaration-owner checks. Do not load account state,
DeltaComm data, OAuth tokens or writable caches from the official app.

The first connection profile uses the isolated PC service through USB reverse:
game API/platform at `http://127.0.0.1:18443`, helper clock at
`http://127.0.0.1:18767`. PostgreSQL port 15432 is not exposed to the client.
Later phone-local service profiles still use explicit numeric loopback origins.
Origins, signing mode and key fingerprint form one immutable startup profile;
configuration changes take effect on a new process rather than halfway through
an in-flight save or response.

Retain the diagnostic APK's removal of INTERNET until the connection build is
ready. The 0.1.9 SDK-only test APK has INTERNET for its explicit local SDK
profile while `redirectEnabled` remains false; the actual clone launch recorded
no SDK initializer entry and no game request. Treat that as preparation, not
network acceptance. Any network-enabled build also needs an allow-only-loopback
policy for its own UID before starting Unity: IL2CPP completion observation
occurs after the game begins initialization, so late hooks alone cannot exclude
early requests.

The 2026-12-01 live check found the `SERAPH_UID_10572` chain attached in both
families: IPv4 allows only loopback TCP 18443/18767 and rejects the rest; IPv6
rejects all. There were no foreign references. The new SDK-only update ran six
actual socket probes under the coexistence UID before Unity: both allowed TCP
connections succeeded, local listeners on another IPv4 TCP port and IPv6 TCP
were unreachable, and local IPv4/IPv6 UDP listeners received no datagrams.
[Acceptance record](../docs/network-boundary-acceptance-2026-12-01.json)
captures the installed package identity and results. This proves the tested
socket boundary for this build/profile; it does not verify arbitrary code paths
or remote application-layer behavior.

Android network security XML should permit cleartext only for the configured
loopback domain; that XML is not a destination firewall. The UID policy must
cover Java SDK/WebView and redirects as well as UnityWebRequest.

The SDK-only test build is not gameplay network acceptance. Keep the game API
redirect disabled until socket policy, target ABIs, and the signed-response
path all pass their separate gates.

Activation is a recorded sequence: profile accepted → network boundary verified
→ runtime targets/ABIs verified → hooks installed → platform init observed →
local API response accepted → independent login and save observed. A failed or
missing stage keeps later stages disabled. Record each outcome separately.

## API and session implementation

The useful Windows behavior is documented in
[api_redirect.rs](../../../upstream/clientpatch-src/src/modules/lilypad/api_redirect.rs):
set `BaseUri`, remove routing overrides, reassert configuration at
`PrepareHeaders`, rewrite an already-created URI, and enforce the destination
again when sending. Android needs its own ARM64 backend and verified native
entry discovery; it cannot reuse retour detours, Windows RVAs or a MethodInfo
layout inferred solely from the PC implementation.

For Android, query complete runtime types/flags before writing fields. Bind
`il2cpp_field_static_set_value`, `il2cpp_field_set_value` and managed invocation
APIs from the same pinned module. Use their reference-write paths rather than
storing a pointer into an offset as the PC implementation does. Resolve
`System.Uri` constructors by the exact string parameter type, allocate/root
constructor arguments before an unconstructed object, inspect invocation
exceptions, and retain strong handles for objects across allocations. Reject a
changed field type or method signature instead of trying a parent method or
count-only overload.

Only exact audited API origins are eligible for redirect:
`api.heaven-burns-red.wfs.games`, `api-ap.heaven-burns-red.wfs.games`, and
`api-kr.heaven-burns-red.wfs.games`. Parse authority boundaries, reject userinfo,
lookalike hosts and unexpected ports, and retain the original encoded path/query.
An already-local request must match the immutable destination authority. Block
unexpected remote requests; resource/CDN URLs are not game API routes. Avoid
logging full URLs or queries.

Generate `x-lilypad-session` once per actual clone process with a cryptographic
RNG, and hold it in memory. Never persist it across launches, derive it from an
official account, change it per request, or log the value. Inject it after the
original `PrepareHeaders` returns its dictionary using the exact instantiated
dictionary indexer or `UnityWebRequest.SetRequestHeader`, with overwrite
semantics. Apply it only to the local game API. Preserve `x-player-id`, `x-msgid`,
body `hdr`, baselines and queued operation identity. The isolated server already
checks session generation/barriers inside the request transaction; Android must
not bypass those guards. A persistent installation/report ID, if enabled, is a
different clone-owned value and never substitutes for the process session.

The server-side guard is already present in the isolated Lilypad source:
`requestMiddleware` calls `CheckSession`, then encloses the handler and its
mutations in `RunRequest` with the returned generation. Retryable push requests
without an explicit idempotency key are keyed by the canonical payload with
`hdr` removed, so a transport retry keeps the queued packet identity even if
`x-msgid` changes. Android must preserve those request fields and must not
manufacture a new packet or session token for a retry. See
[request.go](../../../upstream/lilypad-lilypad-v0.2.0/internal/httpapi/request.go)
and [PostgreSQL sessions.go](../../../upstream/lilypad-lilypad-v0.2.0/internal/store/postgres/sessions.go).

## Response signatures and framing

[codec.go](../../../upstream/lilypad-lilypad-v0.2.0/internal/codec/codec.go) and
[cipher.go](../../../upstream/lilypad-lilypad-v0.2.0/internal/codec/cipher.go)
implement compact JSON → gzip → chained-XOR LCG. Game responses are
`application/octet-stream`; the signer covers those final wire bytes.
[sign.go](../../../upstream/lilypad-lilypad-v0.2.0/internal/sign/sign.go) emits
base64 RSA PKCS#1 v1.5/SHA-1 in `x-signature`. Platform `/v1.0/*` and helper clock
responses are plain JSON and use separate transport paths.

Prefer an isolated RSA test profile: create/store its private key only in the
isolated server instance, carry only the pinned public key to the clone, and
replace the concrete `Lily.ServerPublicKey()` after the offline gates pass.
The server-kit now supports `prepare_instance.py --signing-mode rsa` for a new
Windows test instance: its fingerprinted bundle supplies the key generator,
the private key stays under that instance's `private/signing/`, and the public
PEM plus SHA-256 are exported under `client-config/`. Existing instances stay
unchanged, and the current prepared test service still uses `noop` until a new
RSA instance is explicitly created and accepted.
Keep `HTTPComm.SignatureProvider.Verify` active. The Windows
[keyconv.rs](../../../upstream/clientpatch-src/src/modules/lilypad/keyconv.rs)
uses base64 PKCS#1 public DER rather than PEM or PKIX wrappers; confirm this with
Android `CreateParameters` and a positive/negative verification sample before
declaring it compatible. A tampered body or another key must fail verification.

The current isolated service is configured `noop`, which is not sufficient
evidence of an Android signature path. Do not silently use the PC global
`Verify=true` detour. Static metadata also contains `BaseUriWithoutVerify`,
`RoutingWithoutVerify` and `m_noVerify`; if a temporary noop connection is needed,
first verify their control flow and apply it only to a confirmed local request.
Their field names alone do not prove when or whether verification is skipped.
A signing-mode mismatch is an explicit connection failure.

## Android platform compatibility

Start with the nongeneric Android `initialize` and `setConfig` entry points. The
config argument is a managed object, not Windows native UTF-16 JSON. Preserve
application ID/secret arguments without logging or copying them. Resolve the
config object's exact runtime type, copy the dictionary, and change only values
whose parsed origin is exactly `gl-payment.gree-apps.net`; pass the new object to
the original Android implementation. Observe the original return and lifecycle
state without forcing a static initializer on the diagnostic worker. If init
already ran, a late hook does not establish that its first configuration was
rewritten. Do not equate returning true with working authorization.

The Android wrapper calls Java. Its real plugin class and endpoint/config keys
must be traced from the APK/ARM64 implementation or a sanitized live observation.
The native GameLib functions and Steam timing/ABI from
[platform.rs](../../../upstream/clientpatch-src/src/modules/lilypad/platform.rs)
do not apply. Package/certificate behavior and Android auth payloads remain
unverified. Trace route, field names/types and success/failure codes only; avoid
printing secrets, OAuth tokens, UUIDs, device IDs or account values.

The current platform shim accepts plain JSON, requires a nonempty `id_token` for
authorize, and on first authorization also needs `device_id` and the SDK public
`token`. That creates an installation identity, not an account. `auth/x_uid`
requires an established, valid isolated takeover binding. Its purchase route set
currently includes Steam userinfo; Android purchase/subscription shapes need
separate evidence. Do not invent XUID success or copy an official identity to
make the first login appear successful. Offline shop adaptation must explicitly
avoid Google Play Billing operations and use the project's local transaction
flow with its ordinary purchase limits and idempotency rules.

`UWRServerRequest.LoginSocialKitAsync` and Android SocialKit are additional
startup dependencies present in this metadata. Their existence is not evidence
that the Android SDK can authenticate against the present shim. A minimal
connection should first prove isolated login/save; offline purchase helpers and
other platform features are separate acceptance checks.

## Calendar and queued saves

The helper clock schema 1 exposes `nowUnix/nowUnixMs`, `realUnix/realUnixMs`,
`offsetSeconds` and `revision`. The adjustable calendar and real packet-creation
clock are distinct. For USB testing the phone's wall clock may differ from the
PC; use the server's real-time sample and Android elapsed/boot time to derive a
new packet time, rather than blindly copying the PC plugin's `UtcNow` call.
Use an elapsed clock that includes device sleep, reject unusable/stale samples,
and record freshness. The fallback must not reinterpret virtual calendar time
as real time.

Install and verify the new-packet boundary before enabling calendar changes.
`addPushPackets` has six parameters and its third Int64 becomes each new
`Packet.time`; determine the other parameter value/reference layouts before
writing an ARM64 detour typedef. Freeze the real creation time when the new
packet is made. Never re-date loaded, retried, queued or rebased packets, modify
their hashes, or replace progress dates already serialized in the deltas.

Only game calendar getters are candidates for the virtual sample. Respect the
calling thread's `threadFixedUnixTime` scopes via the proper runtime field API.
Keep transport/auth time real. `System.DateTime` return layouts and thread-static
field access also require Android verification, not Windows ABI assumptions.

## Verified runtime declaration and entry evidence

The 0.1.9 actual clone run closed the selected declaration and entry-identity
stage after the successful VM initialization gate. It verified eight fixed
CodeGenModule tables and 26 exact runtime declarations/slots against the loaded
6.13.0 module. The recorded runtime signatures include
`PrepareHeaders(Dictionary<String,String>) -> Dictionary<String,String>`,
`SignatureProvider.Verify(Dictionary<String,String>, Byte[]) -> Boolean`,
`addPushPackets(List<Delta>, String, Int64, Int32, UInt16&, UInt16&) -> Void`,
and Android `PaymentImplAndroid.initialize(String, String,
Dictionary<String,String>) -> Boolean`. The same capture records UWR request
field types/flags/offsets and concrete key, URL/send and config entry identities.
[Latest runtime declaration and entry capture](E:/seraph-build-cache/android-builds/bootstrap-0.1.9/device/sdk-on/launches/20261130T160247.507437Z/native-startup-logcat.txt)
is tied to the pinned Build ID and target profile.

These checks establish runtime type names and entry identity, not callable
managed ABI. The capture explicitly reports `managed_abi_verified=false` and
`game_hook_installed=false` for those gameplay targets. The separately owned
SDK initializer hook is installed, but the later 0.1.9 launch still recorded
zero genuine SDK entries and original calls; its status shows
`fixed_entry_protected=true`, `local_args_ready=true`, `error=0`, but
`observed_entries=0` and `original_calls=0` ([SDK scalar status](E:/seraph-build-cache/android-builds/bootstrap-0.1.9/device/sdk-on/sdk-scalars/20261130T160403009934Z/status.json)).
The SDK initializer's real forwarding ABI, game request hooks, response
verification, login and saving therefore remain unverified.

## Minimal next evidence and acceptance

The initialization observer described in the
[runtime-gate contract](../runtime-gate/README.md) already supplies a successful
init-return witness, an initialized assembly result and a read lease. Keep that
gate for all further VM API queries. The remaining scoped evidence is:

- Resolve the exact types and runtime behavior of the UWR no-verify control
  fields before considering any local-only signature exception.
- Trace the Android payment plugin class, endpoint/config keys and result path
  from the APK or a sanitized live observation.
- Verify each selected managed entry's ARM64 calling ABI and trampoline
  behavior, including instance/hidden MethodInfo placement, by-reference and
  value arguments, return layout, and exception propagation. Runtime type names
  and executable entry bytes alone do not establish these.
- Exercise the isolated SDK initializer with a fresh local consumer/secret,
  then verify gateway HMAC, a valid signed response and rejection of a tampered
  response before attempting game login.

Entry checks must remain correlated with the loaded code module and the exact
input fingerprint. An executable-looking first MethodInfo word alone does not
establish its layout, ABI or a safe trampoline.

Acceptance requires an actual independent app install; clone-only loopback
boundary; early and send-time URL checks; fresh process sessions across restart;
valid signature plus tamper rejection; real platform init/auth; independent login;
a saved edit observed in the isolated database; retry/session barrier checks;
and calendar advance/rollback without changing packet identity. Root-context
resource tests, compilation and hook-install logs do not replace these app-UID
and game-effect checks. Phone-local operation after USB removal is a later
deployment check.

## Android game API redirect implementation

The Android source now has a separate `SERAPH_GAME_API_REDIRECT` build gate,
which requires the already isolated SDK runtime gate and clone UID network
boundary. Its URL matcher follows the PC implementation's three exact official
API origins and preserves the complete path and query, but only accepts the
fixed `http://127.0.0.1:18443` destination. Redirect-enabled APK profiles must
also provide the test service's PKCS#1 RSA public key. The native gate parses
that key, replaces only `Lily.SignatureProvider.ServerPublicKey`, adds a
per-process `x-lilypad-session` header, rewrites Unity `InternalSetUrl` values,
and checks again immediately before `SendWebRequest`. It does not hook or
weaken `SignatureProvider.Verify`.

The feature is implemented under source gates in `sdk_gate.cpp` and packaging
validation, with counters for hook installation, method-info ABI observations,
URL rewrites, session-header injection, and public-key use. The method tokens,
flags, module tables, slot values, and entry bytes are tied to the pinned
6.13.0/4696 profile. Those static checks and the new URL boundary fixture do
not establish that the proxy ABI works in the game. Compilation, APK creation,
device execution, SDK initialize/reauthorize, RSA positive/negative responses,
login, and a persisted test save are still required; the feature remains off by
default until those checks pass.
