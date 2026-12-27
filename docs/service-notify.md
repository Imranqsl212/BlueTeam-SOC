# Service notifications

[Краткая инструкция на русском](service-notify.ru.md)

The local webhook channel delivers a short incident or recovery notice to a preconfigured process on the same machine. It works with the browser closed. Blue SOC and the local recipient must run for delivery. A full VPS outage requires an independent monitor on another host.

For an unprivileged Linux VPS, [Blue Inbox](service-inbox.md) is a local Go recipient with an unread list, a checkout command and restart recovery. To try delivery with disposable data and a Node.js test recipient, follow the steps below. Choose one recipient per port.

## Try it with a private recipient

Use synthetic data and a private temporary directory. Start one receiver per directory in a terminal on macOS or Linux with Node.js.

```sh
umask 077
RECEIPTS=$(mktemp -d /tmp/blue-receipts.XXXXXXXX)
node ops/protection/receiver.mjs --port 19120 --dir "$RECEIPTS"
```

The loopback receiver exposes `GET /health` with a ready flag and unique receipt count. It writes `receipts.jsonl` in the private directory. Interrupt it with Ctrl+C. Restart with the same port and directory to restore receipt deduplication. Inspect only synthetic receipts locally. Do not serve this directory or commit it.

The operator selects the port, workspace, service and local recipient ID in the private service configuration. For example, this entry belongs in `receivers` for a configuration that already includes `svc-store` and a registered Shop service.

```json
{
  "workspace": "svc-store",
  "service": "shop",
  "id": "oncall",
  "port": 19120,
  "channel": "webhook"
}
```

Use a dedicated recipient and directory per tenant. The fixture is restricted to loopback and trusts local processes. It provides no remote authentication or external forwarding. Protect the host and the receiving account. The browser can select a configured ID. It cannot set arbitrary addresses or read the port from the delivery history.

1. Check the channel. The test sends a fixed informational message without enabling the route.
2. Enable the recipient for the desired minimum severity. High sends only high-priority incidents. Medium includes high, and low includes all three levels.
3. Review the case from the console. An accepted message records HTTP 2xx from the recipient. A separate acknowledgement records the human actor and time. A notification cannot apply a policy.
4. If delivery is delayed, check the pending count, next attempt, reason and channel health. Pause by disabling the route. An in-flight send may finish. Re-enabling the same destination permits pending work to resume. Reassigning the recipient ID to another port cannot redirect earlier messages.

## Local readiness notices

To receive local application checks, set the recipient threshold to medium or lower. Two consecutive failures from the same registered check open a medium incident. A matching response from the expected application clears it. The recipient gets a low-priority recovery after accepting the incident. Both messages leave the route empty and omit the endpoint, response details and failure reason. Public availability stays unknown. An independent observer is needed for a complete outage of a single VPS.

## File review notices

Choose a medium or lower threshold and update the local receiver before
registering a [Fleet comparison](service-integrity.md). A difference or
read error opens one review. A later match sends a recovery. Neither
notice includes a label, path, digest, raw error or request route. Open
the case to distinguish a detected difference from an unavailable check.

## What survives a restart

The service stores each notification in the same SQLite transaction as the incident. The background worker claims a committed row, releases the database connection, and sends HTTP `POST /notify` directly to the configured local port on `127.0.0.1`. No redirects, proxy settings or browser session are used. The body contains a schema version, a delivery ID, scope and recipient identifiers, case ID, message kind, rule, approved route template, severity, time and a fixed summary. It excludes raw logs, notes, request bodies, secrets, personal contacts and action URLs.

The recipient accepts a delivery ID once. The same `Idempotency-Key` and body may arrive again after a lost response. A changed body under the same ID is rejected. The receiver synchronizes the row before replying and reads it on restart. Its 4 MiB private journal is bounded. A full or invalid journal requires local operator attention.

| Behavior | Bound or outcome |
| --- | --- |
| Queue | 256 pending messages per workspace and service. Overflow increments a visible dropped count. A full queue refuses extra channel tests. |
| Dispatch | One worker takes one turn per ready recipient binding in rotation. It polls every 250 ms while idle. Each HTTP request has a two-second deadline. |
| Lost worker | The next worker can reclaim an unfinished delivery after a ten-second lease. Late responses cannot overwrite a newer claim. |
| Automatic retry | Network errors, 408, 429 and 5xx use pauses of 1, 2, 4, 8, 16 and 32 seconds, then 60 seconds. Each cycle stops after 12 attempts. Other non-2xx responses are terminal. |
| Recovery | A lower-severity recovery can follow a matching prior incident. It waits for earlier messages on that case and recipient. A rejected incident does not send a stand-alone recovery. Recovery never closes the analyst's case. |
| History | The console shows the latest 100 deliveries on the first page. Completed and failed rows are limited to 512 per service and 30 days by creation time. Cleanup runs on completion and hourly for configured services. Paused or unbound pending rows remain visible. |

Transport is at least once within those retry bounds. A recipient without deduplication can see repeated messages. A queued message remains in SQLite while the Blue SOC process is stopped. No delivery runs on a powered-off machine.

## When delivery resumes after a pause

A slow receiver can occupy the worker until the two-second request deadline. Other ready recipients then get a turn before the same binding is selected again. The worker skips disabled routes and future retries. A channel test can run with routing disabled. Within one binding the earliest due message goes first, with each case kept in order. Rotation starts again on a worker restart. The service does not promise a delivery time across multiple busy recipients.

An already queued recovery can outlive its incident's acceptance in history. Before removing the acceptance, Blue SOC saves a consistency digest for that one pending recovery in the same SQLite transaction. The link cannot route new messages or qualify another manual retry. It holds no message body, accepting person's name or receiver address. It disappears on completion. A terminal record older than 30 days or outside the newest 512 may leave history immediately. Check the recipient's own retained receipts too.

Older databases gain the link table when initialized. If the original acceptance disappeared before the upgrade, the service cannot reconstruct it. It withholds a stand-alone recovery and records `incident_not_accepted` while that failed record is retained. Queue forecasts cover actual pending messages. Case reports show the retained receipts, with human acknowledgement separate.

## Find delayed deliveries

The history view can show all receipts, pending work, paused routes, unavailable receivers, failed attempts or accepted messages. Each page has at most 100 entries ordered by original creation, newest first. Earlier pages use the last visible delivery ID from the current workspace and service. If that record has expired, refresh from the beginning. A receipt can move between filters when a worker completes a request.

* `total` covers the retained history. It equals `accepted` plus `failed` plus `pending`. These counts exclude messages dropped before insertion. The separate `dropped` counter records those overflows.
* `matching` counts the full selected view before the page boundary. `visible` is the number of deliveries on the current page. An empty `next_before` marks the last page.
* `paused` and `unavailable` each describe a different subset of pending work. A paused recipient is disabled. An unavailable one has a missing binding or a temporary delivery or storage failure. A send that was already claimed may still finish. A terminal storage failure belongs in the failed view.
* `oldest_pending_at` and `oldest_pending_seconds` describe the longest current wait across the service. The clock starts at enqueue or the most recent manual retry and includes automatic backoff. With an empty queue the timestamp is empty and the age is zero. These counters describe a snapshot and can change between pages.

## Retry one failed delivery

A receiver can be reachable but unable to persist a message. HTTP 507 is reported as `receiver_storage_unavailable`. Inspect its storage and unread count. The sender records no response content. Other temporary server errors are reported as `receiver_busy`.

Restore the configured receiver first. If a channel test failed, request a new test. An incident or recovery that exhausted its automatic attempts may offer a manual retry after the receiver is back. Confirm the current case, recipient and number of attempts before trying again.

* A retry restarts one automatic cycle for the same recipient and delivery ID. Attempts accumulate across cycles. The original message and creation time are preserved. At most three manual cycles are available. A retry never sends the partner message again.
* The server checks the displayed attempt count, the queue capacity, the receiver binding and the latest episode for the same rule, route and subject in the write transaction. If the view is out of date, refresh the delivery history before acting. A disabled route, changed receiver or closed, benign, corrected or superseded case prevents a retry.
* An incident must still be active at the same severity and meet the recipient's current minimum. A recovery requires the matching incident's accepted receipt for that recipient. A newer episode or expired history prevents reuse. A rejected message or a recovery whose incident never arrived cannot be retried manually.
* The worker rechecks the local case before each attempt in a manual cycle. A new observation that makes it obsolete can stop the cycle with `stale_case`. The recipient may already have accepted a prior request whose reply was lost. Keep its deduplication history when restoring it.

## Repeat the checks

Run the short checks from a source checkout on macOS or Linux with Go, CGO, a C compiler and Node.js.

```sh
BLUE_TEST_NOTIFY_RECEIVER=1 go test -count=1 -p 1 -race -v \
  -skip '^TestLongLocalWebhookOutage$' ./internal/servicenotify
```

The optional receiver test uses an isolated 503 response, temporary SQLite, the real local Node recipient, a restarted worker and recipient, and a deliberately lost receipt. It compares the unique rows and checks all supported summary templates. Ordinary Go tests use a local transport substitute. They cover counters, service and workspace boundaries, rollback, retries, changed destinations, duplicate delivery, acknowledgement, concurrency and retention.

### Exercise all twelve automatic attempts

The separate long test runs for a little over six minutes on macOS or Linux with the same prerequisites. It uses a private database and three loopback recipients.

```sh
BLUE_TEST_NOTIFY_LONG=1 go test -count=1 -p 1 -race -timeout 9m -v \
  -run '^TestLongLocalWebhookOutage$' ./internal/servicenotify
```

One recipient accepts its incident and recovery while the other two return deliberate HTTP 503 and 507 responses. The test stops the worker and reopens SQLite after attempt five. It checks each gap between requests against the normal waits of 1, 2, 4, 8, 16, 32 and five times 60 seconds. A 503 recipient accepts its incident on attempt twelve and receives its recovery. The 507 recipient exhausts its automatic attempts. One explicit retry then delivers the unresolved incident to the Node receiver on the same port, using the original ID. A separate recovery follows.

The expected total is six accepted messages and no human acknowledgements. This test simulates the receiver's storage response without filling a real disk. The short suite also checks the opposite outcome. If an incident exhausts its attempts without ever being accepted, a queued recovery is withheld. A resolved case cannot be reopened by retrying the obsolete pair.

### Follow a failed delivery through Team

Run `make verify-protection-retry` from a source checkout with the [Team lab prerequisites](protection-lab.md), local PostgreSQL tools and Chromium. For an existing `make protection-build` output, use `node tests/protection/notify-retry.mjs`. Allow about seven minutes after building and keep the host awake. The test starts a private PostgreSQL cluster, SQLite database, local Nginx and two synthetic sites. A temporary file supplies a service stop, heartbeats and a later start. No collector or container runs.

1. The local test recipient deliberately replies HTTP 507 twelve times. The test checks every automatic interval using one monotonic clock. After attempt five the administrator pauses the route and the test restarts the panel. A pre-restart review must be rejected. The same item must remain paused past its due time until a fresh review enables it. A viewer checks the pending state in Chromium. The browser closes for the remaining automatic attempts.
2. After exhaustion only the service administrator can retry. The viewer, analyst and approver cannot submit it. The same delivery cannot be retried for another service or workspace. The original Node recipient starts on the same port with zero receipts. The administrator cancels one review, then confirms once in Chromium. Attempt thirteen must deliver the original incident with the same ID and creation time.
3. A matching start produces a separate recovery. Both notifications must be accepted before an analyst acknowledges only the first. The test restarts the recipient and panel, then compares the two journal entries, audit action, case report and delivery history. Both sites must still serve orders in observation mode.

The final JSON records request gaps, stage times, binary hashes, per-message counts and cleanup. `click_to_visible_acceptance_ms` includes the browser action, server processing, channel response and delivery list refresh. A PASS requires twelve simulated failures, two distinct accepted receipts and one explicit acknowledgement. The test exercises the channel response without filling a disk or contacting a provider.
