# Contribute a detection exercise

Start with the three synthetic rows in [print-preview](testdata/print-preview/events.jsonl). A print helper starts under a task runner, then a report editor. The third start lacks parent-image telemetry. The rule checks for the editor as parent. The expected positive is `job-2`. Both other events must remain unmatched, for different reasons. Missing evidence leaves the parent unknown.

## Run one check

From the repository root with Go and the locked modules cached, run the following command. It needs no web build, running server or database.

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 ./docs/contributing
```

[The test](cases_test.go) reads every case folder under `docs/contributing/testdata`. It calls the production JSONL importer and rule evaluator. It rejects invalid records, duplicate IDs, missing expectations, conflicting labels and mismatched results. A check in a temporary copy changed the required parent to `Unrelated.exe`. The command exited 1 with `"job-2" matched=false, want true`. Restoring the rule passed.

## Add a case

1. Create a sibling folder of `print-preview`. Keep the original unchanged. Use only redistributable, synthetic data and original rules.
2. Write `events.jsonl` using [the input format](../../internal/ingest/README.md). Use one unique string ID per row. The harness defaults to host `ART-01`, product `windows`, user `reader`, source `fixture` and workspace `lesson`.
3. Decide which rows must match before evaluating the rule. Put every ID in exactly one of the `positive` or `negative` arrays in `expected.json`. Include at least one of each. Keep these expectations out of the input rows.
4. Write `rule.yml` with a distinct ID. See [the supported Sigma subset](../../internal/detect/MATRIX.md). YAML single quotes preserve Windows backslashes. JSON strings require doubled backslashes.
5. Run the check above. To ensure it can also fail, change one predicate in your new rule, confirm the expected mismatch, then restore the intended rule. Run `make test` before proposing the change.

This exercise tests a local rule against its fixture. The app seeds its demo from [the third export](../../testdata/third-export/events.jsonl) and does not install contributed rules automatically. Include only the three exercise files and a brief explanation of the expected matches in a fixture-only change. Keep private logs, databases, screenshots containing customer data and generated output out of source control.
