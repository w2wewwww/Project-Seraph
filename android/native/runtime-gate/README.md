# IL2CPP runtime initialization observer

This observer is independent of game release names, Build ID allowlists and
saved initialization RVAs. It remains ARM64 Android code and uses the reviewed
ShadowHook v2.0.1 backend. The backend version/source checks protect the hook
implementation rather than selecting a game release.

## Module and export discovery

The linker callback inspects only the supplied loaded module and its program
headers. `elf_exports.h` resolves owned function exports from PT_DYNAMIC,
DT_SYMTAB/STRTAB and bounded SysV/GNU hash tables. It validates mapped ranges,
function ownership, alignment, symbol uniqueness and executable prefixes.
No loader call, VM call, section table or release-specific RVA is needed there.

The observer attaches to the real IL2CPP initialization and shutdown exports.
It preserves the original call and return value, permits runtime work only after
a positive initialization witness and protects reads with a lease. Actual module
identity is retained for revalidation. It is not compared with a compiled game
Build ID. Late arm, uncertain ownership, cancellation and shutdown remain
explicit states; rollback keeps already-installed hooks under ownership checks.

## Runtime methods

Preinit saves the actual module view. After successful IL2CPP initialization,
SDK and transport methods are found by the current managed declarations, exact
parameter/return types, owner and static/instance ABI. `runtime_method.h` captures
the executable MethodInfo pointer and pristine entry prefix from the actual RX
mapping. Installed hook prefixes and method pointers are read back. Tokens,
codegen slot tables and entry RVAs from historical profiles do not admit or
reject a new game release.

The current ARM64 MethodInfo entry layout and supported managed declarations are
real ABI assumptions. A incompatible method/runtime structure is rejected;
removing a release allowlist does not authorize applying an old pointer or hook
to a different ABI. Failure to establish required SDK protection after a positive
init witness retains fail-stop behavior.

## Verification

`-VersionBuildFixture` builds dynamic ELF/hash-table, MethodInfo, resource-label
and SDK configuration parser fixtures. `-ApiRedirectBuildFixture` adds URL/cache
boundaries. Those fixtures use synthetic bytes and independent temporary files.
They do not establish actual Unity initialization or business API compatibility.
The version decoupling report records compilation, real APK parser checks and
actual device evidence separately.

Use `-ProgramDescription` to generate descriptive build metadata from an actual
APK descriptor without registering a release. The generic manager template
uses real loaded exports/method entries, and does not require the legacy scoped
Unity resource I/O profile. Exact ABI/content protections for explicitly enabled
legacy resource imports remain separate.
