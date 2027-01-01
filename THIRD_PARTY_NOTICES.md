# Third-party notices

The root MIT license applies to original Project Seraph contributions. Upstream and third-party files retain their original terms. This repository does not license or distribute the original game's code, data, trademarks, or resources.

| Component | Origin | License / treatment |
| --- | --- | --- |
| Lilypad backend | https://github.com/SeraphArchive/lilypad | MIT; original license preserved at `upstream/lilypad-lilypad-v0.2.0/LICENSE`; project changes are included in this reconciled tree. |
| clientpatch | https://github.com/SeraphArchive/clientpatch | MIT; original license preserved at `upstream/clientpatch-src/LICENSE`. |
| ShadowHook | https://github.com/bytedance/android-inline-hook | MIT; explicit reviewed dependency at commit `854c775c2c3676e57a0f383597ebf420b5204161`; embedded BSD/xDL notices preserved in Android runtime notices and `third_party/`. |
| Android resource bridge | `android/resource-bridge/` | Preserve its component MIT license. |
| Go and Go modules | Module manifests in each Go component | Dependency versions remain in `go.mod`/`go.sum`; collected notices are in `third_party/licenses/`. |
| Android SDK/apksig | Android SDK build tools | External build input; relevant Apache/Android notices retained. |
| Android NDK/LLVM/libc++ | Android NDK | External toolchain; preserve its full notices when distributing native builds. |
| Xposed API 82 | https://github.com/rovo89/XposedBridge | Compile-only API dependency; no Xposed API/framework implementation is packaged in module DEX. |
| LSPosed | https://github.com/LSPosed/LSPosed | External GPL-3.0 runtime prerequisite; the framework implementation is not shipped here. |
| PostgreSQL/Termux runtime | PostgreSQL and applicable Termux packages | External runtime/build inputs; retain their individual notices in a local binary distribution. |
| Il2CppDumper, UnityPy, interoperability tools | Their upstream projects | External/static-analysis dependencies; applicable collected notices and source headers are preserved. |

## Source provenance

The local project archive supplied authored Windows helper projects and upstream source snapshots. The final Android tree additionally includes production lifecycle/routing changes, durable-manager recovery changes, the complete administration bridge, and the r3 helper fixes. See `docs/SOURCE_PROVENANCE.md`.

The archived ShadowHook notices cover its bundled Linux syscall support, xDL, and BSD headers. A fresh build obtains the explicit upstream checkout and must satisfy the existing commit/clean-source checks rather than disabling them.

## Assets and names

Google Pay branding assets in the helper's presentation layer are third-party trademarks, not Project Seraph artwork and not relicensed under MIT. They do not imply endorsement. Other original game assets and extracted game metadata are not included. Follow the applicable upstream branding/license requirements in any redistribution.

## Binary distributions

This source publication does not upload installed APKs or a runtime bundle. If you produce a separate distribution, include the complete notices for every linked or bundled dependency and verify that you have the necessary rights to distribute each asset and runtime component.
