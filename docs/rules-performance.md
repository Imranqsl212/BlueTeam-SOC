# Measure historical rule comparisons

This procedure measures two revisions over synthetic data in local SQLite. It exercises the [history reader](../internal/app/impact_history.go), the HTTP handler and the shared [comparison engine](../internal/ruleimpact/compare.go). The [profile tests](../internal/app/impact_bench_test.go) create private temporary stores, run one profile per process and clean up their own databases. They require no application credentials, agent, virtual machine or running server.

## Run both profiles

Use a source checkout on macOS or Linux with Go, a working C compiler for SQLite and the module dependencies installed. Keep the same machine, power settings, Go toolchain and background workload across revisions. Record the Git revision, any pending source changes, OS, processor model, physical memory and available disk space alongside each run. Use a quiet machine and keep unrelated builds and virtual machines stopped during timing.

Run these commands at the project root. The Go module cache must already contain the dependencies for offline operation.

```sh
git rev-parse HEAD
git status --short
go version
go env GOOS GOARCH CGO_ENABLED
export GOMAXPROCS=2 GOTOOLCHAIN=local GOPROXY=off
go test -p 1 -tags=impactbench -count=1 -timeout=10m -v -run '^TestRuleImpactLite10K$' ./internal/app
go test -p 1 -tags=impactbench -count=1 -timeout=10m -v -run '^TestRuleImpactServices100K$' ./internal/app
```

Require an explicit pass for each named test and one `impact_measurement` JSON object per process. An omitted test, skip, timeout, failed assertion or malformed measurement invalidates that run. A printed measurement can precede a failed assertion. Keep the test exit status and the complete set of runs. Repeat the pair with fresh temporary databases. When comparing revisions, alternate which revision runs first. Use separate runs for race checks or CPU profiling.

## Workloads and expected counts

| Parameter | Lite | Services |
| --- | ---: | ---: |
| Workspaces under analysis | 1 | 1 |
| Evidence rows | 10,000 | 100,000 |
| Event-time span in seconds | 13,591 | 18,049.9 |
| Expected populated history pages at 256 rows each | 40 | 391 |
| Base matches | 3 | 1,016 |
| Retained matches | 1 | 3 |
| Removed matches | 2 | 1,013 |
| Added, missed or unexpected matches | 0 | 0 |

Lite starts with the eight [third-export observations](../testdata/third-export/events.jsonl) and adds 9,992 unrelated process starts through the ordinary importer. A saved test requires e06 and excludes e03 and e04. The workspace limit remains 10,000 records and 16 MiB of raw data.

Services uses a separate service workspace and the standard service import endpoint with at most 500 records per source per request. One site has 1,016 Nginx records, 98,983 application HTTP records and one deployment. Of the application records, 1,016 have a matching gateway observation and 97,967 are application-only. The base selects Nginx responses. The candidate adds one route and the 5xx class. Three paired gateway responses have status 502. The saved regression includes those three positives and 30 exclusions. The fixture also bootstraps an idle eight-record demo outside the scope. The service workspace limit remains 100,000 rows and 128 MiB of minimized input. The normalized JSON sizes in this report use a different representation from the quota.

All data uses normalized event schema 1. The service readers are `nginx/1` and `app/1`. These profiles use [Sigma Lite](../internal/detect/MATRIX.md) engine `sigma-lite/1` and mapping `event-attrs/2`. Preserve these versions and the test revision with each report. The measurement markers themselves have no separate schema version.

## Time and memory

Each profile seeds once. Two fresh child processes reopen the same prepared database. Both initialize a handler and check the stored evidence count. The control process performs no comparison. The analysis process issues three sequential in-process `POST /api/v1/rule-impact` requests with scope `history`, using the same case and draft. The first call includes cold process state. The OS file cache may already be warm.

The request timer includes request construction, authorization, paged reads, both evaluations, saved-test verification, report persistence, audit and response serialization. It ends when the handler returns. The child also decodes and compares the reports outside each timed request. Its peak RSS includes these assertions. The parent reads the saved result back through the API and checks its digest. Network transit, browser rendering, imports and the background polling interval are outside the request timer.

The reader limits each query to 256 rows. Lite uses one page of up to 2 MiB. Services can read ahead by one page, with 1 MiB for each page. Large records trigger a retry at the same cursor with fewer rows. The tests verify that the generated records fit the initial allowance before estimating page counts. The transport bound covers encoded page data. Decoded events, runtime structures and results also consume memory.

| JSON fields | Meaning |
| --- | --- |
| `rows`, `event_bytes`, `largest_event_bytes`, `event_span_ms` | Evidence count, total and largest normalized stored JSON sizes, and time between first and last events |
| `estimated_pages`, `page_byte_limit` | Estimated data-bearing pages per comparison and byte allowance per encoded page |
| `base_matches`, `candidate_matches` | Verified observation counts for each revision |
| `setup_ms`, `analysis_ms` | Parent setup duration and the three timed request durations |
| `control_process_ms`, `analysis_process_ms` | Child lifetimes including initialization and test checks |
| `control_peak_rss_bytes`, `analysis_peak_rss_bytes` | Each child's maximum resident memory from OS process accounting, converted to bytes on Linux |

The private child protocol uses `impact_worker` followed by JSON with `ID`, `Digest` and `Times`. The analysis child returns the last comparison ID, a digest of the report and its three request durations. The parent verifies the digest across runs on that exact evidence. A fresh fixture changes receipt timestamps and can change IDs and hashes. Compare semantics and counts across fresh fixtures. The parent publishes only aggregate measurements.

## Concurrent service delivery

The full Services workspace has no capacity for new evidence. A second site in another active workspace shares its store and single SQLite connection. The test appends one synthetic Nginx response to a private JSONL file and invokes the ordinary service reader. Each timed interval begins with opening the file for append and ends after the reader has processed the record and committed. This includes the file write and close, normalization, storage checks, projection and incident reconciliation.

1. Warm up with five successful writes.
2. Time 50 writes without an analysis.
3. Time 100 writes starting during another comparison of the original 100,000 rows. If necessary the harness repeats that comparison, up to five attempts. Deliveries ending after the request remain in the sample.
4. Time another 50 writes without an analysis. Combining the two baseline halves accounts for the growing history of the second site.
5. Verify every stored delivery ID, including warmup and any extra boundary deliveries.

| Additional Services fields | Meaning |
| --- | --- |
| `baseline`, `with_analysis` | Each contains `count`, `p50_ms`, `p95_ms` and `max_ms` using nearest-rank percentiles |
| `concurrent_analysis_ms` | One duration per comparison during live writes |
| `live_elapsed_ms` | Whole timed delivery sequence, including waiting for the comparisons to finish and excluding warmup |
| `fully_overlapping` | Number of the 100 sampled concurrent writes that also completed before handler return |
| `live_total` | All confirmed deliveries, including warmups and any writes outside a sampling boundary |

## Check uneven row sizes

One unusually wide event can force a smaller SQLite page. Once a page uses at most a quarter of its byte budget, the next query can try twice as many rows, up to 256. Each query keeps the same byte ceiling. The first retry still starts at the previous cursor. No row from a partial page is counted.

```sh
go test -p 1 -tags=impactbench -count=1 -timeout=2m -v -run '^TestRuleImpactUnevenLite10K$' ./internal/app
```

This separate exercise adds a 220 KiB note to the first of the 9,992 unrelated process starts. Each of six iterations times a read of all 10,000 records and a full HTTP comparison immediately afterwards. The read time is separate from the comparison time. Require all six `impact_uneven` records and a passing test. The ordinary 10K and 100K profiles above do not contain this outlier.

A local comparison on an Apple M1 with 8 GiB used Go 1.26.4 with `GOMAXPROCS=2`. The two test executables differed only in the history reader. The earlier reader came from `810c4e7`. Alternating the order over four pairs of fresh temporary databases gave 24 observations per reader. A separate low-rate synthetic Lite process was running on the same host.

| Reader | Data pages per scan | Median read | Median comparison |
| --- | ---: | ---: | ---: |
| Fixed reduced size after the first retry | 1,250 | 62.13 ms | 170.06 ms |
| Recover larger pages as space permits | 45 | 9.74 ms | 109.34 ms |

All 48 comparisons retained `e06`, removed `e03` and `e04` and passed the saved test. Each run also verifies that repeated reports over its frozen evidence agree. This setup measures the effect of one wide record. It cannot predict a speedup for consistently small events.

## Check the result

Every comparison must return HTTP 200, `pass`, one passing saved test, no limitations, the expected counts and the same report digest on unchanged evidence. Both delivery samples must contain exactly 100 intervals. At least one delivery must finish entirely within the comparison. Every append must produce exactly one accepted observation and every expected ID must be present once. The handler has a 40-second deadline. Each direct reader poll has a 10-second timeout. Child processes have a three-minute timeout. The ten-minute test timeout also covers seeding.

Report all three wall times, their median, the two RSS peaks and their difference for each profile. For Services, report both sets of delivery percentiles and the differences in milliseconds. Keep the overlap count and total confirmed deliveries beside those numbers. These profiles impose no additional speed, percentile or RSS release threshold. They measure a local synthetic workload. Team network, soak, installed-package and formal acceptance checks have separate procedures and criteria.
