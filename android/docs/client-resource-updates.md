# Android client and resource updates

The manager's **从官服同步共存客户端** action reads the current installed official
APK set. Version labels and fingerprint fields describe those bytes. They are
not release allowlists. The coexistence package stays `com.heavenburnsred.seraph`,
with its own UID and data. Official APKs and permitted resource inputs are read
only; official account databases and saves are outside the update path.

## Program construction

`ProgramIdentity` hashes the actual ARM64 IL2CPP and metadata members, extracts
the ELF GNU Build ID and metadata version, and obtains the built-in resource
version/catalog ID from Addressables settings. A content ID identifies the
program independently of a historical release registry.

`CloneManifest` preserves string indices, resource IDs, component classes and
split dependencies while changing package/provider identities and installing
the Seraph launcher activity. `CloneResources` changes package/library names
without changing resource IDs or table offsets. `SdkDex` discovers the SDK key
generator and optional product branch by declarations, registers and instruction
references. It scans the actual DEX files; no fixed DEX filename, source hash,
method RID or byte offset controls eligibility.

The manager carries a six-file Seraph template: `profile.json`, `launcher.dex`,
three native libraries and third-party notices. Its index and all payload hashes
are verified against the manager's signed build metadata. It contains no original
game DEX or signing credentials. `create_client_template.py` prepares this input;
`-ClientTemplateRoot` selects it during a manager build. The resulting manifest
records that root and digest for repeatable builds.

Every complete APK set is rebuilt with 16 KiB native alignment, signed by the
existing Keystore identity and verified before installation. Source APK hashes
and PackageManager paths/version descriptions are rechecked before publication
to catch a concurrent official update. The installed target must match the
signed update's complete APK set and actual program fingerprint. These checks
protect consistency; they do not compare the release against a known-version list.

## Resource selection

A signed selection carries `schemaVersion`, `kind`, `package`, `resourceVersion`,
`catalogId`, `catalogMd5` and `catalogSha256`. `programProfileId` and
`programFingerprint` are optional provenance. A resource package may omit them,
and a combined package may refer to resources generated for another program.
Resource labels are safe bounded path components, not ordered release numbers.

The active pointer and previous pointer survive a client update. Selecting a
new catalog or rolling back still checks its signature, pointer identity,
checksums, owner, paths and payload files. No numerical downgrade gate or
program-fingerprint equality is applied to a resource selection. Catalog IDs,
resource payload hashes and known resource path shapes remain mandatory.

The generic client lets Unity Addressables use the official CDN. Legacy scoped
Unity I/O is optional and is disabled in the generic SDK/CDN template. Its fixed
index/import ABI and exact library/input hashes must remain protected when that
feature is enabled. They are not prerequisites for a generic client update.
Supplemental bundle URLs and directories use the actual resource label, with
unchanged full-file integrity and owner checks.
Catalog URL recognition also parses the actual official resource label and
40-hex catalog identity, independently of the template's descriptive defaults.
Switching resources preserves request query/fragment fields and keeps the
selected catalog checksums and installed-member verification intact.

## Runtime and SDK identity

The native observer locates `il2cpp_init`, `il2cpp_init_utf16` and shutdown from
the loaded ELF's bounded dynamic symbol/hash tables. A runtime method is resolved
by its real owner, name, parameter and return types, static/instance ABI and
executable MethodInfo entry. Captured entry prefixes and installed hook prefixes
remain checked under the initialized-VM lease. Shutdown, cancellation and hook
failure retain their fail-stop behavior. Actual module revalidation protects
against replacement without a compiled release Build ID allowlist.

SDK configuration validates fingerprint shape and retains its independent
instance, package, origin, consumer and secret boundaries. Gateway migration can
change a valid fingerprint in either direction while preserving device keys,
account aliases, nonces and clock state. The instance's server master-resource
version is independent of the client descriptor.

## Transactions and limits

After client/resource publication, the local sync operation continues with public
master synchronization, automatic server start and live readiness. An unchanged
client still takes this path. The master-only button uses the same post-sync
transaction. A current START command ID and the loaded JSON master digest/count
must match before the persistent status becomes complete. Failures retain the
post-sync journal and report client commitment separately from master/service
success. The result notification mirrors the durable update page.

The verified master catalog is also published as a signed client resource update
before START and readiness. `MasterResourceSync` checks the cached catalog's full
SHA-256, MD5 and private file metadata, signs the selection with the existing
Keystore identity, and uses the normal resource publication transaction. The
client's active selection and actual catalog pair must match the server master
catalog before completion. Updating master alone can otherwise return reward IDs
that the client's previous resource master does not contain.

The journal records the prior resource pointer and intended selection digest
before publication. A committed retry preserves the rollback slot. Recovery
restores resources only when the active and previous pointers belong to this
operation; it rejects unrelated pointer changes. Resource rollback commits the
restored active pointer before replacing the previous slot so interruption cannot
consume the only recovery pointer. The result reports both client resources and
the server master identity.

Master rollback restores only this operation's resource selection and
master-related files/configuration; it preserves the current database and save
history. Decoder and public catalog
boundaries are documented in [master-sync.md](../server-kit/docs/master-sync.md).

Installation uses a complete session and persisted marker. Preparation, install,
validation and SDK/resource publication must all finish before game entry is
released. Interrupted sessions retain their recovery state. Signature changes,
missing splits, altered payloads, unsafe paths, wrong owners and incompatible
method/Dex/APK structure still fail explicitly. Root sessions request platform
version rollback where supported; Android's install/signature policy remains in
force.

A future official release with compatible structure can be synchronized without
adding a release registry row or rebuilding a version-specific delta adapter.
Changes to the actual APK/DEX/IL2CPP or game API ABI still need an updated
conversion/runtime implementation and new compatibility evidence. Parser or
signature tests do not establish full login, gameplay or all resource contents.
