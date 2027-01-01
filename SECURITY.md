# Security policy

## Reporting a vulnerability

Do not publish exploitable details, signing keys, account credentials, or raw captures in a public issue.

Use GitHub's private vulnerability reporting feature when it is enabled for this repository. If it is unavailable, contact the repository maintainer through an existing private channel before sharing sensitive details. Do not send a complete working server backup.

Provide a minimal reproduction, affected source version, expected boundary, and sanitized evidence. The project is experimental and does not promise a fixed response or remediation deadline.

## Scope

Relevant boundaries include:

- Account/session ownership, request replay, save integrity, and checkpoint recovery.
- Local SDK authentication and signed responses.
- Android package/signer identity and native method ownership.
- Resource-broker path/FD isolation and arbitrary file access.
- Update manifests, complete split sets, downgrade refusal, and private-key handling.

## Safe operation

Keep services on loopback unless you have explicitly designed and reviewed another access model. Use independently generated local credentials and do not reuse official-service credentials.

Neither the source tree nor GitHub issues/releases are a backup location for database clusters, saves, private signing material, or game resources. See `docs/SECURITY.md` for the development security model.

## Support status

The current imported source baseline is documented in `project-version.json`. Older repair snapshots are historical references and must not be used to silently replace newer verified components. Security fixes should be applied to the current main branch and described in the changelog.
