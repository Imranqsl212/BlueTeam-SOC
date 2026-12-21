# Portable Lite case v2

Export takes one frozen test and its evidence. The records must share a five-minute UTC bucket, workspace, source, host and user. A bundle contains at most 2,000 events and 2 MiB of JSON. Raw rows, analyst notes and the identity map stay local.

## What survives

Review the exact preview before sharing. UTC times, simple executable basenames, product categories, login outcome, rule UUIDs, exercise IDs (`e` plus 2–6 digits) and test expectations remain visible. Treat matching exercise-style IDs as public labels. Host, source, user, process instances, paths, DNS names and other event IDs use case-local aliases. Missing user identity stays missing.

Replay sorts by UTC time, then event ID. Within a timestamp, generated IDs sort between the same exercise labels as their originals. The event array keeps its input order. An exit retains the `process_exit` kind, event identity, time, product category and process alias. No PID, parent, exit message or other exit attributes are exported.

Only process-creation rules with scalar Image or ParentImage executable-name predicates using equality or endswith are portable. The writer checks each event against both rules before and after redaction. It also compares replay order, event kinds, nodes, directed edges, reasons, triggering records and finding citations. Unsupported event kinds and device-scoped endpoint rows are refused before download. The importer rechecks the complete canonical representation and labels.

## Opening older files

The reader accepts canonical v1 cases when their replay context is unambiguous. It refuses a v1 case if an event kind or product was collapsed to `other`, or if a time tie includes a remapped event ID. Older files may have lost a process exit or changed which event sorts first. A passing detection test alone cannot verify the graph. **Re-export from the original evidence workspace with the updated application.** Reopening or editing the old file cannot recover missing facts. New exports use v2 and need a v2 reader.

## Integrity and tests

The manifest records format, event schema, engine and mapping versions. SHA-256 covers each UTF-8 rule and the compact event array. The case checksum covers the UTF-8 prefix `Blue SOC case v2`, one LF byte and the compact JSON payload produced by Go's encoding/json. V1 hashes the payload alone. Preserve key order, string encoding and values. Whitespace between tokens may change. Unknown fields, duplicate keys and noncanonical values are rejected. Compare with a trusted manifest separately because anyone editing a document can replace its digests.

Run `go test -count=1 ./internal/bundle` for the compatibility, redaction and replay tests. After `make web`, run `go test -count=1 -run '^TestPortableCaseAPI$' .` for the HTTP and SQLite round trip.
