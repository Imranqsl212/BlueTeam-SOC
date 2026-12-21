# Compare one event with a local snapshot

In **Search**, select an event and expand **Local intelligence snapshot** in **Evidence**. Choose an authorized UTF-8 JSON file. The browser reads it in memory. The comparison makes no network requests and saves nothing to the case, database, bundle or browser storage. Switching events clears the result.

For an illustrative exercise, select `e08` in the synthetic third-export workspace and choose `web/src/intel/illustrative.json`. Both invented sources describe `reports.example.invalid`. The inventory expects this domain and the review flags it as unexpected. The sources disagree from 2026-03-10 09:10 UTC until their expiry on 2027-03-10 at 09:05 UTC. The signals do not establish malicious activity, a successful connection or data transfer.

## Version 1 format

The entire file must fit within 64 KiB. Use an object with exactly two fields, numeric `version` equal to 1 and `entries` containing zero to 128 objects. Every entry requires all seven fields below. Duplicate JSON keys, extra fields, invalid entries and repeated claims from the same source for one indicator invalidate the whole file.

| Field | Accepted value |
| --- | --- |
| `kind` | `domain` or `sha256` |
| `value` | ASCII domain of up to 253 characters with at least two labels, or 64 hexadecimal digits for a SHA-256 digest |
| `source` | 1–80 characters starting with an ASCII letter or digit. Letters, digits, internal spaces and `_.,()-` are allowed. Source labels are case sensitive. |
| `retrieved_at` | UTC time in whole seconds, for example `2026-03-10T09:05:00Z`. The device clock must have reached this time. |
| `expires_at` | UTC time in the same format, later than retrieval |
| `confidence` | Integer from 0 to 100 supplied by the source |
| `signal` | `expected` or `unexpected` in the source’s own context |

## Scope and limits

Only the selected event’s `attrs.domain`, `attrs.artifact_sha256` and `attrs.sha256` qualify. The raw event digest, original line digest and rule digest are excluded. The panel preserves the original strings and ignores ASCII case when comparing entire values of the same kind. Domain labels contain 1–63 letters, digits or internal hyphens. The final label requires a letter. URLs, trailing dots, wildcards, subdomain expansion, Unicode conversion and partial matches are unsupported.

The check uses device time at file selection. Age is time since retrieval, rounded down to the displayed unit. Reselect the file to refresh it. Expired entries remain visible but stop contributing at the exact expiry time. Both signals on one unexpired indicator produce **Conflicting signals**, regardless of confidence. Other fields are assessed separately. A missing match, an unavailable field or an expired entry leaves the assessment open.

The app cannot verify source identity, independence, clock accuracy or confidence calibration. A snapshot can have been collected after the event. Compare original records and source context before drawing conclusions. This panel never changes detections or triggers response steps.

Run the isolated tests with `node --test web/src/intel/snapshot.test.mjs`.
