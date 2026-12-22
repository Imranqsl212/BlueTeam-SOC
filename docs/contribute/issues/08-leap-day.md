# Test the UTC replay slider across a leap day

**Labels** · `good first issue`

The replay tests already cover ordinary midnight and reject an invalid February 29. Add a positive case to show that seeking into a real leap day preserves the calendar date, even on machines in different time zones.

## Where to start

Use `timestamps`, `parseClock` and `position` in `web/src/replay/model.ts`. Add one small test to `web/src/replay/replay.test.mjs`. Start with two synthetic instants in reverse order, `2028-02-29T00:00:01Z` and `2028-02-28T23:59:59Z`.

## Done when

- [ ] Seeking to `00:00:00` on `2028-02-29` produces `2028-02-29T00:00:00Z`. The previous and next steps are the two original instants in chronological order.
- [ ] The slider spans two seconds. At the midpoint, `offset` is 1 and `atOffset(1)` returns that same UTC midnight.
- [ ] The same clock on `2100-02-29` is rejected. Keep the test independent of the current date, local time zone and browser.

## Check

From the repository root with Node.js 22.18 or later, run

```sh
node --test web/src/replay/replay.test.mjs
```
