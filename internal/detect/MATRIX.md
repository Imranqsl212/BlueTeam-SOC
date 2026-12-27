# Sigma Lite compatibility

Engine `sigma-lite/1` uses mapping `event-attrs/2`. Its grammar covers this project's local exercises. For comparison, the [Sigma Rules Specification 2.1.0](https://github.com/SigmaHQ/sigma-specification/blob/main/specification/sigma-rules-specification.md) defines search identifiers, string handling and conjunction within maps. The [Sigma Modifiers 2.1.0](https://github.com/SigmaHQ/sigma-specification/blob/main/specification/sigma-appendix-modifiers.md) describe suffix matching and default case behavior. Both references are dated 2025-08-02. Broader compatibility with Sigma tools is unverified.

| Area | Executable behavior | Explicit limits |
| --- | --- | --- |
| Input | One UTF-8 YAML document, SHA-256 over exact input bytes | 16 KiB, unique string keys, fixed schema. Reject explicit tags, anchors, aliases and merges. |
| Metadata | Require title and ID. Accept status, description, author and level as optional nonempty strings. | Title up to 256 characters. ID up to 128 ASCII letters, digits, underscores, dots or hyphens, beginning with a letter, digit or underscore. No UUID validation. |
| Technique references | Optional `tags` list of 1–32 `attack.tXXXX` or `attack.tXXXX.XXX` entries with decimal digits. Normalize to uppercase IDs and remove duplicates in declaration order. | Reject other tags. These are author declarations. No ATT&CK catalog or coverage verification occurs. |
| Source | Require a literal product matching the normalized event product case-insensitively and one mapped category below. | Reject services and unmapped categories. Unrelated event sources produce a source mismatch with no predicates evaluated. |
| Condition | One selection name matching its condition. All fields in the map must match. | 1–16 map entries. No expression syntax, additional selections or aggregation. |
| Attributes | Exact lookup in the event's `attrs` object. Keys follow ID syntax. Dots are literal. | No expansion or automatic field aliases. Missing and null report missing telemetry. A present non-string fails with a type diagnostic. |
| HTTP status class | On `bluesoc-service` HTTP requests, derive `http_status_class` from an integral numeric `status` from 100 to 599. The result is `1xx` through `5xx`. | Invalid or absent status gives missing telemetry. A supplied class cannot override the number. Other sources retain literal field lookup. |
| Values | Equality by default. Optional `endswith`, `startswith` or `contains` modifier. Match one literal or any of 1–32 alternatives with Unicode simple case folding. A pair of backslashes decodes to one after YAML parsing. | Nonblank strings up to 1,024 bytes each. Reject all `*` and `?` including escaped forms, other modifiers and modifier chains. |
| Trace | Evaluate in declaration order, even after a failed predicate. Each trace records field, operation, expected string, observed string and pass, fail or missing state. For a list, `expected` encodes a JSON array and `matched_index` points to the first match, starting at zero. A value of -1 means no match. | Traces contain event values. Apply the same access controls as for the original event. |

| Category | Normalized event kind |
| --- | --- |
| `process_creation` | `process_start` |
| `process_termination` | `process_exit` |
| `authentication` | `login` |
| `file_event` | `file_create` only |
| `process_observed`, `network_connection`, `network_alert`, `http_request`, `dns_query`, `login`, `cloud_management`, `file_create`, `file_integrity_observation`, `file_integrity_change`, `file_integrity_error`, `service_change`, `security_event` | Same as the category |

Use single quotes around Windows paths so YAML preserves backslashes. Parse errors invalidate the preview. Store rule revisions, snapshot IDs and evaluation times at the application layer, alongside the engine and mapping versions.

Run `go test ./internal/detect` to exercise source filtering, literal modifiers, alternative lists, tag validation, rejection diagnostics and correlation over synthetic normalized events.
