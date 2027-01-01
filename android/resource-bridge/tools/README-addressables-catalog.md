These tools inspect public APK build metadata offline. They never initialize
Addressables providers, load assemblies, invoke Unity or SDK functions, access a
device, open app account/save directories, or change the resource broker/profile.
Inputs and outputs have explicit identities. Generated files belong outside the
source tree; the Windows CLI requires a new absolute directory on E:.

`inspect_addressables_catalog.py` reads only the exact APK members
`assets/assetpack/aa/catalog.bin`, `catalog.hash`, and `settings.json`. APK and all
three member SHA-256 values, known-resource JSON SHA, and inventory JSON SHA are
required arguments. The settings must declare Android and Addressables 2.9.1.
Extraction preserves the source APK and refuses duplicate members, encryption,
unsupported compression, symlinks, size overflow, unstable input metadata and
fingerprint mismatches.

The parser implements the documented 2.9.1 binary catalog version-2 data layout:
32-byte header, 8-byte key rows, 28-byte location records, typed-object/type
descriptors, length-prefixed arrays and ASCII/UTF-16/dynamic string chains. It
checks the entire requested span, counts, cumulative work, graph depth and cycles.
The numeric magic is the observed Android value `0x0de38942`; Unity's source uses
`nameof(ContentCatalogData).GetHashCode()`, so the numeric value is not a portable
format guarantee. A different verified build can supply `--expected-magic`.
Provider initialization records remain opaque; type names are data and never
passed to assembly loading or reflection.

Candidate output requires every known resource to match one semantic
`IAssetBundleResource` location with `AssetBundleProvider` and
`AssetBundleRequestOptions`, plus one inventory entry with the known key,
size and mtime. Public bundle IDs come from exact parsed InternalId templates;
hex substring scanning is not used. A coverage gap produces a report and exit 3,
with no dependency candidate output. A format/input rejection exits 2. Exit 0
means metadata was assessed, not that any resource is approved or decoded.

Each result JSON is staged, flushed and published with a no-replace hard link.
Graph publication precedes candidates. If a later assessment write fails, the
failure report records any already committed candidate accurately. Retained
`.pending` files are incomplete or cleanup artifacts and grant no approval.

`inspect_title_catalog_assets.py` reuses an exact SHA-bound graph and assessment
from the first tool, checks their catalog/known/inventory identity, and performs
bounded field decoding to identify asset locations directly referencing the
known `existing-title` bundle. It emits at most 64 parent candidates and eight
title-name-related asset subgraphs. Public keys, exact dependency offsets, type
and provider establish a candidate's source; matching a title-like name does not
make it a trusted runtime seed. Optional SHA-bound assetpack inventory and
settings inputs annotate APK member presence and public path templates without
reading bundle payloads or resolving runtime paths.

The first tool's forward graph starts at known **bundle** locations. Asset
locations can carry the actual dependency set while bundles are leaves. In the
current catalog, 51 known bundles are all leaves. The exact `UI/UITitle` candidate
has InternalId `Assets/UI/AssetBundle/UITitle.prefab` and 13 direct bundle
dependencies: 11 URL-form bundles and two RuntimePath-form local bundles. Of the
11 URL-form bundles, five are known UnityCache entries and six have exact
assetpack members. This is evidence in one pinned APK catalog; it does not prove
the active cached/remote catalog, runtime path transformation, loading, decoding,
login, saves or connection-failure cause.

Use `--help` for required arguments. `test_inspect_addressables_catalog.py`
accepts `--artifacts <new-E-directory>` and standard unittest test names. The
synthetic fixtures are retained on E:; they contain no original app data.

Format references are the official `com.unity.addressables` 2.9.1 package:
<https://packages.unity.com/com.unity.addressables/-/com.unity.addressables-2.9.1.tgz>.
The source reference archive and selected files, including its Unity Companion
License notice, are kept in the external build cache with SHA identities. No
Unity implementation source or game binaries are vendored in this directory.
