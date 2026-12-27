# Portable Lite case v2

Export takes one frozen test and its evidence. The records must share a five-minute UTC bucket, workspace, source, host and user. A bundle contains at most 2,000 events and 2 MiB of JSON. Raw rows, analyst notes and the identity map stay local.

## What survives

Review the exact preview before sharing. UTC times, simple executable basenames, product categories, login outcome, rule UUIDs, exercise IDs (`e` plus 2–6 digits) and test expectations remain visible. Treat matching exercise-style IDs as public labels. Host, source, user, process instances, paths, DNS names and other event IDs use case-local aliases. Missing user identity stays missing.

Replay sorts by UTC time, then event ID. Within a timestamp, generated IDs sort between the same exercise labels as their originals. The event array keeps its input order. An exit retains the `process_exit` kind, event identity, time, product category and process alias. No PID, parent, exit message or other exit attributes are exported.

For process investigations, portable rules use process creation with scalar Image or ParentImage executable-name predicates and equality or endswith. The writer checks each event against both rules before and after redaction. It also compares replay order, event kinds, nodes, directed edges, reasons, triggering records and finding citations. Unsupported event kinds and device-scoped endpoint rows are refused before download. The importer rechecks the complete canonical representation and labels.

## Service HTTP cases

This local candidate supports two reviewed service HTTP rule pairs in v2. Both use scalar equality only.

* For an authentication check, each revision tests the application reader `app/1`, optionally with a supported authentication outcome.
* For a gateway check, the original rule tests only the reader `nginx/1`. The reviewed revision adds one exact route and `http_status_class: '5xx'`. The rule and all observations on that route share a single case-local alias. The reader derives the status class from the numeric HTTP status on replay.

Both regressions check individual observations. The operational detector separately evaluates paired requests and their rate over time.

The writer only accepts a single service and environment with application and Nginx observations or an application deployment marker. It replaces the service, resource, environment, source, route template and request ID with case-local values. The two training source labels are reserved so synthetic pairs remain identifiable. Original request IDs, headers, bodies and other arbitrary attributes are excluded. The reader type, UTC occurrence time, HTTP method, status, latency in milliseconds, explicit authentication outcome and rate-limit decision remain visible. Review them before sharing.

Status and latency are canonical decimal strings on the wire. They become JSON numbers on opening. The writer compares both revisions and the replay projection. It also checks pair links, ambiguous or incomplete requests, counted requests, status, timing and decision after aliasing. The reader rejects noncanonical labels even if the manifest was recalculated. Opening a bundle creates an offline review workspace with no service binding, agent, notification route or ability to modify a gateway.

A case spanning more than one five-minute UTC bucket stays local. Even a short case can cross a boundary, for example from 12:04:50 to 12:05:10 UTC. A deployment marker also counts. The local saved test remains available. Export never drops a record or moves its timestamp to fit the bucket.

## Exchanging files with RC3

The default `Export` writes v2 with `event-attrs/2`. The current reader also accepts canonical process cases in v1 or v2 and application authentication cases in v2 under the original `event-attrs/1` mapping. It verifies the original checksums before opening. Re-exporting an old v2 case by default updates the mapping declaration while preserving its payload and checksums.

RC3 rejects the default export. To send a process or application authentication case to RC3, request a separate v2 copy with `ExportForRC3` or include `"mapping":"event-attrs/1"` alongside the saved test ID in `POST /api/v1/bundles/preview`. Review that preview before sharing. Both writers apply the same checks. Only the manifest mapping changes. The current console still evaluates rules under its own mapping when it opens the copy. Inspect and open take the file as `data` and read the mapping from its manifest.

Gateway rules use the virtual status class introduced in `event-attrs/2`. Requesting an RC3 copy fails without producing a file. Use a current reader for these cases.

## Opening v1 files

The reader accepts canonical v1 cases when their replay context is unambiguous. It refuses a v1 case if an event kind or product was collapsed to `other`, or if a time tie includes a remapped event ID. Older files may have lost a process exit or changed which event sorts first. A passing detection test alone cannot verify the graph. **Re-export from the original evidence workspace with the updated application.** Reopening or editing the old file cannot recover missing facts. New exports use v2 and need a v2 reader.

## Integrity and tests

The manifest records format, event schema, engine and mapping versions. SHA-256 covers each UTF-8 rule and the compact event array. The case checksum covers the UTF-8 prefix `Blue SOC case v2`, one LF byte and the compact JSON payload produced by Go's encoding/json. V1 hashes the payload alone. Preserve key order, string encoding and values. Whitespace between tokens may change. Unknown fields, duplicate keys and noncanonical values are rejected. Compare with a trusted manifest separately because anyone editing a document can replace its digests.

Run `go test -count=1 ./internal/bundle` for the compatibility, redaction and replay tests. After `make web`, run `go test -count=1 -run '^TestPortableCaseAPI$' .` for the process HTTP and SQLite round trip. `go test -count=1 -run '^TestServiceHTTPFrozenCaseRoundTrip$' ./internal/app` checks HTTP observations and canonical re-export.

Run `go test -count=1 -run '^TestGatewayImpactExport' ./internal/app` for a gateway case with three required failures, a broken and restored draft, byte-identical re-export and a second case that crosses the UTC boundary.
