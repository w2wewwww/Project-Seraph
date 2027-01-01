# Exchange-shop schedules

The server-admin panel has a separate exchange-shop schedule page. Its catalogue
comes from non-Satsuki `MasterShop` rows, with limited-exchange and lottery-point
metadata joined by their explicit master identities. The canonical override key
is `MasterShop.label`; limited-exchange labels resolve to that same key.

Automatic scheduling checks the shop release, limited-exchange release and
exchange-period release together. Their intersection is shown in JST. Neither
activity overrides nor an active lottery force-open an exchange. Missing release
definitions remain closed. A manual open/close or custom JST window replaces the
time verdict of that shop. Window bounds are inclusive; either side can be
unbounded, but both empty and reversed windows are rejected.

`constants.exchangeOverridesFile` selects the independent JSON override file.
When omitted, an enabled admin surface uses `exchange-overrides.json` beside the
event override file. Version 1 documents contain `version` and `overrides`.
Writes reload existing changes, persist atomically, then publish the new map.
Invalid/unreadable files produce an unavailable response, rather than a stale
opening. Removing an override or its file restores automatic scheduling.

Authenticated plain-JSON endpoints:

- `GET /api/admin/exchange-shops`: schema version 1, server time, catalogue,
  effective windows, overrides and unambiguous exchange-only release overrides.
- `POST /api/admin/exchange-shops/override`: `label`, `mode` (`auto`, `open`,
  `closed`, `window`) and optional `openAt`/`closeAt` in JST.

The compatible ShopFix plugin polls this surface independently. It applies both
opening and closing to shop time gates and menus, and updates item time gates.
Shared goods remain available while a manually active owner uses them; an
automatic owner retains its native item availability when no manual owner is
open. NPC/unknown-owner goods keep their native behavior. Shared releases used by
stories, lotteries or differently configured shops are not globally overridden.

Failed reads remove manual item/release overrides and injected menus. The last
official catalogue retains its own windows for a bounded freshness interval;
after that interval known exchange entries close until a successful refresh.
The plugin uses the server clock advanced by a monotonic elapsed timer. It does
not persist changes into native release fields. Switching profiles clears the
scope with the existing private-server protection.

These controls adjust time and menu visibility. Blockers, payment quantities,
stock, reward settlement and saved progression retain their existing rules.
