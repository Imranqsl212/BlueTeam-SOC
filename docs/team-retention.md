# Team case history retention

**By default, Team keeps decision history indefinitely.** There is no cleanup schedule. Each deletion requires a new preview and confirmation for one workspace. Verify your [paired backup and recovery process](team-recovery.md) before deleting history.

This operation removes selected old entries from PostgreSQL `bluesoc_team.history`. It preserves the current case state, all case notes in the decision record, evidence, workspace grants, the grant audit, the retention audit and every other workspace. Historical attribution and prior field values in removed entries disappear from the live history. The operation leaves backups and previously exported handoffs unchanged.

## Preview

Open **Data → Team administration → History retention** as an administrator. The form starts with 365 days and 10 revisions per case. Choose **Preview cleanup** to calculate one batch. The message **No revisions eligible** means there is nothing to remove. A nonempty preview shows the cutoff and the count. Deleting the displayed batch requires checking the acknowledgment and choosing the separate delete button. Review completed operations in **Audit log → History cleanup**.

Use `POST /api/v1/team/retention` with the selected `X-Workspace`, a same-origin JSON request and a Team administrator credential. Both the local policy and the current PostgreSQL grant must authorize that administrator. The authenticated identity supplies the operator.

Send just the policy to preview a batch. For example, keep at least 90 days of history and the ten highest stored revisions of each case.

```json
{"keep_days":90,"keep_latest":10}
```

| Field | Rule |
| --- | --- |
| `keep_days` | Integer from 30 through 3650. A day is 24 hours. |
| `keep_latest` | Integer from 1 through 1000 per case, ranked by revision number before filtering by age. |
| `cutoff` | Server-generated UTC timestamp. The server rounds the database clock down to the current minute and subtracts the requested days. Entries exactly at or after this timestamp stay. |
| `eligible` | Number selected in this batch, at most 500. The oldest eligible timestamp comes first, then case ID and revision. |
| `more` | True when additional eligible entries remain beyond the batch. |
| `digest` | SHA-256 confirmation value for the operator, workspace, policy, cutoff and selected data. The response omits case IDs and note text. |

A preview leaves the journal unchanged and reports `applied=false` and `removed=0`. Keep the returned values together. The plan expires ten minutes after the start of its issue minute, which leaves between nine and ten minutes to confirm it.

## Confirm one batch

Review the workspace, policy, cutoff and count. If deletion is intended, send another request to the same route as the same operator. Copy `keep_days`, `keep_latest` and `cutoff` unchanged from the preview. Put the entire lowercase `digest` value in `confirm`. Supply both `cutoff` and `confirm` together. The policy applies only to this request.

The server checks the current administrator grant and locks the workspace's decision rows in case order. It recalculates the ordered batch and checks its contents, case revisions, history count and expiration before deletion. A stale plan requires another preview. During confirmation, concurrent case writers in the workspace can wait for these locks. Ranking scans the workspace history even though the deletion count is capped.

A nonempty success returns `applied=true` and the exact `removed` count. The same transaction appends one entry to `bluesoc_team.retention_audit` with the operator, workspace, time, cutoff, policy, digest and deletion count. A journal failure rolls back the deletion. An empty batch removes nothing and creates no audit entry. If `more` is true, preview the next batch separately. After a lost connection, check the audit and current history before attempting any further deletion. The API has no undo operation.

## Verification

Use the [disposable PostgreSQL environment](team-store.md#verification). Run `go test -count=1 -race -v -run Retention ./internal/team` with `BLUESOC_TEST_POSTGRES` set. Each database test creates and removes its own random test database. Without this setting only the cutoff and policy checks run.

The tests cover grant changes, actor and workspace scope, expired and modified plans, competing confirmations, failed audit writes, old timestamps on recent revisions, preserved notes and grant history, and a 502-row cleanup split across two independently confirmed batches.
