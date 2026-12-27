# Page through a local export

The exact event identity, checkpoint, idempotency and live-delivery types are frozen in the [integration contract](CONTRACT.md#live-pipeline-v1).

The Lite file connector is a single CLI invocation that reads a bounded page from an authorized append-only file. Each call processes one page and exits. The source stays read-only. No daemon, API key, server connection or external queue is involved.

Use one of the [seven local profiles](../internal/readers/README.md) and an operator-chosen stable source alias. Start with a current Lite database created by the demo. Preview in read-only mode first. The same command with `-apply` writes local events.

```sh
bin/bluesoc sync -file internal/readers/testdata/sysmon.jsonl -format sysmon -source classroom -batch 1
bin/bluesoc sync -file internal/readers/testdata/sysmon.jsonl -format sysmon -source classroom -batch 1 -apply
```

The example has two records. Run the second command again for the second page. Reload the UI, select the returned `stream-` workspace and inspect Data, Search and Cases. The alias, format and reader version select an isolated destination. Reusing an alias for an unrelated file can cause a prefix mismatch. The path is absent from the database.

- `before` is the last committed line. `through` is the last line examined in this page. `pending` counts remaining complete lines. An unterminated final line waits until LF arrives. Only a response with `committed: true` advances the cursor. On error check the exit code and diagnostic, even if some proposed rows were accepted during validation.
- A successful page commits its evidence, correlation, audit and SHA-256 prefix cursor together. A lost response can be retried. Replayed records in a later page are counted as duplicates. An invalid or conflicting row rolls back the entire page. Fix the uncommitted input at the source. Never rewrite a committed prefix. After log rotation, choose a new alias.
- The file must be regular, at most 16 MiB, and use the exact export projection with one LF-terminated row per record. Each call is limited to 1 MiB of input and 1–500 complete lines, default 250. Workspaces have a separate 10,000-event and 16 MiB limit on converted rows. Check the original file and converted limits independently.
- This is a bounded local connector. HTTP pagination, remote throttling and vendor authentication have no role here. A full export prefix is read again on each invocation. Only synthetic files have been used. See [the integration tests](../internal/app/sync_test.go) for disconnection, restart, duplicate, rollback, rotation, scope and capacity checks.

## Check an unpacked Lite binary on practice files

Use this [standalone test](../tests/serviceinput/verify-installed.py) from a trusted source checkout on macOS or Linux. It needs Python 3 with SQLite and a temporary folder that allows execution. Set `LITE` to the unpacked executable and `EXPECTED_SHA256` to the trusted lowercase SHA-256 of that **executable**. The checksum of the compressed archive identifies a different file. Verify the package and provenance independently before running an executable.

```sh
python3 -IB tests/serviceinput/verify-installed.py "$LITE" --sha256 "$EXPECTED_SHA256"
```

The test copies the executable and synthetic samples to private temporary storage. It checks the following behavior without a collector, an existing workspace or vendor credentials.

- Seven file profiles share a source name and keep separate cursors for 12 records. A second pass resumes at the committed end of each file.
- Two proxy and application requests pair only with explicit trust. Three export preparations require the reviewed digest before writing.
- A new loopback service imports 24 observations from six sources. Source filters, management outcomes, gateway decisions and a container reference are checked through the API. After restart the same 24 observations count as duplicates. The HTTP records must agree with SQLite and saved evidence must stay identical.

Success prints one JSON object with `status` set to `PASS`. The test stops its server and removes its temporary directory. It does not test live ingestion, software installation or compatibility with a particular vendor release.

## Switch the rule for future batches

Select the file workspace, open **Data** and preview a different revision of the same rule. Keep the grouping interval unchanged. **Activate in a new workspace** creates an experiment on a copy of the existing evidence. **Switch rule for future batches** changes the detector on the existing stream. It requires local administrator privileges. The preview shows the last committed line. To roll back, select the previous revision, preview it and switch again. Each switch takes effect at the next committed page, including when the follower is already running.

Use `POST /api/v1/revisions` in the file workspace to preview the proposed `rule` with `activate:false`. A switchable preview includes `through`, `digest` and `stream_snapshot`. Confirm the same rule with `activate:true`, `stream:true`, the stream token in `snapshot` and the exact candidate digest in `If-Match`. A stale cursor or changed assignment requires a new preview. Even a page consisting only of duplicates advances the cursor. Copy and stream confirmations are separate.

The alias, format and reader version still identify one workspace. A committed switch records the boundary and both digests in the same SQLite transaction as the active rule. The next sync reports its `rule_digest`. Late arrivals use the revision in effect at receipt. Duplicate IDs keep their first assignment. Correlation starts a separate set of cases at each boundary, even after returning to the same revision within one UTC window. Earlier evidence, decisions, handoffs and saved test exports retain the original revision. A case preview returns its historical `base_rule` for file streams.

## Explicit local follow mode

For an operator-supplied append-only export, `-follow` polls the local file and applies each new page using the existing `SyncFile` path. It is an explicit opt-in; preview and one-page manual sync above keep their existing behavior.

```sh
bin/bluesoc sync -format sysmon -source classroom -file /path/to/authorized-export.jsonl -apply -follow
bin/bluesoc sync -format sysmon -source classroom -file /path/to/authorized-export.jsonl -apply -follow -interval 1s
```

Each accepted event page and its prefix cursor commit atomically. The command emits JSON status as the file is connected or temporarily unavailable. It retries only when the path is temporarily unavailable; malformed input, rotation, truncation or a changed committed prefix stops follow mode and requires operator review. Keep the source append-only and use Ctrl-C to stop polling.

A separately running server can deliver newly committed rows through `GET /api/v1/live`; the Operations screen reconnects from the last delivered workspace cursor. Persisted health and cursor values do not prove that the local follower process is still running.

Follow mode reads only the named local file. It is not a live vendor connector, does not use network transport, and does not establish that Wazuh, CloudTrail or another source has been verified live. Current source-format verification remains limited to synthetic exports.
