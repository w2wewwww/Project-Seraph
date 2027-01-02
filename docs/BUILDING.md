# Building and testing

## Source checks

```sh
python3 tools/check_repository.py
python3 tools/run_checks.py --python
python3 tools/run_checks.py --java  # requires a JDK; no Android UI or game process
```

Real-APK tests require explicit external `--inputs`, `--old`, or `--new` paths and are reported as skipped in source-only CI. External Il2CppDumper/IDA/Ghidra tool distributions and their generated templates are not bundled; obtain those analysis dependencies separately for the appropriate runtime.

On Android shared storage/FUSE, Go may reject file locks with `function not implemented`; run source tests from a clean ext4 workspace rather than weakening locking.

Use the Go version declared in each component's `go.mod`:

```sh
python3 tools/run_checks.py --go --go-bin /absolute/path/to/go
```

The repair-vault unit fixtures intentionally require root-owned temporary checkpoint metadata. Run them only in an isolated root test workspace; CI does this explicitly with `sudo` and never against a phone's real vault. Do not relax the production owner checks to make an unprivileged test pass.

PostgreSQL integration fixtures require a disposable database. The backend uses `LILYPAD_TEST_DSN`; do not set it to a live server database. Unconfigured integration tests skip rather than touch personal state.

## Server binaries

```sh
python3 tools/build_server.py --target linux-amd64 --output /absolute/path/to/build
python3 tools/build_server.py --target windows-amd64 --output /absolute/path/to/build-windows
python3 tools/build_server.py --target android-arm64 --output /absolute/path/to/build-android
```

The builder does not initialize a database, start services, install APKs, or read signing keys. The repair-vault checkpoint helper is a Linux/Android component and is excluded from the Windows binary set. Android Go binaries use the existing 16 KiB-compatible link alignment setting. You must separately supply PostgreSQL/runtime packaging inputs for a complete phone-local deployment.

## Android helper modules

1. Install your own Android SDK, NDK, JDK, CMake, and Ninja outside the repository.
2. Obtain the compile-only Xposed API and verify its pinned checksum:

   ```sh
   python3 tools/fetch_xposed_api.py --output /absolute/path/to/cache/api-82.jar
   ```

3. Build from source without using a game APK:

   ```sh
   python3 tools/build_android_plugins.py \
     --sdk /absolute/path/to/android-sdk \
     --ndk /absolute/path/to/android-ndk \
     --xposed-api /absolute/path/to/cache/api-82.jar \
     --output /absolute/path/to/plugin-build --unsigned
   ```

For signed output, omit `--unsigned` and supply `--keystore`, `--password-file`, and optionally `--alias`. Both signing inputs must remain outside this repository. Do not invent a new key to overwrite an installed application. The source builder verifies native ELF alignment, module-only DEX classes, native ZIP offsets, and APK v2/v3 signatures for signed output.

The native module CMake definitions retain `libm`, `--no-undefined`, relocation hardening, and 16 KiB alignment. Use an actual Android NDK. Historical Alpine host-driver compatibility recipes are not a replacement for that toolchain, and must not introduce dummy Fortify/stack-protector definitions.

## Android bootstrap

The production source is reconciled in `android/native/`. Fetch the exact reviewed ShadowHook source into an external cache:

```sh
python3 tools/fetch_shadowhook.py --output /absolute/path/to/cache/shadowhook
```

Configure CMake with your NDK toolchain, `ANDROID_ABI=arm64-v8a`, and the explicit `SERAPH_SHADOWHOOK_SOURCE_DIR`. The historical production configuration includes:

```text
SERAPH_RUNTIME_INIT_OBSERVER=ON
SERAPH_SDK_ONLY=ON
SERAPH_GAME_API_REDIRECT=ON
SERAPH_TARGET_DIAGNOSTICS=OFF
SERAPH_NATIVE_ENTRY_DIAGNOSTICS=OFF
```

Retain the pinned clean-source, declaration, lifecycle, and complete-payload checks. A program-specific profile is an explicit external build input; do not fabricate one or infer support from a version string alone.

## Android manager and client packaging

The existing `android/manager/build.ps1`, `android/scripts/`, and `android/packaging/` code require explicit external inputs: a server bundle, Android/PostgreSQL runtime, authorized master resources, a matching client template, and signing material.

The final durable manager source includes `RepairArchive` and the recovery helper. The manager builder explicitly requires `-RepairIdentityPath` and `-RepairVaultBinary`, verifies that they match the client template, packages the recovery identity/helper, and generates the corresponding compile-time digest. Historical build identities and private checkpoints are installation-specific. Generate a complete matching identity/template/helper set for a new build rather than transplanting an unrelated user's private archive.

No original game payload, signing certificate private key, or master-resource archive is included in this repository. A manager/client build is therefore intentionally not a one-command download of a complete game.

## Windows

The C# project files and clientpatch source declare their required frameworks and toolchains. Use the documented PowerShell entry points and external game/interoperability inputs. See `WINDOWS.md` for component boundaries.

## CI

CI runs publication/source checks, Python tests, and Go tests against a disposable PostgreSQL service. It does not operate a phone or access a personal runtime. The optional manually requested Android plugin build uses external SDK/NDK inputs and produces unsigned verification artifacts only.

Historical local validation is documented separately in `VALIDATION.md`; do not claim a new CI run passed until its actual result is available.
