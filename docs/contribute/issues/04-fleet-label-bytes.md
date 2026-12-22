# Show the bytes remaining for each Fleet label field

**Labels** · `help wanted`

A group or individual tag can use up to 64 UTF-8 bytes. Someone typing Cyrillic text can reach that limit with 32 letters. Show the remaining space while editing so the user can adjust the text before saving.

## Where to start

Find `Labels` in `web/src/fleet/connected.tsx`. Reuse the normalization and parsing behind `readLabels` in `web/src/fleet/enrollment.ts`. Display one count for the group and one for the longest parsed tag. Add coverage in `web/src/fleet/enrollment.test.mjs`.

## Done when

- [ ] Test 63, 64 and 65 bytes with ASCII and mixed Cyrillic text. Show one byte left, zero left and the existing validation error respectively.
- [ ] For `"lab,a", b` the longest tag uses five bytes. Quoting, duplicates, empty optional fields, the 16-tag limit and malformed input retain their current behavior.
- [ ] Each field is associated with its count and existing error or help text. Avoid announcing every keystroke.
- [ ] Check English and Russian at 390 px with synthetic labels. No device enrollment is needed. Preserve the existing save and grant checks.

## Check

From the repository root with the locked Node dependencies installed, run

```sh
node --test web/src/fleet/*.test.mjs
npm run typecheck
```
