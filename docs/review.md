# Local review and response simulation

Open a case and choose **Review**. Lite uses the complete case snapshot, even when the investigation timeline was paused. Review supports up to 2,000 events in one incident window. Expand an event ID to check its timestamp, host, source and record hash.

The review focuses on a matched process with the most related file and DNS observations, using parent evidence to break ties. It checks relationships using scoped process instances. A file creation and DNS query leave the question of transfer open. The next check is a suggestion for an analyst. Opening the review does not invoke a model, look up anything externally or perform a response action.

## Ask about this case

Expand **Ask about this case** in the evidence column. Choose the parent process, a contrasting launch, the transfer evidence gap or a suggested next check. Review the displayed workspace, source, host, UTC interval, event count, case version and snapshot before pressing **Ask locally**. Expand the returned event IDs to verify the answer.

The read-only operation uses `POST /api/v1/questions` with `case_id`, `version`, `snapshot` and `question`. The available question IDs are `lineage`, `contrast`, `gap` and `next`. Supply the snapshot from the current review. The evidence scope corresponds to the case replay shown in the preview. The response includes `question`, `answer`, supporting `evidence` IDs, contrasting `counter` IDs, supporting time bounds `start` and `end`, replay `query`, `snapshot` and `provider` set to `deterministic-local`.

The server recomputes findings from the authorized case. The built-in selector receives only the question ID, finding categories and citation IDs. The server verifies its selection against the expected evidence before rendering a fixed answer. A stale snapshot, unsupported question, bad citation or cancelled request yields no answer. The selector has a cooperative one-second deadline and no retries. No free-text prompts or remote providers are supported. The operation leaves the case and simulation unchanged. The ordinary local access audit still applies.

With the [optional local model](local-model.md) enabled, a separate **Ask local model** button calls `POST /api/v1/questions/model`. The app passes only the fixed question key and numbered finding categories to Ollama. A ten-second deadline bounds selection. The app verifies access, the current case revision, selected category and evidence after the call. It displays the verified wording with usage and elapsed time. The ordinary **Ask locally** button remains independent of Ollama.

## Edit a playbook

1. Choose one required condition. Use **Add check** for up to two additional checks. Each check must be distinct and show **Met**. The browser previews current case facts and the server evaluates them again when preparing a draft.
2. Select **Evidence to attach**. The default uses the matched process and related evidence. If the same image also matched under another parent instance, **Include contrasting launches** adds those matching events. Review the listed IDs before proceeding.
3. Choose a **Ticket draft**. Process authorization is always available. Checking network evidence requires linked file and DNS records. Comparing launches against the schedule requires contrasting launches in the attachment scope.
4. Choose **Prepare draft**. Review the draft, event IDs, host, case version, deadline and revision. Choose **Reject** or **Cancel run** to end it. **Approve simulation** enables a separate **Run simulation** action. This records the simulated result in SQLite. No ticket leaves the application.
5. Refresh after a restart or to see another operator's decision. A new draft needs a new review. A cancelled or expired run cannot resume.

With the optional local access policy enabled, analysts prepare drafts, approvers review and simulate, and either role can cancel. Administrators can perform both roles. Viewers cannot open the response simulator. Without an access policy, a single local operator controls the workflow.

## Scope and validation

The playbook is a linear graph. Each node leads to the next listed node. The server requires one trigger, one to three conditions, local enrichment, one draft, approval and simulation in order. Other node types, loops, alternate edges, custom commands and automatic retries are unsupported. The trigger applies to the selected case. Conditions inspect alert count, process lineage, linked file creation, linked DNS evidence and contrasting launches. The evidence scope controls the attachment list. The review still displays all findings for context.

The optional `plan` on a `POST /api/v1/assist` preparation request specifies the exact sequence. For example, the following plan requests a schedule comparison.

```json
[
  "trigger",
  "condition:linked",
  "condition:contrast",
  "enrichment:context",
  "draft:launch_review",
  "approval",
  "simulation"
]
```

The first condition and draft must agree with the request's `condition` and `action`. Repeat the exact sequence and revision for subsequent decisions. Existing single-condition clients can omit the plan throughout a run. Their evidence scope defaults to the matched process and related records.

The proposal digest binds the workspace, case and version, evidence snapshot, findings, chosen sequence, attached IDs, host, draft, run ID and five-minute deadline. An edit or changed snapshot invalidates approval. Retrying an identical completed simulation returns the stored result. The audit groups all condition checks into one step. The UI shows the latest run for the current case version.

## Focused checks

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 -run 'TestAssist|TestLocalSimulation|TestQuestion' ./internal/app
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 -run TestSimulationRoles ./internal/access
```

The tests cover invalid graph order, missing approval, unmet conditions, changed evidence scope, duplicate decisions, expiry, cancellation and restart. The independent [offline evaluation](../tests/evaluation/README.md) checks the cited findings.
