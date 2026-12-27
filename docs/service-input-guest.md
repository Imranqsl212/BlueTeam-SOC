# Reproduce the isolated Linux source

Use these development checks from the repository root. Provide Node.js,
the approved Linux `bluesoc-endpoint` executable and a local Docker engine
with a matching `debian:bookworm-slim` image already cached. The script
accepts only the local `default` or `desktop-linux` Unix-socket contexts.
It never downloads an image. Check the binary against the package digest
before setting `COLLECTOR` to its absolute path.

On an Apple Silicon development machine with the Rust
`aarch64-unknown-linux-musl` target already installed, a local build is
another option.

```sh
export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld
export CARGO_TARGET_DIR="$PWD/.work/endpoint-build"
cargo build --offline --locked --release --manifest-path endpoint/Cargo.toml --target aarch64-unknown-linux-musl
export COLLECTOR="$CARGO_TARGET_DIR/aarch64-unknown-linux-musl/release/bluesoc-endpoint"
```

Run the reader tests and the standalone integration exercise.

```sh
node --test tests/serviceinput/linux-guest.test.mjs
node tests/serviceinput/verify-guest.mjs "$COLLECTOR"
```

The second command checks two real polls, requests a stop, starts a fresh
guest and verifies append-only recovery of the synthetic JSONL. It uses a
private temporary directory and removes only its own output.

For one explicit sample in the service lab, choose a new export path.

```sh
LAB=$(mktemp -d)
node ops/service-input/linux-guest.mjs --output "$LAB/linux.jsonl" --collector "$COLLECTOR" --once
```

Register the absolute path as a `linux` source using the
[structured service reader](service-input.md). Omit `--once` to request
another sample approximately every five seconds. Stop the launcher with
Ctrl+C or SIGTERM. A restart appends to the original private output. The
guest has a one-hour lifetime and the JSONL has a 2 MiB limit.

## What the exercise demonstrates

The launcher transfers the executable over Docker stdin, verifies the same
bytes in the guest and uses a non-root account. The guest has no network
access beyond loopback, no host mounts and no Linux capabilities. Its root
filesystem is read-only and a private tmpfs holds its state. Only the guest
can execute the collector. CPU and memory limits are half a CPU and 96 MiB.

The Custom profile observes the guest's own PID 1, `sleep`, and reads a
dedicated synthetic systemd export. Each poll must report that selected
process. A real collector heartbeat accompanies a first observation and the
sample unit `fixture-api.service`. Later polls emit only the heartbeat.
No process inventory, host system metrics, IP addresses, grant files or
network data are selected. The lab emits only an event ID, observation time,
kind and the selected process or fixture unit. The unit record is an example
from an export. This check does not run systemd or prove a live Fleet link.
Use the separate enrollment exercise for receiver authentication.
