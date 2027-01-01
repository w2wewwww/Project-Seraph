# Phone-local backup and recovery

Keep backups in the Termux instance's private `backups/` directory. A logical
database dump contains private player, authentication, save history and retry
receipt records. The scripts do not export these records to shared storage or
copy any official app state. Android app data removal also removes private
backups; a separate explicitly chosen private export remains a user operation.

Exit the coexistence test client, stop its supervisor, then create a backup:

```sh
sh termux/stop.sh --instance "$HOME/.local/share/seraph-android-test"
sh termux/backup.sh create --instance "$HOME/.local/share/seraph-android-test"
```

The backup action temporarily starts only this instance's PostgreSQL when needed,
uses `pg_dump --format=custom --no-owner --no-acl`, then stops the database it
started. A running game/admin worker prevents a snapshot. The archive contains
the full database dump, a SHA-256 manifest and this explicit JSON state list:

- adjustable server clock;
- lottery, exchange, event and pack schedule overrides;
- simulated purchase ledger.

Physical `pgdata`, Windows PostgreSQL files, log files, runtime PIDs, admin/database
service credentials and arbitrary files are excluded. Scheduled state files retain
their original timestamps, offsets and revisions. Configuration is recreated
from the matching kit; manual configuration edits need their own reviewed transfer.
RSA service identity is also separate from the logical backup and must be retained
privately when the client pins its matching public key.

Restore to a new private instance, using the exact master data used by the backup:

```sh
sh termux/backup.sh restore \
  --instance "$HOME/.local/share/seraph-android-restored" \
  --archive /private/path/to/backup.tar.gz \
  --master-source /path/to/matching-server-master \
  --bundle /path/to/android-server-kit
```

Keep the adjacent `backup.tar.gz.sha256` file. SHA-256, bounded member sizes,
member types, exact filenames, duplicate/traversal rejection, state JSON and
master fingerprints are checked before initdb or SQL. PostgreSQL must support
the source dump version. Restore creates a new cluster and new service credentials,
then uses one `pg_restore --single-transaction --exit-on-error` operation. Existing
paths are never overwritten. Failed work and its private logs are preserved; an
incomplete recovery marker prevents the service from starting.

After success, start the new instance and restart the test client. Obtain a fresh
login/process identity and pull before creating new saves. Existing database save
history, retired identities, opaque table tokens, time barriers and retry receipts
are preserved by the logical dump. Restore does not rewrite existing queued-save
creation times or bypass server protection. Use a disposable account to validate
interrupted saves/rewards and recovery before relying on this workflow.

The archive parser and isolation boundaries have synthetic PC tests. An actual
Termux `pg_dump`/`pg_restore` round trip and Android interruption test still need
to be observed; these documents do not assert that they already succeeded.
