# Check a rule before activation

[Русский](rules-ci-ru.md) · [Sigma Lite matrix](../internal/detect/MATRIX.md) · [Saved tests](API.md#cli)

This command ships in the local candidate. It runs on a reviewed set of events with the same comparison engine as the application. It opens no database and creates no incidents or notifications. The installed binary and the selected suite files are enough to run it offline.

## Try the examples

In the [verified local trial folder](local-trial.md) on macOS or Linux, run `sh try.sh test`. Expect `checkout` and `third-export` to pass. Find `"e06"` on the required event line. Run `echo $?` immediately after the test to see exit code `0`. The console can stay closed.

For JSON output or a specific draft, use the CLI directly. From a source checkout with dependencies installed, run `make build`. Use the following commands from the project root. With an installed binary, replace `bin/bluesoc` with its path and point `--suite` and `--rule` at the corresponding local files.

```sh
bin/bluesoc rules test --suite tests/rules --format json
bin/bluesoc rules test --suite tests/rules/third-export.yaml --variant broken
bin/bluesoc rules test --suite tests/rules/third-export.yaml --rule testdata/third-export/rule-b.yml
```

The second command deliberately exits **1**. Run the third separately if your shell stops on failure.

For a complete comparison, the text summary names required events found by both rules. It shows up to five IDs within 96 bytes for quoted IDs and separators. A count or an omission note indicates a longer list. Use `--format json` in a private job for the full retained set.

| Suite | Original | Candidate | Broken draft |
| --- | --- | --- | --- |
| [Third export](../tests/rules/third-export.yaml) | e03, e04 and e06 | Keeps e06. The other two fail `ParentImage\|endswith`. | Misses e06 because the new parent suffix fails. |
| [Checkout](../tests/rules/checkout.yaml) | Three HTTP 5xx observations | Keeps cart-57. The other two fail the HTTP method or reader condition. | Changes POST to PUT and misses cart-57. |

The checkout example has four normalized records across two UTC hours. The two 5xx observations near checkout come from different readers. These are **event matches**. Counting requests requires reliable correlation. Neither suite models incident grouping, notification policy or delivery.

## Reuse one reviewed portable case

After saving a regression, open **Tests** as the local operator or an administrator. On the saved test, select **Review export**. Analysts can run a test but cannot export it. If the export review opened when you saved the test, continue there.

In **Review sanitized export**, check the recipient version. The default v2 file uses `event-attrs/2`. If a colleague uses an earlier RC3, select **Earlier RC3** for a process or application authentication case, review the regenerated preview, then download the `-rc3.json` copy. It uses `event-attrs/1` and retains the same event and rule checksums. The newer gateway status class requires the current build. The exporter refuses to remove that condition for compatibility.

Inspect the [portable v2 preview](../internal/bundle/README.md) and choose **Download bundle**. Keep the file private. It retains timestamps, exercise IDs, executable basenames and approved HTTP details. Only use a case and draft cleared for that job. Keep company cases and private job output off public runners.

For the current build, the suggested filename is `case-<test-id>.json` or `service-case-v2.json`. Review that exact file. In the commands below, replace `reviewed-case.json` with its path and `reviewed-draft.yml` with the path to your proposed rule.

```sh
bin/bluesoc rules test --bundle reviewed-case.json --reviewed --format json
bin/bluesoc rules test --bundle reviewed-case.json --reviewed --rule reviewed-draft.yml
```

The first command compares the embedded A and B revisions. For the second, start from the decoded YAML in `case.b` and edit a private copy. Keep the portable rule ID and the case's aliases. For a gateway test, changing the class from `5xx` to `4xx` should lose the required gateway failures. Restore the approved revision and check for exit 0.

`--reviewed` records your confirmation for this invocation only. The command accepts one regular file, rejects symbolic links and checks canonical v2 content, original digests and expectations. It never exports a case, opens a database, searches a directory or writes a replacement file in this mode. Do not combine `--bundle` with `--suite` or `--variant`. YAML suites use their own `disclosure` declaration and reject `--reviewed`.

The v2 limit is 2,000 events and 2 MiB within one five-minute UTC bucket. The result covers the selected evidence only. It cannot establish completeness of the surrounding service history. JSON uses the same result schema with one suite named `reviewed-case`. The snapshot hashes the portable events in time and ID order. Reopening the case in a new workspace gives it new receipt metadata, which can change that hash. Compare the anonymized IDs and verdicts across those environments. CLI output omits the original filename, event values, predicate literals and private draft identifiers. Alias IDs, UTC bounds and counts remain visible.

## Interpret the result

A service HTTP rule that selects a `reader` needs a record from that reader in the selected interval. A suite containing only application records cannot verify a gateway rule. `base_reader_missing` or `candidate_reader_missing` in `limitations` means exit 2. The diagnostic can include missed IDs, but the incomplete run cannot confirm a regression.

An explicit `source_id` also needs a record from that input. The same record must meet the rule's reader condition if present. With HTTP data but no such record, expect `base_source_id_missing` or `candidate_source_id_missing` and exit 2. Alternatives on one field remain OR conditions.

| Exit | JSON `status` | Meaning |
| --- | --- | --- |
| 0 | `pass` | Every required positive matched and every explicit negative stayed unmatched. |
| 1 | `regression` | The draft missed a required event or matched a negative example, with sufficient data. |
| 2 | `insufficient_data` | Coverage is partial, labels fall outside the window, a source or field is unavailable, a field has the wrong type or a comparison limit was reached. |
| 2 | `error` | Input, execution or cancellation prevented a complete result. |

The JSON contract is `blue-soc-rules-result/1`. Each entry in `suites` includes the UTC bounds, engine, mapping, revision digests and `snapshot` of ordered, normalized events. The offline importer uses a fixed clock. Its snapshot is repeatable for the same suite and can differ from a separately imported live case.

Compare `retained`, `removed` and `added` with `missed` and `unexpected`. Only explicit expectations decide a regression. `changes` lists the event ID, reason and both predicate traces in declaration order, without values. An addition shows what failed before the edit. A removal shows what fails after it. `buckets` counts base and candidate matches by service and UTC hour. An empty service means no service label was available. If `limitations` is nonempty, treat any displayed counts and IDs as partial. A suite with insufficient data takes precedence over any regression. An execution error discards the aggregate report.

## Prepare one reviewed suite

1. Copy one example to a private directory. Choose synthetic or previously reviewed de-identified data. Check all IDs, labels, service names, rule fields and data values. Only then set `disclosure: reviewed`. This declaration records your decision. The CLI cannot verify that a file is safe to share.
2. Set a unique lower-case `name`, workspace, source and defaults required by your JSONL records. Use a literal `events: |` block, one object per line. Use quoted RFC3339 timestamps for `from` and `to`. Both endpoints are inclusive. Order is determined by instant, then event ID.
3. Set `rows` and `events_sha256` from the reviewed JSONL. Hash the decoded block with LF endings including the final newline. For the first example, `shasum -a 256 testdata/third-export/events.jsonl` reproduces that hash. Use `coverage: partial` for missing records or an interrupted source. Only use `complete` when you can establish the selected history is complete. The digest detects a change to those bytes, without proving source completeness.
4. Set `positive` to at least one required ID. Put explicit counterexamples in `negative`. IDs must be unique across the two lists. Keep the same rule ID in `base` and `candidate`. A deliberate `broken` revision is optional. To try a different draft without editing the suite, pass `--rule FILE` with a single suite.

Sigma Lite uses one named selection and string predicates. With mapping `event-attrs/2`, a Blue SOC service HTTP record exposes `http_status_class` derived from its numeric status. Use the quoted string `'5xx'` to select that class. Numeric comparisons are unsupported. The importer rejects malformed rows. Missing telemetry on an individual record is visible in its predicate trace. An entire field absent across the applicable source prevents a pass.

The CLI reads up to 32 YAML suites in one directory, without recursion. Each suite allows up to 10,000 rows and 4 MiB. Combined inputs are limited to 16 MiB and combined suite reports to 8 MiB. The comparison allows 4,096 service-hour groups and a 4 MiB detail budget per suite. The command has a 30-second deadline. A failed launch, invalid output or any nonzero exit must fail a normal CI check.

## Verify the CLI itself

```sh
node tests/rules/check.mjs bin/bluesoc
```

The [manual GitHub Actions example](../.github/workflows/rules.yml) installs build dependencies before running this [offline check](../tests/rules/check.mjs). It needs no application credentials. It validates both positive suites, the exact exit code and failed parent condition on e06, exit 2 on a missing file and an identical result after restoring B. It prints only a summary. Keep company data and private reports out of public jobs.

## Local measurement

For measurements through SQLite and the history API, follow the [two-profile procedure](rules-performance.md). It includes a separate control process and concurrent synthetic deliveries.

The [comparison benchmark](../internal/ruleimpact/compare_test.go) feeds one synthetic in-memory scope in pages of 256. All event timestamps tie. IDs increase, and the first event on each page matches both revisions. On an Apple M1 running macOS ARM64 with Go 1.26.4 and `GOMAXPROCS=2`, three single-iteration runs per size produced the following measurements.

| Events | Retained | Elapsed per run, ms | Process maximum RSS, bytes |
| ---: | ---: | --- | ---: |
| 10,000 | 40 | 22.108, 20.267, 20.325 | 12,812,288 |
| 100,000 | 391 | 204.444, 203.497, 204.414 | 21,250,048 |

Each row used a separate Go test process measured with macOS `/usr/bin/time -l`. Timing includes generating IDs and evaluating the two rules. It excludes database reads, storage, concurrent delivery and rendering. The larger scale exercises the paged engine directly. The Lite workspace and CLI suite limits stay at 10,000. To repeat the timing without the process memory counter, run

```sh
GOMAXPROCS=2 go test -run '^$' -bench '^BenchmarkComparison$' -benchtime=1x -count=3 -benchmem ./internal/ruleimpact
```
