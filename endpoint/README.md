# Blue SOC endpoint collector

This crate implements the opt-in **Linux and macOS** collector. It writes a
bounded local queue. The [paired agent](../docs/endpoint-install.md) handles
single-use enrollment, the device key and certificate, delivery to the Fleet
receiver over mutual TLS, retries and receipts. Windows uses a separate
[Go companion](../internal/wincollector/collector.go). The installer places
the binaries together without creating a service or starting collection.

Use an ordinary account and a dedicated private directory. The collector
does not execute commands, open a listener or elevate privileges. Review
the selected files and their contents before use. Path restrictions cannot
identify arbitrary secrets. File paths, hashes, program names and network
addresses may themselves be sensitive.

For an enrolled device, use only the paired agent to operate its queue.
Enrollment attempts to send a registration record. Agent `verify` sends a
connection marker and any pending records. Neither command samples
processes. Review `run -dry-run` before starting a foreground run.

## Standalone commands

These examples use a separate, local state directory on an authorized test
machine. No enrollment or delivery occurs. Choose your own private paths.

Initialize an operator-selected private state directory.

```sh
cargo run --manifest-path endpoint/Cargo.toml -- \
  --init --state /private/path/blue-soc-endpoint --device-alias lab-mac-01
```

Collect one poll, or continue polling until SIGINT/SIGTERM.

```sh
cargo run --manifest-path endpoint/Cargo.toml -- \
  --once --state /private/path/blue-soc-endpoint

cargo run --manifest-path endpoint/Cargo.toml -- \
  --run --state /private/path/blue-soc-endpoint --interval-ms 5000 \
  --watch-file /explicit/path/to/important.conf
```

Inspect local state without displaying file contents or telemetry records.

```sh
cargo run --manifest-path endpoint/Cargo.toml -- \
  --status --state /private/path/blue-soc-endpoint
```

The original explicit one-shot interface remains available for local
experiments.

```sh
cargo run --manifest-path endpoint/Cargo.toml -- \
  --once --output /private/path/endpoint.jsonl
```

That compatibility mode uses an unregistered identity and is not suitable for
backend enrollment or multi-device ingestion.

## Data collected

All records carry device ID, alias, observation time and sequence. For exact
fields and supported values see the [schema](SCHEMA.md).

- **Minimal** is the default. Health includes OS, architecture, version,
  profile, source status, process scope, count and errors, logical CPU count,
  collector uptime, user and system CPU time and peak memory where available.
  It does not sample processes, TCP, user files, package or log exports.
- **Standard** requires an explicit process scope. On Linux it also includes
  available total and idle CPU ticks, total and available RAM and storage on
  the queue filesystem. These may reflect the whole host. On macOS these
  aggregate counters are unavailable.
- **Advanced** adds individually selected sources to Standard.
- **Custom** adds only selected sources to Minimal. Process scope and Linux
  `--system-metrics` are optional. For compatibility, `--watch-file` alone
  selects Custom without enabling processes or aggregate metrics.

`--process-scope single:PID` selects one process without enumerating the
inventory. Linux reads its procfs entry. macOS uses a targeted libproc
query. These APIs can return parent information that the collector discards
before recording the sample. The selection retires on exit or detected PID
reuse. Recheck the PID before restarting. Linux `pid:PID` follows a root
and its descendants and omits the root's parent. On Linux and macOS, `all`
polls every visible process and can include a parent PID even if its identity
is unavailable. Process records include the short name and start marker.
They exclude command lines and environment variables.

Polling can miss short processes. Exits mean disappearance from scope.
Visibility depends on permissions. A failed poll reports an error and keeps
the previous baseline. Rust limits a snapshot to 4,096 processes and one
poll to 1,024 lifecycle records. When a valid snapshot exceeds the latter
limit, it becomes the new baseline without emitting those lifecycle records.
Health marks the gap.

### Optional sources for Advanced and Custom

These inputs are independent of PID scope. Use only approved regular files
with one link outside credential and device state directories. A selected
export can originate on another machine. Systemd and package records describe
the export contents, even when the collector runs on macOS.

- `--watch-file` reads up to 64 named files of at most 16 MiB each per poll.
  It reports initial or changed path, size, modification time and SHA-256,
  or the path and an error. File contents stay local.
- `--system-log` starts at the beginning of one selected export. It reads up
  to 1 MiB per poll and processes up to 1,024 complete lines, each at most
  16 KiB. Recognized SSH outcomes and IPs, systemd unit changes and kernel
  or audit actions are recorded without raw lines or SSH usernames.
- `--package-db` reads a Debian status export of up to 16 MiB. It reports
  names, architectures, versions and changes for up to 4,096 package and
  architecture pairs listed as installed in that export.
- Linux `--network` reads up to 2 MiB each from the IPv4 and IPv6 TCP tables
  for the visible network namespace. Up to 4,096 distinct established
  endpoint pairs produce sampled changes in IPs and ports without payloads
  or process attribution.

Process, file, network and package baselines live in memory. Restarting
produces fresh observations. The log cursor persists across restarts.

## Private state and bounded buffering

Choose a private parent and a dedicated state directory. On Unix it belongs
to the effective user with mode `0700`. The collector uses private files
(`0600`) and rejects symlinks and multiply linked files. It stores the
device ID and alias in `device.conf`, a durable `sequence`, `collector.lock`
and `spool.jsonl`. Standalone initialization generates a random 128-bit ID
unless a server-issued ID is supplied. A local lock prevents concurrent
collector writers. Sequence reservation before atomic replacement can
leave gaps after interruption.

Log selection also stores `log.cursor` with the file identity, byte position
and a SHA-256 digest of up to 4 KiB before that position. A rotation,
truncation or changed anchor requires review. In reliable mode, a temporary
`log.pending` stores the next cursor, two row hashes and a checksum for
interruption recovery.

- Standalone mode defaults to 1 MiB. The state-mode `--max-bytes` range is
  4 KiB to 64 MiB. The legacy Minimal-only output mode permits 128 bytes
  as its lower limit. By default the oldest complete rows roll off at capacity.
- The agent uses `--reliable` with a queue of 1 to 64 MiB, default 8 MiB.
  Pending rows persist without time expiry. The agent writes the highest
  acknowledged sequence to `ack`. The next successful append removes that
  prefix. A full queue pauses continuous sampling. An oversized sample
  fails, and stopping while full can lose the waiting in-memory sample.
  A zero pending count can still leave acknowledged rows on disk.

## Shutdown and removal

SIGINT and SIGTERM request a stop. A paired agent also uses a dedicated
pipe to signal shutdown. The loop checks for stop during interval and
queue waits. An in-progress read may take longer. No login item or scheduled
task is created. For enrolled devices, follow the [stop, drain, revoke and
remove steps](../docs/endpoint-install.md). Removing the pair leaves
identity and buffered data intact. Deleting the dedicated state directory
loses both. Delivered records have no automatic time expiry.

## Verification scope

A Linux ARM64 exercise used two temporary unprivileged guests with no host
mounts or external guest networking. A loopback relay connected each agent
to an isolated Team workspace. The exercise covered installation, enrollment,
a selected synthetic process in the guest, visibility in two browser
sessions, queue recovery after interrupted delivery, duplicate replay,
certificate rotation, revocation of one device and removal of both pairs.
Both private state directories remained intact. This covers the tested
Linux build and inputs. It does not validate every profile or a remote
physical network.

Native macOS and Windows collector execution are **NOT_RUN** in this review.
An earlier standalone macOS check covered a prior local-only implementation.
The Rust crate has no third-party dependencies. The declared Rust 1.66
minimum remains unverified. See the [platform checks](../docs/PLATFORMS.md)
for the component and platform boundaries.
