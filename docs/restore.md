# Back up and restore Blue SOC Lite

A database backup contains **all workspaces and unsanitized evidence**, including original records, notes, saved tests and local activity history. Keep it in a private directory on a trusted local filesystem. Lite adds no encryption or signature. For sharing a reviewed case, use a [sanitized case bundle](../internal/bundle/README.md).

## Create a backup

For a [Lite installation](lite-preview.md#keep-your-evidence-through-an-update), the database is `~/.blue-soc/data/evidence.db` on macOS and Linux or `%LOCALAPPDATA%\BlueSOC-Lite\data\evidence.db` on [Windows x64](../ops/windows/RUN.md). If Fleet is enabled, also preserve the matching `receiver` directory and original launch settings while Lite is stopped. A database backup alone cannot recover device enrollment.

The following examples use a source checkout with a built binary and an initialized demo database. Choose a new backup name each time.

```sh
bin/bluesoc backup -db .data/lite.db -file .data/backups/snapshot-01.db
```

The command opens the current database read-only. SQLite copies committed pages, including committed changes in the write-ahead log. If writes keep interrupting progress, stop the local service and retry when idle. Store a protected copy on separate storage if you need recovery after disk failure.

## Restore to a new location

Use a trusted backup created locally. Choose a new path in a directory you control. Keep the original and the backup until you have verified the restored data.

```sh
bin/bluesoc restore -file .data/backups/snapshot-01.db -db .data/recovered/lite.db
bin/bluesoc search -db .data/recovered/lite.db -workspace demo-third-export -query 'id=e06'
```

For the seeded demo, check that the returned event ID is `e06` and the host is `LAB-01`. Use the intended workspace and a known event ID for your own data. Search output can contain private fields. If the restored workspace has a regression, run `bin/bluesoc test -db .data/recovered/lite.db -workspace demo-third-export` to check the latest saved test. The default `make demo` still uses `.data/lite.db`. To inspect the restored copy explicitly, start `bin/bluesoc serve -db .data/recovered/lite.db -port 0` and use the printed URL. Serving opens the copy for writing and seeds a demo workspace if absent.

## Guarantees and limits

- Restore supports Lite schemas 1, 2 and 3. Older schemas migrate to 3 on the staged copy. The input file stays at its original version. Backup expects the current schema.
- Both operations stage in a private temporary directory beside the destination, verify the copy, sync it and publish by hard link. The staged file uses mode `0600` on macOS and Linux. Windows creates it with a protected access control list for the current user. Existing files, symlinks and SQLite sidecars at the target are refused. Choose another filename if the target is occupied. A filesystem without hard links cannot complete publication.
- Checks include SQLite integrity and foreign keys, required tables, record JSON, event identities, UTC event times and SHA-256 digests of original records. These checks detect some corruption. They cannot establish who supplied a database or validate every analyst decision. Never use restore to open an untrusted file.
- A forced interruption can leave a private `.bluesoc-snapshot-*` directory. Treat it as sensitive and recover only from a successfully published file. Disk failure and power loss were outside the local tests.

## Verified locally

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test ./internal/app
```

The package tests copied a live SQLite database in WAL mode to a fresh temporary directory, reopened the restored database read-only, compared the event set and a raw record, and reproduced the saved match `e06`. Tests also covered concurrent publication, schema migration, cancellation, altered evidence and malformed input. A separate CLI check restored an empty schema 1 database, created a backup, restored it to a new path and searched the result. A repeated restore refused to overwrite that path and exited 2.
