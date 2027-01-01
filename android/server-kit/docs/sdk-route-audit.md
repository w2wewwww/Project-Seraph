# SDK route audit

`scripts/audit_sdk_routes.ps1` builds a read-only route matrix from four
evidence sources:

* Android SDK static declarations generated from the inspected APK;
* the shared Windows Steam/Lilypad shim registrations;
* the Android gateway source;
* an optional Windows `WFS.Gamelib.Payment.dll` managed assembly and runtime
  gateway logs.

The Windows assembly contributes operation-name evidence. For example,
`querySubscriptionHistory`, `queryBalanceUnitList`, `queryTicketStatus`,
`querySubscriptionStatus` and `confirmPurchaseTransaction` identify client
capabilities that should be checked against the Android gateway. The report
keeps this evidence separate from observed HTTP traffic because some Windows
URLs and verbs are assembled in native code.

Generate a current matrix for the isolated Android instance with:

```powershell
pwsh -NoProfile `
  -File C:\Users\Silent\Documents\seraph\android\server-kit\scripts\audit_sdk_routes.ps1 `
  -Declarations E:\seraph-build-cache\android-server-kit\sdk-protocol-assessment\java-sdk-declarations-v3.json `
  -WindowsPaymentAssembly C:\Users\Silent\Documents\seraph\tools\shopfix\bin\Release\net6.0\WFS.Gamelib.Payment.dll `
  -LogPath E:\seraph-build-cache\android-server-kit\pc-test-instance\log\autostart\sdk-gateway-20261205T1731011920818Z.stdout.log `
  -JsonOut C:\Users\Silent\AppData\Local\Temp\seraph-route-audit-windows.json `
  -MarkdownOut C:\Users\Silent\AppData\Local\Temp\seraph-route-audit-windows.md
```

The current isolated run reports 56 Android static routes, 13 Steam shim
routes, 14 gateway source routes, 49 Windows SDK operation-backed route hints,
and five runtime-observed Android SDK routes. Forty-four Android static routes
remain outside the gateway. With the Windows method mappings and verb/risk
corrections enabled, the report classifies nine unimplemented routes as
read-only candidates and six as side-effect candidates. Only read-only routes
are reasonable next inspection targets; purchase, account, migration and QR
routes require request/response evidence before implementation.

The JSON and Markdown reports also expose an evidence level for every route:

* `runtime-confirmed`: a real gateway log accepted the request;
* `gateway-source`: the Android gateway has an explicit route branch, but the
  current log does not prove that the client exercised it;
* `android-static+windows-sdk`: the Android declaration and Windows managed
  operation name agree, while the HTTP contract still needs capture;
* `android-static-only`: the APK declares the route, with no matching Windows
  operation in the inspected assembly;
* `windows-sdk-operation-only`: the managed DLL exposes an operation name but
  the Android declaration does not contain the mapped route;
* `steam-shim-only`: the route is registered by the Steam shim only.

Android declarations include the declaring class, method and JSON body keys.
This makes the Windows SDK a reference for capability discovery without
mistaking an operation name for a fully confirmed URL, verb or response
schema.

The report also lists `windowsSdkUnmappedOperations`. These include order
reconciliation (`queryForOrder`, `queryUnfinishedOrder`, `querySubmittedOrder`,
`restoreOrder`, `submit`), device/security (`verifyDevice`,
`updateDeviceStatus`, Securebridge JWT and SSO), and store-country operations.
Their names are real SDK evidence, but no inspected Android path fragment or
Steam shim registration proves the corresponding HTTP URL. They must remain
capture targets rather than being guessed as purchase or commit routes.

The route classifier treats `queryPurchaseAlert` and
`queryPurchaseAlertSetting` as read-only GET operations. Only purchase,
purchase commit, subscription purchase/commit, and alert-setting update are
side-effect candidates. `auth/clientlog` is reported as a POST log operation
with unknown risk, despite the static declaration containing no explicit HTTP
verb.

The runtime log currently proves:

```text
POST /v1.0/auth/authorize
GET  /v1.0/moderate/keywordlist
GET  /v1.0/payment/balance
GET  /v1.0/payment/productlist
GET  /v1.0/payment/subscription/productlist
```

This audit never sends probes, enables routes, changes the running gateway or
accesses the original Android package. It is therefore suitable for repeating
after each clone-only login attempt or gateway build.

## Local payment and subscription behavior

The Android Gateway recognizes the purchase and subscription routes above and
checks their JSON fields. It consumes the authenticated request nonce, then
returns a signed SDK `NG` response for all four purchase operations before
forwarding the order. The Portal shim also registers the same four routes,
checks that the requested SKU exists in the configured master data, and returns
`NG`. Neither layer creates a successful `Order`, changes quartz, or issues
purchase rewards. Google Play order verification is not configured, so Steam's
local synthetic receipt and settlement behavior is not used for Android.

`GET /v1.0/payment/purchase/alert` and
`GET /v1.0/payment/purchase/alert/setting` return the account's local alert
settings. `POST /v1.0/payment/purchase/alert/setting/update` validates and keeps
those settings in the Portal process memory; they reset when the server
restarts. The alert summary reports zero verified purchase amount and price.

`GET /v1.0/payment/subscription/status` reads the current
`user_subscription_second` rows for the authenticated account. It does not
reconcile with Google Play. Subscription history returns an empty valid page
because the local save schema has no notification history. These read routes
can therefore provide current saved state, but they do not prove a live store
subscription or transaction.
