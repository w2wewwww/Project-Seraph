# Windows setup and tooling

Project Seraph includes the authored Windows support code restored from the project source archive:

- `upstream/clientpatch-src/`: clientpatch integration and manager source.
- `tools/offlinehelper/` and `tools/shopfix/`: C# helper implementations and tests.
- Other `tools/` subprojects: local interoperability, master-data, UI, and diagnostic utilities.
- `scripts/`: shared server management, resource/update orchestration, and regression helpers.

## Build inputs

Use the framework versions declared by each `.csproj` and the Rust toolchain declared by clientpatch. Supply your own original game installation and generated interoperability assemblies. Set `SERAPH_GAME_ROOT` or pass `-p:SeraphGameRoot=C:\\path\\to\\your\\game` when building the helper projects; no generated game assembly is bundled. Those inputs are neither committed nor downloaded automatically by this repository.

The historical PowerShell workflows use explicit Windows cache paths. Override them with your own external directories, and review the relevant parameters before running a deployment script. Outputs, captures, credentials, and runtime state must stay outside source.

## Shared backend

`upstream/lilypad-lilypad-v0.2.0/` is the reconciled shared local game backend, and `android/server-kit/` also contains the cross-platform administration bridge. The service scripts use a shared backend source/bundle contract rather than treating the Android administration bridge as the game server.

## Safety

Keep Android and Windows installation state independent. Do not deploy a phone test build to a PC production service or overwrite a game installation by guessing package/signature compatibility.

Diagnostic and helper source is included for development, not as a promise that every historical probe is a supported feature. Preserve account/session checks and the original payment-confirmation flow; do not use debug hooks to initiate purchases or bypass an official service's authentication.

See the component READMEs and `BUILDING.md`. This initial publication does not claim a fresh full Windows build or device test.
