# Remove one Lite workspace

By default Lite retains workspace data until a local operator explicitly removes it. No timer or browser endpoint runs this operation. It requires local filesystem access to the SQLite database. The seeded `demo-third-export` workspace is protected.

The workspace removal command refuses service journals. In a local
Services workspace, review **Infrastructure → Storage and retention** for
one service. Lite can expire eligible records by receipt time only after
explicit confirmation. Retained references, case history and fingerprints
have separate rules. See the [console guide](service-console.md) and
[storage limits](KNOWN_LIMITATIONS.md). Team Services keeps its evidence
in the paired stores and does not offer automatic expiry.

## Review the scope

Use the exact workspace ID displayed in the application, such as a local import or reopened review workspace. Replace the example ID and check the database path before running the command.

```sh
bin/bluesoc retention -db .data/lite.db -workspace local-0123456789ab
```

Without a confirmation, the command returns JSON with `workspace`, per-table row `counts`, a SHA-256 `digest` and `purged` set to false. It leaves the workspace intact. The CLI opens the database for writing and can apply schema migrations or create an empty database at a new path.

The counts cover the workspace, events, raw originals, incidents including embedded alerts and notes, history, rule revisions, evaluation runs, frozen regression tests, saved searches and bookmarks, simulation runs and submissions. Counts refer to database rows. A single frozen test row may hold many events.

## Confirm a reviewed removal

**This removes the entire selected workspace.** For recovery, create and protect a [backup](restore.md) first if your retention policy permits it. Use the same database and workspace from the preview. Replace the quoted placeholder with the full lowercase digest only after checking the scope.

```sh
bin/bluesoc retention -db .data/lite.db -workspace local-0123456789ab -confirm 'REVIEWED_DIGEST'
```

The digest binds the workspace ID and all values in the rows being removed, including binary evidence. Changing a note, original record or frozen snapshot invalidates the confirmation even if the counts stay the same. A mismatch requires a new preview. The digest is reproducible and has no expiry. It cannot establish the operator's identity or distinguish identical database copies.

A successful command returns `purged` set to true and the counts removed. The transaction recomputes the digest, removes dependent rows, checks affected counts and foreign keys, and writes a local audit entry. Failure rolls back the transaction. Repeating a removal for an absent workspace returns an error.

## What remains

The independent audit journal retains its entries, including workspace ID, actor, action and time. A successful removal appends `retention.purge` under `local-cli`. Inspect the most recent entries with the original ID.

```sh
bin/bluesoc audit -db .data/lite.db -workspace local-0123456789ab
```

Other workspaces, including promoted copies, remain intact. Remove those separately if required. Backups, original input files, exported case bundles and downloaded handoff reports remain wherever they were saved. Removing SQLite rows provides logical deletion only. Database free pages, filesystem snapshots and storage media may still contain prior data.

## Verification

Run `GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test ./internal/app -run Retention -count=1`. The tests use temporary synthetic databases and check isolation, stale confirmations, cancellation, rollback when the audit write fails, broken foreign keys and reopening after removal. A separate local CLI check via `go run .` exercised preview, invalid confirmation, successful removal and audit retrieval on a temporary database.
