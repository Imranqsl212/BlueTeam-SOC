# Build and check the private Linux node kit

The [operator guide](service-input-agent.md) needs only the verified kit.
These commands are for a development machine. Use the project's matching Go,
Node.js, Rust and Python 3.11+ tools, a populated Go module cache and the
appropriate Rust musl target. Select `linux-arm64` with
`aarch64-unknown-linux-musl` or `linux-amd64` with `x86_64-unknown-linux-musl`.
Both builds are offline. The existing platform builder creates the matched
Go agent, Rust collector and setup. The additional kit contains setup with
the embedded pair, a service launcher for Minimal and Custom, a Minimal
user-unit example, installation and [Fleet](service-input-fleet.md) guides
in English and Russian, a manifest, notices, licenses and checksums.
Run the blocks in one shell. Stop on any error. This example keeps the
Cargo target directory outside both checkouts. Without `CARGO_TARGET_DIR`
the platform builder writes to `.work/endpoint-build` in its checkout.

```sh
umask 077 &&
target=linux-arm64 &&
out=$(mktemp -d) &&
out=$(cd "$out" && pwd -P) &&
export CARGO_TARGET_DIR="$out/cargo-target" &&
node ops/agent/platform.mjs "$target" "$out/current" &&
python3 -I -B ops/service-input/package.py build "$target" "$out/current" "$out" &&
kit="$out/blue-soc-node-$target.tar.gz" &&
digest=$(awk '{print $1}' "$kit.sha256") &&
python3 -I -B ops/service-input/package.py verify "$kit" "$digest" &&
python3 -I -B tests/serviceinput/test_package.py
```

The last local digest is suitable for checking a build you made yourself.
For an externally supplied package verify it against an independent digest.
The kit verifier reads the fixed archive layout without extracting supplied
paths. It rejects mismatched metadata, payloads and archives with extra data.
Publish no files from the temporary build directory automatically.

The node builder checks the agent, collector and installer for common local
build paths before writing a kit. Rebuild the matched set if it refuses
a file. Do not edit a payload after embedding it in the installer.
Verifying an earlier archive still checks its original layout and digests.
That does not confirm that every local path was removed from earlier builds.

## A13 in a fresh guest

Use a local Unix-socket Docker context and a cached `debian:bookworm-slim`
image without volumes. Set `PREVIOUS_CHECKOUT` to a separate, verified copy of
the previous source. The reference run uses RC2 follow-up revision
`b4cc544d0ad0c0bbb1c36553d9d9442f740b5f3a`. Keep both checkouts and the
output directory separate.

```sh
test -n "$PREVIOUS_CHECKOUT" &&
(cd "$PREVIOUS_CHECKOUT" && node ops/agent/platform.mjs "$target" "$out/prior") &&
prior=$(awk '$2=="bluesoc-setup" {print $1}' "$out/prior/SHA256SUMS") &&
python3 -I -B tests/serviceinput/verify-agent.py "$kit" "$digest" --previous-setup "$out/prior/bluesoc-setup" --previous-sha256 "$prior"
```

Pass `--allow-translation` only when explicitly testing a different CPU
through an already supported local translator. Read the reported image
architecture. A translated run cannot establish native support. Omitting
both previous-setup arguments skips the separate previous-kit check.

### Include the service database and API

For the stronger check, set `ZIG` to the absolute path of a trusted local
Zig executable with Linux musl support. The test uses it to link SQLite
statically in the disposable test runner. The end user needs no compiler.
This option uses a 768 MiB tmpfs ceiling and an 896 MiB memory limit to
leave the standard 512 MiB evidence reserve intact after extraction.
The following command assumes a native guest. Add `--allow-translation`
when exercising another architecture.

```sh
python3 -I -B tests/serviceinput/verify-agent.py "$kit" "$digest" --previous-setup "$out/prior/bluesoc-setup" --previous-sha256 "$prior" --zig "$ZIG"
```

For the full A13 run, require five passes and no skips, including
`TestPreviousSetup` and `TestCustomServiceToJournal`. Confirm
`"service_store": true`. The installed pair monitors one child process
and a synthetic system export in the guest. The real Fleet receiver stores
its receipts in a temporary SQLite database. A background service reader
selects a unit, an executable name and authorized login outcomes. The test
checks persisted minimized records, API searches, restart and refusal to
reuse a PID automatically after a worker exit.

### Check the commands from both guides separately

Use this mode to exercise the packaged Minimal and Custom shell examples
with a temporary mTLS receiver and a single synthetic service export.
It accepts no earlier installer, Zig option or control file. The guest
first compares every shell block in both languages against fixed test
commands. It never executes arbitrary text from the archive.

```sh
python3 -I -B tests/serviceinput/verify-agent.py "$kit" "$digest" --guide-only
```

Require `"exercise": "node-guide"` and a passing `TestLinuxNodeGuide`.
The plain shell checks that a digest mismatch stops extraction and that
an existing directory remains intact. The exercise verifies installation,
two independent grants, reviews, explicit starts and restarts, a pause,
same-kit replacement and removal. It checks mTLS receipts in memory.
The earlier installer, real database and service UI have separate checks.

### Optional independent control file

To authorize only one synthetic control record, use a second isolated
guest with the same verified kit and compiler. This option does not accept
an earlier installer or a host file to monitor. It does not run A13.

```sh
python3 -I -B tests/serviceinput/verify-agent.py "$kit" "$digest" --zig "$ZIG" --control-record-only
```

Require `"exercise": "synthetic-control-record"` and a passing
`TestCustomControlRecord`. The exercise checks Minimal refusal, the Custom
dry run, one stable marker and a same-length one-byte change, exactly
one `fleet-file-integrity` alert with both evidence IDs, pause, a fresh
baseline on restart, revocation and removal. Metadata including the
synthetic path and digest stays in the guest's private Fleet database.
The marker contents are absent from the journal and incidents.
Sampling cannot establish whether a transient edit occurred between
polls or while the agent was stopped.

This guest checks Fleet's own baseline. The service comparison in
`docs/service-integrity.md` uses a separately approved reference and the
`file_review` rule. Its synthetic receipt tests are independent of A13.

### Optional file comparison through Services

Run this exercise separately with a verified node kit and the matching
source checkout. It requires Zig. It accepts no previous installer or
host file. The guest creates one synthetic marker and a private reference,
then uses the installed Custom agent and collector. The Fleet receiver,
SQLite store, service worker and application API use this checkout.
The ordinary A13 and Fleet control-record commands remain independent.

```sh
python3 -I -B tests/serviceinput/verify-agent.py "$kit" "$digest" --zig "$ZIG" --service-file-only
```

Require `"exercise": "synthetic-service-file"`, `"service_store": true`
and only `TestCustomServiceFile` passing. Missing or incorrect label
confirmation must fail. With explicit consent, the service must record
`match`, then `different` after a one-byte edit, then `match` after
restoration. The same case must recover with the analyst's disposition
still open. The test checks the file observation times, evidence order
and omission of the marker path, contents and digests from service API
responses and stored service records. The agent pauses, drains its queue
and is revoked before removal. No system service is enabled.

### Scope of the exercise

The guest has no host mounts, compilers or external network. It uses an
unprivileged account with a private tmpfs and a dedicated mTLS receiver on
guest loopback for each test. Every receiver uses the product Fleet handler,
registry and endpoint decoder. Without Zig, four tests run with the
previous installer and three without it. These tests use a callback to
record accepted row digests and model temporary receipt failure.
PostgreSQL and the Team browser have separate checks.

The exercise verifies clean extraction and executable hashes, enrollment,
explicit approval, health receipts after an independent restart, refusal of
a second writer, pause, offline queue retention, recovery after a forced
worker exit, certificate rotation, replacement into a fresh directory,
revocation, removal and preservation of private data. Custom enrollment
requires distinct permission and a private export. An explicit restart
checks the selected file again. The previous-kit exercise carries a queued
record across installation and checks its exact
bytes. Both installers may embed the same 0.2.0 payloads. Inspect
`same_setup` before describing the replacement. The container runs no
systemd user manager and does not test OS reboot. See the separate
[user service check in a clean VM](service-vps-vm.md).

An additional 2 MiB temporary filesystem in the guest holds the device
state for one isolated test. A synthetic reservation prevents one local
receipt from being written after the receiver commits. The test checks
the independent storage warning, unchanged queue and acknowledgement
after releasing the reservation. The agent retains its default 8 MiB
logical queue limit. Other exercises and the receiver use separate space.
