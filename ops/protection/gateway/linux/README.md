# Prepare a local Linux gateway check

For use of a finished kit see [the operator instructions](../../../../docs/service-gateway-linux.md). The kit exercises an isolated Nginx data plane and autonomous rollback. It has no production installation mode. These commands create local, unsigned files only.

## Inputs

Use an ordinary account in the project root and a clean committed revision with a matching packaging script. Use absolute paths in a private staging area with no symbolic links. Python 3, Go, Git and the local Go build cache are needed. No Node.js or browser is used.

The builder supplies a trusted local Nginx artifact, its build receipt, the exact official source archive pinned in [build-nginx.sh](../build-nginx.sh) and the same Zig distribution that linked musl statically. Do not reuse a system Nginx or copy an unverified binary. The receipt in `$CACHE/nginx.sha256` contains `stripped-1`, the pinned archive SHA-256 and the SHA-256 of `$CACHE/nginx` on one space-separated line. Keep this private output with the build record. A matching receipt cannot establish who built a file.

The lab uses the module and prefix options from the pinned build script. Build for the selected Linux machine with the matching Zig target `aarch64-linux-musl` or `x86_64-linux-musl`, no C debug information and a static link stripped of build paths. The Nginx configure script executes feature tests. Perform those tests on the target ABI. A cross compiler alone cannot determine their results. Keep the build isolated from live configuration. Never run `make install`. The package stage checks the source pin, recorded binary digest, release string, ELF machine, program headers and local path markers. It reads the Nginx license from the verified archive.

## Stage the executables

Set `WORK` to an existing private directory. Set `CACHE`, `ARCHIVE` and `ZIG_ROOT` to the matching Nginx output directory, pinned archive and extracted Zig distribution. Select `arm64` or `amd64`. The stage and release folders must be new.

```sh
umask 077
ARCH=arm64
REV=$(git rev-parse HEAD)
BUILDER=ops/protection/gateway/linux/kit.py
python3 -I -B ops/protection/gateway/linux/test_kit.py
python3 -I -B "$BUILDER" --arch "$ARCH" --revision "$REV" --output "$WORK/stage" stage \
  --cache "$CACHE" --source "$ARCHIVE" --zig-root "$ZIG_ROOT"
```

The stage builds the executor and the external test driver from Git objects at `REV`. The two Linux programs use `CGO_ENABLED=0`, trimmed paths and the Go standard library. Stage creation starts no services.

## Check before packaging

Move a copy of the exact stage to a fresh isolated Linux guest running with an ordinary user, private writable `/tmp`, loopback only, no host directories or service sockets and no image pulls. From the parent directory of that copy run the following command. Keep the result outside the staged directory.

```sh
./stage/bin/blue-gateway-lab check >check.json
```

Copy only the JSON result back as `$WORK/check.json`. The packaging step verifies that all eight short checks passed against the exact checksum list. An x86-64 executable exercised on an AArch64 guest is recorded as emulated. Record the actual test environment separately. A self-reported machine name alone cannot prove native execution.

```sh
python3 -I -B "$BUILDER" --arch "$ARCH" --revision "$REV" --output "$WORK/release" package \
  --stage "$WORK/stage" --evidence "$WORK/check.json"
```

The release directory contains an archive, a separate checksum and the test receipt. Recheck the extracted archive in a fresh guest using the operator instructions before including it in a candidate. The ten-minute default lease and the panel's role and approval workflow are separate checks.
