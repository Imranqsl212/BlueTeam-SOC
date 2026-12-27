# Install the private Lite candidate

[Русский](private-install.ru.md) · [Platform evidence](PLATFORMS.md) · [Public RC2](lite-preview.md)

Use the offline kit for **your OS and CPU**. Its name, full source revision
and digests must match the handoff from the builder. These files are unsigned.
Check the digest of `SHA256SUMS` against a trusted copy received separately
before relying on the hashes in that directory. Keep the installer, the
archive and the checksum list together on a local disk under your account.

Use a fresh test account. The installer leaves an existing installation
alone. To keep an earlier investigation, [save a backup](upgrades.md) first.
Restore into a separate empty data directory and check the old and new copies
independently. A Lite evidence backup cannot restore Team or start a gateway.

## macOS or Linux

Open a terminal inside the matching kit. On macOS use
`shasum -a 256 SHA256SUMS` and `shasum -a 256 -c SHA256SUMS`. On Linux use
`sha256sum SHA256SUMS` and `sha256sum -c SHA256SUMS`. After both checks pass,
run the command from `one-command.txt`.

```sh
sh ./install.sh --start
```

The shell verifies the archive and its source revision before installing to
`~/.blue-soc`. Open the local URL printed in this terminal. Keep it private.
Press **Ctrl+C** to stop the panel. Start the same installation with
`~/.blue-soc/start`. The evidence is in `~/.blue-soc/data`.

## Windows x64

Use 64-bit PowerShell from the verified directory on a local fixed drive.
Check `Get-FileHash -Algorithm SHA256 .\SHA256SUMS` and compare each listed
file with its expected hash. Read `one-command.txt`. Paste its complete
single line into PowerShell. It checks and expands the **local** ZIP in a
new user installation, then opens a separate console. Keep the local URL
private. Leave execution policies unchanged. Stop with **Ctrl+C** in the
new console. Retain `%LOCALAPPDATA%\BlueSOC-Lite\data`. To start it again,
run both lines in the same window.

```powershell
Set-Location -LiteralPath (Join-Path $env:LOCALAPPDATA 'BlueSOC-Lite')
& .\app\bluesoc.exe start -home .\data -port 0
```

## Check the result

1. Open the eight-event exercise. Compare the two rules. Save and run the
   regression. Confirm that only `e06` remains. Restart the panel and reopen it.
2. In **Services → Add Infrastructure**, create a separate workspace and
   service with the route `/api/orders`. Choose **Sanitized JSONL file**.
   Copy each synthetic JSON object from the [paired example](service-input-pair.md#try-a-private-example)
   into its own UTF-8 file with a final newline. Replace the two `ts` values
   with the same current UTC time (for example, the output of `date -u +%FT%TZ`
   or `[DateTime]::UtcNow.ToString('o')` in PowerShell). Keep the shared
   `request_id`. Register Nginx and Application on the same service. Enable
   gateway-generated IDs for **both** synthetic sources. Import one file per
   source, confirm one accepted record in each receipt and open the overview.
   Expect one paired order and two events. On a real service, verify the
   gateway and application trust boundary before enabling this option.
   File imports stop at EOF. Revocation retires that source ID.
3. Keep the panel running to process configured readers or notifications.
   Closing the browser only ends that browser session. To run a supervised
   Linux installation follow [one website on a VPS](one-site.md). To rehearse
   a temporary Nginx limit use the [separate lab](protection-lab.md).

## Reproduce locally

Use an isolated clean checkout, the locked project dependencies and a C
compiler. Build the browser bundle first. Building an installation kit does
not start the programs.

* On macOS and Linux, `make package-offline` prints JSON identifying the
  new kit, full revision, installer digest and archive digest. Pass those
  values in order to `node tests/community/lite-native.mjs --candidate DIR REVISION INSTALLER_SHA256 ARCHIVE_SHA256`.
  You can append the path to the reviewed public RC2 archive for the same
  platform. This runs an additional restore, independent edit and rollback
  check with a synthetic case. The temporary home is removed on exit.
* With the project browser tools and a local Chromium installation, prefix
  that candidate command with `BLUE_SOC_TEST_KIT_BROWSER=1`. It imports
  the example files twice in separate workspaces on the installed Lite
  service. The dated pair remains outside the live chart. Open the
  application file interval, select the row and choose **Same ID · ±5 min**
  to see the other record a millisecond later. The current pair produces
  one order in the chart. The test compares the exact event IDs and stored
  observations after a restart, a separate restore and another restart.
* Check both executables for local build paths. The POSIX packager rejects
  common host directory prefixes in the staged bytes. A Go build with
  `-trimpath` can still carry C linker debug sections. For Linux musl builds
  using Zig, run `zig objcopy --strip-debug INPUT FRESH_OUTPUT` on each newly
  built executable. Keep the originals outside the package. Check executable
  mode, architecture and `go version -m` on both outputs. Package the checked
  copies, compute the hashes from those bytes and repeat the installation
  exercise. A prefix check alone cannot prove the absence of private data.
* On Windows, run the build and PowerShell sections in the
  [local job template](../ops/ci/services-native.yml) with the clean checkout's
  SHA. For a delivered build, supply the independently trusted manifest hash
  to `tests/windows/lite.ps1 -LocalKit`. Keep the ZIP, command and installer
  in the same directory. Check refusal on a missing ZIP and a changed copy.
* The job template lives outside the workflows directory. It defines four
  POSIX jobs and one Windows job. Runner provisioning uses build dependencies.
  Each installer test uses only local kit bytes and temporary data. The jobs
  do not exercise a collector, external provider, Team or production gateway.
  A job definition or cross-build alone provides no proof of native execution.
