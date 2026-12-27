#!/bin/sh
# Produce a private, unsigned Linux kit. This script never installs a binary
# or unit, starts a process manager or accesses a service configuration.
set -eu
umask 077
[ "$#" -eq 1 ] || { echo "Usage: sh ops/service-inbox/build.sh ABS_NEW_DIR" >&2; exit 2; }
dest=$1
case "$dest" in
    /*) ;;
    *) echo "Use a new absolute destination" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/../.."

checksum() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$@"
    else
        shasum -a 256 "$@"
    fi
}

export GOTOOLCHAIN=local GOWORK=off GOPROXY=off GOENV=off
export CGO_ENABLED=0 GOOS=linux GOAMD64=v1 GOARM64=v8.0
mkdir -m 700 "$dest" || { echo "Choose a new destination in an existing directory" >&2; exit 2; }
for arch in amd64 arm64; do
    GOARCH="$arch" go build -p 1 -mod=readonly -trimpath -buildvcs=false \
        -o "$dest/blue-inbox-linux-$arch" ./cmd/blue-inbox
    chmod 700 "$dest/blue-inbox-linux-$arch"
done
cp ops/service-inbox/blue-inbox.service LICENSE NOTICE third_party/go.LICENSE "$dest/"
cp docs/service-inbox.md "$dest/README.md"
cp docs/service-inbox.ru.md "$dest/README.ru.md"
(
    cd "$dest"
    checksum blue-inbox-linux-amd64 blue-inbox-linux-arm64 blue-inbox.service \
        README.md README.ru.md LICENSE NOTICE go.LICENSE > SHA256SUMS
    checksum -c SHA256SUMS
)
echo "Blue Inbox kit verified. Review README.md before use."
