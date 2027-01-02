# Project Seraph

> **Responsible Use Notice**
>
> Please use Project Seraph only for local, personal research, early previews of new versions, battle testing, and similar experimental purposes.
> Respect the game's creators and other players, and help maintain a healthy game ecosystem.

A source-first, self-hosted offline development and preservation toolkit for **Heaven Burns Red**, with Android and Windows components.

Project Seraph combines a local Go game server, an administration and SDK bridge, an Android coexistence launcher, native runtime integration, read-only resource reuse, offline helper modules, and recovery tooling. This repository contains the project's source code and build infrastructure—not a dump of an installed game or a personal server backup.

> **Experimental software.** Back up your own data before changing a local installation. Use only game files and accounts you are authorized to use. Project Seraph is an independent community project and is not affiliated with, endorsed by, or distributed by the game's rights holders.

## Features

- **Local server:** a repaired Lilypad backend with PostgreSQL persistence, signed responses, session and save integrity checks, and administration endpoints.
- **Android coexistence:** the independent `com.heavenburnsred.seraph` client target leaves the original `com.heavenburnsred` installation and its writable data separate.
- **Android runtime integration:** ARM64 native code, observed IL2CPP lifecycle boundaries, explicit method and module validation, and 16 KiB-compatible native packaging.
- **Read-only resource reuse:** a scoped resource broker and adapters that do not expose an entire game data directory or its save databases.
- **OfflineHelper and ShopFix:** in-game helper settings, local schedule synchronization, and separate game-calendar and save-creation clocks.
- **Durable recovery:** checkpoints outside application data, authenticated local configuration, version/hash checks, and explicit refusal of stale repair artifacts.
- **Windows support:** clientpatch-based integration, C# helper projects, PowerShell service management, update orchestration, and diagnostic tools.

## Current source baseline

The imported and reconciled baseline is **`2026.12.31-r3`**; the current maintenance revision is **`2027.01.02-r5`**, completed January 3, 2027. OfflineHelper `0.2.7/51` uses a physical-window **bottom-left** rapid triple tap, verified in the game. ShopFix `0.1.35/49` corrects remaining purchase allowance via explicit Android SKU aliases, while manager `0.5.20/94` supports independently checked offline original-price quotes. ShopFix's entry remains **top-left**. See [shop display repair](docs/android-shop-display-fix.md) for the data boundaries and validation.

| Component | Baseline |
| --- | --- |
| Android manager | `0.5.20`, version code `94` |
| Android OfflineHelper | `0.2.7`, version code `51` |
| Android ShopFix | `0.1.35`, version code `49` |
| Last locally validated Android client program | `6.14.0`, version code `4748` |
| Android native ABI | `arm64-v8a` |

The clock fix covers the real `DeltaCommController.Sync` / `sync` new-packet creation paths as well as `addPushPackets`. The game calendar may be advanced while **new save timestamps remain on the real clock**. Existing queued packet timestamps, server-side save barriers, session checks, and response verification are not silently rewritten or disabled.

The baseline was validated in a local Android installation, and successful game entry was confirmed. Those historical checks are **not** a claim that every gameplay feature, every device, the Windows build, or this repository's CI has been exhaustively tested. See [validation](docs/VALIDATION.md) and [source provenance](docs/SOURCE_PROVENANCE.md).

## Repository layout

```text
android/
  launcher/             Coexistence launcher and client bootstrap entry
  native/               ARM64 bootstrap, lifecycle gates, profiles, and tests
  manager/              Phone-local server and update manager
  update-core/          Signed update contracts and application logic
  resource-bridge/      Read-only resource broker, native client, and adapters
  offlinehelper-lsposed/OfflineHelper source and isolated regression fixtures
  shopfix-lsposed/      ShopFix source, independent clock sampling, and fixtures
  lsposed-shared/       Process-local lifecycle interface declarations
  server-kit/          Administration/SDK bridge, supervisor, and master tooling
  repair-vault/        Durable checkpoint and recovery helper
  packaging/           Manifest, payload, signing, and update-bundle tooling
  scripts/             Android build and deployment helpers
upstream/
  lilypad-lilypad-v0.2.0/  Reconciled local-server source with project fixes
  clientpatch-src/        Windows client integration source
scripts/                 Shared Windows service, update, and test orchestration
tools/                   Windows helper projects and portable build/check tools
recovery/android/        Reference repair scripts; artifact inputs stay local
third_party/             Preserved dependency licenses and notices
docs/                    Architecture, setup, builds, security, and validation
```

The established directory names are retained where existing build scripts use relative paths. Project-wide entry points are documented below; historical component notes may describe earlier milestones.

## Requirements

### Server and source checks

- Git and Python **3.11+**.
- The Go version declared by the relevant `go.mod` files. The reconciled baseline uses **Go 1.26.6**.
- PostgreSQL **16** for integration tests or an actual local server.
- Node.js for the included JavaScript administration/UI checks.

### Android

- An Android SDK with build tools, `android.jar`, and an NDK providing ARM64 compilation.
- JDK, CMake, and Ninja for source builds.
- A compatible rooted Android environment and an installed LSPosed distribution for the helper modules.
- Your own original game installation, resource files, locally generated configuration, and signing material.

The historical Android environment used Android 16, ARM64, and KernelSU. That is a tested baseline, not a guarantee that every ROM or root implementation works.

### Windows

- PowerShell, the .NET SDKs required by the C# projects, and Rust where required by clientpatch.
- Your own Windows game files and generated interoperability assemblies.
- Explicitly configured external build caches and local service settings.

## Getting started

```sh
git clone https://github.com/w2wewwww/Project-Seraph.git
cd Project-Seraph
python3 tools/check_repository.py
python3 tools/run_checks.py --python
```

Build and test the Go modules independently:

```sh
(cd upstream/lilypad-lilypad-v0.2.0 && go test ./...)
(cd android/server-kit && go test ./...)
(cd android/resource-bridge && go test ./...)
(cd android/repair-vault && go test ./...)
```

**Never point integration tests at a live save database.** Some fixtures deliberately create, replace, or delete test records. Use a disposable database. Tests that require PostgreSQL are skipped unless their documented test DSN is supplied.

To build the server binaries without installing them:

```sh
python3 tools/build_server.py --target linux-amd64 --output /absolute/path/to/seraph-build
```

For Android plugins, use the source-only builder and supply external SDK/NDK/API inputs:

```sh
python3 tools/build_android_plugins.py \
  --sdk /absolute/path/to/android-sdk \
  --ndk /absolute/path/to/android-ndk \
  --xposed-api /absolute/path/to/api-82.jar \
  --output /absolute/path/to/plugin-build \
  --unsigned
```

`--unsigned` is for build verification; an unsigned APK cannot update an installed signed module. A real installation needs your own keystore and a password file **outside this repository**. An update must use the original signing identity. See [building](docs/BUILDING.md), [Android setup](docs/ANDROID.md), and [Windows setup](docs/WINDOWS.md).

## What is intentionally not included

- Original game APKs, split APKs, Unity/IL2CPP binaries, extracted game metadata, or downloaded game assets.
- Accounts, saved progress, database clusters, exported saves, or checkpoint archives.
- Signing keystores, private keys, passwords, administration tokens, migration credentials, or OAuth tokens.
- Packet captures, raw request/response logs, runtime memory snapshots, or personal diagnostics.
- Bundled SDK/NDK/JDK distributions, build caches, generated executables, or historical installed repair packages.

Fetch upstream tools from their original sources and generate your own local runtime inputs. Do not upload a working server directory, an installed-client backup, or the private repair vault to an issue, pull request, or release.

## Recovery and safe updates

The scripts in `recovery/android/` are **reference source**, not a ready-to-install binary bundle. They expect a locally prepared repair suite containing matching artifacts and manifests. Historical hashes describe the baseline installation and must not be treated as universal signing identities.

- Default repair operations target the helper modules only.
- Full manager/client restoration is an explicit separate operation.
- Preserve application data, account ownership, the original game, and signing keys.
- Verify package identity, version, signatures, complete split sets, and artifact hashes before installing.
- Do not force downgrades, remove integrity checks, or re-date existing queued saves to hide a failure.

See [recovery](docs/RECOVERY.md) and [security boundaries](docs/SECURITY.md).

## Development and contributions

Read [CONTRIBUTING.md](CONTRIBUTING.md) before submitting changes. Keep generated data outside the source tree, add meaningful regression coverage, and distinguish compilation, isolated fixtures, and actual device observations. The [CI configuration](.github/workflows/ci.yml) uses disposable test services and never deploys to a personal phone or production server.

Report reproducible bugs with sanitized versions, steps, and error codes. For security issues, follow [SECURITY.md](SECURITY.md) rather than posting credentials or raw captures publicly.

## License and acknowledgements

Project-authored code is licensed under the **[MIT License](LICENSE)**. Third-party and upstream code retains its original copyright and license notices; the root license does not relicense those files or any original game content.

Project Seraph builds on [SeraphArchive/Lilypad](https://github.com/SeraphArchive/lilypad), [SeraphArchive/clientpatch](https://github.com/SeraphArchive/clientpatch), ByteDance ShadowHook, and other open-source tools. See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and `third_party/` for attribution and dependency terms. LSPosed is an external runtime prerequisite, not a framework implementation bundled by this source repository.
