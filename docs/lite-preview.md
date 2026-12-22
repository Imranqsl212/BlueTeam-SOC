# Blue SOC Lite · 0.2.0-rc.2

[One-command install](../README.md#install-and-run-in-one-command) · [Download RC2](https://github.com/Imranqsl212/BlueTeam-SOC/releases/tag/v0.2.0-rc.2) · [Try the synthetic case](https://imranqsl212.github.io/BlueTeam-SOC/) · [Previous preview](https://github.com/Imranqsl212/BlueTeam-SOC/blob/f06164cb3bca98e9e0ef170ce9f27323cdc71bdd/docs/lite-preview.md)

Start with the eight-event demo. Compare the two rules and keep `e06`. The browser demo stores changes in memory until reset or reload. GitHub Pages serves the initial page. For an offline version, open [the HTML file](demo/index.html) on GitHub and choose **Download raw file**. Installed Lite saves evidence, notes and tests in a private local SQLite database. Anyone able to use your loopback console can read or change that evidence. Keep the console private.

## Pick a package

| Your system | File in the RC2 release | First launch |
| --- | --- | --- |
| Windows x64 | `blue-soc-lite-windows-amd64.zip` | [PowerShell](../README.md#windows-x64) |
| Apple Silicon | `blue-soc-lite-darwin-arm64.tar.gz` | [macOS](../README.md#macos-and-linux) |
| Intel Mac | `blue-soc-lite-darwin-amd64.tar.gz` | [macOS](../README.md#macos-and-linux) |
| Linux x64, glibc 2.28+ | `blue-soc-lite-linux-amd64.tar.gz` | [Linux](../README.md#macos-and-linux) |
| Linux ARM64, glibc 2.28+ | `blue-soc-lite-linux-arm64.tar.gz` | [Linux](../README.md#macos-and-linux) |

No administrator rights, build tools or API key are needed. Open the exact `127.0.0.1` address printed by the program. Select **Try the sample**. To exit, press **Ctrl+C** in the Lite console. The next launch can use a different local port. For a busy fixed port, try `-port 0`.

Each package includes `RUN.md`, attribution files, the server with its embedded client and `SOURCE_REVISION`. POSIX packages also include `soc-observe`. The Windows ZIP contains an internal checksum list. Installation starts no collection, adds no service and enables no external provider. See the [platform record](PLATFORMS.md) for the checks on each target. There is no Windows ARM64 Lite download.

## Verify the files

All five builds use [one source revision](https://github.com/Imranqsl212/BlueTeam-SOC/commit/080669dc3fc9591f64a8bee89be3b62099e86e7b). The separate [POSIX installer revision](https://github.com/Imranqsl212/BlueTeam-SOC/commit/30551e583b7d5133bfc771ae8ce5340e99d1c118) pins the four tarballs. The [PowerShell template](../ops/install/lite.ps1) becomes `install-windows.ps1` when the release tool fills in the tag and the ZIP digest. The paste-in [one-command.txt](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/one-command.txt) downloads only the ZIP and checks the same digest before extraction. Inspect the commands before using them.

Download the selected package and installer, plus `lite-rc2.pub`, `SHA256SUMS.sig` and `SHA256SUMS` from RC2. Use an empty directory. Compare the SHA-256 of the public key with this value from a trusted copy of the repository.

```text
c1f5b500781a163ee3251b904789bc7d433b71aa07bcefffa440257b561997c0
```

The key is specific to this release. It authenticates the checksum list to a reader who has verified the key independently. It provides no independent certification of publisher identity. These executables have no Authenticode signature or Apple Developer ID signature and no Apple notarization. If operating system policy blocks them, keep that policy in place.

With OpenSSL available, check the key and the signature. Require **Verified OK** for the second command.

```sh
openssl dgst -sha256 lite-rc2.pub
openssl dgst -sha256 -verify lite-rc2.pub -signature SHA256SUMS.sig SHA256SUMS
```

Compare each downloaded file with its entry in the signed list. On Windows you can use `Get-FileHash -Algorithm SHA256 -LiteralPath .\blue-soc-lite-windows-amd64.zip`. On macOS use `shasum -a 256` and on Linux use `sha256sum` with the filenames. Stop if any digest differs.

<details>
<summary>RC2 file checksums</summary>

```text
a96b889bdaa8f9ade4bc8f6772abcd4ea69db092fd120ca41c6282cb54cb032b  blue-soc-lite-darwin-amd64.tar.gz
33699bd408860767c9fb104fb6f94989091e3d5c549fc72863d53841a76a71cb  blue-soc-lite-darwin-arm64.tar.gz
b4a16cda5a8b0ef6e90ff70963330d3ddce80e7f5c369bff963de4575e8a2ec3  blue-soc-lite-linux-amd64.tar.gz
125a1f766a909e53adb827d9981c6d9637f2987860ad5d62433359b90125218f  blue-soc-lite-linux-arm64.tar.gz
6a6d949c57d00cdb84ef9982fabb1a4bfa1551f4c233eac331d14f62e5b1edf0  blue-soc-lite-windows-amd64.zip
30fc75c190e2a557fdd3efe83b4643e16693a02943dabfd4e6e9240ce03530ea  blue-soc-source.tar.gz
83eeb3931c3d2484dbb6f310f85fb02e94d597012c1805506eab8e4d409ed960  install-windows.ps1
615c4df8bf3d089ec0fcd423474ffbbf17c7f9d9283246cceeb25553429e1dbe  install.sh
2ce5495da13f73b5bf82763ae7ee525be764452f50521c7619279de61067f8ce  one-command.txt
c0517ea500dd1a91c88626c74dfd4756f6185f789c3b3aa05e5208f44878ae0f  sbom.spdx.json
e927dc42283bdd52a466e2914c06becbcdbca0538451164635fb2205004a99b9  windows-SHA256SUMS
```

</details>

The secondary `windows-SHA256SUMS` covers the three Windows downloads used by the [native verification job](../.github/workflows/lite-windows.yml). The SPDX document describes the exact `blue-soc-source.tar.gz` and dependency lockfiles. GitHub also generates its own source links with different archive layouts. Use the named source archive for a byte-for-byte check.

## Offline installation and reopening

**Windows.** Use a local NTFS volume and 64-bit Windows PowerShell 5.1 or PowerShell 7. If local policy permits scripts, run the [verified file from RC2](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/install-windows.ps1) in the download folder. Keep the execution policy unchanged.

```powershell
.\install-windows.ps1 -Archive .\blue-soc-lite-windows-amd64.zip -Start
```

To reopen, run the following in a regular PowerShell window.

```powershell
& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite\data" -port 0
```

**macOS or Linux.** Use the file matching your system. For example, on Apple Silicon run the following command.

```sh
sh install.sh --start --archive blue-soc-lite-darwin-arm64.tar.gz
```

Reopen with `~/.blue-soc/start`. If the installer finds a directory or link at the destination it stops without replacing anything.

## Keep your evidence through an update

Stop Lite and keep the entire existing installation, including `data`. Use the paths below for a default installation. Pick a new backup name each time and keep the same name in the restore command. Keep backups private. They contain unsanitized evidence without additional encryption.

On Windows x64, open 64-bit PowerShell.

```powershell
$Lite = Join-Path $env:LOCALAPPDATA 'BlueSOC-Lite'
& "$Lite\app\bluesoc.exe" backup -db "$Lite\data\evidence.db" -file "$Lite\data\backup-01.db"
```

On macOS or Linux, open a terminal.

```sh
"$HOME/.blue-soc/app/bin/bluesoc" backup -db "$HOME/.blue-soc/data/evidence.db" -file "$HOME/.blue-soc/data/backup-01.db"
```

1. If you used Fleet, preserve the matching receiver directory, workspace, TLS settings, database and credentials together. An evidence backup alone cannot restore receiver identity. Use the [connection guide](fleet-quickstart.md) or [paired Team recovery](team-recovery.md).
2. For an evidence-only update, move the stopped installation to an unused private location. Use the examples below if you named the old directory `.blue-soc-prior` or `BlueSOC-Lite-prior`. **Do not use the one-command shortcut during recovery.** It starts Lite immediately and initializes a database. Install without starting, then restore the backup into the fresh home. Verify a known event, note and saved test before reopening without `-restore`.
3. To uninstall the program after stopping it, remove only `app` under `%LOCALAPPDATA%\BlueSOC-Lite` or `~/.blue-soc`. On macOS and Linux also remove the `start` launcher. Preserve `data`, receiver state and backups. Removing the program leaves an existing installation directory in place. Move that directory aside before reinstalling.

### Restore the saved database during an update

Run from the directory containing your verified downloads. On macOS and Linux, change the archive name for your platform.

```sh
sh install.sh --archive blue-soc-lite-darwin-arm64.tar.gz
"$HOME/.blue-soc/app/bin/bluesoc" start -home "$HOME/.blue-soc/data" -port 0 -restore "$HOME/.blue-soc-prior/data/backup-01.db"
```

For Windows x64, use PowerShell with the local installer if allowed by your existing policy.

```powershell
.\install-windows.ps1 -Archive .\blue-soc-lite-windows-amd64.zip
$New = Join-Path $env:LOCALAPPDATA 'BlueSOC-Lite'
$Backup = Join-Path $env:LOCALAPPDATA 'BlueSOC-Lite-prior\data\backup-01.db'
& "$New\app\bluesoc.exe" start -home "$New\data" -port 0 -restore $Backup
```

If you need to roll back, stop Lite and move the entire new installation to another unused private location. Put the entire previous directory back at its original path before restarting it. The POSIX launcher always opens `~/.blue-soc`, even if you run it from a renamed directory. Keep the newer database with the newer application.

## Connecting a server

Fleet is optional. RC2 includes the receiver. Prepare a compatible agent separately from the [RC2 source archive](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-source.tar.gz) on a build machine. Follow the [first connection guide](fleet-quickstart.md) and review the data scope before issuing a single-use grant. A heartbeat confirms contact. Minimal sends health and identity only. For an authorized process profile, look for a separate process record to confirm that the selected source is visible. Use only authorized private test systems.

This is an evaluation preview. See [test results](STATUS.md), [known limitations](KNOWN_LIMITATIONS.md) and the [open release gates](release.md).
