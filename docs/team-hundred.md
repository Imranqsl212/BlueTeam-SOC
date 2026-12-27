# Rehearse one shift with 100 concurrent users

Run this check to measure the cost of sharing case decisions on one trusted host. It uses 100 synthetic HTTP clients and the actual Blue SOC binary. The result describes this local workload. A rollout to people on other machines also needs an approved access path, recovery drills and measurements on the intended hardware.

## Run

Use an ordinary account on macOS or Linux. Prepare the [build dependencies](quickstart/README.md) and add PostgreSQL tools including `initdb`, `pg_ctl`, `postgres` and `psql` to PATH. Use a host that permits execution in its temporary directory and enough open file descriptors for 100 streams plus 100 parallel requests per process.

```sh
make verify-team-hundred
```

For a longer check run `make verify-team-hundred-soak`. It uses 300 waves over ten minutes, with the same two-second deadline. All 100 streams must remain connected and each must deliver at least 59 heartbeats. Expect 31,510 HTTP requests in this profile, including setup, restart and comparison.

The [driver](../tests/teamdemo/hundred.mjs) takes no target or credentials. It creates private temporary snapshots, credentials and a PostgreSQL cluster with a Unix socket and no TCP listener. It runs one Lite server and two Team servers on ephemeral loopback ports. Everything runs on the same computer. The driver deletes the temporary directory after a clean shutdown. It prints a single aggregate JSON result after the build. A failing check exits nonzero.

## What must happen

1. Generate 10 workspaces from the project's synthetic Sysmon example. Each has a distinct host, 100 events, 50 alerts and one case. Each user belongs to just one workspace. Each shift has two analysts and eight viewers.
2. Compare identical copies of the SQLite evidence under the same local policy. Warm each profile with 100 simultaneous state requests. Alternate the profile order over three measured rounds of 100 reads each. Compare `lite_read` and `team_read` before any edits or subscriptions.
3. Open 100 Team event streams. Check every event ID in order, workspace, host and unique cursor. All 10,000 frames must arrive within 30 seconds. Keep all streams open through the concurrent exercise and observe at least two heartbeats per stream.
4. In each workspace, both analysts send a different note against revision one. Exactly one write succeeds and one returns HTTP 409. The second analyst reloads the case and saves against revision two. Check 20 committed decisions and 10 expected conflicts. Any additional error fails the run.
5. Run 15 waves of 100 requests over 30 seconds with all streams connected. Each actor rotates through case state, event search, original evidence, decision history and session checks. Each wave must finish within its two-second slot. The first slot includes the concurrent edits.
6. On the second Team server, all 100 users must see both notes in their own case at revision three via shared PostgreSQL. On the independent Lite copy they must still see revision one without notes. Restart the primary Team server and verify state, actor, role and decision history for all 100 users.

## Read the result

A pass includes 3,010 ordinary HTTP requests across all phases and 100 stream connections. Each metric counts completed requests or streams. Times are client-observed milliseconds through JSON decoding or full stream replay. The median and p95 use the nearest rank. The executable digest identifies the private copy used for every phase. Compare repeated runs under similar machine load before using small differences for sizing.

Choose Lite for independent investigations. Team adds a shared decision history and PostgreSQL grant checks, which add work on reads and require [paired recovery](team-recovery.md). Neither the short read comparison nor the 30-second exercise establishes long-term capacity, browser rendering speed or network performance. These streams replay a fixed snapshot. For concurrent ingestion, device traffic and longer trials see the [Fleet workload](team-load.md). For role-specific browser checks see the [Team guide](team.md).
