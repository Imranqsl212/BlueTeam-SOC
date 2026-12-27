# Team decision and rollback measurements

Run this check to measure how long an explicitly approved gateway change takes to become independently observable. The driver uses two local Nginx listeners, two synthetic HTTP applications, the actual Blue SOC API, SQLite and a private PostgreSQL cluster on a Unix socket. It creates a new lab for each invocation and generates temporary Team credentials. It never selects an existing workspace or database.

## Run the profile

Use an ordinary local macOS or Linux account with the [gateway prerequisites](service-gateway.md), PostgreSQL tools (`initdb`, `postgres` and `pg_isready`) on `PATH`, and the repository's Node dependencies. Build the web client and the protection tools from the same revision. The common tool builder stages a Linux collector executable. This profile starts no collector, browser or container. It only registers the live `nginx` and `app` sources for each service.

```sh
npm run build
sh ops/protection/build.sh
node tests/protection/decisions.mjs --smoke
node tests/protection/decisions.mjs
```

The smoke run uses two cycles. The full `team-decisions-v1` run uses ten. Keep the one-line JSON result outside the checkout. Compare `sha256.panel`, `sha256.gateway` and `sha256.nginx` across runs. Each executable is hashed again after the final check. A change invalidates the run. Retain the source revision with the measurements. The driver rejects additional routes, hostnames, commands and durations as arguments.

## What one cycle proves

A paired synthetic example opens one case for review. Its 20 source observations represent ten logical requests. The ten cycles reuse the same evidence and the same two running sites. Each cycle has a distinct proposal ID, operation ID and review revision. A full run must see 21 distinct Shop gateway versions including the initial observation state. The Second site must retain its initial version throughout.

1. After a three-second gap, an administrator runs the fixed observation check. The driver then makes five ordinary GETs on new connections. It checks the login pair and order route at Shop, plus login and orders at Second.
2. A Team analyst proposes `shop-login-1rps-v1` for Shop's `/api/login` route. A different Team approver verifies the exact pending revision, case, previous policy and forecast. A 1,150 ms interval allows a fresh admission under the one-read-per-second profile.
3. The approver submits an explicit confirmation through `/protection/approve`. The driver checks the matching receipt, the 600-second deadline, a separate gateway status command and five fresh GETs. The second Shop login must return 429 with `REJECTED`. All order reads and both Second reads must still return 200.
4. Once both measured windows contain their full sample, the approver explicitly rolls back that operation through `/protection/rollback`. The same independent checks must now find the second Shop login returning 200 with `REJECTED_DRY_RUN`. The original deadline must remain unchanged and the end reason must be `manual`.
5. The case report must show one proposal, approval, activation, rollback request and confirmed rollback in sequence with the expected actor and policy version at each step. If the reader checkpoint arrives after the rollback, one subsequent `effect_confirmed` entry from the reader may record the completed comparison. Its version must match the restored gateway. The driver checks the full operation history again after ingestion. It also compares the report with both application logs and both Nginx access logs. A request ID can occur only once in the access logs. Every 200 must have exactly one matching application record. Every 429 must have none.

Each of the three phases contributes six Shop reads and three Second reads. Setup adds one order at Shop and two at Second. A full run therefore checks 181 Shop access records and 92 Second records. The final API source totals must agree with the files. The example contributes separately to the service-level request totals and cannot enter the live effect windows.

## Reading the result

`timings.intervals.apply` and `rollback` start immediately before the approver POST and end after the last independent HTTP check. Each has three component distributions.

| Suffix | Measured work |
| --- | --- |
| `_response` | Request, panel coordination, executor checks and validation of the returned decision |
| `_readback` | Separate CLI process, live checks of both running revisions and comparison with the returned receipt |
| `_controls` | Five new HTTP reads and response validation |

All durations use the driver's monotonic clock. The report includes validated counts, attempts, errors, mismatches, timeouts and nearest-rank p50, p95 and p99. With ten successful observations, p95 and p99 both equal the maximum. Percentiles of separate components are not additive. Human review, browser rendering, waiting for telemetry and report creation are outside these decision intervals.

The `observations` array contains the checked effect for each cycle. UTC event time selects two adjacent half-open windows of equal width around activation. The active window stops at rollback intent. Each window must contain exactly four Shop login reads and two successful order reads from the expected phase. The driver recalculates counts and the login p95 in milliseconds from Nginx records and excludes every earlier cycle and restored-mode control. Accesses are readiness checks on synthetic routes. They carry no credentials and establish no actual sign-ins, sales or production capacity.

On failure the driver preserves the first phase and source locations, omits response bodies and local paths, and returns a nonzero exit status. A verified active change for the matching operation can receive one cleanup rollback. The supervisor stops only its own processes and removes its private directory after a clean shutdown. Check both `status` and `cleaned`. A successful cleanup cannot turn a failed sample into a pass.

The browser approval journey, [mixed workload](service-mixed.md) and independent expiry checks have different timing boundaries. Run them separately.
