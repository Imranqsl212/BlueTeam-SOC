# Build and exercise the private Lite site kit

See the [operator guide](../../docs/service-vps.md) for installation on a VPS.
This directory builds an unsigned Linux kit from a reviewed Lite executable.
The scripts keep the original CLI bytes and name the file `bluesoc-lite`
inside the kit. They add the small Go manager, licenses, example unit, owner
guides and checksums. The end user needs no development tools.

## Package a matching binary

Use the project's matching Go version, populated local module cache, Python
3.11+ and a clean source checkout for the manager. Set `PANEL` to the absolute
path of your Linux CLI and `PANEL_SHA256` to its independently verified digest.
Select the matching CPU. Use separate, private local storage with room to
build, compress and check the outputs. No upload or external build is needed.
Use a CLI with local application checks, `check-pair` and `prepare-export`
for Docker, CloudTrail and Cloudflare. The builder checks for markers
before creating the manager. It also checks the panel and manager for
common local build paths. Existing kits can still be verified. A valid
checksum on an old kit does not establish that its binaries are safe to
distribute.

```sh
umask 077 &&
target=linux-arm64 &&
out=$(mktemp -d) &&
out=$(cd "$out" && pwd -P) &&
export TMPDIR="$out" &&
python3 -I -B tests/servicevps/test_vps_package.py &&
python3 -I -B ops/service-vps/package.py build "$target" "$PANEL" "$PANEL_SHA256" "$out" &&
kit="$out/blue-soc-vps-$target.tar.gz" &&
digest=$(awk '{print $1}' "$kit.sha256") &&
python3 -I -B ops/service-vps/package.py verify "$kit" "$digest"
```

Only a locally built kit can use its own freshly generated digest as the
verification reference. A supplied archive needs a trusted digest received
separately. Verification checks the exact archive layout, byte counts,
platform, static ELF headers, roles, manifest and checksums without running
either program.

## Reproduce a local static panel build

First run `make web` using the project's installed local dependencies.
Confirm that `web/dist` is complete. Use the checkout that
will supply the manager. A trusted local Zig executable with Linux musl
support can cross-compile the SQLite-enabled CLI. For `linux-amd64`, use
`GOARCH=amd64` and `x86_64-linux-musl` in place of the ARM64 values. The
following example assumes `ZIG` is an absolute path without spaces. Use an
existing shared Go cache and a fresh private output directory.

Zig can leave local paths in ELF debug sections even with Go's
`-trimpath`, `-s` and `-w` flags. Keep the original in private build
storage. Use `objcopy --strip-debug` to create a separate fresh file,
grant execute permission only to its owner and calculate the distribution
SHA-256 **after** that step. Test and package the same final bytes.

```sh
umask 077 &&
build=$(mktemp -d) &&
build=$(cd "$build" && pwd -P) &&
export TMPDIR="$build" &&
export ZIG_GLOBAL_CACHE_DIR="$build/zig-global" ZIG_LOCAL_CACHE_DIR="$build/zig-local" &&
export GOOS=linux GOARCH=arm64 GOMAXPROCS=1 GOTOOLCHAIN=local GOWORK=off GOPROXY=off &&
export CC="$ZIG cc -target aarch64-linux-musl" CGO_ENABLED=1 CGO_CFLAGS='-O1 -g0' &&
PANEL="$build/bluesoc" &&
go build -p 1 -trimpath -buildvcs=false -mod=readonly -tags=sqlite_omit_load_extension,netgo,osusergo -ldflags='-s -w -linkmode=external -extldflags=-static' -o "$build/bluesoc.full" . &&
test ! -e "$PANEL" && test ! -L "$PANEL" &&
"$ZIG" objcopy --strip-debug "$build/bluesoc.full" "$PANEL" &&
chmod 700 "$PANEL" &&
PANEL_SHA256=$(python3 -I -B -c 'import hashlib, sys; print(hashlib.file_digest(open(sys.argv[1], "rb"), "sha256").hexdigest())' "$PANEL")
```

Stop on any error. If a builder still reports a local path, correct the
build inputs or toolchain and start again in a new private directory.
This check covers common path prefixes and the checkout directory. It
cannot prove that every possible local string is absent.

Run the package commands with these local values. Retain the exact revision,
input digest and tested kit digest together. Do not describe an intermediate
developer build as the final release.

## Verify in an isolated Linux guest

Use a cached `debian:bookworm-slim` image without volumes and a local Unix
socket Docker context. The verification process builds a Linux test runner
and transfers the verified kit into a fresh guest through standard input.
It uses no host mounts, external network, privileges or compilers inside the
guest. The guest has one CPU, an 896 MiB memory limit and a private tmpfs
ceiling of 768 MiB, leaving the real 512 MiB evidence reserve in place.

```sh
python3 -I -B tests/servicevps/verify-site.py "$kit" "$digest"
```

For a new kit, add either or both flags to run an extra guest first.
It uses the same verified archive, test binary, private image and
isolated limits. Each command exercise has its own 10-second timeout.

- `--verify-pair` runs the [offline pair example](../../docs/service-input-pair.md)
  with trust off and on, verifies both samples and rejects an incomplete line.
- `--verify-exports` checks review and approval for synthetic Docker,
  CloudTrail and Cloudflare files. It verifies exact clocks, removal of
  private fields, refusal to replace a file and preservation of the input.

The extra guest exits before the regular suite starts from a clean
directory. The usual 150-second test timeout is unchanged. Neither flag
can be combined with `--unit-commands-only`.

Before either offline CLI runs, the guest creates an empty, private home and
lists one test with its own test binary. This control runs no product. A
translated x64 process can create empty `.cache/rosetta` directories on
startup. The runner recognizes those directories only if the control created
them under explicitly approved translation. Both directories must stay
empty of files, private and unchanged. A late cache, replacement, symlink
or unexpected entry fails the check. An empty baseline always stays strict.
The guest reports the control before the first command. The original file,
approval and output checks still apply.

On a Unix development host run the inert fixture tests with
`go test -count=1 -run '^TestReviewHomeGuard$' ./tests/servicevps`.

Use `--allow-translation` only to test a different CPU through a locally
supported translator. Record the result as **EMULATED**. The native CPU in
a Linux container can establish **CONTAINER PASS**. The test covers actual
loopback HTTP requests using synthetic data and disposable owner access,
three independent file readers, a linked request, source pause and catch-up,
revocation, worker interruption, same-version replacement, explicit approval
of a fresh export, stopped backup and an isolated restore. It checks the
optional local receiver configuration without sending messages. It does not
boot systemd, exercise an OS reboot or replace a real user's installation.

The owner exercise runs the five fixed shell examples from the English
and Russian [one-site guide](../../docs/one-site.md) in a fresh directory.
The packaging test compares each code block against those fixed commands.
A plain shell must stop before extraction on a checksum mismatch and leave
an existing installation unchanged when its directory is already present.
The guest uses the owner API to register one live Nginx source, confirms
the ordinary 200 response, restarts, revokes and checks the retained event.
Another test reserves each local port in turn using its own synthetic
panel. It requires refusal before initialization and an approved retry once
the port is available. Unpaired evidence must never acquire new signing keys.

The application test uses two synthetic HTTP listeners on guest loopback.
It requires separate operator selection and owner confirmation, distinguishes
HTTP 503 from a reader failure and checks pause, unbinding and revocation.
It restores an active check into a new profile and verifies that no port
is transferred. Explicitly binding the same approved endpoint permits
resumption. A different endpoint needs a new source and registration.

An additional 536 MiB guest tmpfs holds only the storage recovery exercise.
It temporarily reserves at most 26 MiB to leave 510 MiB free, below the
unchanged evidence floor. The test requires three offline readers while
HTTP stays available, then recovers the queued prefix exactly once after
both forced and orderly restarts. A separate test finishes an interrupted
JSONL record, rotates the export, and verifies both review steps before
the replacement is read.

The base check also starts a separately approved loopback Fleet receiver
in a new site. It verifies both offline receiver locks, protected backup,
five mismatched snapshot parts, recovery into a fresh owner profile and
the default profile's unchanged access. No agent is included in this kit.

To exercise an installed node alongside the real Lite CLI use the second
verified package for the same target and kit version. Supply the archive
path in `NODE_KIT` and its independently verified SHA-256 in `NODE_SHA256`.

```sh
python3 -I -B tests/servicevps/verify-site.py "$kit" "$digest" \
  --node-kit "$NODE_KIT" --node-sha256 "$NODE_SHA256"
```

The combined test explicitly enrolls a Minimal device over mutual TLS on
guest loopback. It checks a queue across a panel outage, replaces and
revokes the old identity, reviews a distinct Custom enrollment against
synthetic records and restores a complete offline receiver and database.
It requires earlier revocations and the active credential to survive
restore. The optional check reports a skip when no node kit was supplied.

## Check the two foreground commands independently

With the same verified inputs, run the following in a separate disposable
guest. Add `--allow-translation` only for a translated target.

```sh
python3 -I -B tests/servicevps/verify-site.py "$kit" "$digest" \
  --node-kit "$NODE_KIT" --node-sha256 "$NODE_SHA256" --unit-commands-only
```

The exercise compares both packaged `ExecStart` directives with fixed test
commands and launches the approved arguments directly. It checks a Minimal
mTLS receipt before and after SIGTERM, the pause gate, panel restart and the
original Nginx event ID. It never loads a unit or changes boot settings.
Report this result separately from the regular kit checks and the
[systemd VM procedure](../../docs/service-vps-vm.md).
