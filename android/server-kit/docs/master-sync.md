# Public master synchronization

The Android manager extracts schema from the installed official ARM64 program
and metadata without executing game native code. It reads only the explicit APK
set and catalog files in the official Addressables catalog directories. Accounts,
DeltaComm, account tokens and official save databases are outside this path.

The decoder understands metadata layouts 29 and 31, Addressables binary catalog
format 2, UnityFS formats 6–8, serialized TextAsset layouts 17–22, LZ4/LZMA,
AES/PBKDF2, GZip/Brotli and the observed MemoryPack member layouts, including
the field wire order recorded by `MemoryPackOrderAttribute`. These describe
supported structures rather than release allowlists. A format or field ABI
change fails explicitly and may require a manager decoder update.

Catalog candidates come from the APK and the official app's observed catalog
files. Each candidate is matched to the current public HTTPS CDN hash. A newer
observed revision that cannot be verified fails instead of silently selecting
an older built-in catalog. Last-Modified chooses among verified observations;
there is no claim that this discovers a global latest-release pointer. Finish
the official client's resource update before requesting synchronization.

Only Master addresses and their unique owner bundles are downloaded from the
approved public asset origins. Redirects must remain on the same approved
origin and public resource path. Downloads check catalog hash, bundle CRC,
decompression limits, TextAsset identity, decoded member boundaries and complete
catalog coverage. The final catalog hash is checked again before a complete
result is published. Candidate files and summaries are verified again before
the manager switches directories.

Unknown legacy FlatBuffers schemas are never guessed. Empty verified tables can
be represented as empty JSON items. Nonempty verified tables retain decrypted
binary files, appear in `legacyRetainedTables`, and are not counted as JSON
tables loaded by Lilypad. A server feature that needs such a table requires
explicit field-schema support.

The manager stops and verifies its owned services, atomically renames the active
master directory to a previous directory, publishes the candidate, and updates
only the master-related asset configuration and instance metadata. A persistent
journal resumes either rename boundary. A failed startup or health check restores
the prior master and its configuration, then starts and checks the restored
instance. The database is never restored as part of master rollback. Concurrent
external configuration edits are preserved and cause an explicit recovery error.

The decoder holds an OS file lock shared by fetch and candidate verification;
a surviving child cannot concurrently write with a resumed fetch. Complete
updates require a fresh START command ID, independent live HTTP health/readiness
checks, backend build identity, and the JSON master SHA/count actually loaded
into RAM. Two consecutive checks must succeed. Failure reports retain pending
state for retry. A compatible future release uses the same user action; new
client, master or server protocol structures still need explicit implementation.

`build.ps1` packages the decoder and its Go dependency licenses. IL2CPP format
definitions derive from MIT-licensed Il2CppDumper; Unity bundle/serialized format
definitions derive from MIT-licensed UnityPy. Their license texts are retained
under `licenses/` and copied into the signed manager's backend notices. Build
outputs contain no original game payload or player data. The manager build takes
an explicit `-MasterTar` bootstrap snapshot; it is independent of online phone
synchronization and is only used to initialize a missing local master directory.
