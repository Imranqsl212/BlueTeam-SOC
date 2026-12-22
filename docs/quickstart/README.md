# Blue SOC Lite quickstart

[Explore one synthetic case in your browser](https://imranqsl212.github.io/BlueTeam-SOC/) or [install Lite without a compiler](../lite-preview.md). The source instructions below use a different data directory.

Start with the [source setup](../../README.md#run-the-demo) or [watch the walkthrough](../screenshots/case.mp4). Save one required match and two exclusions as a test, then see what happens when a rule edit misses that match.

Lite listens on IPv4 loopback. Use a private, writable folder on a trusted computer. Any local process that can reach the default service can access its workspaces. Keep the console port private. Protect `.data/lite.db`, which holds original records, normalized events, decisions and tests.

## Prepare dependencies

Use macOS or Linux with Make, a C compiler, Go with CGO enabled, Node.js 22.18+, npm and a browser. The [Go module](../../go.mod) declares Go 1.24.0. The [Linux ARM64 exercise](../linux.md) used Go 1.26.4 and Node.js 24.16.0. See [tested platforms](../PLATFORMS.md) for the scope of each check.

From a new checkout or unpacked source archive, run the following commands at its root. Stay in that directory for the rest of the guide.

```sh
make bootstrap
make doctor
make demo PORT=0
```

`make bootstrap` downloads modules from the Go proxy and packages from npm. It replaces any existing `node_modules`. `make doctor` checks the toolchain and reports available resources. The demo builds the embedded web client and the `bluesoc` command, then starts Lite. It works offline after installation. Docker, PostgreSQL and a model are optional for other workflows.

<details>
<summary>Install offline with an existing dependency cache</summary>

If the matching Go modules and npm packages for this platform are already in your local caches, use this sequence in a fresh checkout. Point npm at the cache populated during setup. By default, `make bootstrap` uses the checkout’s `.work/npm` folder. Direct `npm ci` uses your npm configuration.

```sh
npm ci --offline --no-audit --no-fund
make doctor
make demo PORT=0
```

If a locked dependency is missing, return to the online setup. Never copy another operator’s database or credentials into your checkout.

</details>

## Open the case

Open the exact `127.0.0.1` URL on the **Blue SOC Lite** line and leave the terminal running. The OS picks a free port on each start. If prompted, select **Try the sample**. In `demo-third-export`, **Cases** opens one incident with eight synthetic events and three alerts.

1. Open **e06 → Raw**. `LedgerExport.exe` ran under `SheetViewer.exe`. Compare **e03**, whose parent was `Scheduler.exe`.
2. Select **Process tree** and **Findings**. Events `e05` and `e06` link the viewer to the export. That export also appears in a file creation and a DNS query. These records alone cannot establish a completed connection or file transfer.
3. In **Timeline**, enter `09:00:35` in the UTC replay clock and press **Enter**. Expect five events and two alerts. At `09:00:42` expect six and three. Select **End** to restore the full case.
4. Choose **Compare rules**. Select `e03` and `e06` in turn. The added `ParentImage` condition in [rule B](../../testdata/third-export/rule-b.yml) excludes `e03` and `e04` and keeps `e06`. The three original alerts remain intact.
5. Select **Save regression**. Keep `e06` required and `e03` and `e04` excluded. Click **Confirm & save** and dismiss the export preview with **Esc**. You can reopen it later.
6. Select **Tests → Run test**. Expect **Passed · e06**. Under **Try a revision**, change `SheetViewer.exe` to `DifferentParent.exe`. Choose **Test draft** to see **Missed · e06**. Select **Restore saved rule → Run test** to pass again.

The saved rule, the evidence and the active detection stay unchanged while you test a draft. The [gallery](../gallery.md) shows the same steps.

## Repeat or share the test

In the same folder in another terminal, run `make stop`. This preserves your work. Run `make demo PORT=0` again, open the new URL, select `demo-third-export` and choose **Tests**. You can also run the latest saved test from that folder with the [CLI](../API.md#cli).

```sh
bin/bluesoc test -workspace demo-third-export
```

The command returns JSON. Exit code 0 means the expectations passed, 1 indicates a mismatch and 2 indicates an input, storage or configuration error.

For a portable copy, choose **Tests → Review export**. Check the [redaction rules](../../internal/bundle/README.md) and every field in the preview before selecting **Download bundle**. Names, rule text and timestamps can still identify a case. Check the sender and a trusted checksum separately.

Choose **Import**, select the downloaded file and click **Open workspace**. Run the test in the new workspace. If a v1 file lacks enough information to reproduce the original case, export a new v2 copy from the original workspace.

## Check another source

Return to `demo-third-export` and select **Import → Choose a file**. Pick [`testdata/held-out/events.jsonl`](../../testdata/held-out/events.jsonl), leave **Blue SOC JSONL** and the other defaults selected, and click **Import events**. Open **Data** in the new workspace. Expect ten accepted events and one duplicate. The file includes several hosts and crosses a five-minute boundary.

Use **Search** to inspect events even when no rule matches. Review [JSONL fields and limits](../../internal/ingest/README.md) and [privacy](../privacy.md) before importing an authorized export.

## Troubleshooting

- If `make doctor` reports a CGO error, check that `go env CGO_ENABLED` prints `1` and `cc --version` identifies your compiler.
- If Go reports missing embedded files, run `make build` from the project root to build the client first.
- If **Compare rules** is disabled during replay, select **End**.
- If the browser shows an earlier workspace, choose `demo-third-export` in the workspace selector. See [backup and recovery](../restore.md) before moving the database.
- For the optional browser journey in `make verify`, set `BROWSER_PATH` to a local Chromium executable if auto-detection fails.

[More troubleshooting](../troubleshooting.md) · [Team](../team.md) · [Local model](../local-model.md) · [Verification record](../STATUS.md)
