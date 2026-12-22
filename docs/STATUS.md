# Blue SOC verification record

## Lite preview and browser demo · 2026-12-22

[Online demo](https://imranqsl212.github.io/BlueTeam-SOC/) · [Install and verify Lite](lite-preview.md) · [Eight contributor tasks](contribute/README.md)

The pre-release archives use the public source revision `93bb2100a26272d4661467eac5f66e2aad4fefb7`. All three archives passed SHA-256, attribution and member checks. Apple Silicon and Debian 12.15 ARM64 and x64 each passed synthetic startup, stop, restart and installation into a disposable home. The x64 runtime used translation. An initial Linux ARM64 build failed startup and was excluded. Its replacement passed two package checks. No collector ran. The detached signature covers the checksum list. Native publisher signing and notarization remain open.

The public source passed `make verify` on Apple Silicon with 35 Go packages containing tests, 139 client tests, 11 fixture and setup checks, 45 release tests and the Chromium journey. Optional EVTX, YARA, PostgreSQL, three paired recovery tests and live model checks were skipped in this run. The official register remains valid with 0/25 credited and `make release-check` returns nonzero. The Lite preview does not establish formal readiness.

The static demo passed desktop and mobile checks offline and on loopback. Its public GitHub Pages HTML matched byte-for-byte and passed the same workflow at widths of 1366, 390 and 320 pixels. The browser test checks every original event, rule outcomes, regression, restoration, reset and absence of application network calls after loading the page. The 20.8-second README animation uses the original synthetic recording. The community suite passed 14 tests covering installation, negative paths and the eight task descriptions. GitHub returned six `good first issue` and two `help wanted` tasks with the expected text. Next, verify the Linux x64 archive on native hardware and record independent installation evidence before widening support.

## Current release candidate · 2026-12-21

Verdict: PREVIEW ONLY

Actual agent concurrency: 4 (lead + 3 workers).

This source preview is for a local investigation on synthetic data. It has a clean public history because the export starts at a new root and excludes internal instructions, private state, earlier evaluation output and announcement drafts. The following results describe only the private rehearsal on 21 December. No push, tag, package, image, or public release was published. See the 22 December update above for the subsequent rollout.

| Check | Status | Observation |
| --- | --- | --- |
| `make test` | PASS | 35 Go packages with tests, 139 client tests and 11 fixture and setup tests. |
| `make verify` | PASS | Formatting, module checks, vet, type checking, package startup, 4 EVTX and 5 YARA tests and a Chromium journey on synthetic data. The standalone run skipped PostgreSQL, model evaluation and three paired recovery checks. |
| `make release-test` | PASS | 7 archive and 9 installer checks, 45 Node tests, local links, public documentation, licensing, platform matrix and status contracts. |
| `node tests/browser/walkthrough.mjs` | PASS | The [six captures](gallery.md) show the real comparison, original event, deciding predicate, saved expectations, missed event and passing restoration. |
| Portable case and file rules | PASS | Reopening v2 retained tied event order and process exits. A file rule switch, rollback, restart and historic rule inspection passed. |
| Rust source checks | PASS | Rust 1.100.1 formatting and Clippy passed. The locked offline suite passed 47 library and two CLI boundary tests. No host sampling was requested. |
| `make release-check` | FAIL | Valid [register](release-gates.json), 0/25 credited. All 15 core and eight selected scope gates remain open. G23 and G25 are outside the claims. |
| Distribution | BLOCKED | Formal gate evidence, attribution review for each platform, independent installation, signing and owner approval are outstanding. |
| Hosted CI and cloud models | NOT_RUN | No live AI cloud provider was tested. The [provider matrix](AI_MATRIX.md) separates local Ollama checks from simulated HTTP protocols. |

The separate Team procedure uses a disposable PostgreSQL database and a temporary copy of a local model. See the [four-role instructions](team.md#repeat-the-checks). Results for that run and the final clone belong to the independent verification report.

The host ran macOS 15.1.1 on Apple Silicon with Go 1.26.4, Apple clang 16.0.0, Node 26.10.0, npm 11.19.1 and Chromium 159.0.8154.113. The fresh browser exercise covered 390, 768, 1024 and 1440 pixel widths. A restricted environment denied loopback during the first test attempt. The local rerun passed.

### What to try

Follow the [README](../README.md#run-the-demo) to open eight events and three original alerts. Rule B keeps only e06. After saving that expectation and excluding e03 and e04, changing the parent in a draft makes the test report a miss. Restoring the saved rule passes without changing the original case. An independent JSONL import accepts ten events and counts one duplicate.

For v1 bundles, keep the original workspace. If the reader cannot recover event kind, scope or order, use that workspace to [export the case again](../internal/bundle/README.md). A passing detection alone cannot establish that a historical replay is complete.

### Operational boundaries

- The demo starts no endpoint collector. [Authenticated device enrollment](endpoint-install.md) uses a separate TLS receiver and single-use grant. The verification here does not establish native operation on every platform. See the [platform record](PLATFORMS.md).
- An earlier synthetic Lite Fleet review found that a late process observation can leave a superseded novelty alert open. This source snapshot retains that [known limitation](KNOWN_LIMITATIONS.md). Compare out-of-order input against the same complete batch before relying on the score.
- The latest prior ten-minute [Team trial](team-load.md) passed. The longer run missed its dispatch deadline after about 35 minutes with 227,470 confirmed IDs present in both stores. It is outside the acceptance record for this preview. No timed load was launched for the source rehearsal.

### Next checks

Review the exact root commit and the separately generated archive and SBOM. The [release checklist](release.md) keeps post-build evidence outside the files it identifies. Confirm a monitored private reporting route and owner approval before making the source available. Repeat the Fleet late-arrival check on any proposed fix, preserving case decisions and history.
