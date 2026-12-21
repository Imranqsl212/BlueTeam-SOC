# Upgrades and rollback

Never test an upgrade against the only working installation. Keep the original data and binary until a restored copy passes the relevant workflows.

## Lite

1. Stop only the Blue SOC instance being upgraded.
2. Copy the SQLite database and its side files while the process is stopped. Record a SHA-256 digest and restrict access to the copy.
3. Extract the candidate into a new directory and verify its published checksum through an independently trusted channel.
4. Restore the copied database to a disposable path. Start the new binary against that copy on a different loopback port.
5. Verify health, workspace counts, evidence detail, cases, saved tests, audit, import, backup, and restart.
6. If verification fails, stop the candidate and return to the prior binary plus the untouched original database. Do not open a database already changed by a newer schema with an older binary unless its documented rollback explicitly supports that path.

## Team schema v2

Read [Team store migration](team-store.md) and [paired recovery](team-recovery.md) first. Take matching stopped-state SQLite and PostgreSQL backups. Restore both into fresh isolated targets, start the candidate against the restored pair, and inspect the read-only access reconciliation report. A legacy v1 baseline is incomplete historical evidence and must not silently grant access. Reject divergent, conflicting, or incomplete schemas rather than repairing them automatically.

## Endpoint preview

The endpoint has no signed update channel or service installer. Stop the foreground process, retain its private state/spool, replace the verified local binary manually, run `--status`, and restart it. Roll back to the prior binary if the state schema remains supported. Do not copy one device state to another host.

## Candidate rule

An interrupted migration, rollback, restored authorization, historical revoke, evidence reference, and audit continuity must be verified before an upgrade is advertised. Record the exact previous version, candidate digest, OS/architecture, commands, observed result, and limitation in the release gate register.

## Remove a source installation

In the checkout that started Lite, run `make stop` and close the browser tab. A standalone process started without the Makefile control socket stops with Ctrl+C. Keep a [tested backup](restore.md) of anything you need. A source checkout keeps generated binaries in `bin/`, client output in `web/dist/`, dependencies in `node_modules/` and build caches in `.work/`. These can be rebuilt. The demo installs no background service.

Remove a disposable checkout only after checking for unsaved source edits, backups, imported evidence and custom database paths. Deleting `.data/lite.db` discards cases, notes and tests. A custom database or export outside the checkout remains there. Clear site data for the local origin to discard browser preferences.

For Team, stop the matching instance with `make team-stop` or the original foreground launcher. Retain [paired backups and revocations](team-recovery.md). Deleting the web client leaves the PostgreSQL records and endpoint state in place. Stop and revoke any enrolled devices separately using the [removal procedure](endpoint-install.md).
