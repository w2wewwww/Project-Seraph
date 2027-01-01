# Local SDK product catalogue

The Android clone can use its authenticated local SDK catalogue without querying
Google Play for product details during menu initialization. The diagnosed 6.13.0
client failed in `queryProductDetailsAsync` with Billing `NETWORK_ERROR` (12),
which Gree mapped to 17220 after the local product response had succeeded.

This mode requires both profile `sdkLocalProductCatalog: true` and packaging /
verification option `--local-sdk-product-catalog`. It also requires the coexistence
package, SDK networking, local game redirect, and the existing 2048-bit device-key
upgrade. The default profile continues to use the original store query.

`packaging/sdk_local_products.py` checks the complete pinned original DEX and the
specific `payment/internal/e1.onSuccess(Object)` method. Two nop code units replace
the branch to store metadata. A parsed regular or subscription `ProductList` then
reaches the SDK's original success callback. HTTP response authentication, product
parsing and failure handling still run before this callback. Purchase, order,
receipt and wallet implementations are untouched.

The transformation composes with the device-key change and repairs the DEX
checksum/signature. Packaging verification compares the entire resulting DEX to
its fixed fingerprint and independently checks that the embedded profile agrees
with the requested mode. Unknown APK versions or additional DEX changes fail.

Run `test_sdk_local_products.py --inputs <assessed-apk-directory>` and the existing
SDK mode/device-key tests before signing. Verify the signed base with matching SDK,
device-key, catalogue, certificate and CDN options. Installing a base-only update
must retain the existing signer and native/resource splits.

Device acceptance requires a real menu entry, successful signed regular and
subscription catalogue responses, and no Billing product-detail error from that
run. Catalogue success is not evidence of purchase or receipt settlement.

The Android SDK gateway adapts the upstream Steam shelf to the clone's master
identity scheme. It reads only `MasterGamelibProduct` and `MasterSubscription`
inside its prepared instance. Ordinary IDs become their canonical Android labels;
the two synthetic Steam pass IDs become the typed production subscription IDs
declared by that instance. Price, quartz amounts, limits and sale fields retain
their upstream values. Ordinary and subscription routes select their respective
products and sign the adapted response through the existing SDK response path.
Unknown or ambiguous identities fail instead of inventing products. Both fetches
retain the authenticated requestor and bounded upstream client, including account
purchase-limit filtering.
