# Bidirectional save synchronization

The authenticated `/api/admin/save-sync/*` surface pairs two explicit game
accounts. `/save-sync/` provides its administration page. The Android
administration bridge exposes the same page with its existing short-lived login.
Pairing credentials are stored in the instance's private backup directory and
are omitted from status responses. HTTP peers must use a literal loopback
address, such as a USB forwarding endpoint; other peers require verified HTTPS.
Redirects are refused.

Synchronization transfers complete gameplay tables and free/paid quartz. The
receiving `user_version` table remains local. Login credentials, process
identities, opaque table-version tokens, retry responses and local recovery
history are not copied. Each instance keeps its existing account identity.

## Compatibility and conflicts

The contract requires equal sync protocols, table-key schemas and game-data
fingerprints of the master tables actually loaded into both server processes.
The original byte fingerprint remains an independent integrity description.
Decoder reports without an `items` array are excluded from game-data comparison;
JSON whitespace and object-key ordering do not change gameplay identity.
Complete save table sets must match, except that a missing
explicitly supported empty collection is a neutral state. Unknown or populated
missing tables are rejected; receiving empty collections are retained. Populated tables must
have compatible nested field types; empty collections and null fields do not
invent a schema. A different program or resource version label does not by
itself reject a transfer. Master differences remain incompatible even when
their version labels match.

The client-declared `user_login_bonus/_isInitialChecked` boolean can be omitted
from server-created rows. Its declared optional layout participates in the
contract schema fingerprint. If present, the field must be a boolean, including
when the peer's table is empty. The exception does not permit unknown fields or
other value types, insert missing saved fields, or omit the flag from content
hashes. Different initial archives still require a reviewed direction.

The matching master decoder can emit `.save-sync-master-types`, a bounded local
evidence file binding its verified source schema to every game JSON file's exact
SHA-256. Only declared `float` and `double` fields are compared at their native
32-bit and 64-bit precision. Integers, identifiers, strings, field presence,
arrays, nulls and record ordering retain their exact meaning. Reachable field
types have a separate fingerprint; missing coverage, unknown fields, invalid
types or stale file bindings prevent synchronization. Legacy tables without a
row schema must be wholly empty. The evidence is runtime data, not a release asset.

Without evidence, both peers can use exact JSON semantics, preserving numeric
values without guessing float precision. A present but invalid evidence file
prevents transfers while the game service remains available. Mixed comparison
modes and older peers without the current contract fields are refused. All
fingerprints are computed from the startup snapshot; file changes require a
successful reload. Master update workflows publish the evidence with the tables
and restart when the evidence changes, even if table bytes are unchanged.

Content fingerprints cover gameplay tables and quartz, excluding client-local
versions, export timestamps, account IDs and storage version tokens. The last
successful common fingerprint is the synchronization baseline:

| Current copies | Action |
| --- | --- |
| Equal | Record the common baseline without importing |
| Only the local copy changed | Transfer to the peer |
| Only the peer copy changed | Transfer to the local account |
| Different initial copies | Preserve both and request a direction |
| Both copies changed | Preserve both and request a direction |
| Incompatible data | Keep both saves without importing |

`resolve` requires an explicit direction and both reviewed content fingerprints.
A changed copy invalidates that choice. The protocol never chooses a winner
using device clocks, resource version numbers or progression ranks.

## Transaction and recovery protocol

The coordinator holds its local player transaction while acquiring the peer's
`prepare` lease. The peer holds the same per-player database lock used by game
writes. A lease has a 30-second deadline and permits one `commit` or `release`.
Only one lease per account and at most eight per process can exist concurrently.
Use one coordinating instance for an account pair; opposite simultaneous
coordinators can time out while acquiring locks and do not bypass them.

Compatibility checks and the transfer execute with both accounts locked. The
receiver persists a complete before-image before importing. Import, wallet,
session retirement, version allocation and recovery triggers share its player
transaction. The resulting content fingerprint must match the source before
commit. A failed backup or import leaves the target save unchanged. For a pull,
the peer remains locked until the local transaction commits.

The coordinator retains both reviewed snapshots under `backups/save-sync/`
and checkpoints its baseline atomically. Leases and request bodies are not
persisted as replayable commands. On a timeout or lost acknowledgement, reload
both copies; a later equal comparison establishes the baseline, while divergent
copies require review. Recovery snapshots have no automatic destructive expiry.

## Administration and automatic operation

`status` returns the node identity, compatibility contract, redacted pair
configuration and last result. `configure` verifies the peer identity and both
explicit accounts before storing the pair. `run` checks compatibility and the
baseline. `resolve` selects a reviewed direction. `prepare`, `commit` and
`release` are authenticated peer transport, not arbitrary browser proxy routes.

Exit both game processes before intentionally synchronizing. An external local
coordinator may poll `run` while both games are stopped and the authenticated
peer is connected. Keep one such coordinator per pair. The Android instance
needs its local game/database services running; disconnects suspend progress
until the next connection. Reopen the receiving game after an import so it
pulls the new state with a fresh process identity.

Synthetic tests exercise both directions, different account IDs, exact numeric
values, client-local version preservation, initial and concurrent conflicts,
stale choices, master mismatch, held/expired leases, backup failure and token
isolation. These checks do not establish battle or hosted-client parity.
