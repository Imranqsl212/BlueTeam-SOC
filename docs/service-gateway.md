# Private Nginx protection lab

[Краткая инструкция на русском](service-gateway.ru.md)

The optional `blue-lab-gateway` executable manages one synthetic, loopback-only pair of listeners. Blue SOC does not proxy site traffic. The local review simulator remains available independently. A real policy change here requires a separately running executor, the explicit lab option and approval in the console. No model can approve a change.

## What the profile does

`shop-login-1rps-v1` limits the exact Shop route `/api/login` to one request per second per client address, without a burst allowance. Every fixture caller shares the loopback address. The profile starts with [Nginx dry run](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#limit_req_dry_run). In that mode a recorded `REJECTED_DRY_RUN` indicates what the limiter would have done. The upstream response still goes through. During a confirmed lease, `REJECTED` corresponds to HTTP 429. The Shop home page, orders route and second site have no limiter.

The control socket accepts only status, apply and rollback. The panel cannot supply commands, hosts, paths, ports, Nginx configuration or arbitrary probe URLs. All listeners and upstream connections use `127.0.0.1`. Nginx overwrites the request identifier, maps paths and methods to a fixed list, strips request headers, bodies and query strings, and passes the generated ID to the application. Each site has a separate [JSON access log](https://nginx.org/en/docs/http/ngx_http_log_module.html#log_format). Source ID, request ID, occurrence time, method, route, status, response duration in seconds and decision can be correlated without retaining request content or client addresses. Only feed synthetic data to these lab applications.

## Reproduce the gateway checks

Use an unprivileged macOS or Linux account. The focused checks require Go, Python 3, a C compiler, make, tar, curl and either sha256sum or shasum. Run from the source checkout.

```sh
umask 077
LAB_BUILD=$(mktemp -d /tmp/blue-gateway.XXXXXXXX)
sh ops/protection/gateway/build-nginx.sh "$LAB_BUILD"
go build -o "$LAB_BUILD/blue-lab-gateway" ./cmd/blue-lab-gateway
BLUE_TEST_GATEWAY="$LAB_BUILD/blue-lab-gateway" BLUE_TEST_NGINX="$LAB_BUILD/nginx" \
  go test -count=1 -v -p 1 -race ./cmd/blue-lab-gateway ./tests/servicegateway
```

The helper [builds Nginx from source](https://nginx.org/en/docs/configure.html) inside the private directory. No system service, package manager, system configuration or `make install` is involved. It checks the [official archive](https://nginx.org/download/nginx-1.31.11.tar.gz) against the SHA-256 pinned in the helper and reuses the local build after verifying its checksum. The pinned 1.31.11 source sum matches the [Homebrew formula record](https://formulae.brew.sh/api/formula/nginx.json) checked for this version. To prepare offline, set `BLUE_NGINX_SOURCE` to a local copy of that archive for the initial build. Keep or delete only this temporary build directory after the checks.

The integration tests start two small local applications and the private executor. They confirm joined request IDs, dry-run decisions, observed HTTP 429, a successful order and an unchanged second site. They repeat approvals, restart the executor while the lease is active, wait for expiry without a panel, preserve a later operator edit and confirm that both listeners close on exit. A normal `go test ./...` skips these real gateway checks when both test binary settings are absent. Engine tests use a deterministic clock and substitute process and observation interfaces.

### Check the full default lease

The short tests use separate leases of two or four seconds where appropriate. They also exercise an unavailable order check, a second executor, restart with an elapsed deadline and a later operator edit. The optional ten-minute check uses the unmodified 600-second default and both live loopback sites. It waits through the real lease with no panel. After approval it observes ordinary requests at 300 and 590 seconds, and checks the restored listener before reading the executor state again.

```sh
BLUE_TEST_GATEWAY="$LAB_BUILD/blue-lab-gateway" BLUE_TEST_NGINX="$LAB_BUILD/nginx" \
  BLUE_TEST_GATEWAY_DEFAULT_LEASE=1 go test -timeout 13m -race -count=1 -v \
  -run '^TestNginxDefaultLeaseWithoutPanel$' ./tests/servicegateway
```

The check expects 18 Shop and six second-site access rows. These include two sets of four transition controls. The first login on activation may still be in the baseline request's one-second window. The total expected number of 429 responses is therefore three or four. Readiness requests have their own path and are excluded from these totals.

### Check withdrawal during an active lease

Run `make verify-protection-withdraw` from the checkout with the [Team lab prerequisites](protection-lab.md), local PostgreSQL tools and Chromium. For an existing `make protection-build` output, run `node tests/protection/withdraw.mjs` directly.

The exercise uses three fresh private Team instances with 35-second test leases. Each starts two synthetic applications, a real loopback Nginx, a temporary PostgreSQL cluster and SQLite. No Linux collector or container is started. Each trial checks the authorization, gateway version, repeated login, successful order, unchanged second site and equal traffic windows before withdrawal.

- After withdrawing the analyst's grant or revoking the Shop Nginx reader, the remaining authorized approver reviews and rolls back the exact operation in Chromium. The history must show one rollback. A revoked reader cannot substantiate a final traffic comparison.
- After withdrawing the sole approver's grant, the test checks the denied roles, stops the panel, waits for stable observation on both listeners before querying the executor and restarts the panel. The report must record expiry and the grant must remain withdrawn.

For the expiry trial, `listener_samples` uses whole milliseconds relative to the gateway's UTC deadline. `first_observe_ms` is the first completed pair showing observation. `stable_observe_ms` requires matching pairs across at least 150 ms on the test process's own monotonic clock. These values include polling and request time. `expiry_confirmation_ms` uses the executor's stored completion time and deadline. The independent probes can see the new version before the executor records confirmation.

Check the JSON result for three passing trials and `cleaned: true` in each. The [full lease check](#check-the-full-default-lease) covers the ten-minute timer separately.

## Operating the fixture

Start both synthetic application servers first. For the console exercise, return HTTP 200 on `GET /`, `GET /api/orders` and `GET /api/login`. Only the standalone executor accepts other 2xx responses or a Shop login returning 401. Those responses can leave the stricter console checks unconfirmed. For a standalone foreground executor with application ports 19082 and 19083, use a fresh private directory.

```sh
LAB_STATE=$(mktemp -d /tmp/blue-gateway-state.XXXXXXXX)
"$LAB_BUILD/blue-lab-gateway" serve -lab -dir "$LAB_STATE" \
  -nginx "$LAB_BUILD/nginx" -shop-port 19080 -second-port 19081 \
  -shop-upstream 19082 -second-upstream 19083
```

Use `blue-lab-gateway status -dir DIR` for the observed JSON state in a second shell. It returns a nonzero status when verification is missing. The standalone control socket is `DIR/control.sock` and the logs are `DIR/shop.jsonl` and `DIR/second.jsonl`. The interactive launcher creates its own private directory and executor. Keep this path short enough for Unix sockets. The executor lock is exclusive. The private state directory and socket are limited to the current account. Trust that account with all lab operations. Role checks belong to the panel. This local socket alone does not separate people sharing an OS account.

## Choose the right stop procedure

Closing a browser leaves processing active. What happens when a process exits depends on how the lab was started.

- **Interactive [lab](protection-lab.md)**. Use `make protection-lab-stop` in the same checkout or `./bin/blue-lab stop` in the same kit. Ctrl+C in the launcher also ends the session. The supervisor starts shutdown after 55 minutes or if a child such as the panel exits unexpectedly. Successful cleanup removes the whole temporary directory, including configuration, logs and databases. Keep any necessary non-sensitive observations privately before shutdown. If shutdown fails, preserve the directory and check only this session's processes.
- **Standalone executor or controlled expiry exercise**. Stopping only the panel leaves the two listeners and local timer running. The separate `make verify-protection-full` exercise stops the panel and restarts the executor with retained state. The ten-minute check above runs without a panel throughout.
- **Executor failure during a lease**. Ctrl+C or SIGTERM to the standalone executor closes its control pipe. Abrupt loss of the executor also closes the pipe. The surviving child guard asks its own Nginx master to stop. Both lab listeners go offline even if the application processes still run. A process stop does not record a manual rollback. If the guard is also lost, surviving traffic and expiry are unknown. A running Nginx worker has no independent lease timer. Never infer cancellation from a missing panel or socket.

Restart a standalone executor only with the same protected directory, ports and trusted build after confirming that the previous listeners have stopped. It checks the saved configuration before starting Nginx. A still-valid lease can resume with its original deadline. If the limit must stay off, keep the fixture stopped until the original deadline has passed and the clock is correct. A past deadline or a start in the future requires observation mode before serving. An unresolved edit blocks startup.

While the executor runs, the earlier of the stored UTC deadline and the monotonic duration triggers expiry. A sleeping machine processes overdue work on wake. Restart uses only the remaining UTC duration and requires accurate time. Keep control state and logs private. These short-lived fixture logs require a bounded session and sufficient local disk.

## Interpreting a decision

1. The executor requires the current policy version and an operation ID. It validates the fully rendered configuration using `nginx -t`, records the transition in a synchronized journal and verifies the previous configuration digest before replacing its managed file. The default and maximum lease is 600 seconds. Shorter leases are provided for isolated tests.
2. A [graceful Nginx reload](https://nginx.org/en/docs/control.html#reconfiguration) briefly overlaps worker generations. The executor requires matching responses on fresh connections across at least 150 ms, then reads the Shop login twice, an order once and the other site's login once. Readiness checks do not enter the access logs. The four transition checks are real synthetic requests and do enter those logs. A missing result or unexpected revision is unconfirmed. A successful panel HTTP response alone cannot establish enforcement.
3. Repeating an identical approved operation preserves the lease. Reusing its ID with changed parameters or approving against a stale version fails. Local history is bounded at 4,096 operations per disposable instance. Start a fresh instance after retiring the old one at that limit.
4. Manual rollback requires the operation ID. Local expiry runs independently of the console. Both restore dry run and record separate end reasons. The verification timestamp follows the deadline by the time required to check, reload and observe the gateway. If the managed file no longer matches the expected bytes, automation stops and reports conflict. A local operator must reconcile the edit. Do not edit files concurrently or run a second manager in the same directory.
5. The fixed checks prove specific outcomes on a test route. Compare equal observed traffic intervals separately and treat missing input as unknown. Login rate limiting cannot infer intent, establish service-wide availability or absorb volumetric network congestion.

## Roll back an active operation

1. Open **Review protection**, select the affected case or **Latest proposal**, and choose **Check state**. Match the service, operation ID and active version. In Lite use the local lab operator. Team requires a currently authorized approver on the configured list. An administrator or analyst cannot substitute. The default Team fixture lists one approver.
2. Choose **Roll back limit** and confirm the exact operation. Use **Cancel proposal** only before dispatch. Closing a case, revoking a reader or withdrawing the analyst's grant does not remove an active measure. A remaining designated approver can still request rollback with unchanged bindings and a verified active operation. Changing the configured actors, input paths or socket can invalidate the binding.
3. Verify **Observation restored**, the same operation ID and a new version. Check HTTP 200 with `REJECTED_DRY_RUN` on the second Shop login, HTTP 200 for the order and the unchanged second site. Recheck after any missing reply. If no authorized approver remains, verify local expiry or stop the disposable fixture. The standalone CLI exposes status and serving only.

### Read the timestamps

The approval window closes five minutes after proposal creation (`proposal.expires_at`). The executor starts the lease before configuration validation and reload (`policy.started_at`). Its nominal deadline is `policy.expires_at`. Enforcement can be observed only after the change reaches a worker. `last_verified_at` records the most recent successful verification with controls. A later status read can verify both listener revisions while reusing those controls.

`ended_at` records confirmed return to observation. Checks and reload can finish after the deadline. A history entry records when the panel saved a transition, which may be later still after an outage. The report shows the last recorded operation without polling the gateway. Its requested duration does not measure uninterrupted enforcement. Compare traffic only in the reported measurement windows.

## When the rollback is unconfirmed

The local executor checks the file digest and the deadline again after a readiness or application check. On restart it also checks after validation and immediately before starting Nginx. An edit takes precedence over a cached response. An expired active revision cannot be acknowledged as current. A conflict can leave the last loaded policy running beyond its deadline. Preserve the operator's file and stop this isolated fixture while the owner reviews the conflict. This directory requires a single writer. The checks do not provide atomic exclusion against other programs editing the same files.

A return to observation can reach disk while the worker or the order check is unavailable. The executor makes up to five additional local observations with delays of 1, 2, 4, 8 and 16 seconds between checks. While the outcome is unknown, the end timestamp stays empty. Confirmation records the time of the successful controls. Once automatic observations stop, an explicit status request can still verify the same operation.

The original executor can send at most one additional reload signal for an unconfirmed return to observation. It must first observe the exact prior active revision and the expected second site across fresh connections, check the recorded configuration and journal, validate the candidate again and recheck both files. This retry uses the same operation, version, file and original deadline. The executor never retries activation. Seeing the target revision, a conflict or restarting the executor retires the option to signal again. Failed application controls after the target revision appears require observations only.

## Boundaries before a private deployment

This fixture uses synthetic HTTP without user credentials, a single local operator account and hard-coded routes. Real installations require a separately administered gateway, least-privilege identity for the executor, an explicit service and tenant binding, endpoint-specific availability checks, independent monitoring of lease expiry and storage, approved change control, rollback drills and upstream capacity protection. No production Nginx, DNS, firewall, container socket or cloud account is modified by the lab.
