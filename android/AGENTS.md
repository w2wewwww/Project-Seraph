# Seraph Android implementation

This directory is the Android implementation. Keep it independent from the existing
Windows loader, manager, service configuration and deployment.

- Keep the official `com.heavenburnsred` app, resources, account state and saves intact.
  The coexistence app uses `com.heavenburnsred.seraph` and its own writable data.
- Use isolated test server/database data for implementation verification. Do not
  automatically copy official account state or deploy changes to the PC production service.
- Shared source resources are read-only. Restrict access to verified resource files;
  never map the original entire `files` tree or its DeltaComm databases.
- Resolve paths from explicit parameters, Android APIs or this project. Keep downloaded
  toolchains, game binaries, signing keys, generated APKs, captures and runtime outputs
  outside source. Use the configured build cache, preferably on E: in this workspace.
- Native libraries must target Android ARM64 and retain 16 KiB ELF/APK alignment.
  Do not reuse Windows RVAs, x86 instructions or platform SDK entry points.
- Treat program/resource versions and fingerprints as actual payload descriptions,
  without release allowlists or numeric downgrade gates. Keep signature, full payload
  integrity, actual native method ABI, session protection, queued-save timing and
  complete failure reporting. Installing a hook is distinct from observing its effect.
- Test meaningful parsing, isolation, FD and protocol boundaries. Record actual device
  checks separately from compilation and synthetic tests.
- Preserve third-party licenses. Do not redistribute original game binaries as source.

Subdirectories are owned concurrently during implementation: `native` for client
runtime, `resource-bridge` for the read-only resource broker, `server-kit` for phone
service management, and `packaging`/`scripts` for APK/toolchain orchestration.
