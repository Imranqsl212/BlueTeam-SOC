# Blue SOC data contracts

The Go server and the browser share a workspace-scoped event model. The [API](API.md), [client types](../web/src/api.ts) and [contract tests](../tests/contract/api_test.go) describe the current requests. Use the [source examples](../testdata/third-export/events.jsonl) for synthetic inputs.

## Components

| Stage | Contract |
| --- | --- |
| [Import](../internal/ingest/README.md) | Preserve the original row. Normalize timestamps to UTC and count accepted, duplicate, conflicting and invalid rows separately. |
| [Detection](../internal/detect/MATRIX.md) | Each supported predicate yields an expected value, actual value and a pass, fail or missing state. |
| [Investigation](../internal/investigate/snapshot.go) | Replay by event time. Use event IDs to connect findings to rows in the same workspace. |
| [Regression](../internal/bundle/README.md) | Compare against the case snapshot. Only labeled examples decide whether the test passes. Running a draft leaves the saved rule unchanged. |

## Live pipeline v1

### Ownership, identity and durable acceptance

Every accepted `model.Event` is scoped by `(workspace, authenticated source, event ID)`. The server supplies or verifies the workspace. Repeating that tuple with the same normalized `hash` is a duplicate. Reusing it with different content is a conflict and cannot overwrite the first accepted event. File-page acceptance commits events, incident evidence, import summary, audit record and the confirmed prefix cursor in one SQLite transaction; acknowledgement follows commit.

The file cursor is `(source alias, reader version, confirmed line count, confirmed prefix SHA-256)`. Rotation, truncation or a changed confirmed prefix stops follow mode for operator review. It never silently resets the checkpoint. Current `model.Event` fields are the exact normalized event type. Fleet assigns a device ID at [enrollment](endpoint-install.md). The receiver uses the authenticated device and sequence for delivery. A local file alias carries no proof of origin. For the optional PostgreSQL journal, see the [Team store](team-store.md).

### Persisted stream cursor, health and envelope

`GET /api/v1/ingestion/health` returns the implemented `IngestionHealth` JSON object. Its opaque `cursor` binds the maximum committed SQLite event position to the SHA-256 of that stored row. It is ordered independently of event timestamps. A restored or VACUUM-built database, a missing position, or different evidence at the same position invalidates the cursor instead of silently resuming in a different snapshot. The digest detects snapshot mismatch; it is not a trusted signature.

`GET /api/v1/live` is an authenticated fetch-compatible SSE stream. Send `X-Workspace` and, for Team, `Authorization` headers. A token is never accepted in the URL. Resume with one identical server-issued cursor in `Last-Event-ID` or `?after=`. A cursor absent from the requested workspace or bound to different stored evidence returns HTTP 409 before streaming and requires an explicit resynchronization decision.

```text
id: <workspace cursor>
event: telemetry
data: {"cursor":"<same cursor>","event":{...model.Event...},"alerts":[...model.Alert...]}
```

Successful streams start with `retry: 1000` and comment heartbeats. The server reauthorizes before every poll and before each queued event. Revocation emits `access-revoked` when possible, closes delivery and requires the client to clear workspace caches. A bounded slow consumer is disconnected and resumes from the last event actually delivered. The browser uses bounded exponential retry with jitter.

### Provider status

The [provider API](API.md) distinguishes configured profiles, cached catalog entries and actual model responses. [Test evidence](AI_MATRIX.md) is specific to the selected model and task. The local investigation requires no model.
