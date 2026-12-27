# Architecture

Blue SOC is one Go application with an embedded React client. Lite and Team use the same event, detection, investigation, and regression-test semantics.

## Components

| Component | Responsibility | Durable state |
| --- | --- | --- |
| Go server and CLI | Bounded import, normalization, detection, cases, replay, search, SSE, backup commands | SQLite in Lite; SQLite evidence plus PostgreSQL shared case/access state in Team |
| Embedded web client | Operations, investigation, rule comparison, tests, Academy, and administration | Current token in memory; selected non-secret UI preferences in browser storage |
| Rust endpoint preview | Low-privilege process inventory/lifecycle and opt-in file hash observations | Private device ID, sequence, and bounded complete-record local spool |
| File readers | Strict source-specific decoding into one normalized event contract | Server-owned source checkpoint in the same SQLite transaction as accepted events |
| Detection engine | Explicit Sigma subset, trace, grouping, immutable preview, and saved regression expectations | Rule copies, alerts, frozen snapshots, and test labels |
| Team store | Workspace roles, case decisions/history, access journal, retention receipts, reconciliation | PostgreSQL schema v2 |
| [Services](service-api.md) | Register scoped readers, correlate application and proxy requests, review incidents and save HTTP regressions | Dedicated service workspaces in Lite or the paired Team stores |
| [Blue Inbox](service-inbox.md) | Receive local notifications when the browser is closed | Separate recipient journal with delivery and acknowledgement records |
| Optional local model | Selects among bounded server-provided categories; server verifies citations | Local audit and usage metadata; no provider secret in evidence |
| Provider catalog/router core | Offline catalog snapshots and deterministic privacy/capability/budget route decisions | In-memory router budget; catalog snapshot store supplied by the caller |

## Ingestion transaction

The server chooses the workspace and authenticated source. A normalized event carries stable source ID, event/observed/ingest clocks, typed fields, process identity, parser metadata, source offset when available, and a raw hash. Within one SQLite transaction the importer records the accepted event or duplicate/conflict outcome, detection/case effects, the safe file checkpoint, and audit metadata. It acknowledges only after commit.

An identical event ID and payload is a duplicate. The same identity with different normalized evidence is a conflict and does not replace the first accepted record. Malformed or unsupported source input is reported rather than reinterpreted.

## Historical and live delivery

Historical queries and live delivery share the committed SQLite event rows. The live cursor is ordered per workspace and combines the storage position with a SHA-256 digest of the stored event. A missing row or reused position with different evidence returns HTTP 409 and requires operator resynchronization. SSE rechecks authorization before each poll and before each queued event.

## Profiles

- Lite binds IPv4 loopback, embeds assets, and keeps one portable SQLite database. Optional bearer-token roles are suitable for controlled local exercises, not a public listener.
- Team adds PostgreSQL roles, shared decisions/history, audit, retention, and reconciliation while evidence remains pinned in SQLite. Current launchers use a private Unix socket with TCP disabled.
- [Fleet](endpoint-install.md) adds an opt-in TLS receiver. Lite stores accepted events locally. In Team Fleet, one writer projects a PostgreSQL event journal into SQLite on the same trusted host. Enrolled devices use mutual TLS. The management console stays on loopback.
- Lite can hold an existing investigation and a separate Services workspace in one database. Each keeps its own evidence, cases and rules. Opening a [portable case](../internal/bundle/README.md) creates a review workspace without activating readers or sending notifications. [Team Services](team-services.md) uses an isolated deployment with its own recovery procedure.

## Extension boundaries

Readers decode transport-specific records; transports do not own detection semantics. Provider route metadata does not execute inference. Native parsers run as bounded child processes. No downloaded plugin, rule, model output, or event text is executed automatically.

See [the API](API.md), [live contract](CONTRACT.md), [threat model](threat-model.md), and [known limitations](KNOWN_LIMITATIONS.md).
