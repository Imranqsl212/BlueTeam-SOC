# Services in Blue SOC

[Русская памятка](service-console.ru.md) · [One site on Linux](one-site.md) · [Several services in Team](team-services.md) · [Private lab](protection-lab.md)

Open **Services** in the existing Blue SOC console. A service workspace has its own journal, sources and decisions. Keep the training workspace separate. A service belongs to exactly one environment in its workspace. Use separate service IDs for staging and production, even when both share a host.

| Question | Where to look |
| --- | --- |
| Does a service need attention? | On **Overview**, check the priority incident and the time of the last source receipt. **Local availability** shows the latest approved application check. |
| What happened to one request? | [Select the interval on the chart](#follow-a-request). Inspect the records for the gateway and application. |
| Has a person seen the notification? | Under **Notifications**, [compare channel acceptance with human acknowledgement](#review-notification-conditions). |
| Which decisions need a handoff? | Open [**Workspace handoff**](#hand-over-a-workspace). Check the environment and review unassigned cases separately from training. |
| How do I stop a reader or reverse a limit? | [Pause or revoke the source](#pause-or-revoke-a-source) to stop collection. An active lab limit requires a [separate rollback](#check-a-temporary-login-limit). |

## Connect a source

Open **Prepare a live reader** in the connection wizard for setup guidance. A [single Linux VPS](service-vps.md) can use dedicated private files or a local receiver selected when creating the profile. The [Linux node kit](service-input-agent.md) handles separate enrollment and consent. For several servers, use [Fleet bindings](service-input-fleet.md) managed by the operator. When creating the service, list the approved HTTP route templates you expect to use. A single slash matches only the root path. Check the exact list again before registering another reader.

1. Choose an authorized service workspace. For a first run, follow the [single-site walkthrough](one-site.md) or [Team setup](team-services.md) to start a dedicated profile and confirm access. In unrestricted Lite, **Add Infrastructure** also offers to create a new workspace. The server prefixes its ID with `svc-`. Ask the administrator for workspace access in Team.
2. As the authorized operator or administrator, choose **Add Infrastructure** and select a website, application, Linux server, Docker export, AWS CloudTrail export, Cloudflare Logpush export or an approved local application check. Use a configured live reader or a reviewed JSONL file for logs. Cloudflare supports a manually prepared file only. If another site has a log reader ready and the current site has only an optional application check left, the wizard proposes the log reader. **Add local check** keeps the current site selected and requires separate permission. A domain alone grants no access. The console never asks for a server password, private key, file path or Docker socket.
3. For a live reader, select **Configured live reader** and choose the service and source listed by the operator. Choose **Review connection**. The operator sets the reader on the host using `-service-inputs`. Review the environment, resource alias, data format and allowed route templates. Select additional readers only when they belong to this service. Enable request ID correlation only if the gateway generates the ID, replaces incoming values and is the only path to the application. The setting covers all HTTP sources selected together.
4. Confirm permission and choose **Connect sources** for a live connection or **Register file source** for a snapshot. With `atomic_connect` enabled, the wizard saves the service and all selected sources in one transaction. Either the full registration succeeds or nothing changes. Older clients or servers without this capability can register sources one at a time. If the response is lost, close the wizard and refresh the page or choose **Refresh services**. Check every selected ID under **Infrastructure**. A timeout can follow a successful save. Add only missing sources.
5. Verify a stored event, its time and its source. Use one ordinary operation in your authorized service. **Send test request** is available only with the dedicated private lab connector. It targets that fixture. A successful button response alone does not prove receipt. Open the stored record to check.
6. Set up **Notifications** for a receiver configured by the operator. Choose the minimum severity and enable the route. Test the channel, then check delivery history. Channel acceptance and a person's acknowledgement are separate records. The server handles delivery while the browser is closed. A single machine cannot independently report its own complete outage.

### Use one proxy for several sites

Give each site a distinct service ID. Before the first registration you can [compare two sample files locally](service-input-pair.md). Ask the operator for a separate [structured export](service-input.md) per virtual host and application, and a private file for each live reader. The standard Lite VPS profile covers one site. A second live site needs its own approved reader configuration.

1. Under **Website · Nginx**, check the service ID, environment, source and resource alias. Two services can share a machine. No IP address or domain selects a service automatically.
2. Under **Review connection**, select only the matching application. Check **Store HTTP records in** and confirm the workspace, service, environment and the source to resource mapping. For a file import, choose the service by ID even if the names match. Never use a combined proxy log.
3. Perform an ordinary operation on each authorized service separately. In **Log Explorer**, check the source and **HTTP latency** in milliseconds for each record. Check that each operation appears only in its intended service.

### Review notification conditions

The operator sets up each [local webhook receiver](service-notify.md). As a local operator or administrator, choose **Minimum severity**, then select or clear **Send incident updates**. You can save directly or choose **Preview route** before saving. A preview makes no changes and sends nothing.

1. Check how many of the latest 100 case changes over 24 hours would qualify. Training changes appear separately. A missing sample leaves the result unknown. Review the latest five examples, open a case or expand the default rule severities. The severity recorded at opening can differ from the rule default.
2. New incidents qualify at the selected severity or above. A recovery requires a pending or accepted incident notice for this case at this receiver. Delivery waits for the incident to be accepted. Corrections and updates alone do not trigger a new notice.
3. Compare case messages waiting or sending to this receiver with the total service queue, which includes channel tests. A full queue or duplicate can prevent delivery. Pausing holds waiting case messages. An in-progress send can still finish. Enabling the route can resume waiting messages.
4. Choose **Save route** to apply your settings. A previewed route must be reviewed again after editing or a conflict. A preview binds the settings to your session and receiver. New events and queue movement can still affect actual delivery. Earlier incidents are never replayed. After a lost response, check the refreshed setting before trying again.
5. **Send test notification** separately exercises the channel, even for a paused route. It creates a real test delivery to the operator's configured receiver. If using the [local inbox](service-inbox.md), compare the delivery ID with the inbox entry. Use **Acknowledge** after a person has reviewed the notification.

Under **Delivery history**, filter by state and use **Older deliveries** or **Newer deliveries**. Pending includes paused routes and unavailable receivers. Check how long the oldest unfinished cycle has been waiting before intervening. These counts describe retained deliveries. Queue overflow is cumulative. If a page has expired, the console returns to the first page with your filter still selected. A channel test appears in the latest deliveries.

If an incident or recovery notification fails after its automatic attempts, check the case and receiver first. A storage warning indicates that the receiver could not save a delivery. Check its free space and inbox capacity. The server may offer **Review retry** to a local operator or administrator for a current, retryable delivery. Verify the destination, case, reason and cumulative attempt count before **Confirm retry**. Each of up to three manual cycles reuses the original delivery ID. If the record changes, choose **Refresh deliveries** and review again. Test messages use a fresh channel test.

After a test or a confirmed manual retry, check the delivery ID in **Delivery history**. The console briefly checks a visible queued or sending row more often. These checks only read the current page. A row can leave the **Failed** or **Pending** filter when its state changes. Select **All** and return to the latest deliveries before considering another send. **Accepted by channel** confirms receipt at the configured receiver. A person must still review the message.

### Check a file before importing it

For a file, choose **Sanitized JSONL file** before registration. When you have both Nginx and application samples, expand **Check Nginx and app files locally**. The [optional local comparison](service-input-pair.md) starts with request ID trust off. It never changes the registered sources. You can register either source on its own.

Choose **Sanitized JSONL** after registration. Select a previously reviewed UTF-8 file of at most 1 MiB, with 1–500 lines of up to 64 KiB each. The browser checks the records locally before asking for permission to send them. Remove unrelated fields, untrusted request IDs, credentials, personal data and full URLs at the source. Schema checks cannot guarantee that a permitted alias is free of identifying information. Stored records are normalized. File imports are snapshots.

### Pause or revoke a source

1. In **Infrastructure**, check the environment, source ID and resource alias. Compare the last successful read with the most recent receipt. Check receipt lag and invalid, duplicate or conflicting rows. A quiet reader can be healthy.
2. Choose **Pause reader** or **Pause checks** for a temporary stop. **Resume** continues collection. Confirm file rotation before reading a changed file from the start.
3. To stop future intake permanently choose **Revoke source**. Verify the service and source ID before **Confirm revocation**. The source leaves **Current sources**. Open **Revoked sources** and choose **View logs** for the retained records. Check the date filter if the list is empty. The workspace retention policy still applies. Stop external exporters and Fleet devices separately. Review device enrollment and certificate revocation in **Fleet**. Revoking a source does not roll back a gateway limit.

A service has 32 source IDs in total, including paused and revoked registrations. A revoked ID stays reserved. Check the count before adding readers. With one ID left, the wizard will ask you to reduce a two-source selection before registering either reader.

Closing a browser tab leaves the server running. Stopping the Blue SOC server interrupts intake and notification delivery. Use an independent monitor for a complete host outage.

### Confirm a local application's readiness

Use a [local check](service-availability.md) when the application and Blue SOC share a host. The operator must first approve the application in the private service configuration. The console cannot select a network address. Application checks alone leave HTTP traffic and log coverage unverified.

1. As the local operator or a workspace administrator, choose **Add local check** on **Overview** or **Local application check** under **Add Infrastructure**. You can also select it alongside a reader for the same service and environment.
2. Review the source and the response label `X-Blue-SOC-Service` for the displayed workspace, service and environment. Authorize the recurring check and permission to store records separately. Changing the connection clears both approvals.
3. Choose **Connect sources**. Blue SOC issues a read-only `GET /healthz` to the approved local application with a two-second timeout. It follows no redirects and waits 30 seconds after each attempt. The monitor runs while the browser is closed.
4. On **Overview**, check **Local availability**. A monitor can be working while its application fails. A matching label with HTTP 200 or 204 confirms a local response at the stated time. A label mismatch, changed binding, monitor failure or sample older than 75 seconds leaves readiness unknown. Check the timestamp of the last confirmed success separately.
5. Choose **Check results** to filter the journal by the exact source and event type. Two consecutive failed checks from this source within 90 seconds open an operational case. A later identified success records recovery. Set **Notifications** to medium or lower to receive these incident notifications. The service report captures the last check at generation time.

Use **Infrastructure** to pause checks. **Resume** requires another explicit review. An earlier success remains historical until a new check completes. Pausing reserves the check on this service. To replace the application, revoke the source and choose a new operator-approved ID. An independent observer is needed for public reachability and complete host outages.

Using only the local monitor. A successful check can appear alongside **No live readers**. Until an HTTP source is connected or retained traffic is available, a dash takes the place of request counts and rates. This also applies in the private lab. Select **Connect HTTP logs** in **Infrastructure** or **Overview**. With the keyboard, focus the button, press Enter and use the arrow keys to choose the site or application reader. Verify the service and environment before approving collection. A configured live reader can record zero requests during a quiet period. A file import gives a historical sample only.

### Add HTTP route templates to a service

Use this when a service starts exporting a new exact path template. A local operator or workspace administrator can extend the list under **Infrastructure** outside the private lab. The list keeps all previous templates and has a maximum of 32 entries.

1. Select the service and environment, review **Allowed routes**, then choose **Add route templates**. Enter only the additional templates, one per line. Use the same literal value as the export, for example `/orders/{id}`. Do not include customer identifiers or query strings.
2. Choose **Compare templates**. Check the current list, additions and affected application and Nginx readers, including paused and import sources. The review is valid for five minutes. Editing the draft or switching services discards the approval.
3. Authorize the reviewed additions and choose **Confirm route additions**. Check the updated list and service history. If the service, readers or grant changed, refresh and compare again. After an uncertain response, check the actual list first. The console does not retry a save automatically.

The change allows future matching HTTP records. It leaves Nginx, traffic, reader permissions, pauses, file positions and earlier evidence unchanged. Previously rejected records are not replayed. The new list also applies to HTTP sources registered later. Repeat any pending rule-threshold comparison after changing the service.

### Recover from a storage interruption

Keep the input files and retained evidence. A capacity check can fail when the next batch exceeds the workspace record or byte limit or the server cannot maintain its disk reserve. Free disk space alone cannot reduce the retained counts. An unavailable store calls for a check of database access and storage health. The console shows separate warnings for these conditions. A live reader automatically retries after recovery. For an interrupted manual import, check which records were accepted and confirm again before resubmitting the reviewed file.

### Review storage and retention

Open **Infrastructure → Storage and retention** to request current figures for one service and its workspace. **Refresh storage** reads them again. Record sizes count normalized data. The database can occupy more space, and deleting rows may leave reusable pages in the database file. The disk indicator shows whether the server meets its reserve. The receipt time is when Blue SOC accepted the record, even for an import of older events.

Automatic deletion is off by default. In Lite, an authorized local operator or administrator can change one service at a time. In Team this panel is read-only. The separate Team history policy applies to decision revisions.

1. Check your backup and retention requirements. Choose one hour, one day, seven days, 30 days or 90 days. Select **Preview retention**. This keeps the active policy in place.
2. Verify the workspace, service, receipt cutoff in UTC, eligible count and size, protected count and batch limit. Blue SOC keeps records supporting cases, history, tests, exercises and the last record from each source. The preview covers all currently eligible rows, including any beyond the immediate batch.
3. To proceed, check the explicit approval and confirm. Confirmation starts deletion of up to one batch immediately. Further batches run automatically as records age, even if the preview was empty. The original input files stay in place. **Off** also requires a preview and confirmation. Turning deletion off cannot bring records back.
4. Read the verified active period. A changed or expired preview requires a fresh review. If the reply is interrupted, select **Read active policy** before trying any further change. The console never resends a confirmation automatically.

Blue SOC retains fingerprints of expired records to recognize replays. Automatic deletion pauses when the workspace reaches its receipt limit, the disk reserve cannot be met, storage becomes unavailable or the prior approval loses its authority. Check with the operator. The current authorized operator can still switch the service to **Off**. After an authorization change, review the period again before resuming.

### Use an enrolled Linux device

Choose a configured live reader marked **Fleet**. Confirm the selected resource alias and profile with the operator. The reader accepts new records after registration. Depending on the approved selection, they can include heartbeats, unit state, named process events and sign-in results. Earlier device history stays in Fleet. A heartbeat can arrive while a selected input has stopped. Check any reported gap in **Infrastructure** separately.

Pausing or revoking this source affects the service reader. Device enrollment and certificate revocation are managed in **Fleet**. If the binding changed, confirm the choice with the operator and use a fresh source ID. For a missing heartbeat, check the last receipt and connection. For a degraded reader, verify the approved input on the device.

A selected process name covers only the approved events for that process. A silent process feed cannot establish what else was running on the host.

#### Check an approved file through Fleet

1. Choose **Linux server** and a configured Fleet source with a **File label**. A Linux device with a Custom profile must already observe the file. Confirm the label and resource alias with the operator. The wizard cannot select a different file or enable device collection.
2. Under **Review connection → File checks via Fleet**, review each source and label. Approve the listed file checks separately from the general permission. Changing the selection clears both approvals. Only new results arrive after registration. The service receives a label and comparison result without the private path, digest or device error.
3. In **Infrastructure**, read **Last file observation** and its time. A heartbeat confirms contact with the device. A rotated log concerns the log reader. Neither confirms the state of this file. Open **File check results** to inspect the source's `file_check` records and the linked incident. If the result predates the visible interval, adjust the time filter. A paused or revoked reader shows the last historical observation when available. For a revoked source, use **View logs** and the `file_check` filter.

If the latest eligible result differs or the check was unavailable, Blue SOC opens one medium-severity **File review** incident for the source and label. Repeated results can appear in the log without a new incident link. An unavailable check leaves the file state unknown. Compare the release, deployment time and access with the service owner. At the same timestamp a difference takes priority over an unavailable check, then a match. Recovery requires a strictly later match for that source and label. A person decides when to close the case. Operators can check the private selection and timing rules in `docs/service-integrity.md` in the source checkout.

## Review Docker and CloudTrail exports

Use JSONL prepared by the operator under the same service, environment and resource alias. A configured live reader follows an approved local export file. A manual import checks every line before asking for confirmation. Neither path requires access to a container daemon or a cloud account. Inspect **Record format and scope** for examples.

For a manual snapshot, **Prepare a file locally** shows two optional terminal steps. Review the summary before confirming a new private file. Decide on any separately approved CloudTrail references before the first import. Reusing an event ID with changed fields can create a conflict. Review [input formats and limits](service-input-exports.md) before choosing the prepared JSONL. The browser never runs these commands.

- **Docker export** accepts lifecycle actions for containers. Keep the full lowercase 64-character container ID and exact integer `timeNano`. Tools that convert nanoseconds to floating point can lose precision. For a manually uploaded container log, keep only the approved JSON level marker in `log`. An optional `container_id` links the same container to its lifecycle events. Remove labels, image details and messages.
- **AWS CloudTrail export** accepts one Management event per line from the 1.x family starting at 1.07. The example shows the minimum fields. Remove addresses, session names, account details, request parameters and unrelated metadata. Optional references are available for a reviewed principal ID without a session suffix and for a single approved resource ARN. An event may explicitly report an error. Otherwise the result remains unconfirmed.
- In **Log Explorer**, expand **Export actions and references**. Filter by a recorded action, region or reference. Open a record and choose **Follow container**, **Follow actor** or **Follow resource** when available. These references are scoped to a service and registered resource. Treat them as sensitive pseudonyms. A matching reference alone cannot establish a person's identity.

### Open the interval of a reviewed export

After a reviewed Nginx, application, Linux, Docker, CloudTrail or Cloudflare import, choose **Open file interval** on its receipt. This sets the source and the earliest and latest event times in **Log Explorer**. Both endpoints are inclusive, even if they differ by only one nanosecond. Rows in a custom interval or ID search show fractional seconds where present, with dates when the interval spans midnight UTC. The link filters by event type when the matching rows have one type in common. Mixed application records can include requests and deployments. A Docker file can include both container events and log levels.

The interval covers accepted rows and duplicates. Other records from the same source can also fall within those boundaries. An older duplicate may have only a retained fingerprint. Conflicting and invalid lines do not set the boundaries. If the receipt omits a rejected line number, choose a range manually. The link belongs to the current receipt and does not persist the file or its name.

### Review a historical request

The [paired sample](service-input-pair.md) contains two observations one millisecond apart on 10 March 2026. The rolling chart can be empty when both records predate the selected period.

1. In an isolated service workspace, register **Website · Nginx** using **Sanitized JSONL file**. Set the route to `/api/orders`. For this synthetic example, enable trusted request IDs. For any other files, verify ID provenance with the gateway operator first.
2. Import the reviewed `nginx.jsonl`. Register **API · application** as another file source on the same service and environment, with the same trust setting. Import `app.jsonl`.
3. On the application receipt choose **Open file interval**. Open the event at `11:01:08.999 UTC`. **Follow request** searches the same interval. The single application row alone cannot show the later Nginx observation.
4. Review the displayed UTC bounds before selecting **Same ID · ±5 min**. This replaces the filters with an ID search across the current service, up to five minutes either side of the selected record. The action is available on trusted imported HTTP observations when the current interval omits part of that range. Check both observations, including the Nginx record at `11:01:09 UTC`.

Matching IDs alone cannot prove a unique pair. Confirm the method, route, timestamps and sources. For the documented sample, the local comparison with trusted IDs reports `paired_requests=1`. Opening a receipt never imports again. The receipt retains only the counters, source, time boundaries and optional event type. An ID search includes `request_id` in the authenticated events API query. Configure any intermediary to keep query strings out of access logs. The console keeps saved filters in tab memory. The console does not copy the request ID into shared links, `localStorage` or `sessionStorage`. An authorized reader can still see the ID in the retained event.

## Review Cloudflare firewall decisions

1. Select a private, authorized `firewall_events` snapshot for one service, zone and host. A shared zone or a missing host label cannot identify a service. Confirm ownership and environment before preparing the file. Follow the [local preparation guide](service-input-cloudflare.md). Keep the original Logpush file on the source machine.
2. Choose **Add Infrastructure → Cloudflare Logpush export** and verify the service. This source uses manual imports only. Expand **Prepare a file locally** for the two command examples. Review the summary before creating the private file. Register the file source using an alias and select only the prepared UTF-8 JSONL output. Keep the six fields unchanged. An invalid line prevents submission of the entire file. Review the count and confirm permission before importing.
3. In **Overview** expand **Cloudflare · Imported WAF records**. Each retained decision counts once under an action and once under a Cloudflare module. Select a count to review matching records with the exact period boundaries. In **Log Explorer**, use the event type `edge_decision` with **Export action** and **Cloudflare module**. The action `log` also appears in Docker exports.
4. A service or incident report includes the service's imported decisions for its selected interval. **Back to report** returns to the reviewed snapshot. A later import can change results when reopening the period in the journal. Regenerate the report to refresh the counts.

These are retained records from a web application firewall (WAF). A single request can have multiple matches. A recorded action cannot establish coverage or the final response. Imported decisions are counted independently of the HTTP sample limit. They do not change traffic counts, local Nginx actions or gateway verification. Revoking a file source stops future imports while retained decisions remain visible.

## Follow a request

The traffic chart shows a source coverage label and recorded request counts. A dash indicates no recorded request in an interval. Gaps in coverage can hide activity. On partial samples the request rate is unavailable. Hover or focus a bar for counts, use the arrow keys, Home or End to select an interval, and press Enter to review the exact bounds in UTC. A recent live 2xx response does not establish availability at other times.

Select the service, environment and period. On a narrow screen, choose the current view under **Service tools**. The time chart opens the original UTC bounds of the selected interval. Traffic counts a correlated proxy and application pair as one request. **Log Explorer** still shows both records. A request ID pivot lists observations with that ID. Confirm the route, method and time before inferring a relationship. A successful HTTP status alone does not establish a successful sign-in.

**Gateway decisions** shows the number of counted requests with a recorded decision divided by the selected request total. A dry-run decision means the gateway recorded what it would do. It does not confirm that a request was limited. Select a decision to see the original observations. Training requests in the totals are labeled separately.

Open a record for nearby context and the stored sanitized representation. The record list pauses while you inspect a row. Resume live updates to return to the selected sliding period. Pausing this view leaves collection running. A custom UTC interval takes precedence over the selected period. Filters are exact. On a phone, open **Filters** to edit them. Applying a search collapses the panel and returns focus to its button. Save a named filter in the current tab to rerun it while investigating. Reloading the tab discards those saved filters.

In **Event context**, **Open incident** follows the single case that currently cites this record, including cases outside the overview. For several matches, expand **Related incidents**. Filter the results by incident state or case scope, then use **More incidents** for older results. This list has its own filters. It keeps the journal paused at the selected record and leaves the main incident queue unchanged. A retained record can outlive a case's reference to it. If a reference changes, refresh the record before drawing conclusions. Older servers without a reference list can provide only a link from the recent overview.

The live list waits for a change in the selected service and then requests one filtered page with current server timestamps. An idle reply also advances the window. A paused list, open record, older page or hidden tab stops waiting. A delayed-update notice indicates a fallback to the last available service interval. When access is withdrawn the console asks for authorization again.

## Check an incident

Open **Incidents** to see retained cases independently of the selected traffic period. The list prioritizes open service incidents, followed by open training cases. Filter by **Incident state** and **Case scope** to isolate a service or training view. Use **More incidents** for the next page. If a decision changes the list, **Refresh incidents** returns to the first page with the same filters.

Open the related incident to review the observations, unresolved questions and suggested next check. Choose **Inspect trigger record** when the rule identifies its trigger. **Inspect supporting record** opens a related observation when the trigger is unavailable. For a particular record, expand **Supporting events** or follow a citation under **Case summary and evidence links**. **Back to incident** or Escape returns to that record in its disclosure while the case revision is unchanged. A revised case opens at the start for a fresh review. Close the dialog to resume at the original log row with its applied filters and scroll position. Check the incident assessment alongside the analyst's disposition. An operational recovery can occur while the case still requires review. Choose **Investigate** to open the full case workspace.

### Assign a case and hand it over

1. Choose **Edit case** as a local operator, administrator or analyst. Review the case version. Enter a team alias in **Owner** or clear the field to remove the assignment. The alias does not grant access or send a notification.
2. Choose the disposition and, if needed, add a **Case note**. **Reopen case** prepares a change from closed or benign to open. It still requires **Save case**. The decision leaves source evidence, automatic recovery and gateway policy unchanged. Approvers and viewers can read these decisions.
3. Check **Case saved**, the revision, the assigned alias and the new note. **Cases** opens the selected case with its current evidence. Return to **Services** to resume the original filters and position.
4. If the case changed or the response was lost, choose **Review latest case**. The form reloads the current assignment and decision and keeps the draft note unless it has already been appended. Check the result before making a fresh decision. The console never retries a case update in the background. Drafts stay in this open editor.

Choose **Show timeline** for an ordered snapshot of source observations, analyst decisions, gateway actions, notification receipts and human acknowledgements. **Refresh timeline** checks for newer receipts. A case revision must match the report before its history can be shown. The timeline covers up to 100 actions and 100 retained notifications for that case. The private note text stays in **Analyst notes**.

A direct link to an incident or record carries only workspace, service and case or event IDs. Anyone following the link needs access to that workspace. A record link opens the surrounding context with live updates paused.

Open **Incidents** and expand **Detection rules**. Review each rule's version, required inputs, conditions, grouping, positive and negative examples, treatment of late records and the recommended check. Verify the required fields exist in your own sources. A registered source alone does not establish coverage.

### Check API latency and deployments

Open an **API availability** incident and expand **API timing, 5xx and deployments**. This built-in review works without a model. An individual trigger can be a fast request when the reason for opening the case was the latency distribution.

1. Check the two minute summaries. Each denominator is the count of requests on the affected route. The signal minute ends at the displayed assessment time and the previous minute ends sixty seconds earlier. Each minute excludes its start and includes its end. The recorded criteria show whether errors, p95 latency or both met the rule. Compare the last positive assessment with later corrections and recoveries in the case history.
2. Each twenty-second bar shows the maximum latency among retained requests. A dash means no requests were retained in that interval. A diamond marks an application deployment in the same service. Time proximity alone cannot establish a cause.
3. Select an interval, **5xx** or **Deployments** to inspect the linked records. The gateway and application links on a single request open the two observations separately. For a pair, timing and status come from the gateway. Return with **Back to incident**. The console restores the filter and linked record while the case revision matches.
4. A limited sample, an incomplete pair or a missing comparison can leave differences between the retained observations and the full assessment. An older case without its original comparison shows only the retained timeline. Empty intervals cannot establish healthy service.

### Verify a case summary

Expand **Case summary and evidence links** in the incident. Built-in checks read the current case when you open the section. Expand a finding to follow its records in the same service. Counts may overlap. A paired refusal refers to one request with a gateway 401 or 403 and an explicit application denial. Both records can be opened. A successful order response describes HTTP status only. Check the stated uncertainties and recommended follow-up.

**AI Analyst** appears when the server offers the [local selector](local-model.md) to a permitted role. Choosing a question makes no model request. Use **Ask local model** to request a highlight from the existing summary. The selector receives the question key and numbered categories. Case details, identifiers and notes stay in Blue SOC. The console checks the selected category, case version, evidence links and original facts. The model cannot write a case or take action on traffic.

**Cancel model request** leaves the built-in checks available. Closing the section or changing the case version cancels a pending request. If the model is unavailable or its selection cannot be confirmed on the same snapshot, review the built-in links. Blue SOC never retries the model automatically. If the case, scope or evidence snapshot differs, the console hides the summary and all its links. Use **Refresh summary** to retrieve a fresh set of built-in checks. A denied request triggers the usual access check.

### Compare detection thresholds

In **Detection rules**, expand **Detection thresholds**. A local operator or administrator can change the minimum counts for sign-in refusals and 5xx responses separately. Raising a minimum can suppress useful alerts. Required shares, time windows and latency checks remain unchanged.

1. Enter 4–20 refusals and 3–20 server errors. **Keep current values** discards the draft. **Use defaults** fills in 4 and 3.
2. Choose **Compare thresholds**. The comparison uses the latest available minute per route and the preceding minute. It is independent of the period selected at the top of the dashboard. Compare which rules would match before and after. Training uses the defaults in both columns. An empty or truncated sample cannot establish the full impact.
3. Check the service and revision. Confirm the comparison and choose **Apply thresholds**. The console reads back the saved profile. An expired comparison, changed revision or uncertain write requires another review. To restore defaults, run a new comparison using 4 and 3.
4. Watch the next live or imported records. Changing these thresholds leaves existing cases and gateway limits in place.

## Test the workflow in the private lab

Read the [private lab prerequisites](protection-lab.md) first. In the extracted Apple Silicon lab kit, run `./bin/blue-lab check`, then `./bin/blue-lab start`. Open the printed loopback address and keep the terminal open. To exercise separate roles, follow the Team instructions there for a new lab session.

Choose **Add Infrastructure → Website · Nginx** and **Configured live reader**. Select `shop · production · nginx · lab`. Choose **Review connection**, name the service and include the application and Linux guest. Confirm permission, choose **Connect sources** and use **Send test request** for an ordinary order read. Check for accepted records on both trusted HTTP sources. Choose **Website · Nginx** again and connect `second` with its application. Select `shop` and set up notifications before continuing.

In **Infrastructure**, expand **Test the workflow** as a local operator or administrator. **Load normal activity** and **Load sign-in refusals** use fixed synthetic records in dedicated training sources. They send no traffic to either site. Revoking a training source prevents a repeat in that lab. To start over, use a fresh lab.

Open the incident for the affected route. Check the matched records, recommendation and limitations. For an eligible case, an analyst or local operator can open **Regression test** to review the expected matches and exclusions. The test checks the filter for confirmed application refusals. Live detection also pairs records and assesses growth in the refusal share. If the evidence changes before saving, review the updated counts. Save the test, try a nonmatching rule draft and inspect the missed examples. **Run saved rule** repeats the stored rule without editing active detection. Local mode also offers the existing reviewed export.

### Check a temporary login limit

The **Observation only** panel explains how to verify a separate, disposable gateway. Keep operator-managed gateways unchanged. The site kit reads approved data and cannot apply a traffic limit to a working site.

Only the operator-configured private Shop gateway supports this profile. The second site and other routes serve as controls. A source registration alone grants no traffic controls.

1. Select the login incident and choose **Review protection**. Look at the observed decisions, measured interval and preview coverage. A missing preview means there are too few gateway observations. As an administrator or local operator, **Check in observation mode** sends two normal login reads, one order read and one read to the second site. These requests appear in the gateway logs. Allow the readers to catch up.
2. An eligible analyst can select **Propose limit** and confirm the reviewed plan. A proposal leaves the current gateway policy in place. In Team, a separate approver reviews the exact proposal. The local lab operator can exercise both steps.
3. Check the service, environment, route, duration, evidence revision and policy version. Confirm **Approve and apply** only for the intended lab. The limit permits one request per second per client address to the selected route. Extra requests can receive HTTP 429, including legitimate requests. A changed plan requires a fresh review.
4. Wait for **Limit verified** and check the gateway version and operation. In the lab, verify HTTP 429 for the second login read, 200 for orders and 200 for the second site. Check the measured before and after intervals for requests, admitted traffic, limits, 2xx share, 5xx and p95 latency. **Equal windows** appears only when the server confirms the comparison and both adjacent intervals have exactly the same duration. The table shows milliseconds. **Exact UTC boundaries** includes the original timestamps. Each window includes its start and excludes its end. The order success share shows 2xx responses over all observed orders for the same interval. A dash means no usable denominator. These totals may include control traffic. A missing observation cannot establish recovery.
5. An authorized approver or the local lab operator can choose **Roll back limit** while the limit is confirmed active. Check the service, route and operation, tick the confirmation box and select **Confirm decision**. Wait for **Observation restored**. The second login read should pass again with `REJECTED_DRY_RUN`. Confirm normal responses for orders and the second site and check the decision history.

For an expiry test, keep the gateway worker running. It attempts local removal at the ten-minute expiry, even if the panel is unavailable. Closing a tab does not undo the limit. If a receipt is missing, read the current state before making another decision. The client never automatically retries a write. A conflicting policy can leave a previous limit active after expiry. Ask the operator to reconcile versions before stopping the lab.

After checking the rollback, run `./bin/blue-lab stop` in another terminal in the same kit directory. Wait for shutdown confirmation. Stopping removes the lab's temporary databases, policies, logs and credentials. The interactive supervisor shuts down the entire lab if one of its child processes exits.

## Review a service report

Open **Reports** for the service or choose **Incident report** while reviewing a case. Check the UTC interval, generation time, source visibility and limitations. Traffic covers the service. Source and case status reflect the time of generation. An incident report follows the selected case across its lifetime. Open **Evidence references** to review a stored record. **Back to report** returns to the same snapshot. Use **Regenerate** for a new snapshot.

Read channel receipts separately from human acknowledgements. Delivery and decision histories each draw on up to 100 recent retained entries. Channel tests are excluded. The service report selects incident and recovery notifications created in the reporting period. A case report selects retained notifications for the case across its lifetime. If the matching total exceeds the displayed sample, choose **Open delivery history** for older entries. Assignment status appears in the report. The assigned alias and note text stay in the case. The audit history and receipts can include actor names. The latest recorded gateway action uses its own observation interval. Creating a report makes no gateway check.

**Download report JSON** saves the reviewed report locally. Operational identifiers may still be sensitive. Review the file before sharing it.

### Hand over a workspace

Choose **Workspace handoff** on **Overview**, or select it in **Reports** under **Report scope**. The default service report stays **Whole service**. The workspace report includes all services in the selected environment. Use **All environments** for a complete roster.

1. Check the generation time. The period uses the snapshot date when all three timestamps fall on the same UTC day. **How to read the handoff** shows both exact, inclusive boundaries. Open cases, assignments and retained notifications are snapshots. Only case openings, corrections and recoveries use the selected interval. Each case may be both high severity and unassigned. Training appears separately.
2. Services with more open high-severity incidents appear first. Training cases do not affect the order. Use **Open first incident** to review the first operational case in the selected service. Close the case to return to the same handoff. Choose **View service** to inspect current sources, delivery history or active protection. A recorded proposal does not establish the gateway's present state. A local application check covers only its configured application.
3. Treat **Awaiting acknowledgement** as channel acceptance without human acknowledgement. Channel tests are excluded. Check **Notifications** for the latest outcomes. The reported reader count includes configured live readers on pause and excludes revoked readers and local checks. Quiet readers can still be responding.
4. Choose **Regenerate** for a new snapshot. **Download handoff JSON** exports the reviewed operational IDs, case references, counts, local check status and latest recorded proposal status. Names, owner aliases, domains, notes and receiver details are omitted. The service and incident reports retain audit actor labels. Review each file locally before sharing.

## Reproduce the client checks

Run these checks from the repository root after installing the client dependencies.

```sh
node --test --test-concurrency=1 web/src/serviceLink.test.mjs web/src/services/*.test.mjs
node tests/browser/services.mjs
node tests/browser/services-navigation.mjs --session-only
```

The browser commands use fresh headless Chromium contexts with in-memory fixtures. The session check covers a legacy reply without a role, an unchanged role and a role change for the same actor with a case open. Omit the flag to include the navigation layout matrix. Set `BROWSER_PATH` to a supported Chromium executable if needed. The service journey checks separate virtual hosts behind one proxy, the API assessment and its retained evidence, case edits and reopening, lost responses, assignment and filter handoff, exact comparison intervals, limited receipt samples, keyboard submission, localized layouts, scoped evidence links, paged incident references and return paths, change hints, cancellation, access recovery, rule examples, reviewed notification settings, delivery states, registration with and without atomic support, the source ID limit, retained access after revocation, Fleet reader status, local check approvals and expiry, keyboard access from a check to HTTP logs, route scope, stale comparisons, storage capacity and retention approvals, evidence summaries with optional local model selection, reviewed Docker and CloudTrail files, historical application and Nginx observations from the documented sample, source-specific Linux intervals, Cloudflare imports and decisions scoped to a report interval, reference filters, access loss, observation checks, proposal revisions, separate role actions, an interrupted approval response, report download, workspace handoff, cross-service case navigation and a saved rule regression. These are client contract checks. They do not establish server delivery, gateway behavior or Linux compatibility.
