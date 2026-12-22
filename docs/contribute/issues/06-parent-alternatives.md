# Add a three-row exercise with two allowed parent applications

**Labels** · `good first issue`

The print exercise teaches one parent condition. Give rule authors a second example showing how two alternative filenames can satisfy a single condition. A publishing team wants to count PDF jobs started by either of two editors.

## Where to start

Follow `docs/contributing/README.md` and inspect `docs/contributing/testdata/print-preview/rule.yml`. Add a sibling folder named `pdf-helpers` with `events.jsonl`, `expected.json` and `rule.yml`. Check the list syntax in `internal/detect/MATRIX.md`. The exercise harness discovers folders automatically.

## Done when

- [ ] Create three synthetic Windows `process_start` events for `MakePDF.exe`. Give them distinct IDs, timestamps and parents. Use `PageEditor.exe`, `SlideEditor.exe` and `Scheduler.exe`.
- [ ] Use a new rule ID. Require the helper image and a single `ParentImage|endswith` list containing the two editors. Label both editor jobs positive and the scheduler job negative.
- [ ] Temporarily remove the second alternative, observe the missing positive, then restore it. Include that outcome in the pull request.
- [ ] Submit only the three new files. Keep the print example, active rules and packaging checks intact. Flag the new fixture paths for maintainer review.

## Check

From the repository root with Go modules cached, run

```sh
GOPROXY=off go test -count=1 -run '^TestContributedCases$' ./docs/contributing
```
