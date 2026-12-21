# Shared decisions on a fixed evidence snapshot

Team is an opt-in profile. The application authenticates actors with a private [access policy](access.md). PostgreSQL stores the workspace grants, evidence fingerprints, case decisions and revision history. Each node still needs an identical, frozen SQLite evidence snapshot. Keep Team snapshots separate from writable Lite workspaces. Private Lite decisions stay local.

## Startup and access

1. Use a dedicated PostgreSQL database accessible through a private local Unix socket. The service role needs ownership of its database and schema for migrations. Keep other writers and untrusted schema owners out. The package accepts a caller-supplied pool and returns generic storage errors.
2. Use explicit workspace IDs for every actor, including administrators. Each actor and workspace pair has one case-sensitive role. The app checks both the authenticated policy and the stored grant. An absent grant or a different role denies the request.
3. Startup serializes migration with a transaction lock. Schema v2 adds `grant_audit` and `retention_audit` to `bluesoc_team.meta`, `grants`, `evidence`, `decisions` and `history`. Unknown versions stop migration. Each configured workspace gets a SHA-256 digest of its stable evidence and rules. A mismatched digest stops activation. The first accepted pin persists even if a later workspace fails. Review the snapshots independently before commissioning the first node.
4. The first successful seed saves all grants and the initialization timestamp in a single transaction. Subsequent starts preserve database grants, including revocations. Changing the policy file alone cannot add a PostgreSQL grant. An operator manages policy files across nodes. A Team administrator can revoke, restore or synchronize the corresponding grants in Data.

After restoring a pair, an administrator can use `GET /api/v1/team/reconcile` in each granted workspace to compare effective grants with the journal from one repeatable, read-only snapshot. The report identifies missing, inconsistent and conflicting entries. A v1 migration's `baseline` rows establish membership only at migration time; the report marks that history incomplete. Review findings against current approvals and policy before any manual change. Reconciliation never grants access automatically.

## Migration and journal guarantees

Before the first v2 startup, stop all writers and create a [paired v1 backup](team-recovery.md) using the existing release. Preserve the matching executable and access policy separately. Restore the pair to new targets and verify the grants before enabling the new application. Do not mix v1 and v2 writers.

On startup the database owner takes a transaction-level migration lock. A new installation creates the base tables, upgrades them and then seeds fresh roles. Migration of an existing v1 schema validates the table structure and inserts one **baseline** row per surviving grant. A baseline proves membership at migration time only. Earlier changes cannot be reconstructed. The original seed marker is preserved, including when every grant was revoked. Fresh installations record **seed** instead. Opening v2 again checks the schema, trigger wiring and identity positions. It does not duplicate entries.

Changes use row triggers for insert, update and delete. The journal captures the subject, scope, operator, PostgreSQL login, old and new roles, UTC time, action and reason. A failed journal write rolls back the grant. No-op role updates are ignored. Changing the identity columns or truncating the grants table is rejected. To move a membership, revoke it and issue a new grant. Direct database owners can change schema, supply session metadata or edit history. Neither audit table provides tamper resistance.

Migration errors roll back the schema transaction. After a successful upgrade there is no in-place downgrade. To recover the earlier version, stop the new application, preserve the current pair, restore the original v1 backup into fresh targets, reconcile any later revocations and verify with the preserved v1 executable. Later decisions must be reconciled separately.

## Live event storage

New PostgreSQL live journals use 16 hash partitions of `bluesoc_live.events` keyed by workspace. Each partition has separate data and index files. Expanding one file no longer requires every workspace to wait for the same relation to grow. Two workspaces can still share a partition or wait on the same disk. The fixed count bounds catalog growth without creating tables when another workspace binds.

The logical live schema stays at version 1. Both unique keys include the workspace. The case history foreign key still targets the workspace and position. The head lock, immutable bytes, publication check and receipt boundary are unchanged. Startup accepts a complete partition set or the earlier single table. A missing partition fails the binding check. Existing single-table journals stay in place and do not gain physical separation on upgrade. No live data conversion runs on startup.

Keep all partitions and their indexes with the parent when restoring a live deployment. The live recovery test dumps and restores both PostgreSQL schemas and verifies the journal and case history. The paired snapshot workflow for fixed evidence does not support live receivers.

## Case changes

All four roles may read decisions in granted workspaces. Analysts and admins can update them. The case key combines workspace and case ID. First view binds the ordered event and alert references, source, host, user and time window. A batch read accepts one workspace and checks all case fingerprints in one transaction. Any mismatch fails the whole batch. A new Team case starts open at revision 1 with no owner or notes.

Submit the displayed revision with at least one of `owner`, `disposition` or `note`. Owners accept up to 128 UTF-8 bytes. An empty owner clears the assignment. A trimmed note must contain 1–4096 bytes, up to 100 notes per case. Valid dispositions are `open`, `investigating`, `benign`, `escalated` and `closed`.

The transaction holds the actor's grant stable, locks one case, checks its evidence and revision, and writes the new decision alongside the attributed history row. A concurrent writer on the same revision receives a conflict. Reload and reconcile before retrying. If conflict persists after reload, compare the pinned evidence on the nodes. If a connection drops during commit, read the current revision and history before retrying.

History returns at most the latest 100 revisions in ascending order with the actor, role, UTC write timestamp and submitted fields. Older revisions remain until a confirmed [cleanup](team-retention.md). Notes and owner values are private. This journal covers successful decision changes. It excludes read activity, rejected requests and grant administration. Database administrators can modify it directly. The store provides no automatic history pruning or tamper resistance. Protect both stores and their [paired backups](team-recovery.md).

## Verification

Run the deterministic package tests with cached dependencies.

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 -v ./internal/team
```

The PostgreSQL test skips unless explicitly enabled. Set the following shell variables for a **disposable test cluster** with a private Unix socket, TCP disabled and a test role allowed to create databases. Use a socket path without spaces. The test creates a random dedicated database, closes both pools and removes only that database.

```sh
BLUESOC_TEST_POSTGRES="host=$SOCKET_DIR port=$TEST_PORT user=$TEST_ROLE dbname=postgres sslmode=disable" \
  GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 -v ./internal/team
```

On macOS arm64 with PostgreSQL 14.18, three consecutive runs passed. They covered concurrent startup, failed grant initialization, grant revocation, different workspaces with identical case IDs, 301 cases in one batch, evidence drift, competing writers, rollback after a forced journal failure, reconnect and a 101-change history. These tests use synthetic records and independent local database sessions. They do not measure replication, crash recovery or distributed throughput.

## Database maintenance

Prefer [Team administration](team.md#administer-a-workspace) for routine changes. Use this procedure only as a trusted database operator. Version 2 triggers record individual SQL changes in the same transaction. The database login is stored as `db_user`. Direct SQL uses the session identity as operator when no transaction-local operator is set. Only the authenticated application should supply a browser identity. Record who authorized the operation separately. Never include a credential, raw log or personal data in a reason.

Stop application instances for a coordinated policy change. If needed, start only the existing demo database with `make team-db`. Check the target cluster and database before proceeding. Use the actual database name for a recovered pair. Open a private local terminal with the application database owner.

```sh
psql -X --no-password --host "$PWD/.data/team/socket" --port 15437 \
  --username bluesoc --dbname bluesoc --set=ON_ERROR_STOP=1 --set=HISTFILE=/dev/null
```

Replace the synthetic names below with the approved actor and workspace. Review all grants for this actor before choosing an operation. The access file gives one actor a single role across its workspaces. A role change on just one grant will deny any workspace where the two roles disagree.

```sql
\set actor trainee
\set space training-lab
BEGIN;
SET LOCAL bluesoc.reason = 'Approved training rotation';
SELECT actor, workspace, role FROM bluesoc_team.grants
 WHERE actor = :'actor' ORDER BY workspace FOR UPDATE;
```

Choose **one** of the following statements. The examples expect an existing analyst or a previously removed grant. Match the old role exactly to guard against a stale change request.

**Revoke one assignment**

```sql
DELETE FROM bluesoc_team.grants
 WHERE actor = :'actor' AND workspace = :'space' AND role = 'analyst'
 RETURNING actor, workspace, role;
```

**Change an analyst to a viewer**

```sql
UPDATE bluesoc_team.grants SET role = 'viewer'
 WHERE actor = :'actor' AND workspace = :'space' AND role = 'analyst'
 RETURNING actor, workspace, role;
```

**Reinstate an approved viewer on an already pinned workspace**

```sql
INSERT INTO bluesoc_team.grants (actor, workspace, role)
 SELECT :'actor', workspace, 'viewer' FROM bluesoc_team.evidence
 WHERE workspace = :'space'
 ON CONFLICT (actor, workspace) DO NOTHING
 RETURNING actor, workspace, role;
```

Inspect the returned row before committing. For zero rows, unexpected scope or any uncertainty, run `ROLLBACK;` and check the approval and existing assignments. If the single row matches the approved operation, run `COMMIT;` and read back the final assignments.

```sql
SELECT actor, workspace, role FROM bluesoc_team.grants
 WHERE actor = :'actor' ORDER BY workspace;
\q
```

Keep the seed timestamp intact. Update the private policy on each node to match the approved assignments. Remove an account whose workspace list becomes empty. Keep a valid operator account for startup. Replace any compromised authentication material independently. Restart each instance and verify the intended positive and negative access checks. Previously opened screens may still show already delivered data, and an in-flight transaction can finish before a competing revocation commits. Reconcile revoked grants again whenever an older backup is recovered.
