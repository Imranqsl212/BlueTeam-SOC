# Detection coverage in Lite

Open **Data → Detection coverage** to inspect the selected workspace. The panel loads on demand. Close and reopen it to take a new snapshot. The read-only `GET /api/v1/coverage` request uses the current workspace and the same access gate as Data health. All counts come from one SQLite transaction. The response includes rule and scope identifiers and attribute names. It omits record values, host and user details, case notes and raw rule text.

## Reading the snapshot

| Measure | Interpretation |
| --- | --- |
| Executable revisions | Stored YAML revisions accepted by the current engine whose SHA-256 matches the recorded digest. This includes supported previews. Unsupported or mismatched revisions are counted separately. |
| Distinct rule IDs | Unique IDs among those executable revisions. Multiple edits can share an ID. Only the active revision runs on import. |
| Observed sources and event kinds | Distinct sources and kinds across all stored events, including kinds the active rule ignores. Lite permits one configured source per workspace. With no stored events, the observed source count is zero. |
| Eligible events | Events that pass the active rule’s product and category checks. The current mapping maps `process_creation` to `process_start`. Product comparison ignores case. |
| Attribute availability | One count per distinct attribute per eligible event. Text includes empty strings. Missing includes absent keys and JSON null. Other types fail the string predicates. Dots in names are literal. A text value can still fail a predicate. |
| Rule matches | Eligible events satisfying all predicates in the active revision. This count provides no evidence of attack success by itself. |
| Saved tests | Frozen regression expectations in this workspace. The active count requires the identical YAML bytes. Opening this panel never executes tests. Use **Tests** for a fresh run when permitted. |
| ATT&CK references and verified techniques | Both are zero in this build. No [ATT&CK catalog](https://attack.mitre.org/resources/attack-data-and-tools/), metadata mapping or test-backed technique verification is installed. Rule names, comments and passing local tests cannot add a technique. |

**As of** records the server’s UTC snapshot time. The revision timestamp records when that digest was saved and may predate a workspace copy. The event range uses the earliest and latest normalized event times with their stored precision. An empty workspace has no event range. Frozen tests have no saved run date. The snapshot cannot establish uninterrupted collection, identify missing source records or estimate a coverage percentage.

## Reproducible check

In a fresh demo, two executable revisions share one rule ID. The eight events span one source and four kinds. Five events fit the active log source, five have text in `Image` and three match. No tests exist until a regression is saved.

Run the scoped checks from the repository root with cached dependencies.

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 -run '^TestCoverage' ./internal/app
```

The tests use temporary SQLite files and in-process HTTP requests. They exercise revision integrity, frozen test counts, scope isolation, empty sources, source mismatches, missing and mistyped values, duplicate field predicates and nanosecond event ordering.
