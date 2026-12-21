#!/bin/sh
# From the project root on a local arm64 Docker host.
set -eu
export LC_ALL=C LANG=C LC_CTYPE=C COPYFILE_DISABLE=1
case "$(uname -m)" in
  arm64|aarch64) ;;
  *) echo 'This runner targets native arm64.' >&2; exit 2 ;;
esac
context=${1:-desktop-linux}
case "$context" in desktop-linux|default) ;; *) echo 'Choose desktop-linux or default.' >&2; exit 2 ;; esac
case "$(docker context inspect "$context" --format '{{.Endpoints.docker.Host}}')" in
  unix:///*) ;;
  *) echo 'Only a local Docker Unix socket is supported.' >&2; exit 2 ;;
esac
engine() { docker --context "$context" "$@"; }
test "$(engine info --format '{{.Architecture}}')" = aarch64
source_root=$PWD
cache="$source_root/.work/linux"
mkdir -p "$cache"
scratch=$(mktemp -d "$cache/run.XXXXXX")
image=ubuntu:24.04@sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18
for url in https://dl.google.com/go/go1.26.4.linux-arm64.tar.gz \
  https://nodejs.org/dist/v24.16.0/node-v24.16.0-linux-arm64.tar.xz; do
  file="$cache/${url##*/}"
  if [ ! -f "$file" ]; then
    curl --proto '=https' --proto-redir '=https' --fail --location --show-error --silent \
      --max-time 300 --output "$scratch/${url##*/}" "$url"
    mv "$scratch/${url##*/}" "$file"
  fi
done
# Only dependency metadata reaches the network-enabled preparation phase.
tar --format=ustar -cf "$scratch/dependencies.tar" Makefile package.json package-lock.json go.mod go.sum ops/requirements.txt
sh ops/linux/snapshot.sh "$source_root" "$scratch/source.tar"
id=$(engine run --detach --rm --cpus=2 --memory=2200m --memory-swap=2200m --pids-limit=384 \
  --security-opt no-new-privileges --platform linux/arm64 --network bridge "$image" sleep 1800)
trap 'engine stop -t 2 "$id" >/dev/null || true' EXIT
trap 'exit 1' HUP INT TERM
worker() { engine exec -i --user 1000:1000 -e HOME=/home/ubuntu "$id" "$@"; }
for file in "$cache/go1.26.4.linux-arm64.tar.gz" "$cache/node-v24.16.0-linux-arm64.tar.xz" "$scratch/dependencies.tar"; do
  engine cp "$file" "$id:/tmp/"
done
engine exec -i "$id" sh -s < ops/linux/prepare.sh
worker sh -s < ops/linux/dependencies.sh
engine network disconnect bridge "$id"
test "$(engine inspect --format '{{len .Mounts}}:{{len .NetworkSettings.Ports}}:{{len .NetworkSettings.Networks}}' "$id")" = 0:0:0
worker tar -C /work -xf - < "$scratch/source.tar"
if [ -n "${2:-}" ]; then
  # Copy only the two prior release artifacts. upgrade.sh checks their
  # pinned SHA-256 values in the isolated container before extraction.
  worker mkdir /work/.work/v1-release
  for archive in blue-soc-lite-linux-arm64.tar.gz blue-soc-source.tar.gz; do
    test -f "$2/$archive" && test ! -L "$2/$archive" || exit 2
    worker sh -c 'cat > "/work/.work/v1-release/$1"' sh "$archive" < "$2/$archive"
  done
fi
worker sh -s < ops/linux/offline.sh
engine cp "$id:/work/release" "$scratch/"
printf 'Linux package and checksum in %s/release\n' "$scratch"
