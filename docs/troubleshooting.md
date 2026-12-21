# Troubleshooting

## The server starts but a remote machine cannot connect

`127.0.0.1` is reachable only from the same machine. Use it for same-host evaluation. Do not expose the Lite database or dashboard by opening a firewall or forwarding a router port. An authorized device needs an explicitly configured [Fleet receiver](PLATFORMS.md#connect-a-device) on a reachable private interface. Both Lite and Team Fleet support this option. Keep the dashboard on loopback.

## Operations shows unavailable instead of zero

Unavailable means the server cannot establish the measurement. Check the source snapshot note, last accepted event, checkpoint, clock warning, queue state, and live connection separately. Do not interpret a disconnected source, stale checkpoint, partial search, or failed import as all clear.

## Live delivery asks for resynchronization

The saved cursor belongs to a missing or different evidence snapshot. Review the stored workspace first, then use the explicit resynchronize action. The client never resets a rejected cursor silently.

## File follow stops after rotation or truncation

The committed prefix no longer matches. Preserve the file and checkpoint, inspect the generation change, and choose a new reviewed source alias or a fresh workspace. Do not edit the checkpoint or restart from zero silently.

## The endpoint misses a process

Collection is polling-based. Increase the lifetime of a harmless verification process beyond the configured interval, confirm `process_visibility`, check private state permissions, available disk, and the bounded spool. A simulated row does not prove OS observation.

## A release check exits nonzero

- Exit 1: the register is valid but a required core gate is unresolved or PASS evidence is stale.
- Exit 2: the register or evidence is malformed, missing, empty, unsafe, symlinked, contradictory, or from the wrong requested revision.

Run `go run ./cmd/release-check -file docs/release-gates.json -root . -max-age 168h` for the detailed JSON result.

## Build or browser checks fail in a restricted environment

Use the project-local caches and follow [the quickstart](quickstart/README.md). Loopback binding, browser launch, and dependency downloads may require host permission even when the product itself stays local. A sandbox failure is not a product PASS; rerun the same command in an authorized isolated environment and record the distinction.

## Team data or access looks inconsistent

Stop writes, preserve paired backups, and run the read-only reconciliation as an administrator in the affected disposable restore. Never grant a missing role automatically. See [Team recovery](team-recovery.md) and [retention](team-retention.md).

For security-sensitive failures, follow [SECURITY.md](../SECURITY.md) and use only synthetic reproductions.
