# Service API for the local candidate

[OpenAPI 3.1 operations](openapi-services.yaml) · [Console guide](service-console.md) · [Private lab](protection-lab.md) · [Core API](API.md)

Use the same origin as the existing console. The base route is `/api/v1/services`.
Send exactly one `X-Workspace` header and, for a restricted installation, an
`Authorization: Bearer …` header. Team requires both local access policy and
current database grants. Keep credentials out of URLs, saved searches, examples
and process arguments. Send changes from the exact console origin as JSON.

## Who can do what

The OpenAPI `x-access` field describes the extra check on top of workspace access.
An **operator** below means the local user of unguarded Lite. Keep that instance
private. A service workspace is an access boundary. People who can read a
workspace can read all its services. Create separate workspaces for separate
customers, environments or teams with different read permissions.

| Value | Required access |
| --- | --- |
| `read` | Any current reader. The server filters workspaces and shows connector choices only to managers. |
| `create` | Operator or global administrator in Lite. Team workspaces come from private configuration. |
| `manage` | Operator or administrator in the selected workspace. |
| `manage-nonlab` | Manager outside the gateway lab. Only additional route templates can be approved. |
| `manage-lite` | Authorized Lite manager. Team preserves its paired journal. |
| `analyst` | Operator, analyst or scoped Lite administrator for regression preparation and saving. Team administrators cannot act as analysts. |
| `acknowledge` | Operator, analyst, approver or administrator. |
| `local-model` | Operator, analyst, approver or administrator with an enabled local model for this workspace. |
| `lab-manage` | Manager on a configured test site in the dedicated lab. |
| `lab-propose` | Operator or explicitly listed lab analyst for Shop. |
| `lab-approve` | Operator or explicitly listed lab approver for Shop. In Team this must be a different person from the proposer. |
| `lab-cancel` | Authorized proposer of the pending action or an eligible approver. |

Use the current `capabilities` and per-action fields to decide what to display.
The backend rechecks the operation. Administrator access alone never authorizes a
Team traffic change. Keep the private configuration, credentials, paired storage
and executor socket out of client requests.

## Register a group in one transaction

Use `GET /services` in the intended service workspace. When `atomic_connect`
is true and `capabilities.manage` is granted, send the whole selection to
`POST /services/{service}/connect`. This example registers two file readers
for a new, synthetic `shop` service. Registration alone imports no data.

```json
{
  "create": true,
  "service": {
    "id": "shop",
    "name": "Store",
    "environment": "production",
    "owner": "retail",
    "domain": "shop.test",
    "routes": ["/", "/api/orders", "/api/login"]
  },
  "sources": [
    {"id":"edge","mode":"import","format":"nginx","resource":"shop-edge","trusted_request_id":false},
    {"id":"api","mode":"import","format":"app","resource":"shop-api","trusted_request_id":false}
  ]
}
```

For an existing site, set `create` to false and send the six reviewed fields
shown above. Copy those values from the current service, including the order
of its routes. A changed definition returns HTTP 409. Refresh and review the
new settings. A configured live reader needs its exact approved mapping.
A recurring local availability check also requires `confirm_local_check: true`
on that reader. Omit that field for every other reader.

An enrolled Linux Fleet connector with a [file check](service-integrity.md)
advertises `file_label`. Review the alias with the operator. Add
`confirm_file_label` with that exact value to the selected live Linux
reader. Omit it elsewhere. Never submit a path, digest or watch request.
The receipt and subsequent source reads include `file_label`. Until the
first eligible observation, `file_observed_at` and `file_integrity` are
absent. A newer heartbeat cannot update them. Query
`GET /services/{service}/events?kind=file_check&source_id={id}` to
distinguish individual observations from the last accepted result.
The new `file_review` rule requires a compatible receiver. Upgrade
[Blue Inbox](service-inbox.md) before enabling the file check.

Use 1 to 32 distinct source IDs. Revoked IDs still count toward the per-site
limit of 32. The group must fit in 16 KiB of JSON and each source in 4 KiB.
A rejected group leaves the service, readers, initial positions, route
approvals and registration audit unchanged. The response includes the six
service fields and `sources` for this submission only, in submitted order.
Read the refreshed catalog to see all readers and their current state.

If the response is lost, a commit may already have happened. Compare the
service, its environment and every requested ID and mapping in the catalog.
Never resubmit the group as separate operations after an ambiguous response.
The earlier single-resource operations below remain available. Each such
request commits separately.

## Connect one service

1. Call `GET /services` under `/api/v1`. Check `enabled`, `workspaces`,
   `can_create` and `connectors`. In an ordinary Lite workspace an eligible
   creator can send `POST /services/workspaces` with `{"id":"store"}`. Select the
   returned workspace `svc-store` for the remaining calls.
2. Send `POST /services` with the service definition. Use aliases for the
   responsible team. A hostname is an optional label. Entering it performs no
   DNS lookup, log discovery or website request.

```json
{"id":"shop","name":"Store","environment":"production","owner":"retail","domain":"shop.test","routes":["/","/api/orders","/api/login"]}
```

3. Register a reader at `POST /services/shop/sources`. For a live reader,
   take `source` as `id`, and copy the service, environment, format and resource
   mapping from the operator's advertised connector. Set `trusted_request_id`
   only for a verified, common request ID generated by your proxy and forwarded
   to your application. Prefer `false` when uncertain.
4. To try an **import** instead, register a separate source without a live
   binding. Use `POST /services/shop/sources/edge-copy/import` with a pre-cleaned
   UTF-8 JSONL string in `data`. An import accepts up to 500 physical lines and
   1 MiB of decoded bytes. Check `accepted`, `duplicates`, `conflicts`, `invalid`
   and the line issues even on HTTP 200.

```json
{"id":"edge-copy","mode":"import","format":"nginx","resource":"shop-edge","trusted_request_id":false}
```

5. Read `GET /services/shop/events?source_id=edge-copy`. Confirm the first
   event's service (`host`), origin (`attrs.source_id` and `attrs.resource`),
   schema and clocks (`ts` and `ingested`). Use `GET /events/detail?id=…` in
   the core API for the stored **sanitized** representation. The original raw
   request, headers and bodies are outside this contract.

The [source guide](service-input.md) covers Nginx, application JSONL and Linux.
The [export guide](service-input-exports.md) covers Docker and CloudTrail.
For a [Cloudflare firewall export](service-input-cloudflare.md), register
`{"id":"cdn","resource":"shop","format":"cloudflare","mode":"import"}`.
Only submit reviewed, prepared JSONL with `ts`, `id`, `kind`, `edge_source`,
`action` and `match_index`. Prepare each zone and host separately. A live
binding or a trusted request ID is invalid for this source. No provider
credentials are used. Revocation prevents further imports on this source.
These connectors read operator-provided records. A [local readiness check](service-availability.md)
requires a separate configured binding, `mode: live`, `format: availability`,
`trusted_request_id: false` and `confirm_local_check: true`. It has no file,
import or client-selected network target. It never creates an HTTP visit.

Under `/services/shop/sources/{source}`, send `{}` to `pause` or `resume` a
live reader. After an unexpected file replacement, inspect the file before
`restart-file`. Use `revoke` for permanent withdrawal. Revocation preserves
existing records and retires that ID. Stop the upstream export and, where
applicable, [revoke the enrolled device](service-input-fleet.md) separately.

## Find an observation and turn it into a decision

* `GET /services/shop?minutes=15` accepts 1–1,440 minutes. The server joins
  nearby proxy and application records before cropping the window. Up to
  12,000 HTTP observations, including the boundary margin, feed the summary.
  Respect `truncated` and `traffic.ambiguous`. Use the service's live readers
  to distinguish missing coverage from zero recorded traffic. Readiness and
  log coverage have separate timestamps.
* With a registered Cloudflare import, the detail and report include
  `edge.decisions`, `edge.by_action` and `edge.by_source` for the exact inclusive
  `from` and `to` times. The server counts retained decisions from all such
  sources, including revoked ones. Replays are identified per source. Importing
  the same file into two sources counts it twice. One HTTP request may have
  several matches. These counts do not change the HTTP totals or issue a
  gateway command. A zero count says nothing about traffic outside the export.
  Reconcile a count using `GET /services/shop/events?kind=edge_decision&edge_source=waf&action=block`
  and the same time bounds. Omit either filter to include all its values.
* `GET /services/shop/changes?since=…&minutes=15` uses the detail revision.
  It returns a new hint or the current one after up to ten seconds. Fetch
  the filtered page again. This hint carries no evidence. Cancel it when
  changing scopes. The existing `/live` SSE contract stays workspace-wide.
* `GET /services/shop/events` combines exact filters with inclusive RFC3339
  `from` and `to`. Each filter appears once, up to 128 bytes. Pages contain up
  to 50 records ordered by decreasing event time and ID. Reuse `next` as
  `cursor` with unchanged filters. For nearby evidence, send `context` alone
  with the event ID for up to ten records on each side. This response also
  includes `related.case_ids` (up to 50 current case references for the
  center event) and `related.total` across all case pages. These come from
  the same read snapshot as the records.
* `GET /services/shop/cases` lists up to 50 items per page, with open service
  cases first. Filter by `state=all|open` and `scope=all|service|training`.
  Add `event_id` for all current references to a particular record. An
  older reference kept only for retention does not count as current.
  On a stale cursor, start again. Use `/services/shop/cases/{caseID}` to read
  the operational assessment. Edit the existing `PATCH /cases/{caseID}` with
  the current case version. Recovery of a signal and an analyst closing the
  case are independent.
* `GET /services/shop/cases/{caseID}/analysis` works without a model. Resolve
  each `event_ids` citation in the same workspace. An optional POST uses the
  returned `snapshot` and `version` plus `lineage`, `contrast`, `gap` or `next`
  as `question`. Only pre-existing categories are offered to the local model.
  The optional `model` field of this response identifies the selector.
  With `-service-model-only`, the regular Review model remains disabled.
  A missing grant or disabled selector returns 403. A changed case returns
  409. A missing or unverifiable model answer returns 503. Cancelling or
  losing the model leaves the built-in evidence available. Refresh the
  summary after a change and verify each citation before acting.
* On an `api_errors` case the `api` field gives the affected route and its
  **retained** request observations. Each request carries UTC `ts`, `status`,
  `latency_ms` and one or both of `proxy_id` and `app_id`. Resolve them as
  event IDs in this case. A linked pair contributes one point using the
  gateway's status, time and latency. `deployments` contains separate UTC
  timestamps and event IDs. Proximity alone cannot establish cause.
* Optional `api.comparison` records the last positive assessment. It stays
  with the cited records after a correction or recovery. Read the current
  signal and analyst status separately. The two event-time windows are
  `(end - 120 s, end - 60 s]` and `(end - 60 s, end]`. Each includes
  `requests`, `errors` (5xx) and `p95_ms` over counted requests. The previous
  minute is omitted below five requests. `errors_met` and `latency_met`
  report which condition held under the then-current rule. The final request
  can be fast even when many earlier requests were slow.
* `api.partial` covers limited or unpaired observations, a clipped sample
  and older assessments without this comparison. A case retains at most
  256 event references. Counts across retained evidence can include both
  minutes. Do not use chart samples to reconstruct the original totals.
  The optional selector receives no chart data or record identifiers.
* Review `GET /services/shop/cases/{caseID}/regression`. If available, POST
  the reviewed `snapshot` back to that URL. Run, inspect and export the
  resulting test with the existing [test and bundle API](API.md). This checks
  the application predicate on fixed evidence. A traffic rate needs its own
  time-window test.
* `GET /services/shop/report` returns an owner summary. Add `case` for the
  incident, decisions and receipt history. Keep the UTC range, generation
  time, coverage and `limitation_codes` alongside any excerpt. The receiver
  history excludes channel tests. `delivery_total` counts matching retained
  receipts before the 100-row limit. A service report selects by creation
  time. A case report follows that case across its retained history.

### Hand over a shift

`GET /services/workspaces/current/shift?minutes=60&environment=production`
reads one authorized workspace. Omit the environment for all services.
The period defaults to 15 minutes and accepts 1 through 1,440. Each service
appears once in ID order. `from` and `to` are inclusive UTC bounds.
The end is one nanosecond before `generated_at`.

* `opened`, `corrected` and `recovered` count retained rule transitions by
  assessment time within the period. A correction can refer to an older event.
* The remaining fields describe the current snapshot. `open` follows the
  signal and excludes superseded, closed and benign cases. `high` and
  `unassigned` are subsets. Follow `first_case_id` under that service for
  the highest-priority open case. The `training` group is separate. The
  `cases` group can include file imports, which do not prove live coverage.
* `pending`, `failed` and `unacknowledged` count retained incident and recovery
  deliveries across all pages, excluding channel tests. The last count means
  accepted by a receiver but not yet acknowledged by a person.
* Responding live readers include quiet sources. Paused readers count in
  the denominator. Imports, revoked sources and local readiness checks are
  excluded. Check `readiness` and `checked_at` separately.
* `latest` identifies the last recorded proposal, even outside this period.
  Recheck the gateway before relying on this state. Generating the report
  never contacts it or sends a notification. Keep the workspace ID and
  aliases private even though this response omits names and notes.

## Review without silently applying changes

For each row below, POST to `/services/shop/{area}/preview`. Inspect the scope
and result. On explicit confirmation, repeat the identical fields plus the
returned `preview_id` and `confirm: true` at `/services/shop/{area}/apply`.
Previews expire after five minutes. User, permission or configuration changes
can require a new review. Treat the preview as transient.

| Area | Fields to review | Effect after confirmation |
| --- | --- | --- |
| `routes` | `add`, an ordered array of new exact route templates. Review current routes and affected HTTP sources. | Future log normalization accepts the approved templates, up to 32 per service. Counters, checkpoints, earlier rejections and stored evidence remain unchanged. No request is sent. |
| `rules` | Current `revision` from `GET /rules` under the service, `min_denied` 4–20 and `min_errors` 3–20. Inspect the bounded comparison, including `truncated`. | Changes minimum sample sizes on subsequent observations. Training keeps its standard values. Resolve any pending or live gateway action first. |
| `storage` | `hours` of 0, 1, 24, 168, 720 or 2,160. Inspect cutoff, eligible records and protected evidence. | Lite only. Zero disables future automatic removal. Previously expired records require a backup for recovery. |

A workspace accepts up to 64 services, each with up to 32 registered source
IDs. Monitor `GET /services/shop/storage` for workspace row and byte limits,
the free-space reserve, retained replay fingerprints and any paused cleanup.
The [console guide](service-console.md) describes retention and recovery.

## Follow one record

In a Services workspace, choose a retained row in the journal and open its delivery path. Use the full opaque event ID returned by the journal for lookups. The 20-character `reference` in a trace is a display value. The trace omits raw event bodies, credentials, request headers and delivery targets.

| Call | What it proves |
| --- | --- |
| `GET /services/{service}/trace?id={eventID}` | Returns the source, last check, last successful check, current lag and state, receipt time, stored and projected timestamps and ingestion position where recorded. Missing historical measurements remain unknown. |
| `GET /live?service={service}&event={eventID}` | Replays one committed observation through the normal SSE encoder and closes the response. Omit `after` and `Last-Event-ID`. This never appends another event or schedules another message. |
| `POST /services/{service}/trace/read` | Supply `{"cursors":["…"],"replay":true}` after decoding that frame. Use `false` for ordinary live frames. Include one to 100 unique nonzero server cursors. The returned `confirmed` counts matching frames, including previously confirmed ones. |

Both `live` and `replay` can contain `sent_at` after a successful flush and `read_at` after the client reports receipt. Only the first confirmation counts. These measurements belong to the current workspace, service, actor, cursor and mode. Two tabs with the same account can share them. The running console keeps up to 4,096 entries in memory across all such keys. They expire on eviction or restart. A missing timestamp alone cannot establish a lost record. A client confirmation cannot establish that a person saw the message.

The trace also lists related cases, the opening time, whether this event was the trigger, and the linked notification IDs, attempt counts, state, queue time, acceptance time and reason when available. `limited` means more than 64 joined rows were available. `service_dropped` is the aggregate service counter. A pending retry or a receiver's acceptance is independent of the browser. For a human response inspect the [Inbox and duty route](service-inbox.md).

For a gateway incident, use [rule impact](API.md#rule-impact) to replay its expectations before changing a monitor. A monitor records future matching observations only. Creating a comparison, replaying the event or reporting a client read cannot acknowledge a case.

## Deliver and verify

Inspect `GET /services/shop/notifications`. The operator binds a private
receiver. To model a change, POST `receiver`, `min_severity` and `enabled`
to `/preview` under this path. The server reads the current binding, queue
and thresholds without sending or saving a change.

* Check the prospective filter for each rule. The example window includes
  up to 100 retained signal transitions in the last 24 hours. Only the five
  newest examples are returned. `eligible` includes `eligible_training`.
  The filter uses severity at opening. `above_threshold` includes equality.
  An update or correction alone produces no extra message.
* A recovery requires an enabled route and a retained original incident on
  this same binding with a pending or accepted delivery. A hypothetical
  opening in the preview never counts as a real delivery. Queue capacity,
  duplicate suppression and successful acceptance remain separate checks.
* `waiting` counts queued or retrying case notices at this binding.
  `sending` counts claimed notices which may complete even after pausing.
  `pending` includes all receivers and channel tests for this service.
* To save a reviewed change, POST the three exact settings plus the returned
  `revision` to `/configure`. Refresh the preview on 409. Another change, a
  new administrator grant or a panel restart can invalidate this comparison.
  New events and ordinary queue progress do not. The earlier three-field
  request continues to support direct configuration without a comparison.

Changing a route never sends past incidents retroactively. Use `/test` to
queue a separate test. Inspect `pending`, `unavailable`, `failed` and `dropped`.
The test response ID means queued. An accepted receipt and a person's
`/acknowledge` record are separate. Use `next_before` as `before` for older
pages. Recheck the receiver and current incident before an explicit `/retry`.
See [delivery semantics](service-notify.md).

In the [private lab](service-gateway.md) only, `sample` sends an ordinary
order read. `exercise` loads a fixed training set. Under
`/services/shop/protection`, read `?case=…`, check `policy.verified`, review
the observed forecast and propose against `policy.version`. The optional
`observe` step makes four fixed control reads. It requires the gateway to be
in observation mode. Approval, cancellation and rollback each require the
exact proposal `id`, `revision` and `confirm: true`. The default lease is
600 seconds. Check the independently verified operation, policy version and
controls after dispatch. Compare the equal windows only when `effect.comparable`
is true. Preserve an unconfirmed outcome or conflict for review.

## Handle interruptions

Ordinary administrative JSON bodies have a 4 KiB limit. Service creation
allows 16 KiB. Use the import-specific limits above for JSONL. Expect JSON
errors, including 400 for invalid input, 401/403 for access, 404 for absent
objects and 409 for stale state. Cancel outstanding reads on scope changes.
After an interrupted write, reload the affected object and reconcile the
result before deciding whether to retry. The service process runs readers,
delivery, expiry and gateway reconciliation independently of the browser.
Stopping the panel pauses its workers. A separate running lab executor still
owns its temporary lease. An independent observer is needed for a whole-host
outage.

Run `go test -race ./tests/contract -run OpenAPI` to check the document,
workspace headers, confirmation requirements and required JSON members against
a synthetic Lite journey.
