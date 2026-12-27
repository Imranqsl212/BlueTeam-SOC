# Blue SOC 0.2.0 platform and source checks

Start with the [online demo](https://imranqsl212.github.io/BlueTeam-SOC/) or [install Lite](lite-preview.md). The console, optional TLS receiver and Team mode share a server executable. The [endpoint installer](endpoint-install.md) is built separately. It places an agent and a companion collector on an authorized device. Installing the tools does not start collection.

## Private RC3 service rehearsal · 22 December 2026

See the [verification record](STATUS.md) for the tested revisions. The services below require a matching local checkout or [private kit](private-install.md). They have no RC2 download. Each observation applies to a specific program and environment. Historical results for the public packages are separate.

| Environment | Lite services | Browser console | Team and private receiver | Linux agent and collector | Nginx exercise |
| --- | --- | --- | --- | --- | --- |
| macOS 15.1.1 ARM64 | NATIVE PASS, offline setup and RC2 rollback | NATIVE PASS, Chromium | NATIVE PASS, PostgreSQL 14, mTLS, isolated roles | NOT RUN on host | NATIVE PASS, private lab |
| Debian 12 ARM64 guest | CONTAINER PASS, single-site VPS | NOT RUN | CONTAINER PASS, Lite device receiver only. Team NOT RUN | CONTAINER PASS, both programs | CONTAINER PASS |
| Translated x64 on ARM64 | EMULATED, single-site VPS | NOT RUN | EMULATED, Lite device receiver only. Team NOT RUN | EMULATED, both programs | EMULATED |
| macOS Intel | BUILD ONLY | NOT RUN | NOT RUN | NOT RUN | NOT RUN |
| Windows x64 | BUILD ONLY | NOT RUN | NOT RUN | NOT RUN | NOT RUN |

- **Offline Lite**. At `2c521b1` the installed ARM Mac kit passed both current and dated imports in Chromium, exact request IDs across a restart and a restore to an independent directory. Debian ARM64 and translated x64 each passed 14 checks, including an RC2 upgrade on a copy, a new note and rollback. Each ran with one CPU, no host mounts and no external network. Both Mac archives, both Linux archives and the Windows ZIP were built. No Intel Mac or Windows runner was used for RC3.
- **Earlier macOS checks**. `75a9f1a` installed from an empty directory. The app, two stored observations and one paired order survived backup and restart. A separate restored RC2 copy accepted a new note while the original program, database and backup kept their digests. On `c35c82a` the [Team import](../tests/teamdemo/services-edge.mjs) recovered a nanosecond interval after restart. The browser ran on macOS, including narrow viewports. No physical mobile devices were used.
- **Linux**. At `9e12a87` each CPU passed five [node scenarios](service-input-agent.md), the guide commands, the explicit file-marker check and nine [VPS scenarios](service-vps.md). A13 used a real agent and collector, a TLS service and temporary storage. Four scenarios use bounded receiver callbacks. The full service scenario uses SQLite and the service API. An earlier installer supplied an upgrade fixture. Installation leaves collection stopped until the user explicitly approves a scope. The user service command was restarted directly. A systemd user manager, OS reboot and an independent machine remain **NOT RUN**.
- **Fleet and service verification**. At `64106bb` two ARM64 guests installed the earlier `c35c82a` agent kit and two analyst sessions on the ARM Mac followed a shared record. All 187 journal rows matched after a stopped restore. A separate [file comparison](service-integrity.md#verify-the-installed-linux-pair) with the same application and earlier node kit used a synthetic marker, the Custom profile and one guest. The earlier and later digests stay in Fleet. The latest authorized result reached the service and recovery left the analyst decision intact. See [the specific revisions](STATUS.md#fleet-file-review).
- **Local gateway**. The [Linux lab](service-gateway-linux.md) at `da9f548` ran eight checks on the staged programs and another eight on the extracted kit on each CPU. The x64 guest reached its 192 MiB memory limit, including the temporary filesystem and translation. Neither guest reported an out-of-memory kill. This is a single-route exercise on Nginx 1.31.11. There was no provider or production traffic.
- **Reproduction**. Use the [offline kit exercise](private-install.md#reproduce-locally), [paired Team guide](team-services.md), and [inert job definition](../ops/ci/services-native.yml) for independent OS validation. Publisher signing, Apple notarization and independent operational acceptance remain **BLOCKED**.

## RC2 checks on 22 December 2026

The five [published Lite kits](https://github.com/Imranqsl212/BlueTeam-SOC/releases/tag/v0.2.0-rc.2) and source archive identify revision `080669dc3fc9591f64a8bee89be3b62099e86e7b`. Later checks use those same binaries unless marked as source builds. The public demo comes from [Pages](https://github.com/Imranqsl212/BlueTeam-SOC/commit/86144b32efea441b67c3ec53e4f555c489dfcc36). Its responsive layout changed after packaging.

| Test environment | Web demo | Lite and browser console | Team | Fleet receiver | Endpoint agent | Process collector |
| --- | --- | --- | --- | --- | --- | --- |
| macOS 15 Apple Silicon | NATIVE PASS | NATIVE PASS | NATIVE PASS | NATIVE PASS, paired | BUILD ONLY | BUILD ONLY |
| macOS 15 Intel | NATIVE PASS | NATIVE PASS | NOT RUN | NATIVE PASS, loopback | BUILD ONLY | BUILD ONLY |
| Ubuntu 24.04 x64 | NATIVE PASS | NATIVE PASS | NATIVE PASS, paired | NATIVE PASS, paired | BUILD ONLY on host | BUILD ONLY on host |
| Ubuntu 24.04 ARM64 | NATIVE PASS | NATIVE PASS | NATIVE PASS, paired | NATIVE PASS, paired | BUILD ONLY on host | BUILD ONLY on host |
| Debian 12 x64, private guests on x64 | NOT RUN | NOT RUN | NOT RUN | NOT RUN | CONTAINER PASS | CONTAINER PASS |
| Debian 12 ARM64, private guests on ARM64 | NOT RUN | CONTAINER PASS, Lite API | NOT RUN | NOT RUN | CONTAINER PASS | CONTAINER PASS |
| Debian 12 x64 translated on ARM64 | NOT RUN | EMULATED, Lite API | NOT RUN | NOT RUN | EMULATED | EMULATED |
| Fedora 44 ARM64, private guest | NOT RUN | CONTAINER PASS, Lite API | NOT RUN | NOT RUN | NOT RUN | NOT RUN |
| Windows Server 2025 x64 | NATIVE PASS | NATIVE PASS | NOT RUN | NATIVE PASS, enrolled | NATIVE PASS, synthetic input | BUILD ONLY |
| Windows 11 ARM64 | NATIVE PASS, Chromium | NATIVE PASS, source and Chromium | NOT RUN | NATIVE PASS, loopback | NATIVE PASS, synthetic input | BUILD ONLY |

- **NATIVE PASS** means an exercise ran on the matching OS and CPU. This includes fresh hosted runners. **CONTAINER PASS** means it ran inside an isolated Linux guest with matching CPU. **EMULATED** indicates translation. **BUILD ONLY** gives no runtime credit for that payload. **NOT RUN** has no current observation. See the [component matrix](supported-platforms.md) for the narrower scope of these checks.
- **Web demo** covers the static HTML from disk and loopback. On Ubuntu x64 the public URL matched the reviewed HTML before each navigation and reload in all 12 exercises across three browser engines. **Lite** includes the packaged console and saved rule regression in Chromium, Firefox and WebKit on all five package targets. Narrow screens, keyboard, touch emulation and scaled layouts were exercised. Physical phones and Safari were not tested. Windows ARM64 ran a source build with a Chromium-based browser only and has no Lite download.
- **Installation** used empty application directories, isolated data and a runtime PATH without build tools. The [Windows checks](../.github/workflows/lite-windows.yml) cover 64-bit Windows PowerShell 5.1 and PowerShell 7, including interrupted startup, restart, port conflicts, refusal to replace existing data, backup, restore and cleanup. The [POSIX checks](../.github/workflows/lite-posix.yml) cover both Mac and Ubuntu architectures. RC1 migration and rollback used separate data copies on Apple Silicon, on both native Ubuntu architectures and in Debian and Fedora guests. On Apple Silicon and both Ubuntu architectures, reopening RC1 after a write to the RC2 copy preserved the original database and backup digests. The separate guest checks compared the original before reopening. RC1 had no Intel Mac or Windows package.
- **Team** used temporary PostgreSQL and SQLite stores. Linux used two enrolled clients and two browser sessions. macOS ARM64 also ran the four roles and the [timed workload](team-load.md). **Loopback** covers listener startup, grant creation and identity across restart. **Paired** includes mutual TLS delivery, replay, revocation and recovery. It does not establish wide-area availability.
- **Endpoint** setup passed native install, verify and removal on all six OS and CPU combinations. On both Windows architectures the agents checked a grant from a private file and from stdin over loopback TLS. The checks sent no records. Enrollment used stdin and verification added a second marker. On x64, the released Lite server also accepted an actual registration and connection test, kept the two original records through restart and blocked further delivery after revocation. These markers do not establish that a heartbeat or process event was observed. The Windows companion is written in Go. macOS payloads remained stopped. Only isolated Debian guests ran the Rust process sampler. One device used an explicit test process scope. The other used Minimal for identity and health. No physical endpoint, OS reboot or power loss was tested.
- **Boundaries**. The signed checksum list covers release files. Publisher code signing and Apple notarization remain **BLOCKED**. The [formal gate check](STATUS.md) reports **FAIL** for production distribution.

### Evidence by revision

Use these harness revisions to distinguish the source of a binary from the test that exercised it. The manual workflows use read-only repository permissions.

| Harness revision | Scope |
| --- | --- |
| [080669d](https://github.com/Imranqsl212/BlueTeam-SOC/commit/080669dc3fc9591f64a8bee89be3b62099e86e7b/checks) | Windows x64 fresh installation and public one-command install, Linux x64 source verification and Rust unit tests. The Windows agent stdin harness first failed here. |
| [bd47f3a](https://github.com/Imranqsl212/BlueTeam-SOC/commit/bd47f3ac21f4c30d29580d7be6066fb0555b6cbf/checks) | Published POSIX installer on four native targets. |
| [f069bd6](https://github.com/Imranqsl212/BlueTeam-SOC/commit/f069bd66c012f2a5deee046d70e299c25023bcbf/checks) | Source-built desktop, receiver smoke and endpoint setup on six native hosts. File and stdin grant checks passed on both Windows architectures after separating those checks. |
| [2b3dede](https://github.com/Imranqsl212/BlueTeam-SOC/commit/2b3dede2e5c83302dcf3465095032701e53659a5/checks) | [Browser journeys](../.github/workflows/lite-browser.yml) against published Lite, including the corrected 320 px demo layout. |
| [1bbb7d5](https://github.com/Imranqsl212/BlueTeam-SOC/commit/1bbb7d5e4d257194843576d3e9983858a73fc6ca/checks) | [Two-device lab](../.github/workflows/fleet-release.yml) on x64 and ARM64 Ubuntu. The server comes from the published Lite kit. The Linux agent and Rust collector are built from the matching RC2 source archive. |
| [be35574](https://github.com/Imranqsl212/BlueTeam-SOC/commit/be35574075a9241d39252b4a0cd1e56b9ab52968/checks) | Repeat the fresh POSIX install on four targets and migrate then roll back on all three with an RC1 kit. |
| [5925205](https://github.com/Imranqsl212/BlueTeam-SOC/commit/59252055ada5a18a1d1f2e57eb36b8f3b1ddc62f/checks) | [Public demo](https://imranqsl212.github.io/BlueTeam-SOC/) and local copy in Chromium, Firefox and WebKit, each at four viewport settings. |
| [bbd06f1](https://github.com/Imranqsl212/BlueTeam-SOC/commit/bbd06f1160a336101adb9b49ba66cc1f1f8681dc/checks) | [Windows x64 receiver](../tests/windows/receiver.mjs) using the released ZIP and an agent built from the published source. |

With the pinned browser engines installed, run `node tests/browser/static-demo.mjs firefox` to exercise the local page. For the optional public check, add `--published`. This allows only GET navigation to the exact Pages URL and refuses redirects or changed content. The default test needs no network access beyond loopback.

<details>
<summary>Earlier local checks on 19–20 December 2026, before the RC2 native runners</summary>

A **PASS** applies only to the operation named in a cell. **NOT_RUN** means this review has no runtime result for that component on the specified host. A build checks the format, architecture and bytes of the binaries. It cannot establish that they start on the destination OS.

| Environment | Lite server and CLI | Team server | Browser console | Offline installer | Agent | Collector |
| --- | --- | --- | --- | --- | --- | --- |
| macOS 15.1.1, Apple Silicon | PASS, startup, backup, restore and file sync | PASS, temporary PostgreSQL, Fleet restart and restore | PASS, Chromium 159.0.8154.107 | PASS, install, verify and remove | NOT_RUN | NOT_RUN |
| macOS Intel | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN |
| Linux arm64, Debian 12 container | PASS, Lite HTTP and restart | NOT_RUN | NOT_RUN | PASS | PASS, guest loopback mTLS | PASS, selected process |
| Linux amd64, translated in a Debian 12 arm64 container | PASS, Lite under translation | NOT_RUN | NOT_RUN | PASS, translated | PASS, translated | PASS, translated |
| Windows amd64 | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN |
| Windows arm64 | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN | NOT_RUN |

The Linux Lite checks started the static server as an unprivileged user in a network-isolated Debian guest. Each build served the eight-event sample and a separate eight-record import, delivered eight SSE frames, rejected duplicate insertion and resumed after cursor four following a restart. HTTP response bytes were compared with the input. The guest did not run Chromium or the separate `soc-observe` binary. The x86-64 executable ran under translation on ARM64.

On 20 December 2026 UTC, the local kit quickstart passed against `public/SHA256SUMS` SHA-256 `0a8975e456df4d672cddfd9f779908e30f9f43d0882749efe0e9db35f70109c5`. An isolated Debian 12 ARM64 guest with x86-64 translation and no external networking verified the checksum list, returned eight events and three alerts, stopped on SIGINT and reopened the local database. The runner reported 8.350 seconds. The server SHA-256 was `939ff31c7291eff124bc55188229bceca8ce1757288b123668e993212b6e6d17`; the quickstart probe SHA-256 was `919047bfa0876e07bb8a3911da4adc47d62a604f1ab0ae68cf60243fa46d539f`. This exercise had no native Linux x64 runner.

All six **endpoint** archives passed local build and read-back checks. Linux and macOS use a Rust collector. Windows uses a Go companion. The two macOS packages are named `darwin-arm64` and `darwin-amd64` in the build tools. Fleet uses `macos`. The installer test on Apple Silicon did not launch either payload. Windows queue and selection tests used synthetic probes. Windows ACLs, PowerShell enrollment and native process access were outside that earlier exercise.

Both Linux exercises used Docker Desktop with a non-root account, no added privileges, no host mounts and external networking disabled. The [upgrade test](../tests/agentlab/upgrade_linux_test.go) used a real TLS receiver, grant registry and record decoder with an in-memory test sink. Both targets exercised first contact, refusal of a reused grant, a delivery outage, replay, pause and resume, certificate rotation, revocation and removal. The receiver ran in the guest. The [separate Team exercise](../tests/teamupgrade/versions.mjs) used a server on macOS, disposable PostgreSQL and an older Linux agent.

The installed-pair Team exercise on 20 December used two isolated Linux ARM64 guests. A local loopback relay carried mutual TLS traffic from the guests to a disposable Team deployment. Each guest had no external networking or host mounts. Two browser sessions saw the selected synthetic process. The exercise covered interrupted delivery, recovery, duplicate replay, certificate rotation, revocation of one device and removal of both installations with device state preserved. This exercise covers a controlled guest path. It does not establish connectivity on a physical remote network.

Host limits matter. There was no native x86-64 Linux, Windows or Intel Mac runner in this lab. The development Mac was excluded from endpoint sampling. Native Windows and macOS collector execution are **NOT_RUN** in this review. Independent physical machines, power loss and OS reboot remain **NOT_RUN**. The installer creates no background service or login item.

</details>

## Connect a device

For an installed console, [reuse the original data and receiver settings](fleet-quickstart.md). The console and TLS receiver have separate addresses. For a fresh single-machine lab only, run this from an unpacked POSIX Lite directory.

```sh
./bin/bluesoc start -home ./private -fleet-listen 127.0.0.1:9443
```

For a separate authorized device, replace the loopback address with a private IP assigned to the server. Set `-fleet-host` to a private name or IP reachable from the device, without a scheme or port. The advertised name must match the certificate. Keep the listener port stable. The console stays on loopback. A loopback address entered on a remote device reaches that device itself.

1. In **Fleet → Add server**, select the OS, CPU, profile and a unique alias. Verify the unsigned archive against a SHA-256 obtained independently. The bundled `SHA256SUMS` checks internal consistency. A digest supplied with a package cannot prove the publisher's identity.
2. Follow the [platform commands](endpoint-install.md). Use a private grant file or protected stdin. Keep grants and identities out of command arguments, tickets, screenshots and exports. A grant lasts ten minutes. A replacement invalidates the unused grant for the same workspace and alias.
3. `check` verifies TLS without sending the grant. `enroll` creates the identity and attempts registration. Agent `verify` sends a test marker and any pending records. Installer `verify` checks local files only. Neither check establishes that sampling is active.
4. Review `run -dry-run` and the selected sources. Only remove `-dry-run` after agreeing to collection. Confirm a fresh health record, the device ID and a record from the intended source. An initial process observation means the process was already visible at the poll.

### Reproduce an interrupted enrollment

With the build dependencies and Chromium installed, run `make verify-fleet-recovery` from source. It uses an isolated Lite database, two browser pages and a [synthetic TLS client](../tests/fleetlab/recovery/main.go). It requests two invitations for one alias, rejects the replaced grant and checks status after a dropped request. A temporary database trigger refuses the audit write after saving a label change. This exercise does not start a collector. Keep it separate from the two installed Linux guests in `make verify-team-installer`.

### Local choices

| Profile | What the receiver can see |
| --- | --- |
| Minimal | Device ID, alias, observation time, sequence, OS, architecture, version, profile, heartbeat, source visibility, process scope, count and errors. Logical CPU count, collector uptime, user and system CPU time and peak memory where available. No process inventory or optional sources. |
| Standard | Minimal plus an explicit process selection. Short name, PID, start marker, observations and sampled transitions. Linux and Windows also report available pairs of total and idle CPU ticks, total and available RAM, and total and available capacity on the state volume. These may cover the whole host. macOS marks aggregate counters unavailable. |
| Advanced | Standard plus individually selected files. On Linux and macOS the Rust collector also accepts selected log and Debian package exports. Linux supports optional TCP metadata across the network namespace. |
| Custom | Minimal plus the local choices enabled for that OS. Windows permits an optional single PID. Windows file checks require Advanced. Linux and macOS allow selected files, log and package exports. Explicit network and aggregate system metrics require Linux. |

Use an ordinary account. Review `run -dry-run` with the exact options before activation. It checks the selection without opening the specified inputs. Confirm access independently. The default interval is five seconds. The agent accepts `-interval` from `500ms` to `1m`. Polling can miss brief processes. A disappearance indicates loss of visibility in the selected scope.

Use `-process-scope single:PID` to report one process without a parent identity or descendant records. The selection retires on exit or detected PID reuse. A fresh run selects anew, so recheck the PID. Linux `pid:PID` includes descendants and their parent IDs and suppresses the root's parent. Linux and macOS `all` selects every visible process. Parent PIDs can appear even when their matching identity is unavailable. The collector excludes process command lines and keystrokes.

**PID selection does not restrict other sources.** Choose regular files outside device state and credential storage. Review their contents first. Path restrictions cannot classify sensitive data. The [record schema](../endpoint/SCHEMA.md) describes the resulting rows.

- Agent file checks require absolute paths. They read contents locally and report the path, size, modification time and SHA-256, or the path and an error. Linux and macOS allow up to 64 files of at most 16 MiB each per poll. Windows Advanced allows eight distinct local files of at most 2 MiB each with at least 30 seconds between checks.
- The collector reads a selected log export from the beginning and resumes at a private cursor. Recognized lines in that export can disclose SSH outcomes and source IPs, systemd unit names and changes, and selected denial and audit actions. The collector omits raw lines and SSH usernames. Timestamps reflect observation.
- A selected Debian status export provides package names, versions, architectures and inventory changes. Both export types can describe a different system from the reporting device.
- Linux TCP polling covers established connections across the network namespace. It reports addresses, ports and sampled changes without packet payloads or process attribution.

### Find a failed step

| Symptom | Check and recover |
| --- | --- |
| Listener fails to start | Check that the private IP belongs to the server and the port is available. Restore the expected endpoint before retrying existing devices. |
| Receiver unreachable | Wake the server, check private DNS, route and port from the enrolled network. The foreground agent retries temporary delivery failures. |
| Certificate or name mismatch | Verify the advertised name, original CA, clock and trusted grant. Keep TLS validation enabled. |
| Wrong OS or CPU, expired or used grant | Confirm the installer target and check whether Fleet already registered this device. Request a fresh grant if needed. Preserve any existing state. |
| Registration succeeds but no activity appears | Check for an explicit foreground run and an available selected source. Fleet marks a valid device online for 45 seconds after contact. A recent receipt can precede the first health sample. |
| Offline queue grows | Inspect `queue -state ./device`. Check the pending count, oldest pending time and pressure. A busy writer can make the report approximate. An unavailable source or paused collector can leave gaps. |
| Certificate revoked | Stop the agent. Preserve pending records and contact the Fleet administrator. Revocation prevents further delivery. |

Choose a 1–63 character alias starting with an ASCII letter or digit. Further characters may also include `_`, `.` and `-`. A device can have one group and up to 16 distinct nonempty tags. Each label allows up to 64 UTF-8 bytes, without control characters or leading or trailing spaces. The Fleet filter searches loaded rows by alias, OS, status, group or tag.

A workspace administrator can set a target version by OS and architecture. `unmanaged` means no target, `unknown` means comparison was unavailable, and `upgrade`, `current` or `newer` compares the reported version with the target. This setting never installs software. See the [version and authorization tests](../internal/app/fleet_version_test.go).

## Stop, recover and update

At enrollment, `-queue-mib` accepts whole numbers from 1 to 64. The default and legacy limit is 8 MiB. The private device directory retains identity and credentials, a receipt watermark and `collector/spool.jsonl`. Pending records survive restarts without time expiry. When the queue fills, sampling pauses and a waiting in-memory sample can be lost on shutdown. A single oversized sample can fail. `unpublished_sequences` counts reserved numbers above the receipt without retained rows. It cannot measure missed activity.

The next successful append drops acknowledged rows. A zero pending count can still leave local bytes after `flush`. The server retains original records and converted events without scheduled expiry. [Lite workspace removal](retention.md) requires explicit confirmation. [Team history cleanup](team-retention.md) preserves event evidence, including the shared Fleet journal. Uninstalling the tools and revoking the device leave the server records and backups intact.

Use Ctrl+C to stop the foreground run. A confirmed `pause` persists across agent restarts and blocks collection, delivery, verification and rotation. If the stop is unconfirmed, stop the foreground run and check the queue again. `resume` only clears the block. A separate explicit run is required.

| Operation | Procedure | Evidence |
| --- | --- | --- |
| Same-version copy | Use a fresh destination and verify both pairs. Extra files prevent removal. | Exercised separately for both Linux targets. |
| 0.1.0 to 0.2.0 | Stop the old pair. Drain if authorized. Back up its private device directory. Run the new setup with `update -from ./tools -dir ./next` and verify the new directory. | Distinct Linux binaries. One pending marker survived a failed install and was replayed byte-for-byte. |
| Interrupted update | Use `recover -from ./tools -dir ./next` on the new setup. It retries an absent destination or verifies an already complete one. Keep unexpected contents for review. | Both Linux targets passed interruption before publication and a repeated recovery. |
| Rollback | Stop the new pair, explicitly clear any pause, drain with `flush` and confirm zero pending on a stable queue. Verify the original pair and reuse the current device state with one pair at a time. | Both Linux tests preserved identity across a certificate rotation and rollback. Version 0.1.0 ignores the new pause and queue settings. |
| Removal | Stop, reconcile pending data, revoke the device, then remove each pair using its matching installer. Retain private state until its records are accounted for. | Removing binaries leaves local state and delivered records intact. |

Keep server evidence and receiver state together. For a live Team installation use the [Team recovery procedure](team-recovery.md). Replacing the endpoint binaries cannot recover an inconsistent server backup.

## Local sources

The [reader registry](../internal/readers/manifest.go) contains seven profiles. Each row below passed a synthetic example conversion, import, local file commit and resumed local polling. These are controlled exports. No external vendor account, cloud API, router or live log daemon participated.

| Profile | Tested projection | Example rows | File import | Local follow |
| --- | --- | ---: | --- | --- |
| `sysmon` | Event ID 1 process creation JSON | 2 | PASS | PASS |
| `wazuh` | Filtered alert JSON containing decoded Sysmon creation | 1 | PASS | PASS |
| `auth` | RFC3339 SSH success and failure lines | 2 | PASS | PASS |
| `zeek` | Connection JSON with TCP or UDP endpoints | 2 | PASS | PASS |
| `suricata` | EVE alert JSON | 2 | PASS | PASS |
| `cloudtrail` | Management events, one object per line | 2 | PASS | PASS |
| `endpoint` | Blue SOC schema 1 JSONL | 1 | PASS | PASS |

Lite `sync` previews one page. Add `-apply` to commit and `-follow` for foreground polling of the named export. The [connector tests](../internal/app/connectors_astra_test.go) check partial lines, temporary disappearance, retries, malformed rows, truncation, changed prefixes and restart. The cursor validates a content prefix. A replacement with the identical committed prefix can resume. A conflicting prefix stops the reader. Review a rotated source before selecting a new alias. Converted exports retain the original record and its digest, so treat the workspace as sensitive. See the [local connector](connector.md) for file and page limits.

To repeat the reader and file checks from the repository root with the Go dependencies available locally, use the bundled synthetic inputs.

```sh
go test -mod=readonly -count=1 -run '^TestManifests$' ./internal/readers
go test -mod=readonly -count=1 -run '^TestConnectorImportAndFollow$' ./internal/app
```

For a VPS or VM, install on an authorized supported guest or supply a matching export. A container sees only its permitted namespaces and files, though aggregate counters may reflect the host. Kubernetes has no automatic cluster discovery or native watch in this preview. Supply an explicitly selected workload export. For cloud activity, project CloudTrail management records before import. For network devices and routers, supply a matching Zeek or Suricata sensor export. The readers do not poll devices, acquire packets or subscribe to vendor APIs.

## Reproduce the native checks

Use disposable hosts and a fresh checkout with approved dependencies. The [platform workflow](../.github/workflows/agents.yml) lists Go, Node and Python versions. Prepare the matching Rust 1.88.0 target for Linux or macOS and the Go module cache first. Use a separate clean checkout per target. Stop on an error.

On native Linux or macOS, run the following from the repository root. Linux requires the corresponding Rust musl target. The setup smoke runs install, verify and remove without starting the payloads.

```sh
target="$(go env GOHOSTOS)-$(go env GOHOSTARCH)"
node ops/agent/platform.mjs "$target" installer --smoke
python3 -I -B ops/agent/archive.py "$target" installer .
go test -mod=readonly -count=1 ./cmd/bluesoc-agent ./cmd/bluesoc-setup ./internal/privatefs ./internal/wincollector
```

On a Windows x64 or arm64 test host with native tools and local NTFS, use PowerShell. The first Go exercise uses synthetic loopback registration and verification. The installed-pair checks run on both Windows architectures.

```powershell
$target = "windows-$(go env GOHOSTARCH)"
node ops/agent/platform.mjs $target installer --smoke
python -I -B ops/agent/archive.py $target installer .
go test -mod=readonly -count=1 -timeout=6m -run '^TestWindows' ./cmd/bluesoc-agent ./internal/fleet ./internal/readers ./internal/wincollector ./internal/privatefs
```

For the additional Windows file and stdin exercise, keep the freshly built `installer` directory and use PowerShell 7.

```powershell
$env:BLUESOC_TEST_PWSH = Join-Path $PSHOME 'pwsh.exe'
go test -tags=bluesoc_installed -mod=readonly -count=1 -timeout=3m -v ./tests/agentlab
```

For Linux cross-version testing on Docker Desktop, use two independently trusted archives for the same architecture and their lowercase SHA-256 values. The [test harness](../tests/agentlab/upgrade.py) requires the local `desktop-linux` context and the cached `rust:1.88-slim-bookworm` image. It runs the pair and the selected test process only inside an isolated guest.

```sh
python3 -I -B tests/agentlab/upgrade.py "$OLD_ARCHIVE" "$OLD_SHA256" "$NEW_ARCHIVE" "$NEW_SHA256"
```

For server checks, build the web client before the CGO-enabled server, then use `node tests/agentlab/desktop.mjs ./bluesoc` or `node tests/agentlab/desktop.mjs ./bluesoc.exe`. This checks two launches, SQLite, a loopback receiver and grants. It enrolls zero devices. The [verification workflow](../.github/workflows/verify.yml) separately covers the browser, temporary Team database, Rust tests, Go race detector, attribution and package contents. Workflow definitions and syntax checks do not establish a hosted result.
