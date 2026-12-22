# Blue SOC verification record

## Current release candidate · 2026-12-22

Verdict: PREVIEW ONLY

Actual agent concurrency: 4 (lead + 3 workers).

Published preview [v0.2.0-rc.2](https://github.com/Imranqsl212/BlueTeam-SOC/releases/tag/v0.2.0-rc.2) uses source `080669dc3fc9591f64a8bee89be3b62099e86e7b`.

[Browser demo](https://imranqsl212.github.io/BlueTeam-SOC/) · [Windows, macOS and Linux downloads](lite-preview.md) · [Platform evidence](PLATFORMS.md) · [Connect a Linux test server](fleet-quickstart.md)

Only the checksum list is signed. Authenticode, Developer ID and Apple notarization remain open.

The clean public history excludes internal instructions, private databases and local test output. All 14 named assets matched on independent download. The source archive contained 755 files. Its SHA-256 was `30fc75c190e2a557fdd3efe83b4643e16693a02943dabfd4e6e9240ce03530ea`. The [SPDX record](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/sbom.spdx.json) binds that archive to 46 packages and 13 direct dependencies. The release tag predates the final installer pins. Follow the current [README](../README.md) or the installers attached to the release.

| Check | Status | Observation |
| --- | --- | --- |
| `make test` and `make verify` | PASS | 35 Go packages with tests, 144 client tests, 15 fixture and 14 setup checks. Type checks, vet, formatting, 4 EVTX and 5 YARA cases and the local investigation journey ran. |
| `go test -race -p 2 -count=1 ./...` | PASS | Apple Silicon with synthetic data. Opt-in PostgreSQL and model checks ran separately. |
| `make verify-team` and `make verify-profiles` | PASS | Temporary PostgreSQL and SQLite, revocation, roles, stale edits, audit, paired recovery and four roles in Chromium. The local model returned 8/8 and 24/24 correct, 48/48 citations and 6/6 abstentions on missing evidence. |
| `make release-test` | PASS | Windows package, archive and setup tests, 47 Node tests, documentation, license, source hygiene and evidence checks. |
| `node tests/release/source-archive.mjs` and `make candidate-sbom` | PASS | Published runtime revision, clean checkout. Offline npm installation and tests passed in an extracted copy. |
| Rust | PASS | Locked offline tests passed for 47 library and two CLI cases. Formatting and Clippy passed. |
| Portable data and offline registry export | PASS | Three v2 case graphs retained 5, 3 and 5 events, ties, slices and evidence links. Reopening, canonical export, v1 warnings and rejection of a busy registry were exercised. A later browser check ran a saved test after a separate unsupported event blocked export. |
| Detection on live input | PASS | A → B → A kept historical cases. Late process input withdrew obsolete novelty alerts and recomputed risk while retaining existing notes, decisions and history. Four synthetic devices produced 1,024 rows per store, 2,048 live frames, 2,048 replay frames and 16 recognized retries. |
| Published Lite | PASS | All five installs used isolated homes. Windows x64 PowerShell 5.1 and 7 took 5,566 and 1,380 ms respectively from installer launch to the first saved rule pass, including an interrupted start. Backup, restore and removal kept the original data. On Apple Silicon and both Ubuntu architectures, updating RC1 and rolling back preserved both database hashes. The previous version had no Windows or Intel Mac kit. |
| Browser checks | PASS | Five targets passed 60 static demo checks, 45 installed investigations and 45 receiver setup checks before grant issuance. Median launch to saved test across the 45 investigations was 1,069 ms, range 470–10,507 ms, excluding installation and browser launch. The public demo passed all 12 HTTPS exercises and 12 separate local checks after the 320 px Russian layout fix. |
| Authenticated device enrollment | PASS | Both Ubuntu architectures ran the released server, a TLS receiver, two isolated Linux devices and two analyst sessions in one Chromium instance. The [agent](endpoint-install.md) was built separately from the release source. The Windows x64 kit also accepted two agent markers, reopened their original contents and refused further delivery after revocation. |
| `make team-load-network` and `make team-load-soak` | PASS | Both scored 13/13 on the same driver with unchanged limits. 65,000 and 390,000 confirmed rows, 195,000 and 1,170,000 SSE frames, 60 matching subscriptions per run. Zero missing or duplicate frames. Peak dispatch was 89.314 and 1,761.481 ms against 5,000 ms. See [timings and restart checks](team-load.md). |
| `make release-check` | FAIL | Valid register, 0/25 credited. All 15 core and eight selected scope gates remain open. G23 and G25 are outside the claims. |
| Production distribution | BLOCKED | Formal evidence, independent acceptance, publisher signatures and owner review are outstanding. |
| External services and physical endpoints | NOT_RUN | No live AI cloud provider was tested. Cloud protocols used local fixtures. No workstation process sampling, field enrollment or independent-site failover was attempted. |

### First connection and recovery

On each Linux architecture the first device used a selected process scope. The second reported health in Minimal. After the initial snapshot, a new four-second `sleep` in the first guest reached both analysts in 1,322 ms on x64 and 581 ms on ARM64. Both analysts compared the original record. On each architecture the first device drained five queued rows. Replaying those five rows produced no new entries. The queue was empty immediately after replay. Paired recovery matched 186 of 186 and 182 of 182 records respectively. Revoking both devices blocked new delivery and kept earlier evidence. Each intentionally rejected verification stayed pending on that device. The installer removed both pairs while preserving separate device state. A repeat with the same release on x64 and ARM64 reached both analysts in 981 and 507 ms and matched 185 and 183 rows through restore. All six queued rows on each first device drained. Each replay recognized six repeated rows. These observations cover this [private lab](../.github/workflows/fleet-release.yml) only.

Use [the platform record](PLATFORMS.md) for the later test revisions. After packaging, changes covered the public demo, installation pins, documentation, tests and CI. The application, agent and collector implementations did not change. Before wider server use, test the intended route, certificates and restore on authorized disposable hosts. Keep the console local and verify the [open release gates](release-gates.json) independently.

## RC1 history · 2026-12-22

[Online demo](https://imranqsl212.github.io/BlueTeam-SOC/) · [Install and verify Lite](lite-preview.md) · [Eight contributor tasks](contribute/README.md)

The pre-release archives use the public source revision `93bb2100a26272d4661467eac5f66e2aad4fefb7`. All three archives passed SHA-256, attribution and member checks. Apple Silicon and Debian 12.15 ARM64 and x64 each passed synthetic startup, stop, restart and installation into a disposable home. The x64 runtime used translation. An initial Linux ARM64 build failed startup and was excluded. Its replacement passed two package checks. No collector ran. The detached signature covers the checksum list. Native publisher signing and notarization remain open.

The public source passed `make verify` on Apple Silicon with 35 Go packages containing tests, 139 client tests, 11 fixture and setup checks, 45 release tests and the Chromium journey. Optional EVTX, YARA, PostgreSQL, three paired recovery tests and live model checks were skipped in this run. The official register remains valid with 0/25 credited and `make release-check` returns nonzero. The Lite preview does not establish formal readiness.

The earlier static demo passed desktop and narrow viewport checks offline and on loopback. Its public GitHub Pages HTML matched byte-for-byte and passed the same workflow at widths of 1366, 390 and 320 pixels. The browser test checks every original event, rule outcomes, regression, restoration, reset and absence of application network calls after loading the page. The 20.8-second README animation uses the original synthetic recording. The community suite passed 14 tests covering installation, negative paths and the eight task descriptions. GitHub returned six `good first issue` and two `help wanted` tasks with the expected text. The RC2 record above includes the subsequent native Linux x64 checks.

## Private source rehearsal · 2026-12-21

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
- The previous ten-minute [Team trial](team-load.md) passed. The longer run missed its dispatch deadline after about 35 minutes with 227,470 confirmed IDs present in both stores. It is outside the acceptance record for this preview. No timed load was launched for the source rehearsal.

### Next checks

Review the exact root commit and the separately generated archive and SBOM. The [release checklist](release.md) keeps post-build evidence outside the files it identifies. Confirm a monitored private reporting route and owner approval before making the source available. Repeat the Fleet late-arrival check on any proposed fix, preserving case decisions and history.
