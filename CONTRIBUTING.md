# Contributing to Project Seraph

Thank you for helping improve Project Seraph.

## Before making changes

1. Read the root README, the relevant component documentation, and `docs/SECURITY.md`.
2. Keep original game files, local servers, account data, and signing material outside the repository.
3. Work in a feature branch. Use clear commits and a pull request describing the problem, the change, and its tests.
4. Preserve upstream copyright/license notices and document third-party source changes.

## Development rules

- Keep Android and Windows source paths separate where their ABI, lifecycle, or runtime assumptions differ.
- Native Android payloads must remain ARM64 and 16 KiB-compatible.
- Validate actual method declarations and module ownership; do not assume that a hook installed successfully has been called or has had the intended effect.
- Never remove response verification, session protection, save barriers, complete-payload checks, or account ownership checks merely to make a test pass.
- Game-calendar adjustments must not re-date existing queued saves.
- Read-only resource reuse must not expose a whole application directory, another account's data, or save databases.
- Default maintenance operations must not clear data, import an old save, initiate a purchase, or deploy to a phone automatically.

## Tests

Run `python3 tools/check_repository.py` and the checks appropriate to your change. See `docs/BUILDING.md` for Go, Python, native, Java, and Windows commands.

Use a disposable PostgreSQL database for integration tests. Do not run fixtures against a real save. Keep Android runtime tests isolated from the game process unless a deliberate, documented device test is required.

Report results accurately: distinguish source/format checks, compilation, synthetic fixtures, integration tests, and actual device observations. Include failing cases and limitations.

## Pull requests and bug reports

Describe:

- Component and version/commit.
- Expected and actual behavior.
- Minimal reproduction steps.
- Sanitized error codes and relevant environment details.
- Tests executed and tests not executed.

Do not attach keys, tokens, passwords, account exports, original game files, packet captures, full request/response bodies, or unreviewed logs. Security reports belong in the private reporting process described in `SECURITY.md`.

By submitting a contribution, you agree that your original contribution is available under this project's MIT license, without changing the licenses of any third-party code.
