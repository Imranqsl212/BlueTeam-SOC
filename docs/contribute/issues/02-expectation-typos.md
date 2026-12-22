# Report misspelled keys in exercise expectations

**Labels** · `good first issue`

An exercise author can add a misspelled `positve` field alongside valid `positive` and `negative` arrays. The harness silently ignores the extra field. A clear error would tell the author why their new expectation had no effect.

## Where to start

Read `docs/contributing/testdata/print-preview/expected.json`. Extract the decoding step from `TestContributedCases` in `docs/contributing/cases_test.go` and test the helper with in-memory JSON. Go's `json.Decoder.DisallowUnknownFields` is useful here. Remember to check for more input after the first object.

## Done when

- [ ] An otherwise valid object with the extra key `positve` fails with an error naming that key.
- [ ] Trailing whitespace is accepted. A second object or stray non-whitespace text is rejected.
- [ ] All existing checks for duplicate, conflicting and missing labels still run. Only `job-2` matches in the unchanged synthetic print exercise.

## Check

From the repository root with Go modules cached, run

```sh
GOPROXY=off go test -count=1 ./docs/contributing
```
