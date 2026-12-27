# Mixed service workload

The mixed workload exercises a disposable local Lite panel, an actual browser and a private Node notification receiver. It writes original synthetic JSONL to three new files under the lab directory. Neither a host collector nor a container runtime is started for this profile. The lab's two loopback Nginx sites run for configuration compatibility. They receive no generated request traffic from this test.

## Run it

Use a regular macOS or Linux account with the [private gateway prerequisites](service-gateway.md), built panel and protection tools, Node.js, Playwright and a local Chromium-compatible browser. The standard tool builder `ops/protection/build.sh` stages the executable set, including the separate Linux guest binary. This profile skips guest startup. Set `BLUE_PROTECTION_BIN`, `BLUE_PROTECTION_CACHE` or `BROWSER_PATH` only for alternative local build locations. The tests need permission to bind loopback and to read CPU and resident memory for the panel child via `/bin/ps -p`. Use a fresh lab and the same source revision for the panel client and server. Keep reports, binaries and execution logs outside the checkout.

```sh
node --test tests/protection/workload.test.mjs
BLUE_TEST_PROCESS_METRICS=1 node --test tests/protection/metrics.test.mjs
node tests/protection/mixed.mjs --smoke
node tests/protection/mixed.mjs
```

The three-group smoke test verifies setup and accounting. A complete run uses 30 groups, planned 4,500 ms apart. Each group waits for the preceding group to complete. Delays relative to the original schedule remain visible in `lag`. The test does not skip groups or push the schedule forward after a delay. This is a bounded functional workload. Its measured throughput depends on UI refresh cadence and on the acknowledgements required before each recovery.

Each group has a unique service unit and two phases.

| Stage | Nginx rows | App rows | Linux rows | Total new observations | Repeats | Logical requests | Paired requests |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Stop | 120 | 119 | 3 | 242 | 0 | 120 | 119 |
| Start, added | 1 | 2 | 2 | 2 | 3 | 0 | 1 |
| Complete group | 121 | 121 | 5 | 244 | 3 | 120 | 120 |
| 30 groups | 3,630 | 3,630 | 150 | 7,320 | 90 | 3,600 | 3,600 |

Each group contains 96 ordinary order requests and 24 successful sign-in records with explicit application outcomes. It also contains a heartbeat, one approved process observation and an explicit service stop. The second phase adds a service start and the previously missing application half of one order. It repeats one proxy record, one application record and the heartbeat byte for byte. A repeated record must retain the first observation and a late counterpart must leave the logical request count unchanged.

One medium-priority case is expected per stop. The matching start must recover that case while preserving the original stop evidence. The profile expects two unique receipt IDs per case. A human acknowledgement is a separate operation. After timing, the test checks the ordered pages against every expected record ID, the complete normalized SHA-256 digest and selected fields. An unset Nginx decision (a dash) is omitted during normalization.

After these checks, the driver temporarily renames the Linux file and waits for the reader to report lost visibility. It restores the same inode and verifies the reader's return. Two additional internal reader transitions, one additional case with a recovery and two additional confirmed deliveries must be observed. Source acceptance, duplicate counts and the last real input time must remain unchanged. The reader transitions are separate from the totals in the table.

## Measurement boundaries

All elapsed intervals use the driver's [monotonic millisecond clock](https://nodejs.org/api/perf_hooks.html#performancenow). The event timestamps set ordering, identity and rule windows. They are never subtracted from a browser, receiver or driver timestamp. Reported percentiles are nearest ranks over completed validated observations. Each metric also reports the sample count, attempts, errors, mismatches and timeouts. With 30 samples the 99th percentile is the largest successful duration.

- `feed` starts when the driver begins writing a phase. It ends after synchronization of all three files. The stop or start is the final line in the Linux file. Processing can begin before file synchronization completes.
- `ui` starts at the synced stop phase. It ends when the returned browser event ID is linked to the visible Log Explorer row and two animation frames have elapsed. The row must show the expected service unit and time. Builds that expose a row event ID also compare it directly. A DOM observer is armed before the writer starts. It finishes independently of the HTTP listener, case observation and next file group. This is an approximation of visibility, including refresh, browser and driver scheduling.
- `browser_wait` measures the time to the browser request that first returns the matching record. `browser_read` spans that request to the parsed response. `browser_data` spans the full interval from synchronization to the parsed response. The report includes individual offsets for that request, response and visible row. A request already underway when observation began has no matching start sample.
- `opened` and `recovered` begin at synchronization of their respective phases and end when the expected case state is observable from the service API. These are observation bounds. Evidence time is independent of commit time.
- `receipt` and `recovery_receipt` start at the corresponding synchronized phase and require both a matching unique row in the local recipient's journal and an accepted status after the recipient has replied. The driver polls the case and notification endpoints independently with a 75 ms pause after an incomplete response.
- `search` begins immediately before submitting a request-ID query after recovery. It ends after parsing and validating both counterpart IDs.
- `resources` covers the panel process only, from before the first group to the final checked lookup. It records periodic RSS samples and cumulative user plus system CPU time via `ps`. One fully occupied CPU is 100%. Record the reported CPU clock resolution, observed span and largest sample gap. The [Linux ps format](https://man7.org/linux/man-pages/man1/ps.1.html) can have whole-second CPU resolution. Peak RSS is a sampled maximum. Disk changes are logical file lengths, with SQLite, WAL, shared memory and logs shown separately. A WAL checkpoint can reduce the net file growth. Browser, gateway and receiver processes are outside the CPU and RSS numbers.

The live gateway action and rollback use a separate run. This file workload does not confirm that a gateway decision was enforced. Historical Team load numbers, active users, external web capacity and production service availability have different meanings.

## Compare the shared Lite routes

Set `BLUE_PROTECTION_BASELINE` to the absolute path of the earlier, verified Lite executable named `bluesoc`. Set `BLUE_PROTECTION_BASELINE_SHA256` to the independently recorded digest before measuring. The candidate comes from the same local protection tool directory as the mixed profile.

```sh
node tests/protection/baseline.mjs --smoke
node tests/protection/baseline.mjs
```

The comparison starts the earlier and candidate binaries sequentially, each with a separate temporary Lite database. It imports byte-identical synthetic JSONL through `POST /api/v1/imports`. Every batch must produce exactly 244 accepted observations and three duplicates. It runs the same `GET /api/v1/events?q=` lookup per batch and validates both expected source records. The first request creates a workspace. Later requests append to it. Both the binary and input digests are reported. This companion run uses a fixed UTC epoch for repeatability. It samples the panel every 250 ms and takes an initial and final reading. In a very short smoke test there may only be two samples. The service workload uses a 1,000 ms sampling interval and current UTC event times so the live source stays observable. The comparison excludes the service reader, service signals, delivery, UI and gateway. It has no fixed pacing. Do not compare the generic substring search directly to the request-ID filter in the mixed run.
