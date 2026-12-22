# Blue SOC Lite · 0.2.0-rc.1

[Try one case online](https://imranqsl212.github.io/BlueTeam-SOC/) · [Download the preview](https://github.com/Imranqsl212/BlueTeam-SOC/releases/tag/v0.2.0-rc.1) · [Read the installer](../ops/install/lite.sh)

The web demo runs a single synthetic investigation in the browser. You can filter the timeline, inspect the raw events, compare rules, save a test and try a broken change. Reset or reload to clear your edits. The page has no upload, account or analytics. GitHub Pages handles the initial page request. For an offline copy, save [the HTML file](demo/index.html) and open it locally.

## Install and start Lite

Use a private account on Apple Silicon or Linux x64 or ARM64 with a shell, curl, tar, gzip and sha256sum or shasum. Review the script first. This command runs code from a fixed Git commit as your user. It downloads one archive and verifies its pinned SHA-256 before extracting it. No build tools or administrator permissions are needed.

```sh
curl -fsSL https://raw.githubusercontent.com/Imranqsl212/BlueTeam-SOC/b90a12b59626ced5dac3a13a90c7e699abef2903/ops/install/lite.sh | sh -s -- --start
```

Open the exact local URL printed in the terminal. Select **Try the sample** if prompted. In **Cases**, open `e06` and compare the rules. The scheduler accounts for the first two exports. The third was launched by the spreadsheet viewer. Follow the [walkthrough](../README.md) to catch a rule edit that misses the third export.

- Stop with **Ctrl+C**. Reopen with `~/.blue-soc/start`. Each launch uses a free loopback port. The browser can treat a changed port as a new origin.
- The application lives in `~/.blue-soc/app`. The launcher uses the separate private directory `~/.blue-soc/data` for evidence. It starts no agent, collector, receiver, model, scheduled job or background service. It makes no changes to shell profiles. Only use trusted local accounts. Other processes on this computer can reach the console.
- The installer refuses an existing `~/.blue-soc`. To remove the program after stopping it, remove only the `app` folder and `start` launcher inside that directory. Keep the complete data directory and [back it up](restore.md) before replacing software. To reinstall, move the stopped installation to a separate private backup location first. Never roll back by opening newer data with an older build.
- The native executables have no publisher code signature or Apple notarization. If platform policy blocks the preview, use the static demo or build from source. Keep platform protections enabled.

## Verify a download before use

The three Lite packages come from [the public source revision](https://github.com/Imranqsl212/BlueTeam-SOC/commit/93bb2100a26272d4661467eac5f66e2aad4fefb7). The [installer revision](https://github.com/Imranqsl212/BlueTeam-SOC/commit/b90a12b59626ced5dac3a13a90c7e699abef2903) pins the exact archive hashes below. Download `install.sh`, the archive for your platform and the three verification files from the preview. Save them in a new private directory.

```text
dd3937b52ad7499d068a1a11c5e0453f27382f9632f975ed6ac31588f6c98423  blue-soc-lite-darwin-arm64.tar.gz
aef773234886429e3d7ffe4f3cc97c46e7b2438706d06784054ea00799de8631  blue-soc-lite-linux-amd64.tar.gz
9170bea7e4bfdac1d0b3aa75e93a2dee1944a3cd94bc7c29733b8e6b159981ba  blue-soc-lite-linux-arm64.tar.gz
163223bc2c261cdf8827792f130aed5fdf4c0bc8412677df0f7d71bfbc386022  install.sh
```

The SHA-256 of `lite-rc1.pub` is `f949b293fc4fccac97b98a791db0d98ce2b6eb76cb8b5b20996cac3a3c377e93`. Compare it with this independently reviewed repository copy before trusting the key. The one-time RSA key signs the checksum list for this preview only. It provides no independent certification of publisher identity.

```sh
openssl dgst -sha256 lite-rc1.pub
openssl dgst -sha256 -verify lite-rc1.pub -signature SHA256SUMS.sig SHA256SUMS
```

Require **Verified OK**. Check the two downloaded files against the signed list. For example, on Apple Silicon run `shasum -a 256 install.sh blue-soc-lite-darwin-arm64.tar.gz`. On Linux run `sha256sum` with the corresponding two filenames. Stop on any mismatch. For a local install on Apple Silicon use the following command. On Linux substitute your archive name.

```sh
sh install.sh --start --archive blue-soc-lite-darwin-arm64.tar.gz
```

## What was tested

Each archive has 14 regular files, including the embedded Lite client, the optional observation utility, a run guide and license notices. Package checks exercised startup, eight synthetic events with three alerts, restart, local-only access, installation in a fresh home and refusal to overwrite an existing installation. The observation utility was not run.

| Package | Runtime check |
| --- | --- |
| macOS ARM64 | Apple Silicon, Go 1.26.4 with CGO, Chromium journey |
| Linux ARM64 | Debian 12.15 ARM64 in an isolated container |
| Linux x64 | Debian 12.15 under x86-64 translation on Apple Silicon |

These are pre-release evaluation builds. The [formal release checklist](release.md) is still open. Native x64 hardware, Windows, Intel Macs, hosted CI, code signing, notarization and independent production acceptance remain outside this check. This packaging change does not change the application API or storage schema. See the [upgrade notes](RELEASE_NOTES.md) and [limitations](KNOWN_LIMITATIONS.md).
