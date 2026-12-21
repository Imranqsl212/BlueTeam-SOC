# Lite local operations

Keep Lite on loopback under one trusted OS account. The application stores original telemetry alongside normalized events and analyst decisions. Use separate database paths for separate operators. Preserve the database when stopping the app. Dependencies are installed during setup. Ingestion, matching and replay can then run offline.

Use the actual local origin printed at startup for a readiness check.

```sh
curl --fail --silent --show-error "$ORIGIN/health"
```

Look for `profile=lite` and `status=ready` in the JSON response. This checks the running handler. For data readiness also open the demo incident and inspect an event. The benchmark verifies both readiness and access to the seeded incident through in-process HTTP.

## Engineering workload

Run from the repository root with the usual Go and C toolchain.

```sh
go test ./tests/perf
go run ./tests/perf -events 120
```

Omit `-events` for the two standard scales, 10,000 and 100,000. The flag selects one scale up to 250,000 when time, RAM and free temporary disk space permit. One fresh temporary SQLite database is created per scale. The harness writes sequentially to **independent workspaces of at most 10,000 events each**. At 100,000 this represents ten separate imports on one instance. Every search still targets a single workspace. No listener or external service is involved.

- The PCG seed is 42027. Input consists of synthetic Windows process starts one millisecond apart, one A hit every ten rows, one B hit every twenty. Generation time is excluded.
- Startup covers opening the database, migrations, demo bootstrap, health and incident retrieval. Compilation, socket setup and browser rendering are outside this measurement.
- Import includes JSON request encoding, the real handler, SQLite writes, A evaluation, correlation and response decoding. Retry repeats every input with append enabled. Incorrect counts, failed calls and incorrect search pages result in a nonzero exit.
- EvalBMS times the production B evaluator over normalized records in memory. Parsing, DB reads, trace storage and rendering are excluded from this metric.
- Search uses a host filter and varying inclusive start times. After one warm-up per workspace, the harness reports nearest-rank p50 and p95 across 100 pages of up to 100 rows, including JSON encoding and decoding.
- DatabaseBytes covers the SQLite file including the demo. ProcessPeakRSSBytes is the process high-water mark including the harness and previous scales. Use a single-scale invocation for an isolated process. Restricted environments may return `unknown` or `-1` for unavailable hardware metrics.

Results describe one serial run per scale on the reported host. No AI provider is used.
