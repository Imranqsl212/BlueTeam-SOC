# Blue SOC API and CLI

## Service workspaces in the local candidate

See the [service API guide](service-api.md) and its [OpenAPI 3.1 document](openapi-services.yaml) for service registration, live readers, imports, log search, case reports, notifications, retention, detection tuning and approved lab actions. These operations share the local origin, workspace checks and case records below. They require the new local candidate. The RC2 downloads predate this interface.

The current catalog advertises `atomic_connect`. Use [one reviewed registration](service-api.md#register-a-group-in-one-transaction) for a service and its selected sources. After an interrupted response, read the catalog before deciding whether to submit anything else.

A selected [Linux file comparison](service-integrity.md) adds a second
consent step. Use only the label from the reviewed Fleet connector. See
[the registration request](service-api.md#register-a-group-in-one-transaction)
for fields and the status query. The observation time is independent of the
last device heartbeat.

## Local HTTP

Use the origin printed by `bin/bluesoc serve`. The client and API share it. `GET /health` returns the process profile and readiness. Every route below uses `/api/v1` and an explicit `X-Workspace` header. The demo ID is `demo-third-export`. Restricted deployments require [a bearer token](access.md). Send mutations from the exact local origin with `Content-Type: application/json`. Never include a token in a URL.

```sh
curl --fail --silent --show-error -H 'X-Workspace: demo-third-export' 'http://127.0.0.1:8123/api/v1/events?proc=p5'
```

[OpenAPI 3.1](openapi.yaml), [client types](../web/src/api.ts), [Go models](../internal/model/model.go), the [integration contract](CONTRACT.md#live-pipeline-v1) and [contract tests](../tests/contract/api_test.go) cover the core investigation. Event times use RFC3339 with nanosecond precision. Empty optional identity strings mean unavailable. Original timestamp and observation time are distinct from the UTC event and ingest clocks. The [OpenTelemetry log model](https://opentelemetry.io/docs/specs/otel/logs/data-model/) informed that distinction. OTLP input is unsupported.

| Method and route | Input and output |
| --- | --- |
| GET /state | Profile (`lite` or `team`), actor, `local_model` (empty if unavailable for this role or workspace), workspace, permitted workspace IDs, role, creation capability, source, last import summary, count, grouping minutes, current `cases`, optional `superseded_cases`, active SHA-256 digest, active and comparison YAML, frozen test descriptors. |
| GET /session | Recheck a Team grant. The local candidate returns the current `actor`, `workspace` and verified `role`. Discard displayed evidence and unlock again if any changes. Earlier servers omit `role`. |
| GET /fleet | Read devices on the primary receiver. To track one enrollment across pages use `active_alias` alone. Only a current, non-revoked device is returned. Omit parameters for the full list or request `limit=1..500`. Use both `next_alias` and `next_id` as `after_alias` and `after_id` when `has_more` is true. Device grants, changes, targets and revocations require an admin. |
| POST /imports | UTF-8 `data`, `format`, `source`, optional defaults `host`, `product`, `user` and `append`. Creates an isolated local workspace unless appending to the same local source. Returns the workspace ID and row counts with up to 100 issues. |
| GET /events | Combine exact `host`, `user`, `proc`, `kind`, `id`, `device` (normalized `attrs.device_id`), `source`, `rule` (the alert trigger only), inclusive `from`, `to` and substring `q` on normalized JSON. All filters must match. Use each filter once with a value up to 512 bytes. Malformed query encoding and reversed ranges return 400. Returns up to 100 events by UTC time then ID. Use `order=desc` for newest first or omit it for ascending order. Supply `next` as `cursor` with the same filters. An empty next value means the end. |
| GET /events/detail?id=… | Normalized event and original row text. URL-encode the external ID. |
| GET /cases/{id}/replay | Optional Team live `version` selects the evidence at a positive decision revision. Optional inclusive `until` reconstructs events, alerts, nodes, edges and findings by event time. Omit for the full case. |
| PATCH /cases/{id} | Current integer `version` plus any of `owner`, `note` or `disposition`. Returns the updated case. |
| GET /cases/{id}/history | Team only. Latest 100 committed revisions in ascending order with actor, role, UTC timestamp and submitted fields. |
| GET /cases/{id}/handoff | Private JSON with timeline, decisions and evidence. Keep this local. |
| GET or POST /library | Lists observed host timestamps and saved items. Save a `search` or `bookmark` using `kind`, `name`, optional `filters` or `remove`. |
| POST /preview | `case_id` and candidate `rule` produce base and candidate evaluations with traces, digests, snapshot, added, retained and removed IDs. For [list predicates](../internal/detect/MATRIX.md), `expected` is a JSON array encoded as a string. Optional `matched_index` is zero-based and -1 means no alternative matched. |
| POST /tests | Supply the same `case_id`, `rule`, the preview candidate’s `snapshot`, required `positive` IDs and `negative` IDs. Negative IDs may include events that matched neither rule. Only explicit expectations affect the result. Other hits appear in `matches` and the client lists them separately. Returns a saved test bound to frozen evidence. |
| POST /tests/{id}/run | Send `{}` to run the saved rule, or `{"rule":"…"}` to check a temporary revision against the same frozen evidence. The candidate never replaces the saved rule. Returns `pass`, `matches`, `missed` and `unexpected`. Only explicitly labeled expectations affect pass/fail. |
| POST /bundles/preview | Test `id` produces reviewable sanitized `data`. The default is v2 with `event-attrs/2`. Optionally add `mapping` set to `event-attrs/2` or, for a process or application authentication case compatible with earlier RC3, `event-attrs/1`. An explicit selection adds `supports_rc3` to the response. Only the `data` field belongs in an inspect or open request. Inspect the [portable format](../internal/bundle/README.md) before sharing. |
| POST /bundles/inspect or /bundles/open | Supply a single JSON document as the string `data`. Inspect verifies it and lists expectations. Open creates a fresh review workspace. Both accept v2 and unambiguous v1 cases. HTTP 400 requests a fresh export from the original workspace if v1 lost event kinds, device scope or ordering at a time tie. |
| GET or POST /revisions | List up to 100 revisions. POST `rule`, `minutes` (1 or 5) and `activate:false` for preview. Repeat with `activate:true`, the returned `snapshot` and `If-Match` equal to the exact digest for a new copy. For a [continuing Lite file](connector.md#switch-the-rule-for-future-batches), explicitly set `stream:true` and supply the returned `stream_snapshot` as `snapshot` instead. |
| GET /health or /coverage | Scoped data freshness, ingestion and storage indicators or rule and telemetry visibility. |
| GET /ingestion/health | Persisted workspace ingestion state, accepted event and alert counts, ordered stream cursor, last file checkpoint, commit count and measured clocks. `checkpointed` does not claim that a source is currently connected. |
| GET /live | Authenticated fetch-compatible SSE of committed `{cursor,event,alerts}` envelopes. Remove any alert IDs in optional `superseded_ids` and refresh state and health. For one committed service record use [single-event replay](service-api.md#follow-one-record) instead of opening a stream. Resume a stream with the opaque server-issued `Last-Event-ID` or URL-encoded `after`. Never put a token in the URL. A cursor outside this workspace snapshot, including reused storage position with different evidence, returns 409 before streaming. |
| POST /questions or /assist | [Bounded case questions and approval workflow](review.md). Only local simulations are available. The audit records one committed `assist/simulate`, then `assist/replay` for retries. Closing an expired approval records `assist/expiry` even when another operation discovered it. |
| POST /questions/model | One [opt-in local selection](local-model.md) for a permitted analyst, approver, administrator or the unguarded Lite operator. Same four fields as `/questions`. Returns verified evidence, provider and usage with unknown monetary cost. |
| GET or POST /automation | [Workspace review mode](modes.md) and latest bounded batch. Administrator only under an access policy. |
| GET or POST /academy | List self-study exercises in the demo. Supply exercise `id` and `action` of `hint`, `submit` or `review`. Submission takes an `answer` with ordered `evidence`, `conclusion` and `check`. |

Errors use JSON with an `error` string. Expect 400 for rejected input, 401/403 for access, 404 for an absent object, 409 for stale state and 408 for a cancelled or timed-out operation. Team store or inference unavailability can return 503. Ordinary requests run synchronously with a 15-second context and a 32 MiB body cap. The live SSE route remains open until cancellation, authorization loss, backpressure or transport failure; it reauthorizes throughout delivery. The browser uses a 20-second timeout for ordinary requests. After an interrupted write, reload state before retrying. An identical append is deduplicated. A new import or bundle open creates another workspace. The core requests above complete synchronously. With service inputs configured, background readers, notification delivery, retention and private lab reconciliation continue when the browser closes. See [service interruptions](service-api.md#handle-interruptions).

### Rule impact

The local candidate adds a [comparison and decision workflow](rule-impact.md). A preview explains the case rule. An impact check starts with the current revision. A saved test has a third baseline, its frozen rule. Keep the rule ID in each draft.

| Request | Result |
| --- | --- |
| `POST /rule-impact` | Supply `case_id`, `rule` and `scope`. Choose `case`, `test` with `test_id` from this case, or `history` with optional inclusive RFC3339 `from` and `to`. Optional `positive` and `negative` ID arrays supplement saved labels. |
| `GET /rule-impact` | Up to 16 recent summaries in the workspace. Use the individual report to inspect the evidence and current decision. |
| `GET /rule-impact/{id}` | The input, applied labels, current and draft rule text at check time, case version, high-water position, test inventory digest, independent test outcomes, comparison report, expiry and decision. |
| `GET /rule-impact/monitors` | Current service filters by site and rule ID. Includes the position through which observations were excluded at activation, retained match count and up to ten recent IDs. |
| `POST /rule-impact/{id}/submit` | A Team analyst requests a second review for a service filter. |
| `POST /rule-impact/{id}/activate` | A separate Team approver confirms a pending service filter. In Lite, the authorized author confirms a copy, a continuing file switch or a service filter. Inspect `action` first. |
| `POST /rule-impact/{id}/reject` | A separate Team approver declines a pending service filter. |

Run this against a fresh local Lite demo. It stores a comparison. It does not activate a rule.

```sh
origin=http://127.0.0.1:8123  # Use the local origin printed by the demo server.
scope='X-Workspace: demo-third-export'
curl -fsS -H "$scope" "$origin/api/v1/state" |
  python3 -c 'import json,sys
s=json.load(sys.stdin)
print(json.dumps(dict(case_id=s["cases"][0]["id"],scope="case",rule=s["rule_b"],positive=["e06"],negative=["e03","e04"])))' |
  curl -fsS -H "$scope" -H "Origin: $origin" -H 'Content-Type: application/json' \
    --data-binary @- "$origin/api/v1/rule-impact" |
  python3 -c 'import json,sys
r=json.load(sys.stdin)["report"]
print(r["status"],r["retained"],r["removed"])'
```

Expect `pass ['e06'] ['e03', 'e04']`. A comparison reports event matches per service and UTC hour. The `tests` array lists independent frozen evaluations. Each has its own snapshot, baseline digest and explanations for missed or unexpected IDs. The summarized `matches` array stays empty here. Run the individual saved test for its full match list. The comparison status includes those independent gates. Known coverage gaps always result in `insufficient_data`.

For normalized service HTTP data, each revision needs an observation in the interval satisfying its `reader` and `source_id` selectors together. If only the reader is specified and no observation qualifies, expect `base_reader_missing` or `candidate_reader_missing`. When the selection includes a source ID, expect `base_source_id_missing` or `candidate_source_id_missing` instead. A missing log source has its own limitation. The selector uses ordinary predicate semantics, including OR lists. Required fields must be observed within that selection.

The top-level `positive` and `negative` arrays combine explicit request labels with those of the selected test or the current case. A saved test from another case contributes an independent verdict. Use the full comparison `id` to hand a pending check to a second employee. The dashboard filters the current authorized list locally. A partial ID is only a search prefix.

A new check records the evidence policy in `coverage`. Older summaries may omit it. When an unused proposal has an absent or obsolete version, the list and detail return `needs_recheck: true`. Detail returns an empty `confirmation`. The stored `stage`, original `status` and evidence remain available. Compare the draft again to create a new decision. An absent `needs_recheck` flag does not guarantee eligibility. The server still checks the current version, scope, authority and expiry on every decision.

Decision requests require a single `If-Match` header containing the exact `confirmation` string, and `{"confirm":true,"input":…}` with the unchanged `input` object. Preserve even explicitly supplied labels. Never forward either field to an external service. A pass alone confers no authority. At least one positive must belong to the selected case (`required_here`). In Services a replacement affects the same service and rule ID across routes. Only new committed positions after the decision are monitored. The service incident detector, traffic policy and delivery queue are separate.

Requests accept up to 256 KiB of JSON for checks and decisions. Checks allow 40 seconds on the server and 45 in the client. A concurrent comparison on the same store returns 429. If a check is interrupted, query history before retrying. A completed response may have been lost. A blocked, superseded, expired or changed proposal can return 409. Check the latest evidence and access before another attempt. The older `/revisions` path also reruns applicable frozen expectations.

### Profile-specific behavior

[Team](team.md) requires `serve -profile team -access FILE -pg-socket DIRECTORY`. The database defaults to `bluesoc`, the runtime user to `bluesoc`, the socket port to 15437 and the SQLite file to `.data/team/evidence.db`. The source launcher supplies a private socket, cluster and demo policy. The PostgreSQL grant and local policy must agree. Each actor has explicit workspaces. Team rejects core workspace imports, workspace creation through HTTP and core revision activation. Administrators can submit sanitized service pages only through explicitly registered import sources in configured service workspaces. Successful PATCH requests store decisions and attributed history in a single PostgreSQL transaction. Refresh after a 409 and reconcile changes before resubmitting. There is no SQLite fallback for grants or decisions.

In either profile the three options `-ollama`, `-model` and `-model-workspace` must be supplied together to enable inference. No provider is enabled by default. Add `-service-model-only` for an operator-configured service workspace to enable just the case selector. In this mode `/state.local_model` stays empty, `/providers` has no profiles, `/questions/model` is unavailable and only the eligible [service analysis response](service-api.md) offers `model`. Local selection takes place outside the evidence transaction, with verification of permissions, case revision and snapshot after the call. A successful response includes `provider: "ollama-local"` and usage fields `model`, `input_tokens`, `output_tokens`, `elapsed_ms` and `cost`. No token or raw evidence enters the prompt.

`GET /providers` returns configured, role-permitted provider profiles and any cached model catalog. Each profile includes `catalog_supported`, a boolean indicating whether this protocol supports model-catalog discovery and connection testing. A false value disables the catalog test in the setup UI. `blocked_models` lists configured IDs rejected by current exact model or privacy evidence; the UI keeps them visible with the reason and removes them from model choices. Unknown capability remains unknown and does not create a block. Vertex and Bedrock's `/openai/v1` endpoint return false. The response does not include the configured base URL or API key.

### Fleet replay and historical cases

A late observation can change a behavioral alert on an earlier event from the same device. A full device replay replaces the current matches. When a group loses its last match, the case moves from `cases` to `superseded_cases` with `superseded: true` and a new version. The original alerts, evidence references, notes, owner and disposition remain available. That disposition describes the previous decision. Current device risk, alert counts, rule search and automated review exclude the withdrawn matches.

Replay includes the marker for a superseded revision. Case edits and new previews return 409 while it is superseded. Frozen tests still run on the saved events. A new match in the same group can restore the case at a later version. The Lite handoff includes prior snapshots under `superseded_evidence` after reactivation or partial withdrawal. Team retains the previous evidence for versioned replay under its [history policy](team-retention.md).

On an older receiver, Lite checks devices with behavioral cases once during pairing. Team runs that check on the next advancing delivery, since a published journal position cannot be rewritten. Reopening or retrying at an unchanged position preserves that publication.

### Fleet administration

Each device in `GET /fleet` distinguishes three clocks. `last_event` is the most recent receipt of any event, including health and connection checks. `verified_at` records receipt of a connection test. `last_process_start` is the latest UTC observation time of a `process_start` for that device and workspace, even when older records arrive late. An empty string means there is no matching evidence. If an older receiver omits the field, the observation time is unknown. An initial process snapshot, connectivity test or heartbeat cannot confirm a new process started.

The primary receiver exposes four POST operations on the dashboard origin. They require the configured receiver workspace. With a role policy, only admins may call them. The [request and response schemas](openapi.yaml) describe all four. Use JSON bodies up to 4 KiB.

An enrollment status poll may add the `X-Fleet-Grant-SHA256` header to `GET /fleet?active_alias=…`. The value is the lowercase SHA-256 digest of the 64-character grant token, sent in a header rather than a URL. Under an access policy, only an admin may include this header. The exact workspace, alias and unexpired pending grant must match. The response adds the boolean `grant_pending`; it never echoes the digest or raw token. A false result means no matching pending grant remains. `devices` still lists the current non-revoked device for the alias, which may have been registered with a replacement grant. Check `expected_device_id` to bind it to one invitation.

| Route | Effect |
| --- | --- |
| `/fleet/grants` | Supply `alias`, `os`, `arch`, `profile` and optional `group` and `tags`. Returns the receiver origin, public CA, one-time secret, scope, ten-minute expiry and `expected_device_id`. Verify the returned device ID before claiming success. The alias may be reused by a newer grant. Keep the grant out of logs and URLs. |
| `/fleet/update` | Set `group` and `tags` for a device `id`. Omitted labels are cleared. |
| `/fleet/revoke` | Block future delivery for a device `id`. Stored evidence remains. |
| `/fleet/version` | Set a semantic `version` for `os` and `arch`. Send an empty version to clear the target. This never installs software. |

Use up to 16 distinct nonempty tags. Each tag and the group accepts up to 64 UTF-8 bytes with no controls or surrounding whitespace. A device request can return 400 with `device_invalid` or `device_revoked`. On 503, `registry_unavailable` means the registry operation could not be confirmed. With `device_audit_unavailable`, the registry changed before the local transaction failed. Refresh Fleet, check storage and reconcile the audit. A revocation remains effective. Status 507 takes precedence on local storage exhaustion.

A grant request can return 400 with `grant_invalid` or `alias_conflict`, or 503 with `registry_unavailable` or `grant_audit_unavailable`. Other errors can omit `code`. After a timeout, loss of access or a storage error, check the active alias and audit state. A grant can have been created without reaching the operator. The client never retries issuance automatically. Explicitly issuing a new grant for the same alias cancels the previous unspent one.

### Endpoint receipts

See [installation and platform profiles](endpoint-install.md) before creating a device grant. The agent advances its local sequence acknowledgement only after the authenticated receiver reports non-negative `accepted` and `duplicates` counts totaling the sent batch. An empty heartbeat acknowledges no queued rows. Repeating a delivery uses the original device and record sequence.

### Team live evidence

`make team-fleet` creates a separate private cluster with one receiver. See [Team](team.md) for the first sign-in. The explicit CLI equivalent adds `-team-fleet -fleet-workspace fleet-main -db PATH -fleet-listen PRIVATE_IP:9443 -fleet-dir DIRECTORY` to the Team profile. Use a new projection. For a second UI on this host use the same policy, PostgreSQL database and SQLite path with a different UI port, omitting the listener, directory and rule flags.

`GET /state` includes `team_live: true` only for the live workspace. On a secondary, `fleet_workspace` is empty. The journal assigns a workspace position to each immutable converted record identified by device and sequence. Its raw bytes include the original endpoint row and checksum. The local projection advances its committed position atomically with normalized events, alerts and cases. A receipt follows projection and publication of the evidence version. The receiver catches up from the journal after a failed projection. A decision's `evidence_version` and `evidence_position` identify its input. The SSE cursor is separate and opaque. Use `GET /ingestion/health?recent=50` for initial rows and resume from its cursor. Explicit limits are 1–100.

### Team administration

These resources require Team, an authenticated admin in the requested workspace and a matching PostgreSQL grant. POST bodies are flat objects limited to 4 KiB. Duplicate, null, unknown and case-mismatched fields are rejected. The server supplies operator and workspace. IDs and revisions from the journals use decimal strings.

| Resource | Contract |
| --- | --- |
| GET /team/grants | Returns the union of local policy subjects and database grants in this workspace. Each member has `actor`, `role`, `policy` and `revision`. Empty role or policy means absent. At most 512 members. |
| POST /team/grants | Send `actor`, exact displayed `revision`, `role` and a nonempty `reason` up to 512 UTF-8 bytes without control characters. Use `revoked` to revoke or the configured policy role to restore or synchronize. Returns the updated member. Self-edits and arbitrary promotions are forbidden. |
| GET /team/audit | Supply `stream=grants` or `stream=retention`. Returns up to 25 entries by descending ID. Pass the nonempty `next` as `before` for older entries. |
| GET /team/reconcile | Read-only comparison of this workspace's effective PostgreSQL grants with the grant journal from one consistent snapshot. Admin only. Reports missing and conflicting records; never changes access. A migrated v1 baseline is marked historically incomplete. |
| POST /team/retention | [Preview and confirmation](team-retention.md) with `keep_days` and `keep_latest`. To apply, send the same limits with `cutoff` and `confirm` equal to the returned digest. |

The journal ID includes revoked grants. A stale access edit or a changed, expired or reused nonempty cleanup plan returns 409. Refresh before retrying. These changes and their journal inserts commit together in PostgreSQL. A client timeout can occur after commit. Inspect the corresponding journal before submitting again.

## CLI

The [offline rules command](rules-ci.md) uses reviewed suite files or a reviewed portable case. It never opens the application database. Exit 0 means pass, 1 a verified regression and 2 insufficient data or an execution error. Its JSON schema is `blue-soc-rules-result/1`.

```sh
bin/bluesoc rules test --suite tests/rules --format json
```

Run from the checkout after `make build`. CLI access is controlled by local filesystem permissions. By default the database is `.data/lite.db`. Use `-db` and `-workspace` to change scope. Search and regression commands open an existing database read-only.

```sh
bin/bluesoc search -workspace demo-third-export -query 'host=LAB-01&proc=p5'
bin/bluesoc test -workspace demo-third-export
bin/bluesoc test -workspace demo-third-export -rule testdata/third-export/rule-b.yml
bin/bluesoc audit -workspace demo-third-export
```

First save a regression in the demo. Supply `-id` for a specific saved test or omit it for the latest. JSON and exit 0 indicate passing expectations. Exit 1 indicates a mismatch with a diff. Input, storage and configuration errors exit 2. Audit displays up to 100 recent operations. See [file synchronization](connector.md), [restore](restore.md), [retention](retention.md) and [optional observation](collector.md) for additional commands.
