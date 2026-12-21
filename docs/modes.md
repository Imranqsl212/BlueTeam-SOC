# Local investigation modes

Open **Data** and find **Investigation mode**. The setting applies only to the selected workspace. The local operator can change it. With an access policy, reading and changing this setting requires an administrator with access to that workspace.

| Mode | On each import with new or changed incidents |
| --- | --- |
| Copilot | No automatic review. Open [Review](review.md) on demand. This is the default in every new workspace. |
| Autonomous investigation | Record a finding with event citations, an uncertainty and a suggested check for each reviewed incident. |
| Supervised autopilot | Include a proposed simulation plan alongside each finding. A linked file and DNS observation suggests checking network evidence. Otherwise the proposal suggests checking process authorization. |

Select **Save mode** to apply the choice to future imports. To try it on existing cases, select **Save and review current cases** or **Review current cases**. Open an event ID to inspect the evidence. A proposed plan still requires opening **Review**, choosing the settings, preparing a draft and following the separate approval and simulation steps.

To stop automatic reviews, save **Copilot**. Changing mode clears the latest batch in that workspace. Resetting the mode leaves manual case history, existing simulations and the access audit intact.

## Limits and failure handling

The review runs synchronously during correlation or on explicit request. There is no timer, retry queue, model, remote lookup or external action. A review leaves the case, notes, owner, disposition and simulation journal unchanged.

* At most 10 cases and 2,000 events are reviewed per pass. Import selects the last ten changed cases in correlation order. An explicit pass takes the ten newest cases by window start, breaking ties by ID. A case that exceeds the remaining event budget is skipped in full.
* The latest batch replaces its predecessor. The displayed scope counts all changed cases for an import or all existing cases for an explicit pass. Reviewed, skipped by limits and failed counts add up to this scope. Evidence that is missing or out of scope counts as a failure.
* Each read checks the case ID, workspace, version, case contents, complete evidence snapshot and derived result again. Out-of-date results are hidden. Their count is a subset of the original reviewed count. A change to a note or an event can invalidate a result. Use **Review current cases** to refresh it.
* The database stores the setting and latest batch in workspace history under `@mode` and `@triage`. During import a savepoint isolates the batch write. A rejected write leaves the previous batch in place and logs a warning. A manual review reports write errors to the operator. A database failure affecting the entire transaction can still interrupt an import.

## Local API

Use `GET /api/v1/automation` with the selected workspace to read `mode` and `last`. The latter is null before the first review. Use `POST /api/v1/automation` with one of these JSON bodies.

```json
{"mode":"investigate","review":true}
```

```json
{"mode":"supervised"}
```

```json
{"mode":"copilot"}
```

The optional boolean `review` defaults to false. Only the two automatic modes accept an immediate review. The same workspace, origin and access checks apply as for other local operations.

Run the focused checks with `go test -count=1 -run '^TestAutomation' ./internal/app`. They use synthetic inputs in temporary SQLite databases.
