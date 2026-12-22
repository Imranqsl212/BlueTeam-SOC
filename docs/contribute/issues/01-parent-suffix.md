# Test a parent filename that almost matches the rule

**Labels** · `good first issue`

Rule B checks whether a parent path ends with `\SheetViewer.exe`. A file called `SheetViewer.exe.bak` contains that text but ends in `.bak`. A test for this near miss would catch an accidental switch to substring matching.

## Where to start

In `internal/detect/detect_test.go`, find the trace table in `TestMatchSetsAndDebugger`. Add one synthetic row using the existing `proc` helper, a fresh ID, `LedgerExport.exe` as the image and `SheetViewer.exe.bak` as the parent.

## Done when

- [ ] The image predicate passes, the parent predicate returns `fail` and the event does not match.
- [ ] The reason contains `Failed predicate`. The existing absent-parent row still reports `missing`.
- [ ] The original eight events and rules remain unchanged. Rule A still selects `e03`, `e04` and `e06`. Rule B selects only `e06`.

## Check

From the repository root with Go modules cached, run

```sh
GOPROXY=off go test -count=1 -run '^TestMatchSetsAndDebugger$' ./internal/detect
```
