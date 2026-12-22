# Preserve exact event and ingestion times in the record panel

**Labels** · `help wanted`

The Operations table exposes machine-readable timestamps. The original record panel displays both times as plain text. An analyst comparing the views should be able to retrieve the same exact timestamp in either language.

## Where to start

Compare `Timestamp` in `web/src/operations/index.tsx` with `RecordPanel` in `web/src/operations/record.tsx`. Share the rendering logic and reuse `formatTimestamp` and `unavailable` in `web/src/operations/model.ts`. The panel receives its language via a prop. Use the static rendering pattern in `web/src/operations/operations.test.mjs` to test the extracted component without fetching evidence.

## Done when

- [ ] Both valid values render as `time` elements with the original timestamp in `dateTime` and a localized visible label.
- [ ] Test `2026-03-10T10:00:01.123456789Z` and `2026-03-10T10:00:02+01:00` in both languages. Preserve the exact fractional digits and offset in the markup.
- [ ] Missing or malformed inputs show localized unavailable text without a `time` element.
- [ ] Keep event and ingestion times distinct. Preserve the clock warning and original record verification flow.

## Check

From the repository root with the locked Node dependencies installed, run

```sh
node --test web/src/operations/*.test.mjs
npm run typecheck
```
