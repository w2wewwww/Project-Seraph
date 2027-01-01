# Design

lilypad serves three HTTP surfaces from one Go process. PostgreSQL owns persistent
accounts, player tables, wallet balances, process bindings and recovery history.
Decoded master data is an optional, read-only runtime input. The server does not
bundle game binaries, asset bundles, master databases or captured player saves.

## Components

| Component | Responsibility |
| --- | --- |
| `cmd/lilypad` | Configuration, database/master wiring, HTTP dispatch and shutdown |
| `internal/httpapi` | Game routes, codec envelopes, sessions, save sync and economy RPCs |
| `internal/portal` | Web accounts, takeover credentials, archive import/export, platform shim |
| `internal/store` / `internal/store/postgres` | Storage contracts and transactional PostgreSQL implementation |
| `internal/deltacomm` / `internal/model` | Partial-row merging, explicit table keys and initial state |
| `internal/master` / `internal/gem` | Master-data access, rewards and free/paid quartz rules |
| `internal/gameclock` | Persistent, adjustable game calendar shared by the API and platform catalog |
| `internal/codec` / `internal/sign` | Game body encoding and optional response signing |
| `internal/fixtures` / `internal/replay` | Opt-in local protocol diagnostics |

`/api/*` serves the game API, `/v1.0/*` serves the platform shim, and remaining
paths serve the portal. `/healthz` is liveness; `/readyz` checks configured
dependencies, including database connectivity. Startup loads configuration,
applies embedded migrations, loads master data, then admits requests. Shutdown
drains admitted requests for up to 30 seconds before closing resources.

## Transport and identity

Game bodies encode JSON as UTF-8, gzip it, then apply the chained-XOR LCG codec.
The cipher uses seed 1156, multiplier `0x015A4E35` and increment 1. Wire numbers
retain exact JSON representations. Optional response signing uses the client
protocol's RSA-1024 / PKCS#1 v1.5 / SHA-1 scheme. This compatibility scheme does
not replace HTTPS. Platform requests use plain JSON.

Portal credentials bind to a durable 32-hex platform XUID. Login resolves that
XUID into the numeric game `userId`. Subsequent game requests use the numeric
identity; resolving it as a new XUID would create an unrelated account.
Takeover credentials use Argon2 password hashes at rest. The platform password
wire encoding is reversible and is decoded before verification. See
[platform protocol](platform-protocol.md) for login payloads.

The game client must redirect both server surfaces and send a fresh
`x-lilypad-session` identity per process. A compatible
[clientpatch](https://github.com/SeraphArchive/clientpatch) is maintained separately.
The process identity fences concurrent/stale clients; it is not account authentication.
Current game-facing identity handling trusts compatible client headers and does
not provide official platform identity verification or anti-cheat enforcement.

`app/start` returns configured asset version/hash values, or values resolved from
a matching client version report. It also sets the client's
`luaIntegrityCheckDisabled` flag so private clients can load local Lua/master
data without an official Lua integrity manifest. Asset and manifest delivery
remain outside this server. Reports do not justify accepting stale save writes
or incompatible master schemas.

## Saves and transactions

`confirm` reconciles table versions, `pull` returns snapshots, and `push` applies
incremental changes under a per-player transaction lock. Table versions are
opaque tokens allocated by a database sequence, not hashes clients recompute.
The canonical hashing helper remains useful for request digests and legacy migration.

Collection identity comes from explicit table key metadata. Partial puts preserve
omitted rows and fields; singletons have explicit cardinality. Client full
replacements, unknown delta schemas, stale/missing baselines and ambiguous nested
array merges fail atomically. Trusted imports use a separate full-snapshot path.
Imports intentionally delete tables omitted from the archive.

Administrative save edits hold the same player transaction from snapshot and backup through
reward issuance and import. Story completion issues master-defined client gifts with durable
per-story reward keys. Gift receipt returns and persists supported inventory and progression
rewards together with quartz. Fixed Soul gifts use the verified zero-slot row shape; unsupported
accessory generation fails without consuming the gift. Historical flag-only gift receipts can
repair explicitly reviewed story/reward/gift identities, excluding quartz. Durable settlement
receipts and repair keys commit with these writes and remain after inbox cleanup.
Historical missing rewards use explicit completed-story IDs, rather than inferring receipt from
current inventory totals.
Reviewed mandatory main-story Lua rewards use a separate explicit repair list. The
MC05B2_11 repair issues its missing SS card, restores Lua and reward-group receipt
flags, and opens its absent ability mission without completing cultivation. A durable
repair key commits with the save import and survives save restoration.

Database triggers archive mutations, maintain version tombstones and fence game
processes after external edits. Schema upgrades revoke old save sessions and set
a write-time barrier. Rejected packets are retained for manual recovery without
being replayed automatically. [Save integrity](stability.md) defines the complete
session, retry, history and recovery contract.

The embedded initial-state template contains neutral starter rows and empty
tables, not a player account. Personal text, timestamps and instance identifiers
are cleared; campaign inbox gifts are empty. Protocol/master identifiers define
schema and starter content and are distinct from player identifiers. New wallets
start at zero. The configured asset version populates the initial `user_version`.
On account creation, the neutral profile's zero `_registeredAt` becomes the
account's database creation time; later logins and imported nonzero dates retain
their original registration time.

[Bidirectional save synchronization](save-sync.md) pairs explicit accounts with
a common content baseline. Compatible transfers hold both player locks, preserve
before-images and retain each client's local version table. Initial and concurrent
divergence require a reviewed direction; differing master data prevents import.

## Economy

The game calendar advances at real-time speed with a persisted integer-second offset.
The authenticated `GET/POST /api/admin/server-clock` surface reads it, sets a JST date,
shifts it, or restores real time. Updates persist atomically before publication and
can compare the expected revision to reject stale edits. `constants.serverClockFile`
selects the state file; by default it sits beside event or lottery overrides when
administration is enabled. Each admitted request retains its calendar revision.
Release windows, daily resets, gift dates and subscription terms use this calendar.
Lottery caches also compare its revision so a clock edit takes effect immediately.
Authentication, transport timestamps, confirmation deadlines, account creation,
save ordering and recovery records continue to use real time. Client save timestamps permit a fixed
one-second quantization allowance while retaining strict write barriers and current table baselines. Calendar rollback
does not clear reward receipts or advance a daily stamp already at a later reset.

Quartz lives in the platform wallet's `free` and `paid` balances, not in game
currency tables. `internal/gem` validates nonnegative, nonoverflowing balances.
Ordinary quartz draws spend free quartz before paid. Master consumeType one
requires paid quartz and cannot use free quartz to cover a shortage, even when
the client sends consumeType zero. A narrow `BalanceProvider` adapter resolves XUID
and exposes stored balances to the shim as decimal strings.

Ticket and term-stock payments exclude quartz charges even when the client echoes
a quoted quartz price. An explicit ticket choice requires a positive ticket cost;
legacy gem payments can still use consumeType zero and a positive quartz cost.

For gem payments declaring a positive quartz cost, `gem.validate_cost: true` uses a
master-defined quartz cost when available. New/unknown or non-quartz master
entries still fall back to the declared cost. Step prices and reward counts resolve
under the same player lock as their reward rates; a paid step cannot omit its cost.
Setting the flag false always trusts the declared cost. This compatibility policy
is not complete payment validation and should not be described as anti-cheat.
Draw payment, generated rewards and exact
retry responses commit together. The same transaction appends player-visible
quartz transactions with per-claim provenance and actual free/paid debit splits.
A failure rolls back all mutations; there is no best-effort compensating refund
contract. Missions, gifts and daily rewards use master-defined grants. Repeated
mission claims and paid operation retries must not pay or consume twice. The
platform shim reads this journal through `payment/history`; reason descriptions
are localized by the client. See [quartz history](quartz-history.md).

Pack purchase item gifts start their lifetime at purchase time, independently of
account age. Administrative item repair requires explicit recorded purchase numbers
and reuses the original durable issuance keys. A repair batch commits under the
player transaction without crediting quartz or changing purchase counts.
Administrative lottery-payment repair requires paired original journal and recovery
transaction identities proving both a quartz debit and its matching ticket debit.
Compensating issue entries preserve the original free/paid funding. Wallet changes
and durable journal/history/pair receipts commit together without changing draw
results; retrying or restoring a save cannot refund the same evidence again.
An explicit paid-payment correction validates the original debit against its
recovery transaction, restores its free portion and debits the same amount from
paid quartz. Durable receipts, compensating journal entries and both wallet
changes commit together while preserving the draw result and total price.

Missing master data does not settle rewards. An explicitly configured unreadable
or empty master directory fails startup; an empty `data_dir` intentionally disables
master-driven settlement. Unsupported reward categories fail without consuming
payment. The implemented reward/economy boundaries are recorded in
[save integrity](stability.md). There is no real-money purchase settlement.

## Boundaries

Battles remain client-authoritative. Ranking/miscellaneous compatibility routes
include limited responses; route registration is not a claim of full game parity.
Protocol correctness needs fresh evidence for each intended client build.
Synthetic CI checks transactions and invariants, while opt-in local replay checks
response structure. Neither establishes full official-server equivalence.

Portal sessions are in memory. Multiple portal replicas need affinity or a
shared session implementation. Without `db.dsn`, the process runs a nondurable
development portal and does not provide save sync. Persistence requires PostgreSQL.
