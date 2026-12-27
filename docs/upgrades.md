# Upgrades and rollback

Never test an upgrade against the only working installation. Keep the original data and binary until a restored copy passes the relevant workflows.

## Lite

For installed Lite, follow the [backup and restore instructions](lite-preview.md#keep-your-evidence-through-an-update). Stop the selected instance and preserve the full installation. Record the digest of the backup and keep it private. If you enabled Fleet, preserve the receiver identity, workspace and address together with the database.

Verify the new archive against an independently trusted checksum before extracting it. Restore into a fresh directory and check health, workspace counts, evidence, saved tests, notes, audit, import, backup and restart. For rollback, stop the new build and put the original installation back at its original path. Keep the updated copy separate.

## Moving a copy from RC2 to the local Services candidate

Start with a private, stopped copy. Check existing investigations in that
copy before adding a service. Retain the old program and an untouched,
restorable data set. The candidate creates additional SQLite tables and
indexes when a service workspace is created or reopened for writing. Existing case links and saved rule tests must
survive a restart. Use a new service workspace for approved readers.
An older program does not understand these service records.

For a [single site](service-vps.md), keep the separate data directory,
authorized inputs, state of the local recipient and access material
together. For [Team Services](team-services-operations.md#copy-and-recover-the-stopped-set),
stop every writer first. Use that deployment's paired copy procedure and an
independent access checkpoint. The general Team snapshot tool will refuse
a live journal. Review current grants and revocations before reconnecting.
Older API cases without a stored comparison retain their observations and
show the missing baseline explicitly.

For rollback, stop the candidate, preserve new evidence separately and
restore the original program with its original copy. Do not point an older
program at a partially migrated directory. Verify a matching case, rule
revision, note, audit event and device authorization before resuming.

## Team schema v2

Read [Team store migration](team-store.md) and [paired recovery](team-recovery.md) first. Take matching stopped-state SQLite and PostgreSQL backups. Restore both into fresh isolated targets, start the candidate against the restored pair, and inspect the read-only access reconciliation report. A legacy v1 baseline is incomplete historical evidence and must not silently grant access. Reject divergent, conflicting, or incomplete schemas rather than repairing them automatically.

## Endpoint preview

Keep the [agent and collector together](endpoint-install.md). Preserve the original installation, its installer and its private state. Do not move one device's identity to another host.

1. Stop the old foreground pair. Inspect the local queue. If delivery is authorized, drain the pending rows and confirm an exact zero pending count. Preserve the state directory separately from `tools`.
2. On Linux or macOS use the verified new installer to run `./bluesoc-setup update -from ./tools -dir ./next`, then `./bluesoc-setup verify -dir ./next`. If interrupted, use the same installer with `recover -from ./tools -dir ./next`. If the target differs, keep both directories and use a fresh destination.
3. Check the new pair with `./next/bluesoc-agent status -state ./device`. Review scope and pause state before restarting. Keep only one pair active with that device identity. For rollback stop and drain the new pair, then use the verified original pair. Agent 0.1.0 ignores the newer pause marker.

## Candidate rule

An interrupted migration, rollback, restored authorization, historical revoke, evidence reference, and audit continuity must be verified before an upgrade is advertised. Record the exact previous version, candidate digest, OS/architecture, commands, observed result, and limitation in the release gate register.

## Remove a source installation

In the checkout that started Lite, run `make stop` and close the browser tab. A standalone process started without the Makefile control socket stops with Ctrl+C. Keep a [tested backup](restore.md) of anything you need. A source checkout keeps generated binaries in `bin/`, client output in `web/dist/`, dependencies in `node_modules/` and build caches in `.work/`. These can be rebuilt. The demo installs no background service.

Remove a disposable checkout only after checking for unsaved source edits, backups, imported evidence and custom database paths. Deleting `.data/lite.db` discards cases, notes and tests. A custom database or export outside the checkout remains there. Clear site data for the local origin to discard browser preferences.

For Team, stop the matching instance with `make team-stop` or the original foreground launcher. Retain [paired backups and revocations](team-recovery.md). Deleting the web client leaves the PostgreSQL records and endpoint state in place. Stop and revoke any enrolled devices separately using the [removal procedure](endpoint-install.md).
