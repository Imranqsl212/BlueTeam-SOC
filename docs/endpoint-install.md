# Connect an authorized endpoint with Blue SOC Agent 0.2.0

The [Lite release](lite-preview.md) supplies a receiver. Before creating a grant, build the separate endpoint installer from the matching source. See the [Linux instructions](fleet-quickstart.md#prepare-the-endpoint-before-issuing-a-grant) or the [native commands for Windows and macOS](PLATFORMS.md#reproduce-the-native-checks). Windows uses a Go companion. Linux and macOS require Rust. These local builds are unsigned. Use an isolated machine first. Match the OS and CPU to the installer. On Intel or AMD 64-bit choose amd64. On Apple Silicon choose arm64. Verify SHA256SUMS against an independently trusted copy before executing files. On Linux run `sha256sum -c SHA256SUMS`, on macOS run `shasum -a 256 -c SHA256SUMS`, and on Windows compare `Get-FileHash .\bluesoc-setup.exe -Algorithm SHA256` with the matching entry. Do not bypass platform protections.

1. In Fleet choose **Add server**, the target OS, CPU and a unique alias. Start with **minimal**. Review the data notice, approve and download the single-use grant. It expires 10 minutes after issuance. Issuing another grant for the same alias in the same workspace cancels the previous unused grant. A loopback receiver needs the same host or an isolated relay.
2. Transfer the grant and the verified installer over a trusted channel into a fresh private directory. Use an ordinary account. Keep this directory separate from user documents. On Windows use a fixed local drive with persistent access controls, such as NTFS. Avoid network paths, junctions and symbolic links. Let the installer create `tools` and the agent create `device`.
3. Follow Fleet's instructions one line at a time. Stop on any error. Replace the example filename below with the actual grant. No command contains the token.

**Before you run these commands**, review what leaves the device. The installer starts neither program. The agent's `check` verifies the receiver over TLS without sending the grant. `enroll` sends the grant, saves the device identity and immediately attempts to deliver an `endpoint_registration` record with the device ID, alias, timestamp, sequence, OS, architecture and collector version. The agent's `verify` adds a `connection_test` record and attempts to send all pending records. These steps do not sample processes. `run -dry-run` describes collection locally without contacting Fleet or opening selected inputs. The examples use Minimal. For Standard or Advanced, include a process scope in both the dry run and real run.

Linux and macOS

```sh
chmod 600 enroll-edge-01.json
./bluesoc-setup install -dir ./tools
./bluesoc-setup verify -dir ./tools
./tools/bluesoc-agent check -grant enroll-edge-01.json
./tools/bluesoc-agent enroll -state ./device -grant enroll-edge-01.json
./tools/bluesoc-agent verify -state ./device
./tools/bluesoc-agent run -state ./device -dry-run
```

Windows PowerShell

```powershell
.\bluesoc-setup.exe install -dir .\tools
.\bluesoc-setup.exe verify -dir .\tools
Get-Content -Raw -Encoding UTF8 .\enroll-edge-01.json | .\tools\bluesoc-agent.exe check -grant -
Get-Content -Raw -Encoding UTF8 .\enroll-edge-01.json | .\tools\bluesoc-agent.exe enroll -state .\device -grant -
.\tools\bluesoc-agent.exe verify -state .\device
.\tools\bluesoc-agent.exe run -state .\device -dry-run
```

Delete the grant after enrollment. Review the dry run, then repeat the last line without `-dry-run` only after authorizing collection. Watch for the first health sample in Fleet.

## Choose what leaves the device

The grant sets the profile. The operator selects each source locally. Run as an ordinary user with access only to approved inputs. The default poll interval is five seconds. Set `-interval` from `500ms` to `1m` if needed. Every record carries the device ID, alias, observation time and sequence.

| Profile | Data sent to the enrolled receiver over mutual TLS |
| --- | --- |
| Minimal | Health with OS, architecture, collector version, profile, source status, process scope, count and errors. Logical CPU count, collector uptime, user and system CPU time and peak memory where available. Process inventory and optional sources are off. |
| Standard | Minimal plus a required process scope. Linux and Windows also report total and idle CPU ticks, total and available RAM and storage on the state volume when available. These counters can cover the whole host. They are unavailable on macOS. |
| Advanced | Standard plus individually selected files. Linux and macOS also allow selected log and package exports. Linux allows TCP metadata. |
| Custom | Minimal plus an optional process scope. On Linux and macOS, file, log and package checks are optional. Linux also allows `-system-metrics` and `-network`. Windows Custom allows only an optional single PID. |

Use `-process-scope single:123` with an approved PID in place of 123. This reports a short process name, PID, start marker and changes in visibility. It excludes parent and descendant records and retires after exit or detected PID reuse. Recheck the PID before every restart. Linux `pid:123` includes descendants and their parent IDs. Linux and macOS `all` selects every visible process and can expose parent IDs even without a matching parent record. Polling can miss short processes. The first poll records observations. Process command lines and keystrokes are excluded.

Optional inputs are independent of process scope. Choose only approved regular files outside credential storage and device state. File names alone cannot identify secrets. Review the contents before enabling a source.

- Give one absolute path per `-watch-file`. The collector reads contents locally and reports the path, size, modification time and SHA-256, or the path and an error. Linux and macOS check up to 64 files of at most 16 MiB each per poll. Windows Advanced checks up to eight distinct local files of at most 2 MiB each with at least 30 seconds between checks.
- `-system-log` starts at the beginning of a selected export and resumes from a private cursor. It reports recognized SSH outcomes and source IPs, systemd unit changes and kernel or audit actions only where those lines appear in the export. Raw lines and SSH usernames stay local.
- `-package-db` reports names, versions, architectures and changes for packages marked installed in a selected Debian status export. Both log and package exports may describe another machine.
- `-network` reports established TCP addresses, ports and changes across the Linux network namespace. It captures no payloads and assigns no connections to processes.

## What stays after delivery

The private device directory holds the identity and key, queue settings, receipt and records in `collector/spool.jsonl`. Its queue defaults to 8 MiB, including older installations. Append `-queue-mib 16` to **enroll** only for a different limit. Use a whole number from 1 to 64. Pending records survive restarts without time expiry. A full queue pauses sampling. Stopping can lose the waiting in-memory sample and an oversized sample can fail. The next successful append removes acknowledged rows, so a zero pending count can still leave records on disk.

The server retains delivered events and their original records without automatic expiry. Lite supports explicit workspace removal. Team history cleanup preserves event evidence. Revocation and uninstall leave server records and backups intact.

**Before an upgrade or planned removal**, stop the foreground agent with Ctrl+C. The `queue` command only reads local state. If records are pending and delivery is authorized, clear any local pause with `resume`, leave collection stopped and use `flush` while the certificate is still active. Check the queue again for `"pending_records": 0` and `"approximate": false`. Preserve the device directory if delivery fails. Revocation blocks further delivery.

| Step | Windows PowerShell | Linux and macOS |
| --- | --- | --- |
| Inspect the queue | `.\tools\bluesoc-agent.exe queue -state .\device` | `./tools/bluesoc-agent queue -state ./device` |
| Pause locally | `.\tools\bluesoc-agent.exe pause -state .\device` | `./tools/bluesoc-agent pause -state ./device` |
| Clear a local pause | `.\tools\bluesoc-agent.exe resume -state .\device` | `./tools/bluesoc-agent resume -state ./device` |
| Send pending records | `.\tools\bluesoc-agent.exe flush -state .\device` | `./tools/bluesoc-agent flush -state ./device` |

A confirmed pause stops the foreground pair and persists across restarts. It blocks collection, delivery, verification and rotation. If stop is unconfirmed, use Ctrl+C and repeat the pause. Inspect the queue from a second terminal. Reserved sequence numbers can include unwritten records. They do not establish how many events were missed. Resume clears the pause without launching anything. Repeat the scope review before restarting.

To update from 0.1.0 or 0.2.0, keep the private state outside `tools`. Stop and drain the old pair. Use the verified **new** installer with `update -from ./tools -dir ./next`, then `verify -dir ./next`. If interrupted, use the same installer with `recover -from ./tools -dir ./next`. If the target differs, keep both folders and choose a fresh target. Use the same device state with only one pair at a time. Confirm the new version in Fleet after a successful delivery. For rollback, stop, drain, then return to the verified original pair. Agent 0.1.0 ignores the pause marker and uses its original queue limit. Keep both installers for removal.

For removal, stop the agent and revoke its device in Fleet. Run the corresponding installer with `remove -dir ./tools`. Only the original, unmodified pair and manifest qualify. Separately remove only the dedicated device directory when no pending records are needed. No scheduled task, service or login item is installed.
