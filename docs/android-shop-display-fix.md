# Android shop display and corner entry repair

## Remaining purchase allowance

The platform purchase ledger is authoritative. The admin pack scope now carries
`productLabel`, the total `limitedCount`, and `purchased`; these are no longer
collapsed into only a sold-out bit. Android SDK product IDs are labels, not
numeric master IDs. The native snapshot builds an explicit label-to-master-ID
index and the verified `GreeGameLib.Product.getLimitedCount` observer returns
`max(0, limitedCount - purchased)`. Unknown products, legacy six-column scopes,
unlimited products and unverified/stale local services retain original results.

The SDK catalog's `limited_count` carries the remaining allowance while the
master/admin cap stays unchanged. Successful local-order handoff invalidates
only the stale pack scope and requests a fresh snapshot; no purchase is issued
by the repair. Existing payment confirmation, signature and ownership checks
remain intact. No historical ledger, grant or wallet is rewritten.

## Original product prices

Platform prices are not paid-quartz quantities. An optional offline
`state/shop-product-prices.json` beside the configured purchase ledger supplies
original JPY quotes by numeric master ID. The source does not embed a game
catalog or fetch the network during play. Only the quote is overridden; the
underlying grant calculation and purchase caps are unchanged.

Example with a synthetic product ID:

```json
{"schemaVersion":1,"currency":"JPY","prices":{"11":4900}}
```

Snapshots are bounded, require canonical positive IDs/integer JPY amounts, and
reject symlink/non-regular inputs. File identity, size and modification time
invalidate the cache after an atomic update. Missing/invalid entries retain the
legacy quote rather than accepting an untrusted amount.

A local maintenance snapshot may be independently checked against the official
WEBSHOP catalog and its stated five-percent discount relative to app prices.
Keep that public catalog snapshot and its retrieval evidence outside this
source-only repository; never substitute a quartz grant amount for a price.

## OfflineHelper entry

The bottom-left 96 dp triple-release region uses the actual decor window's
screen origin and dimensions, with `MotionEvent` raw coordinates and event
clock. System-bar, display-cutout and IME insets remain in panel placement, not
in gesture recognition. Real resize/position changes reset the gesture. No
floating orb or touch-blocking window is added; original dispatch is preserved.

Pure regressions exercise offset windows, edge touches, resize/cancel/time
boundaries, label identity, remaining counts, legacy scopes and price snapshot
validation. These checks do not substitute for an actual game UI observation.
