# Check a full service workspace

Use an isolated local checkout and the [normal build prerequisites](../README.md). Run one workload at a time on a machine with at least a few GiB of scratch space. The fixtures use disposable SQLite databases. They send no HTTP traffic to a site. They time the in-process handler and response decoding, excluding a user's network and browser.

```sh
npm run build
make verify-protection-volume
make verify-protection-edge-volume
```

## What the checks protect

Both runs fill one service workspace to its 100,000-row ceiling. The 128 MiB input quota applies to retained, minimized records. The database also stores evidence, references and search indexes. Place the 512 MiB disk reserve **in addition to** working space, backups and source files.

- **Trusted requests**. Import 50,000 successful login and order requests through two readers. Search for requests near the beginning, middle and end of the retained interval. Every lookup must return exactly two observations. Reject an additional record at capacity and accept a duplicate as a replay. In the fixture only, move receipt times into the past, review 99,998 eligible records, confirm a batch of 1,000 and exercise four more worker turns. The two newest reader positions remain protected. Replaying an expired page must not bring it back.
- **Imported firewall decisions**. Keep 99,980 [minimized decisions](service-input-cloudflare.md) and add ten paired requests, including six authentication denials. Check the exact service and report totals, filters, time boundaries, and all twenty IDs against case membership. Eight login requests and one earlier order provide eighteen observations in the case. The last order, a second later, stays outside. No firewall record can take a place in that evidence window.

## Local measurements

A development comparison on one Apple Silicon Mac with 8 GiB of memory used the same fixture and `GOMAXPROCS=1`. Earlier readings used the queries present at `4c179e2`. The corresponding changes are `903bd11` and `c35c82a`. The percentiles use nearest rank within each set of twenty reads. Times vary with the host and the filesystem cache. These observations set no acceptance thresholds.

| 24-hour service view | Earlier p50 / p95 / p99, ms | Indexed p50 / p95 / p99, ms |
| --- | ---: | ---: |
| Detail with traffic, evidence and totals | 1573.644 / 4754.846 / 5903.530 | 79.832 / 207.852 / 304.033 |
| Report | 1427.344 / 5328.416 / 7111.346 | 77.397 / 91.734 / 94.961 |
| First page of selected decisions | 1.333 / 1.829 / 2.338 | 1.374 / 18.586 / 22.087 |

The filtered page alternated between the latest 50 matches with a cursor and 25 earlier matches without one. Its tail was slower in this comparison. The SQLite file grew from 295,743,488 to 305,512,448 bytes. An intermediate run that changed only reader selection reached its five-minute test timeout in the decision summary. That run failed. On a copy of the same data, six paired comparisons alternating execution order returned identical decision counts and request records. Median query times fell from 3,967 to 80 ms for decisions and from 3,621 to 1.4 ms for paired traffic. The initial storage status read still took 1.17 seconds in the completed indexed run. An aggregate over warmed pages was faster in a separate diagnostic run.

## Filtering a large import

At `f380542` the handler also checks a missing decision action. Each pair ran seven times in the same transaction, alternating which query ran first. The earlier query is from `2c521b1`. The new partial index was present for both queries. The earlier query searched the service time index instead. Both queries returned identical pages and continuation tokens. Each temporary database held 99,980 decisions and twenty HTTP observations. The second database used the same timestamp for all decisions.

| Filter | Distinct stamps, earlier → current median ms | Tied stamps, earlier → current median ms |
| --- | ---: | ---: |
| WAF block, first 50 | 1.310 → 0.686 | 0.871 → 0.667 |
| WAF allow, no matches | 309.009 → 12.636 | 325.310 → 13.552 |
| Other firewall module, no matches | 299.503 → 10.217 | 299.894 → 10.949 |
| Status 502, no matches | 298.067 → 0.184 | 296.761 → 0.190 |

These pairs time the query and page construction. A separate full import measured the HTTP handler and response decoding twenty times. The selected page took 1.977 / 14.888 / 15.384 ms at p50 / p95 / p99. The absent action took 16.239 / 255.997 / 698.848 ms. The initial storage status took 1.93 s. Cache misses can still dominate the tail. The new file measured 317,292,544 bytes, 11,780,096 more than the preceding full import. Run the volume target above on a fresh temporary store to repeat the handler measurements.

The panel merges only eligible time-ordered readers before applying each evidence limit. The SQLite decision index covers the workspace, service, reader, timestamp, event ID and grouping fields. The ID lets the log view order tied records without sorting the whole interval. The summary projects those keys before grouping so the sorter does not copy the event JSON. A writable service database builds missing indexes when the service catalog is installed. The previous development index is replaced in the same transaction, once. A rollback preserves the older index and retained events. A read-only snapshot check leaves the source alone. Budget for index creation on a copy before upgrading an existing store.

## Storage status

At `1eed488` a single site with expiration disabled reads its workspace counters in the same transaction as its oldest receipt and retained evidence. A second site or an active expiration schedule selects the per-site aggregate. Preview, confirmation and the expiration worker still inspect their own eligible records. All paths keep the last arrival from each reader, including a revoked reader. The SQLite query looks up the selected row IDs directly.

The initial status after a new 100,000-row import took 464 ms, compared with 1.93 s above. These are individual observations from separate imports. A second comparison alternated both versions of the status query fourteen times on the same read-only database. All returned fields matched. The median was 48.097 ms at `c3d4617` and 9.971 ms at `1eed488`. These measurements apply to a single site with no active expiration. Run `go test -count=1 -run '^TestServiceStorageSummaryMatchesEvidenceAcrossSites$' ./internal/app` to compare the optimized result with a full review before and after adding another site.

See the [mixed workload](service-mixed.md) for client-visible timing and [Team load profile](team-load.md) for network receipt and SSE accounting. None of these exercises establishes internet throughput or a supported number of analysts.
