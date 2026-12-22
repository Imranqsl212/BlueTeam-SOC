# Connect an authorized Linux server to installed Lite

[По-русски](fleet-quickstart.ru.md) · [Endpoint commands and data](endpoint-install.md)

The browser demo uses synthetic events. For a real connection you need an installed Lite console, a private network and a separate endpoint package. Start with a disposable Linux server you are authorized to monitor. **The Lite installer does not install the agent.**

## Keep your existing data and settings

Stop Lite with **Ctrl+C**. Back up the complete installed data directory while Lite is stopped. On macOS and Linux this is `~/.blue-soc/data`. The Windows layout below uses `%LOCALAPPDATA%\BlueSOC-Lite\data`. Keep `evidence.db` and the matching `receiver` directory together. A [database backup](restore.md) alone omits the receiver identities. Protect the copies as credentials.

- **Existing receiver.** Repeat its original command. Keep the same `-home`, its `receiver` directory, `-fleet-workspace`, `-fleet-host`, `-fleet-listen` IP and port, and `-fleet-indexed` setting. If you originally used `serve`, preserve its database and `-fleet-dir`. Changing workspaces can hide devices and interrupt delivery. Recover the original settings before proceeding. Avoid issuing replacement grants to fix a missing list.
- **First receiver only.** Use the matching command below with the existing data directory. Replace the IP with a private interface on the console host. Replace `soc.internal` with a name or IP that reaches this interface from the endpoint and matches the receiver certificate. Confirm the route, port and clocks. Keep the console on loopback. A loopback receiver on the console host is unreachable directly from a separate machine.

**macOS or Linux installer**

```sh
"$HOME/.blue-soc/app/bin/bluesoc" start -home "$HOME/.blue-soc/data" -port 0 -fleet-listen 192.168.1.10:9443 -fleet-host soc.internal
```

**Windows x64 console** · Use 64-bit PowerShell only if you already installed a verified Lite package with this layout.

```powershell
& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite\data" -port 0 -fleet-listen 192.168.1.10:9443 -fleet-host soc.internal
```

These examples keep the default workspace `fleet-main`. The console gets a free port each time. Keep the TLS port stable. In Lite v0.2.0-rc.1 the welcome example uses `./private` and `fleet-office`. Copying it into an installed setup can open different data. If those were your actual original settings, keep them.

## Prepare the endpoint before issuing a grant

Obtain a verified agent package matching the server OS, CPU and Lite source revision. For RC2, verify the [matching source archive](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-source.tar.gz) against the [signed checksums](lite-preview.md#verify-the-files). Extract it on a separate build machine. Use Go, Node.js and Rust with rustup. The [build checks](../.github/workflows/agents.yml) pin the tested versions. In the directory containing `go.mod`, prepare the dependencies while online. The last command builds the Linux x64 package offline in a new directory named `installer`.

```sh
go mod download
go mod verify
rustup target add x86_64-unknown-linux-musl
node ops/agent/platform.mjs linux-amd64 installer
```

For ARM64, substitute `aarch64-unknown-linux-musl` and `linux-arm64`. If you need a single archive for the wizard, use Python 3.11 or later and run `python3 -I -B ops/agent/archive.py linux-amd64 installer .` with the matching target. Keep the printed digest for verification.

Transfer the output privately to an ordinary account on the server. Verify `SHA256SUMS` against a trusted copy obtained separately, then run `sha256sum -c SHA256SUMS` inside the package directory. Stop on any error. Keep platform protections enabled.

## Enroll and confirm delivery

1. Open the newly printed local console URL. Choose **Connect a server → Add server**. From the sample case, select **Fleet** and open the receiver workspace first. Confirm the receiver address, platform, a unique alias and **minimal**. Review the scope and grant authorization.
2. Choose **Create single-use grant → Download grant**. Transfer the file privately within ten minutes. Keep it out of chat, screenshots and logs.
3. On Linux follow the [installer steps](endpoint-install.md) in order. `check` verifies TLS. `enroll` registers the device and sends identity information. Delete all grant copies after success. `verify` sends a test and queued records. Review `run -dry-run` before explicitly starting `run`.
4. Confirm the device and a fresh `endpoint_health` record in **Live monitor**. Minimal sends identity and health without a process list. Registration and verification can increase the record count before a heartbeat. Under an approved process profile, `process_observed` means already visible. Look for `process_start` to confirm a new start.

## Stop or disconnect

Stop the foreground agent with **Ctrl+C**. For a persistent pause use `./tools/bluesoc-agent pause -state ./device` in the same package directory. Confirm success and inspect `./tools/bluesoc-agent queue -state ./device`. Pause blocks delivery too.

Before planned removal, keep the receiver running. If delivery is authorized and records remain, clear the pause with `resume`, then use `flush` and `queue` with the [same state](endpoint-install.md#what-stays-after-delivery). Leave collection stopped. Confirm `pending_records = 0` and `approximate = false`. Preserve device state if delivery fails.

Choose **Fleet → Certificate and settings → Revoke device** and confirm. Revocation blocks future deliveries and leaves accepted evidence intact. Remove the tools with the original installer only after revocation.
