# Disposable Team workload

## RC2 on 22 December 2026

Both trials passed on one Apple Silicon Mac with 8 GiB, Go 1.26.4 and PostgreSQL 14.18. The capacity driver from release source `080669dc3fc9591f64a8bee89be3b62099e86e7b` embeds the Team application and receiver. Its SHA-256 stayed `7d2ef7b8826fce4179c4737475bbe57b47ef1a2ae0b484cc06302a1a58e3b391`. A separate 60-second probe passed first. The ten-minute run finished before the hour started. There were no concurrent local builds during these workloads.

The fixed plan uses 500 synthetic devices, 20 workspaces, 1,000 accounts, 100 logical analyst sessions, three senders, one active batch per workspace, at most five rows per batch and 60 SSE subscriptions. It schedules 100 ordinary events per second and 500 health rows per minute. The dispatch limit stayed 5,000 ms. Each profile includes 20 process-start records among the ordinary events. The remaining ordinary rows are connection tests. See the [process replay](#process-replay-diagnostic) for the higher process share.

| Command | Criteria | Events + health | SSE frames | Peak dispatch, ms | Receipt p95 / p99 / max, ms | SSE p95, ms | Drain, ms |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `make team-load-network` | 13/13 | 60,000 + 5,000 | 195,000 | 89.314 | 16.833 / 30.660 / 186.527 | 241.667 | 126.586 |
| `make team-load-soak` | 13/13 | 360,000 + 30,000 | 1,170,000 | 1,761.481 | 14.037 / 25.656 / 1,873.592 | 240.328 | 84.874 |

Every scheduled row had a fresh receipt by the target. All 60 subscriptions in each run matched their own planned ID sequence. There were zero duplicate, foreign, invalid, reordered or missing frames and zero unacknowledged rows in either store. Each run checked the original bytes, hashes, IDs and order in PostgreSQL and SQLite and matched all 20 workspaces again after restart. Each restart exercise intentionally retried 65 rows. The system recognized those retries without adding records. The trials completed 2,000 and 12,000 analyst operations, including 100 and 600 verified edits. The cross-workspace control returned HTTP 404 in each trial. Both temporary stores were removed.

| Profile | PostgreSQL start, s | Warmup, s | Delivery, s | Steady, s | Reconciliation, s | Restart, s | Shutdown, s | Total, s |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| network | 0.972 | 17.251 | 599.960 | 600.000 | 7.249 | 6.268 | 1.980 | 643.735 |
| soak | 0.964 | 18.743 | 3,599.961 | 3,600.000 | 48.106 | 100.699 | 10.958 | 3,840.369 |

Delivery is contained in the steady window. Total time also includes setup, sampling, cross-workspace checks, drain, verification and cleanup. On normal completion the drain is the remaining time waiting for readers. There was no failure-prefix drain in these two runs.

### Last minute of each profile

The table shows whole-run confirmed rows and last-minute timings in milliseconds. Release interval is a mean. The other durations are maxima for individual spans, which can overlap or belong to different batches. The connection columns measure checkout alone. SQL includes the client round trip. SQLite load is projection work. Neither peak dispatch nor peak receipt is a service guarantee.

| Profile | Workspace | Total rows | Mean release interval | Scheduled to worker | Append checkout | Insert SQL | Journal checkout | Journal SQL | SQLite load |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| network | 0 | 24,250 | 118.806 | 31.213 | 0.008 | 21.438 | 0.008 | 5.109 | 40.655 |
| network | 17 | 2,144 | 702.392 | 89.280 | 0.002 | 5.657 | 0.003 | 0.965 | 83.322 |
| soak | 0 | 145,500 | 118.800 | 25.386 | 0.011 | 4.072 | 0.006 | 1.034 | 14.165 |
| soak | 17 | 12,868 | 702.437 | 8.379 | 0.003 | 6.130 | 0.001 | 0.344 | 8.690 |

The PostgreSQL application pool reported 0 waits during the ten-minute trial and 20 during the hour, totaling 1.953 ms of pool waiting. Counts exclude role admission. At 546.850 s in the network run, workspace 17 batch 19,323 waited 89.280 ms for assignment. Its preceding heartbeat returned at 546.939271 s and released the workspace at 546.939279 s. The new request started at 546.939314 s. Of the heartbeat's 97.182 ms request time, 83.322 ms fell within SQLite load. The one-hour peak of 1,761.481 ms occurred outside the retained minute. The maximum dispatch lag within that minute was 25.456 ms across all workspaces. The trace cannot attribute the earlier peak to a specific workspace or SQL operation. The full elapsed time left 29.631 s of the 3,870 s stage allowance. This is limited headroom on one host. The original failed runs below had different builds and timings.

## Earlier attempts on 21 December 2026

On 21 December 2026 the ten-minute synthetic workload passed all 13 checks with 65,000 acknowledgments, 195,000 stream frames, no duplicates and 20 restarts. Peak dispatch delay was 163.305 ms. These measurements used a development build with partitioned new journals on a single Apple Silicon host. They do not establish a capacity guarantee for this source preview.

| Hour attempt, oldest first | Delivery before stop | Confirmed IDs matching PostgreSQL and SQLite | Stream check |
| --- | ---: | ---: | --- |
| Original queue limit | 54:23 | 353,285 | 163 frames unread at cancellation, no separate drain |
| Arrival index | 30:14 | 195,953 | 44 missing frames at failure, all confirmed frames received after draining |
| Partitioned journal | 35:05 | 227,470 | 32 missing frames at failure, all 682,410 confirmed frames received after draining |

The last of those three runs failed the five-second dispatch deadline at 2,104.750085 seconds for batch 74,192 in workspace 15. It confirmed 209,972 events and 17,498 health rows. All 20 workspaces matched the confirmed ID prefix before and after restart. Three additional PostgreSQL rows without receipts appeared in SQLite after restart. Subscribers caught up in 355.197 ms. The 487,590-frame difference against the complete plan is outside the confirmed prefix. The failure concerns delivery timing. It does not establish loss of confirmed events.

Other local build and browser work overlapped the third trial on 21 December. The impact on timing is unknown. None of the three attempts completed full hour acceptance. The detailed measurements below describe earlier development builds.

## Bounded grant reads and pinned pages

In a later run on the same date, both fixed-duration profiles passed all 13 criteria on 21 December 2026. Private source revision `7bef898468a27c476bca8b369da0c88425adaecd` produced driver SHA-256 `f593db5091c3bbad0a0da69ce3b6ca24d4cb4adf0fadd62ad409966ce6d9037e`. The application used macOS ARM64, 8 GiB RAM, Go 1.26.4 and local PostgreSQL. The same executable ran the profiles in sequence. Both plans matched the preceding build's workload, limits and disk floor, including three senders, nine pooled connections and the five-second dispatch deadline.

| Profile | On-time events + health | Analyst actions / edits | Verified SSE frames | Dispatch peak | Receipt p95 | SSE p95 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 600 s | 60,000 + 5,000 | 2,000 / 100 | 195,000 | 38.635 ms | 10.763 ms | 240.961 ms |
| 3,600 s | 360,000 + 30,000 | 12,000 / 600 | 1,170,000 | 1,085.697 ms | 13.679 ms | 240.909 ms |

The driver verified ordered records, source hashes and commit clocks. An independent receipt check matched all workspace and subscriber counts and sequence digests. All 60 subscriptions finished without duplicates or missing frames. PostgreSQL and SQLite agreed on all 65,000 and 390,000 acknowledged IDs before and after restarting all 20 application projections and receivers. PostgreSQL stayed up. All temporary stores were removed. The network receipt SHA-256 is `7964a56271d65712819831f21fd1e73044bf2094af3c47088f722789c8d42dcb`. The hour receipt SHA-256 is `a537213776c5cb6d0f67801a3e5299dcbf56e42f89f71c5d2974985e1efcb40b`.

The PostgreSQL pool recorded zero acquisition waits in both delivery windows. In the last complete minute of the hour, 53,612 role reads waited an average of 100.30 µs for admission. The journal trace had 2,120 page reads with zero redundant head lookups. See the [paired comparison](#connection-availability-during-the-3504-interval) for the latency trade-off. These results cover a single host and a workload dominated by connection checks. The hour included 359,980 connection checks, 20 process starts and 30,000 health records. A process-heavy workload with out-of-order delivery needs a separate measurement.

## Investigating the dispatch limit

The earlier `ac1a618` hour stopped during delivery. The dispatcher checks the oldest waiting start, including when the preceding request for the same workspace is still active. The worker checks the same five-second limit after preparation. Only a successful send releases that workspace for its next request. In the old receipt, workspace 0 had 27,421 successful batches and one additional started batch. The corresponding zero-based plan indices were 115,107 (last success), 115,112 (started without a receipt) and 115,116 (still queued). The last batch could not have reached the worker check. Its start was due at 3,258.000 s. The queue check fired between 3,263.000 s and the sender join at 3,263.002005 s. The old receipt did not timestamp the failure separately.

The half-open interval [0, 3263) contains 326,300 events and 27,192 health rows. Of the 353,492 planned rows, 131,880 were due in workspace 0 and 221,612 elsewhere. The other 19 workspaces confirmed all their rows. Workspace 0 confirmed 131,673. The 207-row deficit includes five from the unconfirmed predecessor plus 40 queued batches of five and two health rows. Five additional rows became due exactly at 3,263.000 s. This arithmetic identifies where dispatch stopped. It does not time the previous batch's internal operations.

The old SSE deficit against 353,285 receipts was 163 frames. Workspace 0 lacked 51, 46 and 51. Workspace 18 lacked three per subscriber and workspace 19 lacked zero, three and three. The old full-plan deficit of 110,308 also includes 110,145 frames for rows without receipts. The run canceled readers without a separate drain. How many of those 163 frames would have arrived remains unknown.

### Reading current diagnostics

- `dispatch_trace` retains the last minute of batch and analyst timings on a monotonic clock. At failure, `first_failure.site` distinguishes `queue_deadline` from `worker_deadline`. Inspect each workspace's last successful, active and first waiting batch, due counts and worker occupancy. For a persistently busy workspace 0 the average service budget is 60,000 / 505 ≈ 118.8 ms per batch. Idle periods count in observed gaps. This is a capacity estimate only.
- Join `receiver_trace` to the dispatcher by batch index. Its columns identify nested TLS, access, pool checkout, transaction, journal, projection and publication intervals. A zero boundary was not observed. The head lock interval includes executing the locking SQL. The device interval includes the registry lookup. Check runtime samples for changes in cumulative CPU, GC pauses and the wall clock relative to steady time. PostgreSQL checkpoint markers use driver observation time. Do not subtract monotonic clocks across processes.
- `sse_drain` records each subscription's validated ordered prefix at the first delivery failure and after a bounded drain. Targets come from receipts, including any fresh responses during sender shutdown. Rows stored without client acknowledgment appear separately in `receipt_prefix`. Draining cannot turn a failure into a pass. Deadlines, resource alarms and reader errors can interrupt diagnostics.

### Separating PostgreSQL pool acquisition and statement time

For one batch, read the receiver spans on the driver clock. The append transaction separates `postgres_checkout`, `postgres_begin`, the locking head query, duplicate check, insert, head update and commit. The ordered page read uses the committed append position. Startup validates the stored prefix against a single observed journal head. Both paths avoid another head lookup per page, so absent `journal_head_checkout` and `journal_head_sql` spans mean no standalone lookup occurred. Pair `journal_rows_checkout` and `advance_checkout` with their corresponding `_sql` spans. A full case publication records its own checkout, begin and commit. Client statement time includes protocol, server work, locks, scanning and validation. Overlapping parent spans must not be summed.

Standalone role reads share a limit per PostgreSQL pool. With at least two slots they leave one third of the pool, rounded down with a minimum of one slot, available to other work. The nine-connection test pool permits six simultaneous standalone reads. The four-connection CLI pool permits three. Unbounded and single-connection pools keep their existing behavior.

The bounded `role_trace` counts standalone role lookups by completion second. It reports time waiting for admission (`admission_us`), acquiring a connection (`checkout_us`) and using it (`after_checkout_us`), including peaks. Add both waiting times when comparing role latency across builds. The same HTTP request can have concurrent readers. Every SSE poll, enqueue and disclosure still checks current authorization. A standalone read executes the locking query in its implicit PostgreSQL transaction. Decision reads and writes retain their explicit transaction and hold the grant lock through the protected work.

For the 35:04 stop, run `BLUE_SOC_TEAMLOAD_ADMISSION_REPLAY=1 go test -p 2 -tags capacity -count=1 -timeout=10m -run '^TestAdmissionReplay$' -v ./tests/teamload` in isolation. This seeds 221,000 rows and exercises [2040, 2160) across a heartbeat boundary with the same sender count and deadline. It is a diagnostic with a populated fixture. Only the full profiles count toward acceptance.

To replay [1800, 1860), set `BLUE_SOC_TEAMLOAD_QUEUE_REPLAY=1` and use `go test -p 2 -tags capacity -count=1 -timeout=10m -run '^TestQueueReplay$' -v ./tests/teamload`. The same private report option below applies. The fixture seeds 195,000 records, including 72,750 in workspace 0, and restores prior edits. Diagnostic replays sample aggregate PostgreSQL activity once a second using the existing pool only when at least two connections are idle. These samples exclude the observer and omit SQL text, credentials and payloads. Missing samples do not establish that the database was idle. The timed network and soak profiles never issue these diagnostic queries.

### Replaying minute 54

Run `BLUE_SOC_TEAMLOAD_HOT_REPLAY=1 go test -p 2 -tags capacity -count=1 -timeout=10m -run '^TestHotReplay$' -v ./tests/teamload` on the disposable host. For a private JSON report, set `BLUE_SOC_TEAMLOAD_HOT_REPORT` to a new absolute filename in a private directory. This test preloads the scheduled 351,000 rows, catches up the SQLite projections, reconstructs prior edits and resumes all 60 readers at their cursors. It measures [3240, 3300) at the original cadence. Prior read traffic, cache state, device timing and checkpoint history are not reproduced. It never substitutes for either timed profile.

The live Team projection now indexes `events(w)`. SQLite orders equal keys by rowid, allowing an ordered seek for each SSE cursor and a reverse seek for the dashboard. Setup installs the index on both fresh and populated projections without rewriting cursor positions or event data. Existing projections require extra disk space and a one-time index build at setup.

## Connection availability during the 35:04 interval

The 120-second diagnostic covered [2040, 2160) with 221,000 synthetic rows already projected, including 82,450 in workspace 0. Each trial accepted 12,000 events and 1,000 health rows in 4,240 batches, completed 400 interactions and validated 39,000 frames on 60 streams. The earlier five-second dispatch failure did not reproduce in this window. The diagnostic cannot recreate the machine's preceding 34 minutes.

| Build in execution order | Fixture setup, s | Pool waits | Cumulative pool wait, s | Receipt p50 / p95, ms | Peak dispatch delay, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| `60e45bd` during other local work | 342.623 | 6,907 | 18.211 | 12.259 / 42.055 | 274.224 |
| `7bef898` | 56.369 | 0 | 0 | 7.469 / 13.408 | 37.825 |
| `60e45bd` repeated immediately afterwards | 55.606 | 22,564 | 10.902 | 7.579 / 10.487 | 28.158 |

The last two setups were closest in duration. Their final-minute traces each contained 2,120 deliveries. The updated projection eliminated all 2,120 additional head lookups and reduced mean journal page time from 0.335 to 0.239 ms. Mean standalone role wait was 116.16 µs before admission and 0.07 µs at pool checkout on the new build, versus 77.20 µs at checkout with unrestricted admission. The limit keeps connections available to other work. It moved some waiting to standalone grant readers. The higher p95 receipt time in this pair prevents a general latency improvement claim. The two-minute diagnostic provides no credit toward the full timed profiles.

## PostgreSQL waits and journal retest

On 21 December 2026 the minute-30 diagnostic replay started with 195,000 synthetic records and repeated 6,000 events, 500 health rows and 200 analyst actions. Three concurrent journal inserts took 1,949.597, 1,903.185 and 1,857.174 ms. Their individual batches spent at most 0.005 ms acquiring PostgreSQL connections in total. During the overlap, six connections were idle and the observer counted one `IO/DataFileExtend` and two `Lock/extend` waits. Workspace 17 batch 65397 waited 1,415.133 ms to start and took 9.206 ms to finish. The older timed stop at batch 63913 had no such wait samples.

| Diagnostic setup | Mean connection use per standalone role check, µs | Maximum journal INSERT, ms | Maximum workspace 17 dispatch lag, ms |
| --- | ---: | ---: | ---: |
| Explicit role transaction, one journal | 376.039 | 1,949.597 | 1,415.133 |
| Single locking role statement, one journal | 244.239 | 505.639 | 151.990 |
| Single locking role statement, partitioned journal | 246.862 | 16.470 | 3.157 |

New journals use 16 hash partitions by workspace. Workspaces can still share a partition. Existing tables retain their layout. No diagnostic replay crossed five seconds. These single-run maxima cannot establish the exact cause of the earlier deadline or predict sustained capacity.

Both local profiles used snapshot `60e45bd9a03fd69826995df28bd6d12479191553` and driver SHA-256 `120fbe31fb3adec8c5954083ef356a858a9417a92950e4ba3e79fce787c99b54` on macOS ARM64 with Go 1.26.4 and PostgreSQL 14.18. Workload, three senders, delivery order, transaction guarantees, dispatch limit and all criteria were unchanged.

| Profile | Delivery, s | On-time events + health | Validated SSE / full plan | Receipt / SSE p95, ms |
| --- | ---: | ---: | ---: | ---: |
| 600 s PASS | 599.962 | 60,000 + 5,000 | 195,000 / 195,000 | 11.726 / 240.899 |
| 3,600 s FAIL | 2,104.762 | 209,972 + 17,498 | 682,410 / 1,170,000 | 34.701 / 244.473 |

The network trial passed 13/13 criteria with a maximum dispatch lag of 163.305 ms, all 60 subscriptions, 2,000 analyst actions, 100 edits, full store reconciliation and 20 restarts.

The hour stopped at 2,104.750085 s. Workspace 15 batch 74192 had waited 5,000.085 ms without assignment. The queue grew from one due batch at 2,095 s to 178. The three senders completed 59 batches during the failed batch's wait while another 179 became due. PostgreSQL checkout and client statement spans occupied 31.62% and 34.02% of available sender time respectively. Slowdowns affected multiple stages and workspaces. The timed trial has no database wait-event samples. Local cache cleanup during minutes 27–29 and other local activity limit attribution to a particular host resource.

At the stop, readers lacked 32 of 682,401 expected frames. One more response during shutdown added nine expected frames. All 60 subscriptions caught up within 355.197 ms of failure with no observed duplicate, foreign, invalid or reordered frames. All 227,470 confirmed IDs matched both stores before and after restart. Three additional unacknowledged rows in workspace 14 reached SQLite on restart. Full byte, order and clock reconciliation remained incomplete. Cleanup succeeded for both profiles.

## Dispatch retest on 21 December 2026

Private snapshot `c389c40880e303cf3a73aff5da9bdc6bfb905bc2` ran both profiles consecutively on macOS ARM64, Go 1.26.4 and PostgreSQL 14.18. Driver SHA-256 `df3acce61e9c8ce4ec73420c229354cfe0b21fea781e146202079212ab3e5a68` was unchanged. Each profile retained its previous limits, workload and stage configuration.

The separate minute-54 diagnostics each processed 6,000 events, 500 health rows, 200 analyst actions and 19,500 SSE frames. The arrival index removed the temporary sorts for cursor and latest-event reads. In workspace 0, SQLite checkout p95 fell from 20.402 to 0.001 ms and the maximum from 986.110 to 1.402 ms. Peak dispatch lag fell from 873.810 to 83.013 ms. The original five-second stop did not recur during either diagnostic.

| Profile | Delivery, s | Events + health confirmed | IDs matched before / after restart | SSE received / expected from receipts | Batch receipt / SSE p95, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| 600 s PASS | 599.958 | 60,000 + 5,000 | 65,000 / 65,000 | 195,000 / 195,000 | 10.324 / 241.244 |
| 3,600 s FAIL | 1,813.853 | 180,880 + 15,073 | 195,953 / 195,953 | 587,859 / 587,859 | 37.133 / 247.872 |

The network trial passed all 13 criteria, including all 60 subscriptions, both stores, original bytes, order, commit clocks, 2,000 analyst actions, 100 verified edits and 20 restarts. The maximum dispatch delay was 119.609 ms.

In the hour trial, batch 63913 was due at 1,808.850 s in workspace 17. Its predecessor released that workspace at 1,809.710720 s. The dispatcher recorded `queue_deadline` at 1,813.852826 s before assigning the batch. The queue reached 178 due batches including one over the limit. The maximum start lag for completed batches was 4,496.109 ms. During the failed batch's 5,002.826 ms wait, the three worker slots were occupied 98.77% of the time. Only 42 batches completed, averaging 342.884 ms per send. Multiple receiver stages slowed across workspaces. PostgreSQL append, journal reads and advancing publication together occupied about 69% of available sender time. The trace cannot separate individual database waits, CPU scheduling or storage stalls.

At failure the 60 readers lacked 44 frames against receipts. They reached all 587,859 confirmed frames within 281.454 ms of failure. Zero duplicate, invalid, foreign or reordered frames were observed. The 582,141 remaining frames against the full plan represent rows without receipts. PostgreSQL contained three additional rows each in workspaces 15 and 16. SQLite recovered these six rows on restart. All 20 confirmed ID sequences matched before and after restart. The interrupted run completed 6,043 of 12,000 interactions and did not reach full reconciliation. Both trials removed their temporary data.

## 21 December 2026 · Team validation

The earlier pair ran on Apple M1 with 8 GiB of RAM and PostgreSQL 14.18. Snapshot `ac1a61818ff2bd052c7056b9bf92cc3b04d93887` and driver SHA-256 `8e7f3685fcc1e50f4981cc41f43778c3831f2b55bde142a754d32a89bfb068a8` were unchanged across both trials. The dispatch limit remained five seconds.

| Profile | Delivery, s | Events + health confirmed | IDs matched before / after restart | SSE received / expected from receipts | Batch receipt / SSE p95, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| 600 s PASS | 599.956 | 60,000 + 5,000 | 65,000 / 65,000 | 195,000 / 195,000 | 9.669 / 241.301 |
| 3,600 s FAIL | 3,263.002 | 326,095 + 27,190 | 353,285 / 353,285 | 1,059,692 / 1,059,855 | 17.166 / 255.664 |

The network profile passed all 13 criteria with 2,000 interactions and 100 verified edits. The hour stopped when dispatch for batch 115,116 in workspace 0 exceeded the schedule limit. The maximum among completed starts was 1,915.426 ms. The stopped batch does not contribute to that maximum. The UTC delivery interval spanned 3,871.734 seconds versus 3,263.002 seconds on the monotonic timer. The available measurements do not isolate the cause of the stall.

All 20 workspaces matched their acknowledged ID sequences in both stores with no extra rows before and after application, SQLite and receiver restart. PostgreSQL remained running. Both trials reported zero duplicate fresh rows or SSE frames. Intentional replay returned 65 duplicate rows per trial. In the failed hour, one started batch had no receipt. At cancellation 163 frames were unread across 60 subscriptions, including 148 in workspace 0. The entire plan included 1,170,000 frames. The partial ID check does not establish a full reconciliation of original bytes, ordering and commit clocks. Temporary data cleanup passed. The network receipt SHA-256 was `003d93ccf60018fe6bc64905f080eb83a647a53bece37a9a8e4c2718cd0b010a`. The hour receipt SHA-256 was `fc554c92e6a40a3784aef13e3616757963ffb88f2c6c110af31c316d2298b14b`.

A separate process-group SIGINT exercise on this build checked all 1,986 acknowledged IDs before shutdown and retained the incomplete result. An earlier network attempt on this build stopped at 432.728 seconds on one invalid SSE record or timestamp. It checked 46,881 acknowledged IDs in both stores before and after restart with 140,569 of 140,643 expected frames, zero duplicates and SSE p95 of 241.904 ms. The local passive batch benchmark with 1,000 cases measured 9.839 ms for full reads and 0.393 ms for guarded reads (medians of three runs on two Go CPUs).

### Earlier builds on 21 December

The synthetic workload on an Apple M1 with 8 GiB of RAM and PostgreSQL 14.18 kept the five-second dispatch limit. Build `c14fe70` passed 600 seconds. Its hour attempt stopped during a case edit after 242.010 seconds of delivery. An HTTP 409 was followed by an unchanged version. All 26,222 confirmed IDs matched in both stores before and after application restart. At cancellation subscribers had read 78,615 of 78,666 frames expected from receipts, with zero duplicates. No full reconciliation ran.

A regression test reproduced an append window between reading evidence and saving the decision. A live edit now retains the projection transaction until PostgreSQL finishes the decision. Stale edits still fail. Separately, the local passive batch benchmark with 1,000 cases fell from 10.212 to 0.391 ms per operation (medians of three runs, two Go CPUs).

Both follow-up profiles use snapshot `8805a070d1a6cf686275dbdcbe0426e60d3f8db9` and driver SHA-256 `3c87a978911e765d7a60130abe0fc4426fa941bc1c3c1532a38c05bd5d8ad2bb`. The 600-second profile passed all 13 criteria. It verified 60,000 events, 5,000 health rows, 2,000 interactions, 100 edits and 195,000 SSE frames with zero missing or duplicate frames. Dispatch lag peaked at 228.469 ms. Batch receipt p95 was 11.445 ms and SSE p95 was 242.824 ms. The 20 PostgreSQL and SQLite ID sequences matched before and after reopening the applications and receivers. PostgreSQL stayed running. The operator stopped the hour profile after 618.693 seconds. The driver confirmed 61,871 events and 5,156 health rows. Subscribers received 201,046 of 201,081 expected frames with 35 unread and zero duplicates. SSE p95 was 283.345 ms. The scan inherited a canceled context and read no rows before cleanup. Database equality is unknown for this attempt.

## Earlier trials

On 19 December 2026, one Apple M1 host with 8 GiB RAM and PostgreSQL 14.18 ran four timed synthetic workloads. The one-hour attempt ended with `FAIL` during `team_reconcile`. The runner accepted 360,000 events and 30,000 health records. All 1,170,000 planned SSE frames arrived. Acknowledgments for 105 events came after the deadline. The final database comparison failed without identifying a specific cause. Ten minutes is the longest complete interval in this series. A separate single-pass population check reached 10,000 identities. This figure gives no sustained rate for that population.

## Reproduce a bounded trial

Use an ordinary account on an isolated host with the project toolchain, local dependencies, and trusted `initdb` and `postgres` executables on `PATH`. Build the client with `make web`. Run one trial at a time. Each execution provisions its own PostgreSQL cluster on a private Unix socket, local SQLite projections, loopback HTTP and TLS listeners. It accepts no existing database, account file or remote target. The load generator uses synthetic clients and starts no collector, browser or model.

| Command | Exercise | Wall limit, s | Directory / largest projection, MiB | Go soft memory / RSS limit, MiB |
| --- | --- | ---: | ---: | ---: |
| `make team-load-plan` | Preview the 600-second allocation without listeners | — | — | — |
| `go run ./tests/teamload -profile=team_soak` | Preview the hour allocation without listeners | — | — | — |
| `make team-load-devices DEVICES=100` | One workspace, one delivery pass | 45 | 160 / 16 | 112 / 192 |
| `make team-load-devices DEVICES=1000` | Same population check at 1,000 | 90 | 224 / 32 | 112 / 192 |
| `make team-load-devices DEVICES=10000` | Same population check at 10,000 | 360 | 512 / 160 | 112 / 192 |
| `make team-load-probe` | Mixed workload, 60 seconds | 150 | 336 / 32 | 112 / 192 |
| `make team-load-network` | Mixed workload, 600 seconds | 780 | 1,536 / 256 | 112 / 192 |
| `make team-load-soak` | Mixed workload, 3,600 seconds | 3,870 | 3,840 / 896 | 288 / 512 |

The execution targets supply the `capacity` build tag, exact opt-in and, for timed trials, matching duration. The [resource guards](../tests/teamload/run.go) require the directory budget plus 256 MiB free before starting, including 4 GiB total for the hour. Stop with Ctrl+C. The runner checks free space, file lengths and process RSS at boundaries and during load. These checks cannot enforce a host-wide quota. PostgreSQL has separate CPU and memory use. The runner caps Go parallelism at two with `GOMAXPROCS`. Three workers handle device sends. Scheduling delays over five seconds and stream drains over ten seconds stop timed trials.

To use the same prebuilt driver for all three timed profiles, build it from the reviewed source, calculate its SHA-256, then provide its absolute path and digest. The driver checks the digest before creating a test environment. Use a new private path for the binary and keep each run's output separately.

```sh
go build -p 2 -tags capacity -trimpath -buildvcs=true -o "$PWD/.work/teamload-frozen" ./tests/teamload
BLUE_SOC_TEAMLOAD_DRIVER_SHA256="$(shasum -a 256 .work/teamload-frozen | cut -d ' ' -f 1)" \
  make team-load-probe TEAMLOAD_DRIVER="$PWD/.work/teamload-frozen"
```

Use the same path and independently verified digest with `make team-load-network` and `make team-load-soak`. The driver contains the Team application and receiver in one process. It does not launch a separate desktop executable.

Keep the JSON locally. Check `status`, `phase`, `delivery_target_met`, receipt counts, individual routes, missing frames, interactions, resource use and `temporary_data_removed`. Functional success alone does not establish throughput. If a step fails, preserve its result and investigate at that tier before attempting a larger run.

## Receipt and restart checks

For each workspace, `receipt_prefix` independently compares the ordered IDs of all acknowledged rows with PostgreSQL positions and SQLite insertion order. It reports the first divergence or unread position, any unconfirmed tail and subscriber shortfalls and excess frames separately. Delivery stops on the existing five-second dispatch limit. Readers and senders join before diagnostics. On SIGINT or SIGTERM the driver stops delivery and allows up to 30 seconds for a read-only scan within the original deadline. If the signal interrupted the scan itself, it can repeat an incomplete read once. The private PostgreSQL process has its own process group so a terminal interruption does not stop the database before this read. Resource or deadline failures can prevent complete diagnostics. An interrupted trial cannot pass the full criteria.

After reconciliation the driver closes and reopens each Team application, SQLite store and mTLS receiver against the original files and the running private PostgreSQL cluster. It reuses the original credentials, checks decisions and evidence, repeats the first confirmed packet as duplicates and verifies the receipt IDs again. A partial restart after a dispatch failure is reported separately. No replay rows count towards the steady-state target. The driver reports `receipt_prefix` and `restart` alongside the previous eleven criteria.

Run `go test -p 2 -cpu 2 -count=3 -run '^$' -bench '^BenchmarkFleetBatchCases$' -benchtime=300ms ./internal/app` to compare full case reads with the guarded path on a passive batch. This measures SQLite and local projection work. PostgreSQL still checks published positions and evidence digests. Changes that require grouping, retries, catch-up and startup use the full publication path.

## What the timed trial measures

One Go process contains the generator, 20 Team receivers and 20 SQLite projections. Each workspace has 50 verified accounts, 25 enrolled mTLS identities and five active logical analyst sessions. Three of those sessions open persistent HTTP event streams. Across the trial this gives 1,000 accounts, 500 device identities, 100 logical sessions and 60 open SSE subscriptions. Device requests use fresh TLS connections with at most three sends in flight. Peak TCP socket count was not instrumented.

The [sender](../tests/teamload/network.go) schedules 100 events per second in 27 batches of up to five. It pads each event to 1,024 bytes. One controlled `process_start` per workspace triggers a rule. The other events are `connection_test` records. Every device sends a separate `endpoint_health` record each minute. Each analyst performs one staggered action every 30 seconds. The average rate describes this synthetic mix and can mask shorter stalls.

| Window | Events acknowledged on time | Health | Ordered rows verified | SSE received / planned | Completed HTTP actions / edits | Warm-up / stream drain / total, s |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 60 s | 6,000 | 500 | 6,500 | 19,500 / 19,500 | 200 / 10 | 16.288 / 0.096 / 78.128 |
| 600 s | 60,000 | 5,000 | 65,000 | 195,000 / 195,000 | 2,000 / 100 | 17.121 / 0.095 / 632.749 |
| 3,600 s | 359,895 | 30,000 | — | 1,170,000 / 1,170,000 | 12,000 / 600 | 20.164 / 0.231 / 3,672.453 |

The 60- and 600-second trials each reached 100 events/s on average and reported `delivery_target_met=true`. They used working builds based on `2e158c4` and `fea7bd1` respectively.

### One-hour trial

A separate derivation from 40 events each second on the busy workspace, 60 distributed continuously and one health record per device per minute gives `3 × (145,500 + 8 × 12,869 + 11 × 12,868) = 1,170,000`. Each of 60 workspace and subscriber pairs matched its own allocation. There were zero missing, repeated, foreign, invalid or out-of-order frames. A cross-workspace lookup returned HTTP 404.

The sender recorded 359,895 event acknowledgments by the deadline and reported `delivery_target_met=false`. Delivery took 3,600.573 seconds at 99.984 events/s. SSE client p95 was 267.855 ms. The longest completed dispatch delay was 3,935.765 ms.

The hour runner based on `7bdfe37` used a [row comparison](../tests/teamload/verify.go) with a shared error for a failed database read or scan, a sequence or ID mismatch, or unequal stored digests or bytes. The affected workspace passed the preceding count and cursor checks. The report gives no row, failed condition or database error. It establishes neither loss nor successful reconciliation. No final statement-to-commit distribution, ordered-row count or verified case totals are available. Temporary data was removed.

The runner used `7bdfe37` with working changes. The later population series exercised an updated enrollment implementation separately.

### 20 December partial hour attempt

A separate attempt used the frozen `0fe5465a5843d8702582aa5762f54c806a00dccb11d26d113fff1f464d56b05c` driver from the `ec3ffb6` working tree. It scheduled the same 360,000 events, 30,000 health rows and 1,170,000 SSE frames across 500 identities, 20 workspaces and 60 subscribers. The test stopped at 762.706 seconds because dispatch delay exceeded the unchanged five-second limit at batch 25,947 in workspace 7. Delivery lasted 739.410 seconds.

The partial run confirmed 73,428 event rows and 6,119 health rows (79,547 rows total). Of 25,947 started batches, 25,944 returned a fresh receipt; 101,253 planned batches had not started. Subscribers received 238,490 frames against 238,641 frames expected from confirmed receipts, a shortfall of 151 at cancellation. The complete allocation was 1,170,000 frames. The run did not perform final PostgreSQL/SQLite reconciliation, so it does not establish record loss or successful store equality. Temporary data cleanup passed. No threshold changed. This run preceded the bounded pool-stat sampler and did not record pool statistics. Receipt SHA-256: `5596bd05c69cbc29069cc8b34d8f2645ef4a74c37c19ff843546fd851be1d232`.

### 20 December second partial hour attempt

The `ec3ffb6` working tree produced the pinned arm64 driver `2d58643f79598ff2756b9d2b47dc9df2d2f93dd5d3778831466729808a0a62a7`. The one-hour profile stopped after 1,375.376 seconds at batch 48,420 in workspace 0 because the next mTLS dispatch exceeded the unchanged five-second schedule limit. It had accepted 137,040 events and 11,420 health records; 4,583 of 12,000 analyst interactions completed. Of 48,424 started batches, 48,421 had fresh receipts and three had no confirmed receipt. The sender had not started 78,776 planned batches, including some already past schedule.

Subscribers read 445,322 frames against 445,380 expected from confirmed receipts (58 not read at cancellation), out of 1,170,000 allocated frames. No final PostgreSQL/SQLite reconciliation ran, so record loss or full-store equality was not established. Cleanup passed. The PostgreSQL pool reached 4/4 connections and accumulated 381,251 waits over 1,986,319.742 ms; SQLite reached 4/20 and accumulated 26,953 waits over 305,260.316 ms. Those aggregate counters do not identify the cause of the delayed batch. Receipt SHA-256: `b05f12c735e10c3223f90f4c4cc1d5b87927d11e6bcfc64714a2023c5af930ef`.

### 20 December current probes and network profile

The private PostgreSQL profile now sets 12 total connections, explicitly reserves three administrative slots, and caps the ordinary application pool at nine, with nine idle connections allowed. An earlier 12-connection application pool could request more connections than the nine non-reserved slots. A short run then returned a generic SSE `unavailable` event, but it did not retain the underlying database error; connection exhaustion is plausible, not proven. The 60-second probe after the cap correction passed all profile criteria. A separate 409 during an analyst case edit was preserved as a conflict; the synthetic load client now refreshes the same case ID, requires a strictly newer version in the same workspace with the same evidence, and retries once. It reports conflicts separately. Loopback unit tests cover both safe retry and refusal to retry an unchanged version. The successful 60-second probe had zero conflicts, so the recovery path is covered by the synthetic unit tests rather than that profile.

The current 600-second profile used driver `77071e4802411d8bfbb4bf37adaa9327837fc17be7736685a720ac27c4983ccc`, with working changes on `ec3ffb6`. It passed all 11 criteria in 621.019 seconds total (600.000 seconds steady time). All 60,000 events and 5,000 health rows were acknowledged on time; all 21,200 batches returned fresh receipts. Both stores and all 195,000 of 195,000 SSE frames matched, with zero missing, duplicate, foreign, invalid or reordered frames. It completed 2,000 analyst actions, including 100 case edits, and observed zero case conflicts. The cross-workspace check returned 404.

PostgreSQL INSERT-statement-to-commit p95 was 0.499 ms for 60,000 events and 0.374 ms for 5,000 health rows. Statement-to-SSE-client p95 was 242.081 ms. Peak combined Go RSS was 148,389,888 bytes; the sampled disposable directory peaked at 569,938,176 bytes. PostgreSQL and SQLite ordered reconciliation checked 65,000 records and cleanup passed. Receipt SHA-256: `d6e841dbbf5d3173ce87a9071d6121973f975d31f02c4fd048c9014a1380cca1`.

Separate population runs passed at 100, 1,000 and 10,000 synthetic identities in 3.021, 21.674 and 207.603 seconds. They verified 110, 1,100 and 11,000 ordered records, respectively, and recognized 10, 100 and 1,000 replayed records as duplicates. The 10,000 run used three paced local workers and loopback; it does not measure 10,000 simultaneously connected endpoints. Every disposable store was removed after its run. The full core verification also passed; optional PostgreSQL integration, live model evaluation and three Team administration tests were skipped because opt-in settings were absent.

### Isolating the final comparison

The revised reader finishes each 128-row PostgreSQL page before advancing the SQLite cursor. It reports cursor errors, positions, IDs, digests, raw bytes and unavailable commit clocks separately, without displaying evidence content. A failed clock check still fails the trial.

A separate run at `ec70eba` replayed the busy workspace allocation through 25 real mTLS identities and both disposable stores. It used a synthetic comparison stream and no paced hour or network subscribers. The read compared all 145,500 ordered rows in 16.775 seconds. It recorded commit times for 144,000 events and 1,500 health records. Changing the expected digest at position 129 caused rejection. The directory reached 1,103,570,230 sampled bytes and the SQLite file 679,936,000 bytes. The first failure remains unexplained. Only another timed hour with end-to-end reconciliation can close it.

A separate control used the earlier interleaved reader with added timing and error labels against the same 145,500-row allocation. The first SQLite row took 20.308 seconds. Reading the PostgreSQL cursor failed at position 11 with SQLSTATE 57014 (query canceled). This reproduces one way the old comparison could fail. The one-hour run did not capture this detail and its cause remains open.

On a prepared disposable host, run the isolated check before the full timed profile.

```sh
BLUE_SOC_TEAMLOAD_RECONCILE=145500 go test -p 1 -tags capacity -count=1 -timeout 5m -run '^TestHotReconciliation$' -v ./tests/teamload
make team-load-soak
```

### Independent frame accounting

The [allocation](../tests/teamload/deployment.go) sends 40% of events to one workspace and distributes the balance continuously across the other 19. Each subscriber receives every record in its own workspace. In 600 seconds, each workspace also receives 250 health records. The expected data frames are `3 × (24,250 + 14 × 2,145 + 5 × 2,144) = 195,000`. In 60 seconds the equivalent count is `3 × (2,425 + 9 × 215 + 10 × 214) = 19,500`.

Before opening streams, the sender assigns device sequences and records the expected ordered IDs and original digests per workspace. The [reader](../tests/teamload/verify.go) checks identity, order, workspace and payload against that plan. It ignores SSE control lines. PostgreSQL positions and original bytes, SQLite rows and subscriber envelope digests are compared in 128-row pages. All 60 routes matched in each complete trial, with zero missing, duplicate, foreign, invalid or out-of-order frames. A separate cross-workspace detail request returned HTTP 404. Readers close at the last planned frame, so later traffic falls outside this check. After early cancellation, `missing_at_close` includes unsent work.

## Latency and resources

Nearest-rank milliseconds in the first 600-second run. The [database interval](../tests/teamload/measurement.go) starts at the INSERT statement and ends at the transaction commit, using the PostgreSQL clock for both. SSE ends when the Go client reads the data line on the same host. Earlier TLS and request handling fall outside both intervals. Batch timings use the sender's monotonic clock.

| Interval | Samples | p50 | p95 | p99 |
| --- | ---: | ---: | ---: | ---: |
| Event statement to commit | 60,000 | 0.597 | 2.838 | 11.443 |
| Health statement to commit | 5,000 | 0.398 | 2.124 | 6.761 |
| Statement to SSE client, including health | 195,000 | 141.982 | 277.447 | 850.180 |
| Scheduled batch time to send | 21,200 | 2.049 | 2,428.611 | 3,203.916 |
| mTLS send to receipt | 21,200 | 9.617 | 54.461 | 253.757 |
| Search for one `process_start` match | 700 | 1.785 | 376.719 | 1,360.359 |
| Read case state and edit | 100 | 4.167 | 1,900.136 | 2,596.027 |

In the first 600-second trial, the longest completed dispatch delay left 854.132 ms before the stop condition. Search and edit latency also rose sharply in the slowest requests. The data establish timing pressure without isolating its cause. Across the 632.749-second trial the generator and application used 283.888 CPU seconds and peaked at 155,287,552 bytes RSS. Sampled directory size peaked at 570,016,194 bytes. PostgreSQL generated 206,737,280 bytes of cluster WAL during the timed workload. The event relation including indexes ended at 136,085,504 bytes.

### Repeat after enrollment and reconciliation changes

The driver built at 530d652 (SHA-256 3dba1f7cec5b1fd6556cdb441a2f59845e65c4a92b7c0cfa379737ff5468bf5e) ran the 600-second profile again. All 60,000 events and 5,000 health records were accepted, 60,000 events within the target window. 195,000 of 195,000 planned frames arrived. All 60 routes matched, and the post-run comparison verified 65,000 rows across the two stores. The clients completed 2,000 HTTP actions including 100 edits.

Warm-up took 16.632 s, delivery 599.959 s, stream drain 0.083 s and reconciliation 9.540 s. The trial took 629.512 s in total. Go CPU time was 214.013 s, peak RSS 158,760,960 bytes and sampled directory size 569,581,783 bytes. PostgreSQL generated 206,352,880 bytes of WAL. This shorter repeated trial leaves the previous hour unresolved.

| Interval | Samples | p50, ms | p95, ms | p99, ms |
| --- | ---: | ---: | ---: | ---: |
| Event statement to commit | 60,000 | 0.383 | 0.873 | 1.471 |
| Health statement to commit | 5,000 | 0.214 | 0.662 | 0.84 |
| Statement to SSE client | 195,000 | 128.632 | 242.554 | 255.579 |
| Scheduled time to send | 21,200 | 2.04 | 12.461 | 13.087 |
| mTLS send to receipt | 21,200 | 7.705 | 12.471 | 20.229 |
| Search | 700 | 1.22 | 3.05 | 5.948 |
| Case update | 100 | 3.126 | 7.685 | 11.968 |

### Separate browser and recovery checks

The [browser exercise](../tests/browser/team-fleet.mjs) runs two network-isolated Linux guests and two analyst contexts against disposable Team stores. A local relay carries TLS over Docker standard input and output. For each journal ID, the browser checks a connected table row with layout boxes after two animation frames. Both contexts use the database host clock. This measures layout on a small, separate workload. The timed workload measured no browser latency.

| Linux guests | Window | Rows | Layout observations | Missing | Ingest to layout p50 / p95 / p99, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| ARM64 | 30.030 s | 118 | 236 | 0 | 180 / 266 / 313 |
| Translated amd64 | 30.055 s | 117 | 234 | 0 | 184 / 485 / 858 |

After a transport pause and server restart, the guest queues drained from five and six pending records respectively to zero. Replaying acknowledged records yielded five and six duplicates with unchanged event counts. Concurrent case updates returned 200 and 409. Both exercises checked recovery of the saved decision. See [live subscription tests](../internal/app/live_test.go), [HTTP resume tests](../internal/app/live_http_test.go) and the [bounded SQLite retry](../internal/app/append_test.go) for separate failure controls.

A later run installed the current endpoint archives against the 530d652 console. Two guests sent data to two analyst contexts per architecture. On ARM64 the browsers displayed 119 rows in 30.034 seconds, with 238 layout observations and p50 / p95 / p99 of 173 / 266 / 281 ms. Translated amd64 delivered 118 rows in 30.039 seconds, with 236 observations and 156 / 277 / 289 ms. Neither run missed a row. Each drained six records and recognized six duplicates on replay. Both concurrent edits produced one success and one conflict.

## Device populations and earlier failures

The [population scenario](../tests/teamload/workload.go) enrolls clients first, then sends one packet per device, with two SSE readers. Starts are paced at up to 100 jobs per second with three workers. The earlier **238.220 seconds** at 10,000 devices covered setup, enrollment, delivery, drain, replay, conflict rejection, verification, one successful case edit, a stale edit, pagination, shutdown and cleanup. Each reader saw 10,000 health and 1,000 process records. Another 1,000 records were recognized on replay. That elapsed time gives no steady traffic duration or peak concurrent socket count.

| 19 December repeat | Requested | Enrolled | Accepted rows | Elapsed, s | Outcome |
| --- | ---: | ---: | ---: | ---: | --- |
| First series | 100 | 100 | 110 | 4.889 | PASS |
| First series | 1,000 | 856 | 0 | 10.653 | FAIL during scoped TLS enrollment |
| Second series | 100 | 100 | 110 | 2.975 | PASS |
| Second series | 1,000 | 1,000 | 1,100 | 21.791 | PASS |
| Second series | 10,000 | 7,247 | 0 | 74.029 | FAIL with HTTP 400 requesting a grant |
| Third series | 100 | 100 | 110 | 3.070 | PASS |
| Third series | 1,000 | 1,000 | 1,100 | 21.863 | PASS |
| Third series | 10,000 | 10,000 | 11,000 | 210.681 | PASS |

The first two failures preceded delivery. Their causes remain unresolved. The later series used a runner based on `8ac29e4` with the updated enrollment checks. The repeat at 10,000 completed one full pass. Two subscriptions accounted for 22,000 deliveries. The service recognized 1,000 repeated rows and the inventory check read 200 pages. This provides no hour-long result at that population or measurement of simultaneous device connections.

[Earlier results](STATUS.md) include 74.951 events/s for unbatched requests, a failed final database comparison after 195,000 frames, and a separate five-second dispatch timeout after 424.771 seconds. The [hot-workspace regression](../tests/teamload/reconcile_test.go) checks 24,250 rows with the original 8 MiB PostgreSQL temporary-file limit and rejects a mismatch on page two. The [dispatcher checks](../tests/teamload/network_test.go) cover per-workspace order and the three-worker cap. A later 600-second run on `309f177` passed independently.

## Boundaries at 100,000

Independent Lite installations have no shared Team service in this exercise. The [capacity profiles](../tests/capacity/profiles.yaml) distinguish 100,000 registered accounts, 100,000 concurrent sessions and 100,000 devices. None was exercised. The separate capacity runner retains its restrictions and `official_team_profile` remains `NOT_RUN`. Measurements from independent runs cannot be combined into a larger capacity claim.

## Process replay diagnostic

Run this optional check with the same isolated PostgreSQL prerequisites. It creates a new private cluster and uses loopback mTLS and two live analyst subscriptions. It generates synthetic process records only.

```sh
BLUE_SOC_TEAMLOAD_PROCESSES=1 go test -tags capacity -count=1 -timeout=70s -v -run '^TestTeamProcessReplay$' ./tests/teamload
```

Four enrolled devices each send one parent and 127 children, with both start and exit records. Delivering launch 6 late corrects an apparent novelty at launch 14. A second delayed start and exit arrive after the parent has exited. The check verifies per-device risk before and after correction, exact source bytes and parent links, journal and projection order, both original streams, receiver restart and idempotent retries. Its 1,024 rows, 2,048 live frames and 2,048 frames replayed on two fresh subscriptions after restart have separate expectations. The network and soak acceptance profiles remain unchanged.
