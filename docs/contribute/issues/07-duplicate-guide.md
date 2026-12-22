# Explain why eleven input rows become ten events

**Labels** · `good first issue`

The quickstart promises ten accepted events and one duplicate. Someone counting the eleven input lines might wonder which event disappeared. Add a short explanation to `docs/troubleshooting.md` that they can verify in a text editor.

## Where to start

Compare lines 2 and 7 of `testdata/held-out/events.jsonl`. Check the totals in `tests/oracle/held-out.json` and the identity rules in `internal/ingest/README.md`. The synthetic file is enough to explain the result.

## Done when

- [ ] Link to the sample and name the repeated ID, `willow`. Explain why its two identical rows produce one accepted event and one duplicate.
- [ ] Explain how changing bytes under the same workspace, source and ID creates a conflict while preserving the first event. Distinguish this from a malformed row.
- [ ] Include the expected totals and a way to check them in **Data** after following the quickstart. Keep the example files and implementation unchanged.

## Check

Run the sample and retry checks from the repository root with Go modules cached, then check the documentation links with Node.

```sh
GOPROXY=off go test -count=1 -run '^TestIndependentAnswers$/^held-out$' ./tests/oracle
GOPROXY=off go test -count=1 -run '^TestReplay$' ./internal/ingest
node tests/release/docs-links.mjs
```
