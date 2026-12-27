#!/bin/sh
# Build developer tools in the project only. This does not install anything
# or run the Linux collector. The guest script refuses a non-Linux executable.
set -eu
umask 077
export LC_ALL=C LANG=C LC_CTYPE=C
[ "$(id -u)" != 0 ] && [ ! -L .work ] && [ ! -L .work/protection-tools ] || {
    echo 'Use an ordinary local account and real project directories.' >&2
    exit 2
}
tools=$PWD/.work/protection-tools
mkdir -p "$tools"
python3 -I -B - "$tools" <<'PY'
import os, stat, sys
entry = os.lstat(sys.argv[1])
if not stat.S_ISDIR(entry.st_mode) or entry.st_uid != os.getuid() or entry.st_mode & 0o077:
    sys.exit('Use a private project tools directory.')
PY
cache=${BLUE_PROTECTION_CACHE:-$tools/nginx-cache}
sh ops/protection/gateway/build-nginx.sh "$cache"
temp=$(mktemp -d "$tools/build-XXXXXXXX")
trap 'rm -rf "$temp"' EXIT
trap 'exit 1' HUP INT TERM
go build -mod=readonly -trimpath -buildvcs=false -o "$temp/bluesoc" .
go build -mod=readonly -trimpath -buildvcs=false -o "$temp/blue-lab-gateway" ./cmd/blue-lab-gateway
if [ -z "${BLUE_PROTECTION_COLLECTOR:-}" ]; then
    case "$(uname -m)" in
        arm64|aarch64)
            target=aarch64-unknown-linux-musl
            export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld ;;
        amd64|x86_64)
            target=x86_64-unknown-linux-musl
            export CARGO_TARGET_X86_64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld ;;
        *) echo 'Build requires a supported Linux guest architecture.' >&2; exit 2 ;;
    esac
    export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$PWD/.work/endpoint-build}"
    cargo build --offline --locked --release --manifest-path endpoint/Cargo.toml --target "$target"
    cp "$CARGO_TARGET_DIR/$target/release/bluesoc-endpoint" "$temp/bluesoc-endpoint"
fi
for item in "$temp"/*; do
    file=$tools/$(basename "$item")
    [ ! -L "$file" ] && [ ! -d "$file" ] || exit 2
    chmod 700 "$item"
    mv "$item" "$file"
done
