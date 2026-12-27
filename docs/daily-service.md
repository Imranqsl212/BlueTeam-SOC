# From a site alert to a checked rule

[Русский](daily-service.ru.md) · [One-site setup](one-site.md) · [Service console](service-console.md)

## Verify the feed before trusting the numbers

In **Services → Add Infrastructure**, open **I have one website** for
the Ubuntu 24.04 x64 instructions. The guide only displays commands.
Run them from the verified console kit under the intended service account.
If the approved per-site JSONL exports are missing, cancel setup. Leave
Nginx and shared log permissions unchanged.

Choose the service, environment and reader. Review every additional
source, the destination and the exact route templates before consenting.
Enable request-ID correlation only if the gateway replaces inbound IDs,
creates a unique ID for each request and is the only way to reach the
application. The [pair check](service-input-pair.md) explains the evidence.

In **Infrastructure → Check sources and notification delivery**, verify
these observations independently.

| Observation | What to check |
| --- | --- |
| Installation | On the host, run `sh one-site.sh status`. The console cannot attest to installation or restart after reboot. |
| Reader | Under **Current sources**, compare **Last reader check**, **Last successful check** and the status of each live reader. Reading an empty file can succeed. |
| Agent | A recorded Fleet heartbeat has its own receipt time. File-only website monitoring needs no agent. |
| Website | Match an ordinary request to its time, route, status and resource on each selected HTTP reader. Use **Verify site request** or open its source records. Imports, training and local readiness probes cannot verify current traffic. |
| Channel | In **Notifications**, check the intended receiver. With permission, send one test and match its delivery ID to the receipt. The inbox-only command skips the console queue. Review and approve any incident route separately. |

A dash marks an observation without a usable timestamp. The summary
shows the latest confirmed test and incident or recovery receipts among
recent deliveries. If absent, check the full history and queue. Acceptance
by a channel leaves human acknowledgement separate.

If you manage notifications, the overview highlights one delivery at a time.
The pending count and longest wait cover the entire service queue.
Choose **Open delivery** or **Review queue** and expand **Delivery ID**.
After recovery, open **Notifications → Delivery history**, set **Delivery
state** to **All** and check the same receiver and full ID for **Accepted
by channel** and its timestamp. Use **Older deliveries** if needed.
The overview may now show a different incident or recovery receipt,
even one that predates the selected period. A test confirms only its own delivery.

## Review a spike

1. Open **Services** from the main menu. Select your service (for example,
   **Store**), its **Environment** and **Period**. Look for missing
   sources, open cases and the current protection state. Team approvers
   can find pending rule reviews under **Tests → Checks and approvals**.
   **Brief summary** shows the independent checks. **Technical details**
   includes the moving chart. A training label or partial interval limits
   what can be concluded.
2. In **Technical details**, use **Inspect 5xx peak** when 5xx responses
   are present. To choose another interval, press **Tab** to reach a bar,
   move with **←** or **→** and press **Enter**. The peak is the displayed
   interval with the most 5xx responses. The latest interval wins a tie.
   The journal pauses at the selected UTC bounds. To return to the chart,
   close any open **Event context** with **Esc** and select **Back to chart**.
   Focus returns to **Reopen interval** while the chart continues updating.
   Changing the service, environment or period clears that selection.
3. Open a gateway record and check its source, resource and times.
   **Follow request** finds records with the same trusted request ID.
   Verify the application record and look for ambiguity. Matching IDs
   alone do not establish a pair. A linked request counts once even if
   the journal has both records.
4. **Trace event delivery** separates storage, indexing, stream flush,
   browser receipt, cases and accepted notifications. **Operations**
   subscribes to the live stream. Closed tabs may leave the live stages
   unconfirmed even when the server has saved the event and the channel
   has acknowledged delivery. **Replay this frame in the browser** checks
   the selected record separately. It leaves the original live receipt
   and notification history intact.
5. Choose **Open incident** on the linked record. If several routes are
   affected, check the route and time. To find a different case, open
   **Incidents** and select the matching **API availability** row.
   Review **What is known**, **What is unknown**, **What changed** and
   **What to check next**. These sections use the recorded signal without
   a model. A rise in 5xx warrants an availability check. It cannot
   establish an attack by itself. If you entered from
   the application record in a pair, choose **Investigate → Open original
   in Operations** to verify that same record and its hash. Return via
   **Services** to the selected request, period and environment, even if
   a new event arrived while you were inspecting the original. Press
   **Enter** on **Open incident** to reopen the dialog.
6. Expand **Regression test** as an analyst, a local operator or a Lite
   administrator. For an API case, review the paired gateway and application
   records and the 2xx control on the same route. Choose **Save regression
   test → Try a nonmatching draft**. Expand **Missed** to inspect the event
   links, then choose **Run saved rule**.
7. Choose **Check impact** to open the editor after a fresh case and
   session check. Alternatively, choose **Open Tests**, find the test by
   the first eight characters of its ID and expand **Try a revision**.
   Both paths have a **Rule impact** panel.
   Returning to **Services** in this session puts focus on the original
   **Open incident** button when available. Changing workspaces or signing
   in again clears this return path.
8. With **Saved test** selected, choose **Check impact** in **Rule impact**.
   Compare the matches from the active rule and the draft. Change
   `http_status_class` from `5xx` to `4xx` and run **Check impact** again.
   In the synthetic exercise, 16 paired requests produce 32 records.
   The test requires the three gateway errors and excludes the other
   29 records, including the application side of each pair. The `4xx`
   draft misses all three required errors.
   Open one missed event, expand **All conditions** and compare the actual
   status with the draft condition. Press **Esc** in the
   evidence, restore `5xx` and check again.
   The top counts cover the selected events. Under **Saved tests passed**,
   inspect each failed test by route for missed events and unexpected matches.
   A filter with the same rule ID replaces the previous one across the
   service. To keep two routes, save a test for each, list both in the
   same `route` field and check **Service history** and both test results.
   A passing comparison alone leaves the monitor unchanged.
9. To enable an eligible filter in Lite, the local operator or site
   administrator selects **Monitor new events → Confirm**. In Team the
   analyst selects **Send for review → Confirm**. Another person with the
   approver role opens **Tests → Checks and approvals → Awaiting review**.
   Match the service, author and check ID, then inspect both revisions
   and the evidence for each route. Select **Review and approve**
   or **Decline**, then **Confirm**. A Team administrator cannot substitute
   for either role. Until approval, no filter changes.
10. Return to the service overview. Under **Monitoring new events**, expand
    the row with the service ID, rule title and match count.
    Check the activation position, reviewer and up to ten recent retained
    matches. The count covers the current revision and only records committed
    after confirmation. This observation filter is separate from alerts,
    notification routing and traffic limits.

## Repeat the local exercise

From the repository root, with the local build dependencies and a
Chromium browser installed, run the following commands.

```sh
make build
node --test web/src/services/daily.test.mjs
node tests/browser/daily-service.mjs
node tests/browser/daily-delivery.mjs
```

The browser exercise uses temporary Lite databases, two synthetic file
readers and a loopback test receiver. Each locale uses a 390 px view with
all tabs closed during receipt and a 1440 px view with Operations open.
It checks 32 records, 16 paired requests, three gateway failures, separate
test and incident delivery IDs, frame replay, the saved rule and a blocked
draft that misses all three required errors. This is a
local UI and ingestion exercise. Host installation and reboot require
the [separate VM check](service-vps-vm.md).
