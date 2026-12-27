# Blue SOC verification record

## Stability checks · 2026-12-27

The source candidate continues the public RC3 tree. Use [the release checklist](release.md) for the frozen archive and its separate evidence register. The checked-in register is a template. All 25 criteria are required, including the shared PostgreSQL comparison and the dated weekly text directory. RC2 installer pins are unchanged.

- `go test -run '^$' -bench '^BenchmarkLivePoll$' -count=3 -benchtime=200ms -benchmem ./internal/app` measured a median 34,096 allocated bytes per idle SQLite poll before the change and 1,355 afterwards on Apple M1, 8 GiB, Go 1.26.4. The one-row medians were 45,793 and 15,016 bytes. These are allocations per operation, not resident memory. Live replay, scoped authorization and late Fleet replacements retain their existing semantics.
- The preliminary [100-user trial](team-hundred.md) on a development build checked 10,000 ordered frames, 20 committed decisions, 10 expected revision conflicts, cross-node visibility and a restart. Repeat against a clean build. The [AI matrix](AI_MATRIX.md) distinguishes a dated public directory from inference tests.
- The targeted live poll, tied timestamp, directory and release criteria tests passed. Native jobs, the longer workload and independent installation must be reviewed against one candidate before a distribution decision. The review record belongs outside the archive it identifies.

## Public source preview · 2026-12-27

[RC3](RELEASE_NOTES.md) packages the application sources from the local candidate below. The local revision IDs in the development record identify private test snapshots. Use the public tag `v0.2.0-rc.3` to reproduce the source tree. The earlier RC2 installer pins and the separate browser demo are unchanged. Formal release gates remain open.

## Local daily-use candidate · 2026-12-27

The [local folder](local-trial.md) is an unsigned continuation of the merged tree below. The earlier private RC3 build used `d949bb8df3cf30cd14f010e496b68d43ac3a3328`. The four subsequent commits through `75a11e6f08522655d7d553a1a3f3d4882b8c574a` changed tests and documentation. The local tree also includes the Inbox branch through `91271d6`. Public RC2 remains unchanged.

### Packaged revision `554ca0e`

The unsigned [trial folder](local-trial.md) and its [one-site kit](one-site-folder.md) use `554ca0e5c315e4847e9e68e52eea83d19ecc6a0b`. The report in this checkout follows packaging. The `SOURCE_REVISION` and verification reports inside the folder identify the tested programs. The digest of the folder's `SHA256SUMS` is `82d0d1e1e33121cefea9ea8a3bcd889795daa63cea6e32a5a609338085963b05`. Check that first and verify all 59 entries. The 60-file archive `daily-554ca0e5c315.tar.gz` has SHA-256 `98d79b789b21f91ca5cb12b3615ed5770b360b5f8e77e2252555ff5baece0cc3`. System tar and shasum confirmed the unpacked files. The distribution, reports, private observations and live data stay outside Git.

| Area | Local result and limits |
| --- | --- |
| Preliminary installation | In an offline Ubuntu 24.04.5 x64 VM under QEMU, a regular account installed from 12 selected files and the trial index with 49 entries. User systemd and lingering were already available. The first eight paired requests arrived at 64.987 s, the panel test at 80.688 s and the incident receipt at 106.082 s. Six scripted operator reviews included 43.365 s of assistant decisions. The trial excluded provisioning, transport, preparing the exports and arranging secure access. These are development timings. |
| Full archive | After extraction the guest received 12 matching files and the new 59-entry index. In two runs on two emulated CPUs the guest confirmed the test and the incident, 17 paired requests, one new match and both services paused. Both runs failed on the final response to the test controller (frames 83 and 82). The host allowed 20 s for the combined checks and pause. The repeat timed out at 20.010 s. In both runs the guest recorded a send timeout after completing its checks. The two incident receipts were recorded at 82.700 s and 64.501 s respectively. The guest used UTC for receipts and monotonic time for reader observations. The cause of the slow final step is unconfirmed. |
| One-site repeat | A fresh one-vCPU guest with 1 GiB RAM used the same 13 files. The first eight paired requests were read at 38.115 s. Inbox recorded the panel test at 46.861 s and the incident at 54.849 s. The incident ID matched at 57.907 s. The next pair was read at 68.094 s. The 4xx draft missed all three expected rows. The 5xx draft passed and its first new match followed position 32. All six assistant reviews together took 24.001 s on the host. The final combined check took 11.036 s of the same 20 s host budget, including 6.996 s in the guest pause command. All steps passed in this configuration. This does not establish why the two-vCPU attempts ran longer. |
| Recovery | Another VM rebooted on `e8341b8` and then upgraded to `554ca0e`. A pending ID survived the upgrade. A restored pair preserved 22 rows. Two new requests added four rows, a duplicate added none and the filter recorded one new match. All seven receipts agreed. Removal kept 12 data files byte for byte. A separate VM rebooted on `554ca0e` with a pending ID. Both units resumed and that ID was accepted. For the cold rollback, restoring an earlier backup and replaying two exported HTTP rows reproduced all four IDs and hashes. The earlier program never opened the newer store. The final revision separately ran for 45 minutes with 412 unique rows and 396 repeats. The five-hour exercise was on `2c928d3`. |
| Rules | In [the saved case](rule-impact.md), A matched e03, e04 and e06, B kept e06 and C missed it on `ParentImage`. The editor and [offline command](rules-ci.md) rejected the regression. Restoring B passed. Three v2 examples repeated A → B → A → B → C → B with exit codes 1, 0, 1, 0, 1, 0. A compatibility export was necessary to return the two supported examples to RC3. |
| Performance | On an 8 GiB Apple M1, the [comparison profiles](rules-performance.md) gave median request times of 79.655 ms for one 10,000-event Lite workspace and 1,301.100 ms for one 100,000-event Services workspace. Median peak RSS for the analysis process was 30.562 and 56.203 MiB. All 300 concurrent writes overlapped the analysis. Median write p95 rose from 4.365 to 6.232 ms. For one 220 KiB field, 24 measurements per reader gave medians of 274.388 and 153.0465 ms. The measurement guide in the packaged source lists an obsolete deadline. The handler allows 40 seconds. |
| Final Mac trial | English from the folder and Russian from the extracted archive passed B → C → B in Chromium and the CLI with codes 0, 1 and 0. Each reopened the same database and test after stopping. Native ARM64 and translated Intel each completed three launches in a path with Cyrillic letters and spaces. Both rejected damaged inputs with code 2. The 14 JSON results per architecture matched byte for byte, including a second service, an overbroad edit, a missing source and partial history alongside a regression. The offline guides passed ten browser runs across both languages and five widths. |
| Protection lab | A01–A12 passed in 659.699 s. The 600-second lease expired with the panel stopped and executor restarted. Observation was confirmed 345 ms after expiry. A13 passed all five checks on Linux ARM64 and translated x64. The latter timed out during its third check under load and took 131.57 s on repeat within the original 140 s limit. The x64 VPS tests also needed a second run within their unchanged limit. Separate Fleet file, consent and recovery, ten two-site decision cycles and three withdrawal scenarios passed. The one-site installer grants no traffic control. |
| macOS ARM64 | `make verify-team` passed, including `make verify`, `make test`, `make verify-profiles`, 293 client tests, 85 service console scenarios, nine Team operations tests and 13 final Team scenarios. A separate opt-in rerun covered all 26 input and protection tests. All 78 top-level and 28 nested initial skips in the 50-package Go race run had direct race passes in follow-up runs. The private model and four-role browser exercise passed. Rust passed 47 library and two CLI tests, formatting and Clippy. |
| Linux ARM64 | The Ubuntu runner built Inbox before Team Services. `make verify`, five race packages and all eight Team checks passed. The four-role exercise and paired PostgreSQL v1 to v2 migration passed on disposable stores. Model and opt-in child measurement checks were omitted on Linux. |
| Team Fleet | The separate local windows of 1, 10 and 60 minutes each passed 13/13 checks at 100 ordinary events/s plus health signals. Acknowledged rows were 6,500, 65,000 and 390,000. Batch receipt p95 was 7.298, 9.813 and 12.036 ms respectively. The same 20-workspace workload used 60 SSE subscriptions and 500 simulated devices. PostgreSQL remained running when the application restarted. The official Team profile remains `NOT_RUN`. |
| Packaging | Two clean local checkouts produced identical bytes across 47 distribution files, the source archive and SPDX file. The clean source test, SPDX checks and content checks passed. The first source build timed out under load and a second attempt lacked its scratch cache directory. The third passed under the same limits. `make release-audit` returned 2 at the required release decision. |

### Earlier integration checks

The following are **development measurements**. Each row names its input. Use the full `SOURCE_REVISION`, accompanying verification report and independently checked `SHA256SUMS` for the exact folder you receive. All trials used private synthetic data and disposable accounts or stores. No external recipient, customer network or host collector on the Mac was used.

| Revision | Check and result |
| --- | --- |
| `1a522f4` | The Ubuntu ARM64 runner passed `make verify`, including both browser cancellations, and the five scoped race packages. Three subsequent Team Services tests stopped during startup. Unlike `ops/team/check.sh` the standalone runner had not built `bin/blue-inbox`. The follow-up adds the same `make team-services-tools` step to that runner. On macOS ARM64, A01–A12 passed in 651.266 s. A08 confirmed observation 332 ms after expiry. On the same Mac the Intel x64 installer, browser, retention, RC2 restore and rollback passed under Rosetta. Native Intel testing remains outstanding. The operator exercise used a translated shell and an unmodified x64 Lite program. |
| `70d95b8` | A01–A12 passed in 650.988 s. The 600 s expiry was confirmed 373 ms after the deadline. The Linux ARM64 offline suite passed the documentation check and the English comparison. The Russian comparison received 429 on the first check after cancellation. The test could forward its paused request after cancellation, competing for the single analysis slot. The follow-up test waits for the browser to abort that exact POST, verifies that the report index did not change and discards the paused route. Four paired English and Russian repeats passed against the packaged Mac program. The slot limit and timeouts are unchanged. |
| `7da2c06` | A01–A12 passed in 650.755 s with Chromium 149. A12 returned to the same 423 px position over 12 records. The independent 600 s timer was unchanged when the panel stopped and the executor restarted. A08 confirmed observation 330 ms after expiry. On the Linux ARM64 runner the rules tests passed, then the documentation checker mistook 18 occurrences in longer names such as `workflows` for the guest root. A follow-up test checks exact paths, nested files and longer component names separately. |
| `f9a9ffc` to `ff0b6eb` | A12 failed when returning from an investigation. The incident button regained focus but recentering it moved a paused log from 423 to 127 px on four visits. Four visits with the fix kept both the 423 px offset and focus. The test now waits for focus before checking the original two-pixel tolerance. The Linux ARM64 build runner also stopped at the rules packaging tests because the snapshot has no Git history and the image lacked Git. The runner now installs Git for offline test fixtures. See the accompanying verification report for repeats on the packaged revision. |
| `7568497` | `make test`, TypeScript checks and `go vet ./...` passed. The Mac ran 50 Go packages with tests, 293 client checks, 15 local fixture and setup checks, 20 community checks and 25 of 26 protection and input checks. Optional host process sampling was skipped. A separate loopback-enabled run passed 22 top-level Go impact checks, including cancellation. |
| `7568497` | [Rule impact](rule-impact.md) kept e06 and removed e03 and e04. A parent-process edit missed e06 and blocked confirmation. Two different HTTP registrations using the same reader distinguished missing evidence from zero matches. An old coverage stamp or an absent stamp now requires a new check. A two-version handler test accepted the original decision on its old policy and returned 409 on the new policy. The saved report and index remained byte-identical until rechecking. |
| `7568497` | Two Team roles completed decline, resubmission, ID lookup and approval in English and Russian at 390 and 1440 pixels. A separate UI fixture changed only the two read responses for a pending review. It showed the historic verdict, original evidence and a new-check warning without a decision control. |
| `6551fe4` | On macOS ARM64, three runs from a 59-file folder used a disposable home and a path with spaces and Cyrillic text. Stops returned 0, 130 on Ctrl+C and 0. A note, one frozen test and two stored reports survived. The deliberate regression returned 1. Damaged examples and a damaged Lite kit each returned 2. |
| `6551fe4` | On a prepared Ubuntu 24.04.5 x64 guest under QEMU with user systemd, [one website](one-site.md) started only after review. The first eight paired requests were observed at 34.787 s. Blue Inbox recorded a channel test at 49.619 s and an incident at 63.560 s. The matching full IDs were verified at 49.959 s and 66.568 s. The clock includes installation, scripted operations and the operator decisions to each point. It excludes VM provisioning, arranging exports and access, and reading by a person. |
| `e8341b8` to `4afc757` | Two Ubuntu boots, queue recovery, pause and catch-up, stopped backup, isolated restore and a change of binaries preserved 22 rows. Explicit approval was required again. Four new rows and one additional filter match arrived. Removal kept 12 data files byte-identical. A separate cold rollback trial at `cedc9c1` restored the old backup and replayed two HTTP records, preserving four IDs and hashes. Replay cannot recover later notes or receipts. |
| `cedc9c1` | Three [measurement pairs](rules-performance.md) on an 8 GiB Apple M1 with two Go processors gave medians of 79.147 ms at 10,000 Lite events and 1,138.975 ms at 100,000 Services events. Median process peak RSS was 30.359 and 50.047 MiB respectively. All 300 live writes in the second workspace overlapped an analysis. Median per-run write p95 rose from 3.722 to 4.757 ms. These single-host figures cover rule comparison and a separate ingestion path. |
| `0944c78` | `make verify-team` passed, including `make verify`, `make verify-profiles`, scoped race tests, nine operations checks and 13 Team exercises. The local selector verified 24/24 choices, 48/48 citations and 6/6 gap abstentions. The personal, compatibility, Kiln and Observatory live-model opt-ins were skipped by this command. |
| `8cb6c13` | In the [isolated lab](protection-lab.md) an initial browser attempt timed out opening a page. The pinned Chromium repeat of A01–A12 passed in 649.381 s. An order and a second service returned 200. Manual rollback succeeded. With the panel stopped and executor restarted, the separate 600 s lease expired and observation was verified 346 ms later. The customer installer has no traffic control switch. |

The **earlier delivery incidents** are separate. During the first RC3 translated x64 trial the local alert was absent from the observed list at the 18 s deadline. No queue snapshot survived. The cause remains unknown. All nine later observed trials delivered. One ARM64 EN run **failed** its browser step while opening a second page after all three messages arrived. The new [delivery trace](service-inbox.md) separates the channel receipt from browser observation. Neither proves that a person read the alert.

**Next checks.** The [release register](release-gates.json) is valid and records 0/25 passed. The current scope requires 23 decisions including independent installation of the exact candidate. Verify platform lifecycles on native Linux x64, Intel macOS and Windows x64. Review isolation, rule round trips, input provenance, static runtime attribution and recovery with independent operators. Validate production routing separately with the owner. No release was published.

## Lite, Fleet and Services integration · 2026-12-26

The local merge `208adba` joins the working snapshot `4ddbfdc` based on `ec3ffb6` with Inbox `91271d6`. It retains the original 36 Make targets and all 59 targets from Inbox. The earlier Lite implementation is also present in the Inbox lineage at `ea65877`. The comparison covered the working files, including the 92 new project files. Earlier development results remain in the snapshot and [Team measurements](team-load.md#bounded-grant-reads-and-pinned-pages). This combined history contains private development material. Keep it local and review the separate source export before any distribution.

**Compatibility.** Two local upgrades used fresh restores of synthetic Lite backups. The first started with the working Lite build. The second used a separate build of `ec3ffb6`. The case, owner, note, saved search, original event, eight-event replay and frozen test survived both. Rule A matched e03, e04 and e06. Rule B and the reopened regression matched only e06. The v2 bundle remained byte-identical. The older unambiguous v1 example opened and exported as v2 with the same payload and event digest. A separate Services workspace accepted three application rows, then reported three duplicates after restart. The source databases and backups were unchanged. Repeat the same-build backup, coexistence and restart regression with `make web` and `go test -count=1 -run '^TestLiteCaseSurvivesServiceImport$' .`.

**Verification on macOS ARM64.** All data was synthetic. The lead and three reviewers compared the backend, browser and distribution paths.

- `make test` and `make verify` passed with 48 Go packages containing tests, 274 client tests, 15 fixture and setup checks, 20 community checks and 24 of 25 protection and input checks. The optional host sampling test was skipped. The first restricted run could not bind local test sockets. The loopback-enabled repeat passed.
- Verification included 48 Node release checks, 55 Python packaging checks, four EVTX and five YARA checks, the extracted Lite smoke test, the Chromium investigation, offline EN/RU demo, 85 synthetic Services UI checks and both CLI input exercises. The project-local Rust toolchain passed formatting, Clippy, 47 library tests and two CLI boundary tests.
- The ordinary verification skipped PostgreSQL, three paired recovery tests and local inference. A separate `make verify-team` with a temporary cluster and the private model included `make verify-profiles`, scoped race checks, nine operations tests and 12 Team browser and service tests. The [four-role browser exercise](team.md#repeat-the-checks) and `make verify-team-services-model` also passed. The held-out local evaluation scored 24/24 choices and 48/48 citations. Personal workspace, compatibility, Kiln and Observatory model opt-ins were skipped.

**Scope.** No existing analyst store was upgraded. No external provider, host collector, production gateway, native x64 lifecycle or timed Team load profile ran for this integration. The earlier timings below belong to other builds. `make release-check` returned nonzero with a valid register and 0/25 approvals. No publication. Next, repeat the native installation, upgrade, new write and rollback checks on disposable Linux x64, Intel macOS and Windows x64 hosts using one reviewed archive revision.

## Private RC3 post-build verification · 2026-12-23

These observations apply to the **local preview only** at `d949bb8df3cf30cd14f010e496b68d43ac3a3328`. The public RC2 and the checked-in release register are unchanged. The shipped tree is frozen. Subsequent tests and documentation live on separate local branches. All inputs were synthetic. The Mac ran no host collector.

| Exercise | Observed result and boundary |
| --- | --- |
| Standard suites | `make test`, `make verify`, `make release-test` and `make verify-team` passed. The Team run took 383 seconds on Apple Silicon with 8 GiB and included PostgreSQL 14, SQLite, `make verify-profiles` and four browser roles. The 908 top-level Go race passes exclude 23 opt-ins exercised separately. Rust passed 47 library and two CLI checks. |
| Optional paths | Four EVTX and five YARA checks passed. One isolated evaluation copy of `qwen2.5-coder:1.5b` passed 24 held-out choices with 48 valid citations and six abstentions on missing evidence. No external inference or general accuracy claim. |
| A01–A12 | `make verify-protection-full` passed in 654.257 s. The local Nginx returned 429 and REJECTED for a repeated sign-in. A separate order and a second service returned 200. Manual rollback worked. A different 600-second lease expired while the panel was stopped and the executor restarted. Recovery was verified 331 ms after the deadline. This fixed profile only runs in the [private lab](protection-lab.md). |
| A13 and Linux kits | The five original device checks passed on each CPU in Debian 12, one with a SQLite receiver and four with callbacks. The wider suite passed 19/19 on ARM64 and failed two of 19 on translated x64. Rosetta created empty directories before two offline CLI checks. A separate test correction at `1307407377bb42c3bbbd8cd2e429f6c01b920e0d` passed 11/11 per CPU against unchanged packages. Preserve the original failures. No service-manager reboot or physical x64 proof. |
| Installed Lite and VPS | Native macOS ARM64 and containerized Linux ARM64 passed. Linux x64 ran under translation. Intel Mac and Windows x64 kits were built only. The [VPS path](one-site.md) and a separate restore each passed four browser trials. An RC2 Lite rollback on a copy preserved the original application and state. |
| Local delivery | Four of five initial closed-browser checks passed. One translated x64 RU check saw no alert within 18 s of recipient readiness. The repeat passed. Queue state at the original deadline is unknown. In nine separate observed trials the receiver showed the alert and recovery. Eight also completed the UI check. One ARM64 EN run timed out creating a second Chromium page after all three messages had arrived. See [local delivery](service-inbox.md) and [retry behavior](service-notify.md). |
| [Mixed traffic](service-mixed.md) | Thirty groups with 7,410 rows yielded 7,320 accepted and 90 duplicates. Paired observations counted as 3,600 requests. From file sync, p95 to the UI was 881.682 ms, to an API case 870.247 ms and to a local receipt 1,185.546 ms. No production latency estimate. |
| [Team network and soak](team-load.md) | On the same driver, `make team-load-network` and `make team-load-soak` passed all 13 checks each. Respectively 65,000 and 390,000 records, 195,000 and 1,170,000 ordered SSE frames, 60 subscriptions, 20 workspaces reconciled across PostgreSQL and SQLite after application restart. Peak dispatch delays were 354.714 and 1,151.831 ms against five seconds. The hour was predominantly connection checks. Earlier unmeasured waits cannot be assigned to a specific subsystem by replay. |
| Release status | `make release-check` refused promotion with zero approvals in the committed register. No publication, owner signature, vendor connection or unattended deployment. |

[Installed input check](connector.md#check-an-unpacked-lite-binary-on-practice-files) at `8f3f0f6b416dc13e0cddfcc678746c72e9270616` used the packaged Lite and the private lab executable on macOS ARM64. Both retained 12 records in seven file profiles and 24 service observations across six sources. Each replay matched the HTTP API and SQLite, including all 24 duplicate results. A wrong digest and an invalid digest each stopped before launch.

Next, reproduce the missed local alert with queue counters on a native target. Test a separate alert channel, systemd boot and recovery on disposable machines, then finish the role and adapter coverage review and owner approval before expanding scope. A real site would need an independent, explicitly approved gateway integration. Keep any trial in observation mode with a separate health monitor.

## Private RC3 service checks · 2026-12-22

These local checks exercise the [service console](service-console.md), [one-site installation](one-site.md) and [on-call workflow](team-services.md). Public RC2 downloads retain the earlier investigation features. Nothing from the private candidate was published. One lead and three contributors worked in parallel. All observations used synthetic data. Use the local package manifest and accompanying results to identify the exact build under review.

### Integration rehearsal

The following results refer to the clean checkout `c35c82a8b8f03263622902ae14a137f40d96c791` on macOS 15.1.1 ARM64. The machine had 8 GiB of memory. PostgreSQL 14 and SQLite were disposable. The panel, Nginx 1.31.11 and the receipt service listened locally. The process sampler ran only in an isolated Debian guest.

| Check | Result | What was observed |
| --- | --- | --- |
| `make verify-team` | PASS | The complete command returned zero in 372 s, including `make verify`, `make test`, `make release-test` and `make verify-profiles`. Chromium completed 63 service journeys. All 11 final Team exercises passed, including an independent snapshot checkpoint, an API incident, a retained decision import, role revocation and a shift handoff. |
| Optional checks | PASS | Four EVTX and five YARA checks passed. Local Ollama 0.35.0 with `qwen2.5-coder:1.5b` produced 8/8 selections and 24/24 verified choices with 48/48 valid citations. The four optional model tests skipped by the default profile also passed in a separate run, including 8 and 36 case sets. External inference was disabled. |
| `make verify-protection` | PASS | A01–A12 completed in 89.70 s. One ordinary order and the second site both returned HTTP 200. The limited sign-in returned 429. A manual rollback and a separate 35-second expiry restored observation. The executor restarted while the panel was offline and verified recovery 395 ms after the deadline. |
| `make team-load-probe` | PASS | 13/13 checks on 6,000 service-test events and 500 health records. Every one of 60 subscriptions matched its ordered quota, 19,500 frames in total. Reopening all 20 projections and replaying the first batch in each produced only duplicates. This is a one-minute run, distinct from the public RC2 hour below. |
| Mac process sampling, live SaaS, physical endpoints and boot recovery | NOT RUN | No personal host collection or live provider accounts. Linux process and installer coverage is listed [by architecture](PLATFORMS.md). |

The short protection exercise uses a shorter lease than `make verify-protection-full`. Never promote it to a ten-minute expiry result. File capacity, search cost and the separate diagnostic timeout are recorded in the [storage check](service-capacity.md). The [mixed workload](service-mixed.md) counts requests separately from observations and timed Team connection tests.

### Offline rehearsal

Five unsigned [Lite kits](private-install.md) came from clean checkout `2c521b1f7d9e4294b290af415e59d5fc8c90fe86`. On macOS ARM64 the offline installer reached a saved test in 825 ms. Chromium opened two file receipts, followed the exact request IDs on both a dated and a current order, and found both pairs after restart. An independent restore preserved those observations. The upgrade and rollback check compared the original RC2 application, data and backup by SHA-256.

Each isolated Debian guest completed 14 installation and recovery checks. ARM64 took 2.992 s and reached 124,395,520 bytes of guest memory. Translated x64 took 5.637 s and reached 218,103,808 bytes. The check opened RC2 event detail on a separate restored copy because that view appends an audit record. The original stayed byte-identical. Microsoft Windows x64 and macOS Intel are **BUILD ONLY** for this checkout.

### Registration and recovery

At `1475003d43bd65bf7e21b11a3e5ccf16c42eee81` a new local clone ran
`make demo PORT=0`, `make stop` and `make protection-lab` both with and
without `TEAM=1`. Each lab stopped through `make protection-lab-stop`.
Lite opened the original eight-event case with three alerts. Both labs
started with seven configured readers across two sites and no registered
service. `make verify` passed in 200 seconds, including the release tests,
80 synthetic service scenarios and the separate Docker, CloudTrail,
Cloudflare and paired-order CLI checks. PostgreSQL and model profiles
were outside that run. Three database backup exercises and the opt-in
child process measurement were skipped in that configuration.

A separate clean run at that revision completed A01–A12 in 85.339 seconds.
The browser observed one registration POST for the shop and all three
readers. The 35-second expiry was verified 340 ms after its deadline.
The two Lite order pairs still matched after restart. In
`make verify-protection-readiness`, four explicit local checks produced
200, 503, 503 and 200 over 97.288 seconds including setup and cleanup.
The second failure opened one incident. The subsequent recovery left the
human disposition open. Both receipts arrived, service traffic remained
zero and all three control requests to the peer returned 200.

### Notification display timing

Two ten-action Team trials used the same local receiver and browser
observer. Each channel test required one explicit POST. The observer
counted two status reads per action on both revisions. The table measures
the time from the browser click to visible acceptance, including the wait
for a status refresh. These are small-sample observations of the interface.
The receipt service accepted the messages earlier.

| Revision | Median | p95 | Median gap from first read completion to next read |
| --- | ---: | ---: | ---: |
| `c35c82a` | 3,049.2 ms | 3,060.5 ms | 3,007.7 ms |
| `72d1b10` | 337.8 ms | 362.3 ms | 304.0 ms |

The browser follows the submitted delivery ID with bounded reads. An
ambiguous outcome still needs a review of the receipt history before a
new action. Duplicate sends remain outside the status refresh path.

A separate manual retry followed twelve HTTP 507 responses on each build.
Those automatic attempts spanned 364.726 s and 364.727 s respectively.
After the administrator restored the route, the button issued one POST
and the page needed two reads on each build. Click to displayed acceptance
fell from 3,045.9 ms to 328.4 ms in this single comparison. The independent
observer first saw acceptance at the sender after 170.7 ms and 293.5 ms
respectively. The shorter display wait says nothing about delivery speed.
Both receivers accepted the original ID on attempt 13 and a separate
recovery on its first attempt. Only the original alert received a human
acknowledgement. The evidence survived a restart.

### Fleet file review

The source at `64106bbff94fa0c90baa02c2a02de721fd513e63` passed the
A01–A12 rehearsal in 84.211 seconds. The panel was stopped and the
executor restarted during the 35 s lease. The first successful check
of restored observation mode finished 336 ms after the original deadline.

On the same clean revision, `make verify-protection-file` opened three
fresh browser sessions on the local Lite console. It confirmed the reader
label, opened a changed file from a 390 px event view, then found the same
case after a later matching receipt. This uses an enrolled mTLS identity
and synthetic observations. It starts no agent. The [comparison guide](service-integrity.md)
explains how to select a single existing Custom observation. A separate
seven-package race run passed 172 checks on disposable PostgreSQL and
SQLite with the loopback Node recipient enabled. It included the two
workspace grants, restart, revocation, delayed samples, clock outliers
and recovery without closing the human investigation.

On this clean checkout, `make verify-team` finished in 355 seconds.
It ran `make verify`, `make test`, `make release-test` and the live
`make verify-profiles` suite using only a private copy of the approved
`qwen2.5-coder:1.5b` model. The console passed 85 synthetic scenarios,
and the separate Team journeys passed 11 of 11. The model returned
8 of 8 and 24 of 24 correct answers with 48 matching citations and
6 of 6 abstentions on missing evidence. Four extended inference tests
require separate opt-ins. A separate child-process check passed all
five measurements including the opt-in sampler.

For compatibility, `make verify-team-installer` paired the `64106bb`
server with the earlier `c35c82a` agent kit in two network-isolated Linux
ARM64 containers. Both browser sessions received all 119 events in
the 30-second observation. The six queued records drained and six
retries were recognized. Before and after restoring the stopped stores,
all 187 rows matched. Both device grants were revoked and installations
removed. The separate `make verify-fleet-recovery` test used a synthetic
Go peer with real TLS. It refused the earlier of two grants, recovered
after two dropped status requests and rechecked the registry when
an audit entry could not be written.

The source-only `make verify-team-fleet` test rebuilt both Linux
devices from this checkout and matched 105 rows across recovery.
`make verify-protection-decisions` passed ten independent operations
and 21 gateway versions using the same panel, executor and Nginx
digests as the short exam. Of 181 Shop observations, 30 were limited.
All 92 Second requests passed. Elapsed time from confirmation to
the last of five HTTP checks was 341.057 / 392.575 / 392.575 ms
for application and 359.822 / 403.838 / 403.838 ms for rollback
(p50 / p95 / p99, n = 10). Both upper quantiles are sample maxima.
Three additional `node tests/protection/withdraw.mjs` checks confirmed
rollback by the remaining approver or expiry with the panel stopped
when that approver lost access.

The additional [one-file guest exercise](service-input-build.md#optional-file-comparison-through-services)
in `8ca03bd` ran separately from A13. The ARM64 rehearsal used
the `c35c82a` node kit, `64106bb` application code and the staged
test in `8ca03bd`. The installed agent and collector observed a private
synthetic marker. The service refused missing and incorrect consent,
then recorded `match`, `different` and `match`. A single recovered
case kept the original evidence and an open analyst disposition.
The guest test took 3.60 s. The expanded package checks passed 55 Python
and 48 Node tests. The source hygiene check scanned 1,253 files with
no reported issues.

These are pre-build results. Look in the private handoff for the source
manifest, per-platform results, installation and restore checks, full
exam, resource measurements and timed Team reports. Check the revision
and verdict in each result before using a kit. A rehearsal does not
complete a formal release gate.

### Boundaries and next checks

Use a restored copy when moving an existing installation. Preserve the old program, database, independent checkpoint and matching backup until the restored copy passes. The [private kits](private-install.md) have no publisher signature. A new file reader needs explicit registration. The [gateway](service-gateway.md) can act only on a prepared route inside the private exercise. Owner installations retain observation and approved local delivery. A public domain does not establish application readiness.

Check the [platform record](PLATFORMS.md) and [remaining limits](KNOWN_LIMITATIONS.md) before a pilot. Independent hosts, systemd user-service startup after reboot, publisher signing, acceptance with a separate organization and formal gate evidence remain outstanding. No lab score overrides the formal register.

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
