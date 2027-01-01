# Android SDK compatibility evidence and local gateway plan

This is a static assessment of the original Android 6.13.0 / versionCode 4696
base APK (20,617,217 bytes, SHA-256
`4e0a1adfbc2aa55fd7a3481930a7064b4abf803a4f71aeaa89b30e7197ebac1e`).
The method-only disassembly omits encoded class-field values and redacts
arbitrary literals before writing reports. It reads no installed account state.
There has been no Android SDK login, XUID success or signed platform response
test. The phone's successful ordinary-Termux dependency installation and the
client's observed IL2CPP declaration resolution are separate checks.

## Endpoint configuration

`net.gree.gamelib.ggllibraryunity.UnityPluginPayment.initializePayment` accepts
`Activity, String, String, Map` and returns a boolean. Its Payment constructor
creates a `RequestUrl(Map)`, then sets `Core.Config.serverBaseUrl` from
`RequestUrl.getBaseUrl()`.

`RequestUrl` reads `policy`, `serverUrlSuffix` and `serverUrl`. A nonempty
`serverUrl` is assigned directly to `mBaseUrl`; it bypasses suffix construction.
Set it in the real managed dictionary before Java initialization, using a
complete local SDK origin such as `http://127.0.0.1:18767`. Builders append their own
`/v1.0/...` routes, so the configured origin must not include that suffix.

`Payment.setConfig/getConfig` implement locale/language, Steam region,
reroll and cloud-gaming options. They contain no endpoint branch. Calling the
managed setConfig with a guessed endpoint key silently leaves the URL unchanged.

The main client agent separately observed the actual managed initializer as
`(String, String, Dictionary<String,String>) -> Boolean` in the running clone,
token `0x060002a4`, matching the fixed metadata. Dictionary copying, calling its
ARM64 implementation and observing the changed endpoint remain untested.

The additional `core/internal/a(Context,id,secret,scramble)` constructor has a
decryption layer. Manifest boolean `skip_decryption=true` uses both strings
directly. Otherwise a nonempty scramble decrypts them, or the app signing
certificate supplies the decoding bytes. The local secret must therefore be
verified at the final signer, while retaining the final app ID. Merely replacing
the initializer's second string does not establish that result; changing the
manifest flag also changes handling of the first string. Only the control-key
name and bytecode were inspected, never an original SDK secret or account value.

The narrowed native call-site trace identifies the public first argument's
source as `GGLSequences.dll / GGLSequences.Common.GGLInitialize`, method token
`0x06000002`, start VA `0x71edd20`. Its call at `0x71ee108` obtains the first
argument from `GGLAppIDs` (field token `0x04000002`, static offset `+0x8`) using
the selected region's dictionary key. The class initializer at `0x71ee22c`
builds four entries with the same inspected empty string literal. These static
defaults do not supply the final public app ID: the dictionary is populated at
runtime. No unrelated nonempty literal, secret argument or complete settings
dictionary was inspected. The detailed scoped report is
`public-sdk-app-id-source-assessment.json` in the external assessment directory.

For a plaintext local configuration, the clone's application must include
`<meta-data android:name="skip_decryption" android:value="true" />`. Both
initializer strings must then be final plaintext: the captured and verified
public app ID as the first string, and a newly generated local secret as the
second. The default certificate decode uses AES/CBC/PKCS5Padding with the same
MD5-derived public-certificate bytes as key and IV. A nonempty scramble chooses
a different AES/ECB/PKCS5Padding path. Runtime capture therefore needs only the
public first string and a boolean indicating a nonempty scramble; it must not
read the secret or full map. The shared decoder logs both strings, so a full
SDK debug log is unsuitable as a source for the public ID. Verify the final
consumer ID and direct local-secret HMAC using the first isolated request, then
observe signed-response acceptance and RSA reauthorization separately.

## Request and response differences

| Android Java SDK branch | Confirmed request or parser | Existing Lilypad shim | Minimum compatibility work |
| --- | --- | --- | --- |
| Fresh SDK identity (`core/internal/r`) | POST `/v1.0/auth/initialize`; JSON `device_id`, `token`; optional `payload`, boolean `is_test_user`, nested `p_reroll`. Response parser `q` reads root-level string `uuid`. | No initialize route; only authorize is registered. | Add an Android-specific initialization route in an opt-in local gateway. Create a device identity and public-key registry, without creating a player or granting an XUID. |
| Existing SDK identity (`core/internal/g`) | POST `/v1.0/auth/authorize`, no entity set; RSA OAuth header supplies `xoauth_requestor_id`. Response adapter requires `result: "OK"` and has no uuid parser. | JSON decoding and nonempty `id_token` are unconditional. | Validate the registered device key and requestor on the Android gateway's empty-body branch; retain the established identity. Preserve the PC ticket branch. |
| Migration initialization | Same fresh builder, POST `/v1.0/migration/auth/initialize`. | No equivalent registered route. | Reuse device initialization mechanics, keeping migration credential checks and source-account bindings separate. |
| XUID query/registration | GET/POST `/v1.0/auth/x_uid`; root `x_uid` and `x_app_id` strings. POST submits those two keys. | Root fields already exist, with an extra entry wrapper; missing valid migration binding returns NG. | Preserve the binding and NG behavior. Do not fabricate a successful XUID for an unbound device. An entry-only reply would not satisfy the Android parser. |
| Client app configuration | GET `/v1.0/client/app/config?platform=<URLEncoder result>`; validated network body requires `result` equal to OK ignoring case, plus root `config` JSON object. ETag/If-None-Match and cached 304 paths exist. | No client/app/config route. | Supply explicit local configuration with its own ETag. Keep scalar/rollout-object types and cache semantics; an entry wrapper is insufficient. |
| Wallet and product reads | `/v1.0/payment/balance`, `/payment/history`, `/payment/productlist`, alerts and several subscription/depositbook reads are built from the configured SDK origin. | Core wallet/product routes already exist; newer optional depositbook/subscription reads have incomplete coverage. | Start with the actual exercised reads, preserve wallet binding, then fill observed missing typed models. |
| Store region / purchase | Android Java Payment exposes store-country and purchase/billing operations. No Android analogue of the Steam userinfo URL was found in the inspected Java route builder. | Only `/payment/purchase/steam/userinfo` is confirmed here. | Do not invent a Google userinfo route from its PC name. Native/Java billing branches and actual exercised requests still need inspection. Real Google Play purchases are not part of the local gateway. |

The optional `i0` reroll helper only adds a `p_reroll` object of its own metadata.
It does not inject the PC `id_token`. The supplied authorize string is placed
under optional `payload` on the fresh branch.

The fresh request's signer uses the consumer secret's direct UTF-8 bytes for
HmacSHA1, with no conventional OAuth `&` suffix. The token is one X.509 public
key block: `-----BEGIN PUBLIC KEY-----\n`, base64 wrapped every 63 characters,
then `\n-----END PUBLIC KEY-----\n`. Existing authorization also supplies
`xoauth_as_hash`, a SHA1withRSA signature over `secret + oauth_timestamp`; this
is verified independently of the RSA signature over the request context.

## SDK OAuth/HMAC response protection

For a SignedRequest with a signer, `onPostRequest` reads
`X-GREE-Authorization`. A 200 response with no usable header is replaced with a
response of status 0, before the JSON response adapter runs. A missing header on
a non-200 response is tolerated by this specific check. The successful header
uses the `OAuth` scheme and an `oauth_signature` parameter.

The signature is Base64(HmacSHA1), keyed by the signer's consumer-secret string
as UTF-8 bytes. The inspected context builder uses the request's method, origin
and raw path, plus the response-header parameter map. It removes default ports
80/443, retains other ports, adds URL query parameters **without decoding them**
and lets the last duplicate replace earlier values. It sorts raw keys, excludes
`oauth_signature`, percent-encodes keys/values, and percent-encodes the assembled
parameter string again. Thus a response served on 18767 must be signed for that
client-facing origin, even if it was proxied internally to 18443.

Include at least one non-signature parameter, such as nonce/timestamp. A
signature-only map on a URL with no query reaches an invalid substring in the
inspected context builder. Authentication timestamps use the real clock; game
calendar adjustment is independent.

This is separate from the game's existing `X-Signature` RSA validation of
chained-XOR/gzip wire bytes. SDK HMAC success does not prove the game-wire RSA
key was imported, and the two signatures must not be substituted for one another.

The inspected onPostRequest compares a signature over request context and
header parameters; it does not compare a header body-hash with the actual
response entity in this method. The synthetic context evaluator consequently
accepts a changed-body sample with the same header. It explicitly makes no
response-body-integrity or actual Android SDK acceptance claim. Any broader
SDK body check requires separate runtime evidence.

## Implemented independent local gateway prototype

Keep upstream production source and the running PC service unchanged. An opt-in
gateway can be added under server-kit, either on a new isolated listener or by
extending the existing loopback-only admin bridge's `/v1.0/` namespace. Using the
existing 18767 listener for SDK traffic leaves the game origin on 18443 and fits
the current clone-UID network allowlist. `internal/sdkgateway` now implements
this optional namespace; both `-enable-android-sdk` and a validated private
configuration are required. See [configuration and boundaries](sdk-gateway.md).
After its isolated listener is actually ready, set the SDK's `serverUrl` to
`http://127.0.0.1:18767`.

1. Require an explicit isolated instance marker, enabled SDK mode, a client
   fingerprint, a local consumer key and a newly generated private consumer
   secret. The clone and gateway share that test secret through private local
   configuration. Never extract or ship the original consumer secret or reuse
   an original account's preferences. Keep the ordinary admin authentication
   rules for management routes.
2. Implement signed-response construction and incoming OAuth HMAC/RSA validation
   with independent vectors before enabling SDK requests. Bind verification to
   the exact client-facing method/host/raw path/query. Retain JSON size limits,
   no upstream redirects, loopback binding and the clone's UID boundary.
3. Persist a per-test-instance SDK device registry with its public key and stable
   device UUID. Initialization grants a device handle only. Reauthorization
   requires a registered key. Unknown, stale or malformed identities return NG.
   Any server restart must preserve the established UUID and binding semantics.
4. Implement configuration reads and ETag caching locally. Forward already
   supported payment/XUID/migration routes to the isolated Lilypad, preserving
   OAuth requestor identity and typed fields. Do not turn missing account
   bindings into success or route a local purchase through an external store.
5. Record the actual first initialize request, signed response acceptance,
   second authorize, configuration cache, unbound XUID NG and valid migration
   behavior. Only then enable the clone's local networking and advance to
   gameplay, resource lookup, save retry and adjusted-clock verification.

The request signer and public-key parsing are now implemented and exercised by
synthetic protocol tests, including an independently generated Python HMAC
vector. Windows and Android builds do not establish actual SDK acceptance.
The remaining client/appID/decryption and first real protocol checks in step 5
are acceptance work for the clone only.

## Reproducible static and synthetic material

Tools `InspectSdkDex.java` and `InspectSdkSmali.java` generate semantic
declarations and selected method-only reports. `sdk_hmac_fixture.py` generates
eight disposable synthetic samples outside source. Its seven boundary tests
cover canonical ports/path, raw-query double escaping/duplicates, wrong key and
changed context, malformed headers, signature-only input, output isolation and
the stated body-integrity limit. They passed on the PC. They do not invoke the
Android SDK or send HTTP requests.

External reports and fixtures are under
`E:/seraph-build-cache/android-server-kit/sdk-protocol-assessment/`. The frozen
dev.3 phone service bundle predates these analysis tools and is unchanged by
this design work.
