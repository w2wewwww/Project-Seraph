# Architecture

## Components

Project Seraph keeps server state, client integration, resource access, and administrative operations separate.

```text
Android / Windows game integration
  ├─ local game API → Lilypad → PostgreSQL
  ├─ local administration/SDK API → server-kit bridge
  ├─ Android runtime → observed IL2CPP lifecycle + native integration
  ├─ Android resource I/O → scoped read-only resource broker
  └─ local helper modules → immutable scope/clock samples

Android manager
  ├─ native-host lifecycle and server supervision
  ├─ verified client/update templates and complete-payload checks
  └─ durable checkpoints outside ordinary application data
```

Lilypad is the shared local game backend. `android/server-kit` provides administration, SDK bridging, master-data synchronization, and supervision; it is not a substitute implementation of the game protocol. The Windows scripts use the same backend source contract.

## Android lifecycle and hook ownership

The coexistence client has an independent package and writable data directory. Original game data must not be merged into that state implicitly.

The native bootstrap owns its lifecycle/routing hooks. OfflineHelper observes validated bootstrap proxies rather than racing for raw Unity request entries. ShopFix subscribes through a process-local C ABI and owns only its feature hooks in the established engine.

A hook being present is not proof of a successful game call. Initialization, live VM permits, declaration checks, module ownership, original forwarding, and actual request-origin observations are separate evidence.

## Two time domains

The adjusted game calendar controls local schedules and calendar-dependent behavior. New save creation uses the authenticated server's real clock. The r3 boundary covers `Sync`, `sync`, and `addPushPackets` because the leaf creation method may be inlined.

Existing queued saves retain their original timestamp. Server-side future-time checks, write barriers, baseline hashes, and session checks stay active. Missing real-clock evidence must not silently produce a future-dated new packet.

## Resource isolation

The broker serves only approved read-only resource files and scoped descriptors. It must not grant access to arbitrary application files, another account's writable state, or save databases. The clone keeps cache metadata and incremental downloads separate.

## Recovery

Recovery identities and matching signatures bind checkpoints and binaries to a local installation. Private archives live outside the source tree and ordinary application data. Healthy current data is not overwritten with an older checkpoint merely because a repair script exists.

The GitHub repository provides code and reference scripts, not an account backup or a universal signed repair package.
