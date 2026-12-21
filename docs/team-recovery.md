# Back up and restore a Team pair

A recovery point needs **both** the local SQLite evidence and the PostgreSQL [Team store](team-store.md). Use a trusted account and filesystem. Keep a separate protected copy of the complete backup directory. These files contain private original events, notes, grants and history. The scripts provide no encryption or signature.

## Before copying

- Stop all Blue SOC instances using either source and pause imports, jobs and administrative writes. For the demo, use `make team-stop` and wait for shutdown. Run `make team-db` in another terminal to start only PostgreSQL. Leave it running until the recovery checks finish. Use Ctrl-C in that terminal to stop it.
- Check that the selected SQLite and PostgreSQL databases belong to the same working Team installation. The scripts perform sequential copies. They check for other PostgreSQL client sessions before and after the dump. A brief change between those checks, a SQLite writer or a mismatched pair can escape detection.
- Run from the checkout with a built `bin/bluesoc`, Node, and compatible PostgreSQL tools on the trusted executable path. The tools used are `psql`, `pg_dump`, `pg_restore` and `createdb`. Use an existing private parent directory and fresh output names for every run.
- Use only a cluster you control with local authentication on a private socket. The socket directory must belong to this OS account and exclude group and other users. The scripts disable password prompts and pass explicit local connection options. Keep application credentials and the current [access policy](access.md) separately protected. The scripts omit policy files, credentials directories, PostgreSQL roles and unrelated tables. They cannot remove secrets present in raw evidence or analyst text.

## Create a recovery point

For the default Team layout, with the application stopped and PostgreSQL running, use the following command. If you set `BLUE_TEAM_ROOT`, keep it set for maintenance and replace the explicit `.data/team` paths throughout. The scripts derive their default socket and evidence paths from the same variable.

```sh
node ops/team/backup.mjs --out .data/team/snapshot_01
```

The backup reads `.data/team/evidence.db` through the [SQLite backup command](restore.md). It checks the initialized Team version and selects a PostgreSQL custom archive format compatible with that version. It writes the manifest last. Require a successful exit and all three files in the new private directory.

| File | Contents |
| --- | --- |
| `evidence.db` | Verified SQLite copy including committed evidence from the write-ahead log |
| `team.dump` | Metadata, workspace evidence bindings, grants, decisions and attributed history. Version 2 also preserves grant and retention audit records, their identity sequences and the grant triggers and function. |
| `manifest.json` | Version, creation time, row counts and a SHA-256 digest for each data file. Version 2 records the two sequence positions as decimal strings and whether each value has already been used. |

Version 1 copies five selected tables. The manifest lists their counts in the order `meta`, `evidence`, `grants`, `decisions`, `history`. Version 2 appends `grant_audit` and `retention_audit`. It dumps the dedicated `bluesoc_team` schema so PostgreSQL includes the trigger function. Keep unrelated objects out of this schema.

Both versions check column names, order, types, nullability, primary keys and the foreign key linking history to decisions. A partial v1 database without the evidence table is rejected. Unexpected relations or functions, disabled or misdirected grant triggers, unsafe next IDs or a different archive inventory prevent a completed v2 backup. If a check fails, investigate schema drift in a separate copy before retrying.

Keep the files together and safeguard the manifest. Hashes detect accidental changes. An attacker who can replace the manifest can replace the hashes. Restore only trusted archives because PostgreSQL dumps may contain executable SQL.

## Recover to fresh targets

Provision an isolated private cluster or use the existing private cluster. The bootstrap role must be able to create a fresh database owned by the application role. Both roles must already exist. Keep the original application stopped.

```sh
node ops/team/restore.mjs --from .data/team/snapshot_01 \
  --out .data/team/recovered_01 --target-db bluesoc_recovered_01
```

Restore checks both hashes and the archive inventory, restores and verifies SQLite in the new directory, then uses `createdb` with the bootstrap role. The application role loads the archive in one `pg_restore` transaction. For v1, the script creates the empty schema first. The v2 archive creates its own schema. Existing database names and output directories are refused. The script checks the recovered version, counts and, for v2, the trigger bindings and sequence positions before writing `ready.json` beside `evidence.db`. Require both a successful exit and the marker. Archive checks cannot establish whether a function body is trustworthy.

An original v1 pair stays at schema v1 until the current server first starts against the recovered copy. The startup migration records the grants then present as `baseline` entries. Revoked grants remain absent. Older grant changes cannot be reconstructed from a v1 backup. Keep the original pair unchanged for rollback. Use a new backup directory for any subsequent v2 recovery point.

### Verify current access before serving

The restore command puts a private `evidence.db.review-required` file beside the new database **before** restoring data. The new binary refuses to serve or search that copy until a successful Team startup. An interrupted restore without a matching `ready.json` stays locked. Discard the incomplete test pair and repeat with fresh names. Leave both files in place.

An operator must obtain a current checkpoint independently of the backup. Keep the authoritative installation stopped with only PostgreSQL running. Compare the role change journal, active grants, access policy and device revocations with the latest approved records. Then run the following command against that **trusted current source**. Do not generate the reference from the copy being evaluated.

```sh
approval=$(bin/bluesoc team-checkpoint -profile team \
  -access .data/team/access.json -pg-socket .data/team/socket \
  -pg-database bluesoc) && test "${#approval}" = 64
```

Keep that value and the time of the last change in separate trusted storage. Refresh it whenever access changes. The read-only command binds effective PostgreSQL grants and the exact bytes of the private access file. A live Team deployment must also pass `-fleet-dir` with its stopped receiver directory, including its issuer and device registry. Allow an indexed registry to finish closing first. The paired backup scripts above still reject live deployments. A live recovery needs an independent, coordinated cold copy of all stores and receiver files.

For an indexed Fleet registry, `bluesoc fleet-export -fleet-dir RECEIVER_DIRECTORY -file NEW_DIRECTORY` produces a legacy-format receiver registry for a controlled rollback. The legacy registry format is limited to 16 MiB. An oversized registry makes the export fail without truncating data. Stop every receiver before exporting and keep it stopped throughout rollback. Current receivers and export coordinate through a private lifetime lock, and an active receiver prevents export. Older executables do not participate in that lock, so stop them explicitly. Export never replaces an existing destination. If interrupted before publication, a private `.fleet-export-*` staging directory can remain in the destination's parent. Inspect it before removing it. The exported receiver registry alone is not a Team backup. Preserve and verify the corresponding PostgreSQL and SQLite stores with it before any rollback.

If approvals changed, the source is unavailable without a current checkpoint, or you cannot verify the revocation history, leave the recovered pair offline. A digest alone cannot establish freshness. Recover a current approved pair or reconcile the stopped copy under operator review. After validating the reference and keeping other writers stopped, select both recovered targets and supply the reference on first start.

```sh
bin/bluesoc serve -profile team -port 0 \
  -access .data/team/access.json -pg-socket .data/team/socket \
  -pg-database bluesoc_recovered_01 -db .data/team/recovered_01/evidence.db \
  -team-approval "$approval"
```

The check runs before the UI or receiver listens. After successful store initialization the server renames the marker to `evidence.db.reviewed`. Later restarts use the current policy and PostgreSQL as usual. Older manual restores have no marker. Supply `-team-approval` explicitly on those installations. The marker relies on the operator preserving the private directory and using the current binary. It cannot constrain a filesystem administrator or an older server.

Startup compares the restored evidence and rule fingerprints with the pinned workspace digests. Verify a known original event, a case revision, its attributed history and the effective role in each workspace. The ordinary demo still selects its original paths. Stop this trial instance before choosing which pair to operate. Changes made after recovery will be confined to that pair.

## Options and failure handling

| Flag | Default or requirement |
| --- | --- |
| `--socket` | `.data/team/socket` |
| `--port` | `15437` |
| `--user` | `bluesoc`, the application role |
| `--out` | Required new directory for either operation |
| `--db`, `--evidence` | Backup source database `bluesoc` and SQLite path `.data/team/evidence.db` |
| `--from`, `--target-db` | Required backup directory and fresh database name for restore |
| `--admin` | Restore bootstrap role `bluesoc_bootstrap`, used only by `createdb` |

A failed command may leave an incomplete private directory or a newly created database. The scripts never drop an existing database or retry an import in place. Keep partial output isolated and investigate the cause before retrying with new names. Each child process has a two-minute limit. The two stores have no shared commit protocol. Power loss and restoration on another PostgreSQL version remain untested.

## Local check

Build the current server first with `make build`. The two database tests require a private disposable PostgreSQL cluster with a database-creating test role. Use the same socket variables as the [Team store tests](team-store.md). Each test creates and removes two randomly named databases and a temporary directory. Both use short-lived application processes on ephemeral loopback ports. Both database tests skip without the environment variable.

```sh
BLUESOC_TEST_POSTGRES="host=$SOCKET_DIR port=$TEST_PORT user=$TEST_ROLE dbname=postgres sslmode=disable" \
  node --test ops/team/snapshot.test.mjs
```

All three tests passed on macOS ARM64 with PostgreSQL 14.18 and Ubuntu ARM64 with PostgreSQL 16.16. They cover required arguments, a five-table v1 fixture, actual v2 server initialization, restored SQLite Sysmon search output, individual PostgreSQL rows, both triggers and the next IDs. A sequence value of 9007199254740993 survived without rounding. Negative cases include another connected client, occupied destinations, a damaged dump, foreign tables and functions, a disabled trigger, a trigger restricted to one update column, a missing primary or foreign key, a renamed owner column and an ID that would collide. The tests use a single disposable role for both operations.

## Reproduce the Linux migration drill

The [isolated Linux runner](linux.md) accepts an optional second argument pointing to an existing trusted directory with the original v1 release. For example, from the checkout root run

```sh
sh ops/linux/verify.sh desktop-linux "$V1_RELEASE_DIR"
```

Set `V1_RELEASE_DIR` to the directory containing the original `blue-soc-lite-linux-arm64.tar.gz` and `blue-soc-source.tar.gz`. The runner transfers these two files only after disconnecting the container network. [The upgrade script](../ops/linux/upgrade.sh) verifies the pinned SHA-256 values of both archives before extracting just the original server and two backup scripts. A rebuilt archive with different bytes fails this check. Omit the second argument to skip the drill. No previous archive is downloaded.

On PostgreSQL 16.16 the original server recorded two synthetic decisions. After a viewer grant was revoked, the original v1 backup script created a pair. The new restore script reproduced all five tables. On startup, the current server migrated the recovered copy, created two grant baselines, preserved both decisions and denied access to the revoked viewer. The drill reinstated and revoked that viewer through the API. It aged one synthetic history entry, previewed retention and confirmed its removal.

The second backup and restore matched all seven v2 tables, including four grant records and one retention record. On restart the latest history entry and both case notes remained. The viewer was still denied until explicitly reinstated. The next grant audit ID was 5. This exercise used a fresh cluster with separate database creation and application roles. The application owner lacked superuser, role creation and database creation privileges.

## Recovery drill with the running application

A separate drill used a Team demo after two browser edits by an analyst and an administrator. The operator stopped the demo with `make team-stop`, started the private PostgreSQL server with `make team-db` and restored a paired backup to a fresh directory and database on the same cluster. The bootstrap role created the target database. The application role owned the target and had neither superuser nor database creation privileges.

All rows in the five Team tables matched the source, as did the SQLite search results for all eight events. The restored pair passed startup evidence checks on an ephemeral loopback port. A viewer read the case at revision 3 and verified both committed revisions against the original history through the API. Actors, roles, timestamps, decision fields and both notes matched. The SHA-256 digest of an original record also matched its stored digest. The restored application and private PostgreSQL server were stopped after verification. This exercise used the demo's synthetic evidence and existing private authentication policy on one machine.
