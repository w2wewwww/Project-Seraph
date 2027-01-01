# Development security boundaries

## Data classification

**Publishable:** reviewed source, tests with synthetic data, public interfaces, configuration templates with placeholders, source provenance, dependency versions, and licenses.

**Local/private:** accounts, credentials, saves, complete rejected packets, database/checkpoint archives, signing keys/passwords, raw captures/logs, installed-client backups, and runtime memory snapshots.

**Not distributed here:** original game binaries, extracted game metadata, and downloaded game resources.

## Authentication and integrity

Retain local SDK authentication, account ownership, response signatures, request replay protection, complete-payload checks, save write barriers, and baseline hashes. An adjusted game calendar does not authorize future-dated save creation or resurrect retired sessions.

## Native and filesystem boundaries

- Never infer a live VM from a loaded library alone.
- Resolve and validate actual method signatures and native module ownership.
- Forward original calls according to their real ABI and keep ownership separate between bootstrap and helper hooks.
- Do not acquire a raw Unity hook to hide another owner's conflict.
- Keep managed calls inside proven live callbacks; Java workers submit immutable HTTP samples, not IL2CPP operations.
- Restrict resource access to approved read-only files/descriptors; reject unsafe paths, links, ownership, and broad directory mappings.

## Builds and CI

Signing material stays in external private storage. CI uses disposable data and unsigned verification builds; it never deploys to a phone. Prefer explicitly pinned dependencies and least-privilege job permissions.

`tools/check_repository.py` rejects common private/binary artifacts and credential formats, but automated scanning is not a substitute for review. Never upload an unreviewed runtime tree just because a scanner found no match.

## Reports

Use the private process in the root `SECURITY.md`. Share minimal sanitized evidence rather than a real account's logs, packet bodies, or keystore.
