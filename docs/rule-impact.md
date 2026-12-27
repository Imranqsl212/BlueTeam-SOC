# Check what a rule edit would miss

[Русский](rule-impact.ru.md) · [One website](one-site.md) · [Services](daily-service.md) · [Offline tests](rules-ci.md)

In the local candidate, open a case and select **Compare rules**. The editor shows the rule preserved with the case and a proposed revision. **Run preview** explains the original observations. **Check impact** compares the current revision with the draft and tests previously saved expectations. They can have different baselines after a revision change. Neither button enables a filter.

## Try it with eight synthetic events

1. Open `demo-third-export`, then **Compare rules**. Rule A detects three starts of LedgerExport. Rule B requires a parent ending in `\SheetViewer.exe`.
2. Select **Save regression**. Require `e06`, exclude `e03` and `e04`, then **Confirm & save**. If the export review opens, press **Esc**. No file is needed.
3. In **Rule impact**, select **Saved test** and choose **Check impact**. Expand **Review event changes** and find `e06` under **Kept**. In **B · Candidate**, change just `SheetViewer` to `GridReader`. This third draft stays on the B tab.
4. Run **Check impact** again. Open `e06` under **Required events missed**. Expand **All conditions** to compare the recorded parent with the failed `ParentImage|endswith` condition. Press **Esc** inside the evidence to return focus to `e06`. Activation is blocked. The original case, active version and saved test are intact.
5. Restore `SheetViewer` and choose **Check impact**. Select **Workspace history**, set **From UTC** to `2026-03-10 09:00:21` and repeat. The interval omits both exclusions. Expect **Insufficient data**. Choose **Clear range → Check impact** to include all eight events.
6. Open **Tests → Checks and approvals** and select a result. Under **Evidence, versions and limits**, check the snapshot and expectations digests and both rules. Expand **Matches by service and hour** to see the counts. No model or internet access is required.

In the B editor, **Ctrl+Enter** or **⌘+Enter** runs the case preview. To compare saved expectations, use **Check impact**. You can also open **Tests**, find the saved test and expand **Try a revision**. **Test draft** checks just that frozen test. **Check impact** also evaluates other applicable saved tests. Viewers have read-only access to saved examples. They cannot run drafts or view the comparison history.

| Proposed behavior | Detected IDs | Removed from A | Required misses | Decision |
| --- | --- | --- | --- | --- |
| Original A | e03, e04, e06 | None | None | e03 and e04 match the exclusions |
| B with SheetViewer | e06 | e03, e04 | None | Pass |
| C with GridReader | None | e03, e04, e06 | e06 | Block |
| Restored B | e06 | e03, e04 | None | Pass |

For the second path, follow the [paired gateway example](daily-service.md). Changing `http_status_class` from `5xx` to `4xx` misses the required Nginx failures. A response seen by both readers can be one request and two events. The overview merges trustworthy pairs. The comparison counts individual event matches. It does not simulate incident grouping, notification routing or receipts. A new match needs review unless an explicit label already settles the question.

## Choose the evidence

| Scope | Membership | Limit |
| --- | --- | --- |
| Current case | The event IDs captured in its evidence | A partial or superseded case cannot authorize a change |
| Saved test | That frozen test and its labels | Other applicable saved tests still run independently |
| History | Retained records from one workspace, or one service, environment and data class | Start and end are inclusive UTC event times. Empty fields leave the corresponding end open |

The same ordered records feed both [Sigma Lite](../internal/detect/MATRIX.md) revisions. Keep the rule ID. One named selection combines all fields with AND. A list of alternatives within a field uses OR. Use string equality, `contains`, `startswith` or `endswith`. Arbitrary expressions, numeric comparisons, wildcards and unrecognized source categories are rejected. The service mapping derives `http_status_class` from a valid numeric status.

For HTTP service rules, check the selected reader within the interval. When a rule selects `reader: nginx/1`, application records alone cannot prove that the gateway was quiet. At least one record must satisfy the reader condition. The fields needed by that rule must be observed on that reader. An observed gateway with valid statuses and no 5xx can legitimately have zero matches. A saved test still requires every marked example, including excluded application records. Recheck pending comparisons after upgrading to this coverage policy.

If a rule names a specific HTTP input, such as `source_id: west`, the same record must satisfy both the source ID and any `reader` condition. Another Nginx input cannot stand in for west. Lists within a field still mean OR. An observed alternative establishes coverage for the selection, without proving that every alternative sent data.

A coverage warning takes priority over a pass or a regression. Check for a missing source, an unavailable field, a non-string predicate, dropped rows, a stale live reader, a retained-history gap, an incomplete test, changed scope or a selection limit. Counts and details on an incomplete report describe only what was observed. A clean result cannot establish that an upstream system emitted every request. Old exports without historical health metadata cannot establish complete upstream coverage either.

The server runs one comparison per open store. It reads at most 256 rows at a time and releases SQLite between pages. A standard Lite workspace holds up to 10,000 events. A Services workspace can hold up to 100,000 under its independent quota. The report is bounded to 4,096 service-hour groups and 4 MiB of event details. The saved-test scan stops at 128 tests or 32 MiB of descriptors and frozen input. Any exceeded comparison limit blocks activation. Use **Cancel comparison** to interrupt a running request. A lost response after completion may leave a committed report, so inspect **Tests** before repeating.

For a live service, select a changed event and choose **Open service log in a new tab**. Check the source record next to the draft without losing your edits. The new tab may require a sign-in. The link is available for retained service journal entries, including imported records in that journal. Ordinary workspace imports and training checks have no service log link.

## Keep other routes covered

Each monitor belongs to one workspace, service and rule ID. Two API routes on the same site can share that ID. A newly confirmed revision replaces the whole monitor at the next position. A second site keeps its own revision.

Suppose the existing monitor matches gateway failures on `/api/orders`. A draft limited to that route can pass the orders test while missing all three required 502 responses from `/api/basket`. Save both incidents as tests. For this example, keep `http_status_class: 5xx` and use `route: ['/api/orders', '/api/basket']`. Check the combined scope and review both tests before confirming.

Saved checks show the required and excluded counts, missed and unexpected IDs, and the conditions from the **saved revision** and the **draft**. These tests can include evidence outside the selected history. Their numbers stay separate from the main comparison. One shared 4 MiB budget covers their violation IDs and explanations. More data requires a smaller set or a narrower rule and blocks activation. At least one required event must belong to the selected case itself.

## Confirm only the intended action

A passing check can still be inspection-only. A change needs required examples, a different revision and permission. The latest 16 comparisons are kept per workspace, with unexpired pending reviews protected from normal eviction. A newer check by the same author for the same case retires the earlier proposal. Reports include rule text and account identifiers. Restrict access to the workspace and its backups.

| Context | What a separate confirmation does |
| --- | --- |
| Static Lite | A creator can replay the entire workspace in a new private copy, even after checking a shorter interval. Return to **Tests → Applied → Open the copy** while the report is retained and you have access to the copy. |
| Continuing Lite file | A creator can switch future batches at the checked cursor. Existing evidence and replay keep their versions. A changed cursor needs another review. |
| Lite service | The local operator or authorized Lite administrator starts a match-only filter for the selected site. New committed positions after the confirmation boundary are eligible, even if their event time is earlier. |
| Team service | The analyst sends a passing check to **Tests**. Another eligible approver inspects both rules and can decline or confirm. A Team administrator cannot replace either role. |
| Training service or unsupported live source | No live activation. |

After **Send for review**, give the approver the displayed **Check ID** and workspace through your normal internal process. The approver opens **Tests → Checks and approvals** in that workspace, refreshes and enters the ID in **Find by check ID**. A prefix may find more than one check. Compare the full ID, author, service and expiry before deciding. The ID alone grants no access.

**Selected test** marks the frozen test behind the primary comparison. For case or history checks, **From this case** identifies the source of the saved labels. The review shows the case, the evidence scope, any selected test and its recorded route when available. The required and excluded counts refer to labels for this comparison, including any explicit labels supplied through the API. Review the other saved tests separately. Their labels are not added to these counts.

After an upgrade, **New check required** means that Blue SOC cannot confirm the earlier proposal under the current evidence requirements. The original result and examples remain available. The author should compare the draft again. In Team, send the new check ID to the approver. Existing active filters continue to run.

Checks expire for confirmation after 30 minutes. Editing the draft or bounds clears the editor result. A change to the relevant case, expectations, active version or effective access can invalidate confirmation. Team also checks the approval grant history. On conflict or an interrupted decision, reopen the comparison and check the service state before another attempt.

A service filter records only future matches. It leaves the service incident detector, channel routing, gateway, old evidence and historical cases unchanged. Open the service overview or **Tests → Monitoring new events** to see the active rule, reviewer, activation position and up to ten recent retained matches. Another confirmed revision of the same rule replaces it at a new boundary. Expired events no longer count. Use a reviewed [portable v2 case](rules-ci.md#reuse-one-reviewed-portable-case) only in an appropriate private CI environment.

See the [API contract](API.md#rule-impact) and [measurement procedure](rules-performance.md).
