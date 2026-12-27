# Blue SOC

[Русский](README.ru.md) · [Interactive demo](https://imranqsl212.github.io/BlueTeam-SOC/) · [Run from source](#run-the-demo) · [Release notes](docs/RELEASE_NOTES.md) · [Apache-2.0](LICENSE)

Blue SOC is a self-hosted workbench for investigating website and API incidents. Trace one request across proxy and application logs, save the evidence in a case and turn it into a regression test for your detection rules.

**Build from source** for Services, a local Inbox and offline rule checks for CI. [Test 100 concurrent users](docs/team-hundred.md) in an isolated Team setup. The browser demo covers one synthetic investigation. Prebuilt installers still target [Lite RC2](https://github.com/Imranqsl212/BlueTeam-SOC/releases/tag/v0.2.0-rc.2).

## Investigate three exports

**Turn an alert into a regression test.** Three exports triggered the same rule. Only one came from a spreadsheet viewer. Find the parent process that sets it apart and save a test that catches the next broken edit.

[![Blue SOC narrows three exports to e06, saves the test, catches a missed event and passes after the rule is restored.](docs/screenshots/walkthrough.gif)](https://imranqsl212.github.io/BlueTeam-SOC/)

[Try it in your browser](https://imranqsl212.github.io/BlueTeam-SOC/) · [Still image](docs/screenshots/comparison.png) · [Watch the MP4](docs/screenshots/case.mp4)

Explore eight synthetic events, compare the rules and try a broken edit. The browser demo keeps changes in memory until you reset or reload. No account or installation required.

In the browser demo, choose **Compare rules → Save regression → Run test**. Select **Try broken edit → Test draft** to see the missed `e06`. Choose **Restore saved rule → Run test** to get back to a pass.

## Run the demo

**From source** · [Gallery](docs/gallery.md)

Use a private folder on macOS or Linux. You need Git, Make, Go 1.24+ with CGO enabled, a C compiler, Node.js 22.18+, npm and a browser. [Tested platforms](docs/PLATFORMS.md) · [Cached setup](docs/quickstart/README.md)

```sh
git clone https://github.com/Imranqsl212/BlueTeam-SOC.git
cd BlueTeam-SOC
make bootstrap
make doctor
make demo PORT=0
```

If you unpacked a source archive, start at `make bootstrap`. That step downloads dependencies. The demo then runs offline without a cloud account, API key or model. It starts no collector.

Open the exact `127.0.0.1` URL printed after **Blue SOC Lite**. Choose **Try the sample** if prompted. **Cases** opens one investigation with eight synthetic events.

Leave the terminal open. When finished, run `make stop` in a second terminal in the same folder. Your work stays in `.data/lite.db`.

## Catch a regression in the terminal

After building, run `bin/bluesoc rules test --suite tests/rules` from the project root. Both synthetic cases should pass. Then run `bin/bluesoc rules test --suite tests/rules/third-export.yaml --variant broken`. The draft misses the required event `e06` and exits with code `1`. [Use the result in CI](docs/rules-ci.md).

## Investigate a service incident

[Daily service workflow](docs/daily-service.md) · [Check rule impact](docs/rule-impact.md) · [Test rules in CI](docs/rules-ci.md)

**Services → Add Infrastructure** connects an approved source to a workspace.
Follow one order from the gateway to the application, count it once and open
both records. If API errors rise, compare the two observed minutes and check
the deployment time before deciding what happened. The manual path works
without a model.

| I want to | Start here | First check |
| --- | --- | --- |
| Monitor one Linux site | [One website on a VPS](docs/one-site.md) | Check the first event and send a channel test before enabling the route. The one-site installer manages both the console and Inbox. |
| Investigate an API | [Connect two readers](docs/service-input.md) · [Check request IDs](docs/service-input-pair.md) | Compare the proxy and application timings in the [console](docs/service-console.md). |
| Verify a deployed file | [One approved Fleet file](docs/service-integrity.md) | Confirm the label for an existing Linux Custom device. Check the latest observation against the approved release. |
| Share on-call duty | [Several services with Team](docs/team-services.md) | Open a case from the handoff as a viewer. Assign it as an analyst and regenerate the report. |
| Rehearse a response | [Two-site lab](docs/protection-lab.md) | Confirm a ten-minute limit on one test route, check the order and second site, then roll it back. |

Use the matching source or [install a private kit](docs/private-install.md). The
public RC2 downloads and browser demo cover the earlier investigation
workflow. **Only the separate lab controls Nginx.** The site and Team guides
use observation and private delivery. Keep the console on loopback. Check
[platform results](docs/PLATFORMS.md) and [limits](docs/KNOWN_LIMITATIONS.md)
before trying a pilot.

## Install and run in one command

**Lite preview · RC2** runs offline without a compiler, an administrator account or an AI key. It starts a local console with **No AI**. No collector starts. Use a private machine and synthetic data. [Verify downloads and back up existing data](docs/lite-preview.md) before installing.

### Windows x64

Open **64-bit Windows PowerShell 5.1 or PowerShell 7** as your usual user. Review the [command](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/one-command.txt) or [installer](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/install-windows.ps1) first. The command downloads the ZIP, verifies SHA-256, installs under `%LOCALAPPDATA%\BlueSOC-Lite` and opens a new console. It leaves execution policy unchanged.

<details>
<summary>Copy the PowerShell command</summary>

```powershell
& { $ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'; $Expected = '6a6d949c57d00cdb84ef9982fabb1a4bfa1551f4c233eac331d14f62e5b1edf0'; $Url = 'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-lite-windows-amd64.zip'; if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64' -or ![Environment]::Is64BitProcess) { throw 'Open 64-bit PowerShell on Windows x64.' }; $Base = $env:LOCALAPPDATA; if ($Base -notmatch '^[A-Za-z]:\\' -or [IO.DriveInfo]::new([IO.Path]::GetPathRoot($Base)).DriveType -ne 'Fixed') { throw 'Use local app storage on a fixed drive.' }; $Dir = [IO.DirectoryInfo]::new($Base); while ($Dir) { if (!$Dir.Exists -or ($Dir.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Use a local folder without links.' }; $Dir = $Dir.Parent }; $Dest = Join-Path $Base 'BlueSOC-Lite'; if (Test-Path -LiteralPath $Dest) { throw 'BlueSOC-Lite already exists. Kept the app and data unchanged.' }; $Stage = New-Item -ItemType Directory -Path (Join-Path $Base ([guid]::NewGuid().ToString('N'))); try { $Zip = Join-Path $Stage.FullName 'lite.zip'; Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $Zip -TimeoutSec 180; if ((Get-FileHash -LiteralPath $Zip -Algorithm SHA256).Hash -ne $Expected) { throw 'Archive SHA-256 mismatch. Nothing was installed.' }; $Tree = Join-Path $Stage.FullName 'install'; Expand-Archive -LiteralPath $Zip -DestinationPath $Tree; [IO.Directory]::Move($Tree, $Dest) } finally { [IO.Directory]::Delete($Stage.FullName, $true) }; Write-Host 'Installed Blue SOC Lite in LocalAppData\BlueSOC-Lite. Ctrl+C stops Lite.'; Start-Process -FilePath "$Dest\app\bluesoc.exe" -WorkingDirectory $Dest -ArgumentList 'start -home data -port 0' }
```

</details>

Open the printed `127.0.0.1` address. Stop with **Ctrl+C** in the new window. To reopen, run `& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite\data" -port 0`. [Offline installation, recovery and removal](ops/windows/RUN.md).

### macOS and Linux

Use an Apple Silicon or Intel Mac, or Linux on ARM64 or x64 with glibc 2.28 or later. [Review the script](ops/install/lite.sh) first. It verifies the package and installs in a fresh `~/.blue-soc` directory.

```sh
curl -fsSL https://raw.githubusercontent.com/Imranqsl212/BlueTeam-SOC/30551e583b7d5133bfc771ae8ce5340e99d1c118/ops/install/lite.sh | sh -s -- --start
```

Open the printed `127.0.0.1` URL. Stop with **Ctrl+C** and reopen with `~/.blue-soc/start`. Both installers refuse to overwrite existing data. The checksum list is signed. The preview has no publisher code signature or Apple notarization.

## Break a rule on purpose

Use the local Lite console for the following steps.

1. In **Cases**, select `e06` and open **Raw**. Find `LedgerExport.exe` and its parent, `SheetViewer.exe`.
2. Choose **Compare rules**. Click `e03`, then `e06`. Rule A matches the export name. Rule B also checks `ParentImage`. The first two exports came from `Scheduler.exe`, so only the third passes.
3. Choose **Save regression**. Keep all three checks. Require `e06` and exclude `e03` and `e04`. Click **Confirm & save**. Press **Esc** to close the export preview.
4. Choose **Tests → Run test**. Expect **Passed · e06**.
5. Expand **Try a revision**. Replace `SheetViewer.exe` with `DifferentParent.exe` and click **Test draft**. **Missed · e06** tells you exactly which event the edit dropped.

![The saved case catches the broken edit. The draft reports Missed · e06.](docs/screenshots/missed.png)

Choose **Restore saved rule → Run test** to see **Passed · e06** again. Drafts leave the saved rule and its evidence intact. To repeat, restart the demo in the same folder and open **Tests** in `demo-third-export`.

## Bring your own data

Try [this synthetic log](testdata/held-out/events.jsonl) first. On GitHub, choose **Download raw file** to save the JSONL file. From the sample workspace, choose **Import → Choose a file** and select `testdata/held-out/events.jsonl`. Keep **Blue SOC JSONL** and the other defaults. Click **Import events**. Open **Data** in the new workspace to verify ten accepted events and one duplicate.

Use only [authorized exports](internal/readers/README.md). Lite accepts one source per import workspace, up to 10,000 events and 16 MiB. See the [file connector](docs/connector.md) for append-only logs.

### Connect an authorized server

Without a receiver, Fleet shows a preparation screen. Lite accepts devices only with `-fleet-listen`. Keep the console on loopback. Set `-fleet-host` to the receiver’s certificate name or private IP reachable from the device. Lite includes the receiver. Build the agent separately from the matching [RC2 source archive](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-source.tar.gz). Follow the [installed Lite connection guide](docs/fleet-quickstart.md) to keep your existing workspace.

1. Open **Fleet**. From the sample workspace, choose **Open fleet-main** or the configured receiver workspace. Choose [**Add server**](docs/screenshots/enrollment.png) and select the platform, alias and profile. Transfer the single-use grant privately within ten minutes.
2. [Install and verify the agent](docs/endpoint-install.md) on the server. Review `run -dry-run` before authorizing `run`. Minimal sends device identity and health over mutual TLS. Standard adds selected processes and, where available, host metrics.
3. Stop the foreground agent with **Ctrl+C**. Use `pause` to block collection and delivery across restarts. Before removal, review the queue, flush approved records and revoke the device. Existing evidence stays on the receiver.

## Choose your setup

| Setup | Use it for | Storage and scope |
| --- | --- | --- |
| [Lite](docs/quickstart/README.md) | Local investigations | SQLite on a trusted machine. [Back up Lite](docs/restore.md). |
| [Team](docs/team.md) | Shared decisions and roles | PostgreSQL with a fixed SQLite evidence snapshot by default. [Back up both](docs/team-recovery.md). |
| [Fleet](docs/endpoint-install.md) | Optional device collection | Dedicated receiver with Lite or Team. Lite supports an indexed registry via `-fleet-indexed`. |

In **No AI** mode you can investigate, compare rules, run tests and write [reports](docs/screenshots/report.png). We tested case questions with `qwen2.5-coder:1.5b` on [local Ollama](docs/local-model.md). The [18 HTTP adapters](docs/AI_MATRIX.md) were tested with simulated responses. Approved external catalog requests and synthetic evaluations can send data to providers and incur charges. Hardware, hosting and third-party services can cost money.

<details>
<summary>Advanced setup · Two Team consoles on one host</summary>

`make team-fleet` starts a lab on one trusted host with one receiver and one writer. Two consoles share a projection. [Review a conflict](docs/screenshots/decision-evidence.png) or run `make verify-team-fleet` with ARM64 Docker, temporary PostgreSQL and Chromium.

For manual setup, prepare a private `../bluesoc-lab` directory (mode `0700`) with a PostgreSQL socket directory `pg`, a fresh database and an [access policy](docs/access.md) in `access.json` (mode `0600`). Assign an administrator and two distinct analysts to `fleet-orchid`. Use database and user `bluesoc`, port `15437` and a new SQLite projection. After `make build`, start the receiver first.

```sh
./bin/bluesoc serve -profile team -team-fleet -db ../bluesoc-lab/projection.db \
  -access ../bluesoc-lab/access.json -pg-socket ../bluesoc-lab/pg -fleet-workspace fleet-orchid \
  -fleet-listen 127.0.0.1:9443 -fleet-dir ../bluesoc-lab/receiver \
  -fleet-rule tests/fleetlab/benign.yml -port 8123
```

Start the second console in another terminal on the same host.

```sh
./bin/bluesoc serve -profile team -team-fleet -db ../bluesoc-lab/projection.db \
  -access ../bluesoc-lab/access.json -pg-socket ../bluesoc-lab/pg -fleet-workspace fleet-orchid -port 8125
```

This listener accepts loopback connections only. For a separate Linux test machine, use a reachable private interface and matching certificate name. Enroll the device from the first console. Under Standard, the first sample yields `process_observed` for an existing process. The [lab rule](tests/fleetlab/benign.yml) expects `process_start`, so start a controlled `sleep` within the authorized process tree after the first sample.

Use separate analyst sessions on ports 8123 and 8125. Open **Operations → Original** for the same event. Copy only the link fragment beginning with `#` between consoles. Never share tokens in links.

</details>

<details>
<summary>Optional checks · Local file connector and unsigned review kits</summary>

These isolated browser checks use a synthetic endpoint spool and synthetic Sysmon records. They need Chromium and start no host collector.

```sh
make build
node tests/browser/endpoint-live.mjs
node tests/browser/live-operations.mjs
```

The source tree ships without binaries. If you already have an unsigned review kit, verify its digest independently before unpacking. In `public/` on Apple Silicon, run `LC_ALL=C shasum -a 256 -c SHA256SUMS`. If every file passes, run `./packages/darwin-arm64/bluesoc serve -port 0`. On Linux x64, run `sha256sum --status -c SHA256SUMS` and proceed to `./packages/linux-amd64/bluesoc serve -port 0` only on exit 0. Stop with **Ctrl+C**.

</details>

## How it works

```mermaid
flowchart LR
  A[Events] --> B[(SQLite)] --> C[Case]
  D[Rule A] -->|Alerts| C
  C --> E[Compare A and B] --> F[Saved test]
```

The [Go API](docs/API.md) serves a React and TypeScript client. A saved test pairs the case snapshot with required and excluded event IDs. You can [review a portable copy](internal/bundle/README.md) and rerun it offline. If Blue SOC rejects an ambiguous v1 bundle, export it again from the original workspace.

## Limitations and contributing

- The engine supports a [subset of Sigma](internal/detect/MATRIX.md). A match alone cannot prove compromise.
- Keep the console private. Lite trusts local callers. [Privacy](docs/privacy.md) · [Upgrade](docs/upgrades.md) · [Troubleshooting](docs/troubleshooting.md)
- Team Fleet supports one writer on one host. The [load trials](docs/team-load.md) used synthetic events. Check the [known limitations](docs/KNOWN_LIMITATIONS.md) and [verification record](docs/STATUS.md) before deployment.
- For sensitive reports, follow the [private reporting guidance](SECURITY.md#reporting-a-concern). Keep details out of public issues.

**First contribution · 15 minutes.** In [`internal/detect/detect_test.go`](internal/detect/detect_test.go), add a trace case to `TestMatchSetsAndDebugger` for `LedgerExport.exe` launched by `SheetViewer.exe.bak`. Expect the parent check to return `fail`. Run `go test -count=1 -run TestMatchSetsAndDebugger ./internal/detect`.

[Contributing](CONTRIBUTING.md) · [Rule exercises](docs/contributing/README.md) · [Changelog](CHANGELOG.md) · [Roadmap](docs/ROADMAP.md)

Which rule is hard to test? Share a sanitized example with synthetic events and the matches you expect.
