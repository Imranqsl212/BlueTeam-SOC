#!/bin/sh
# Only run from the offline verifier. Pin the exact old release bytes before
# extracting just the original binary and two paired backup scripts.
set -eu
test -f /.dockerenv && test "$(id -u)" = 1000 || exit 2
node -e 'if (Object.values(require("node:os").networkInterfaces()).flat().some(a=>!a.internal)) process.exit(1)'
old=.work/v1-release
echo '23c7fac091e4555989dd047005cc3e7d57b1292b3e1ab089fcf3f76f866f8486  .work/v1-release/blue-soc-lite-linux-arm64.tar.gz
6cf244f1e6d6288e60bdde5130510434a9d2fe8892612791e582011e230c2e19  .work/v1-release/blue-soc-source.tar.gz' | sha256sum --check
pg=$(mktemp -d /tmp/bluesoc-pg.XXXXXX)
mkdir "$pg/legacy"
tar -C "$pg/legacy" -xzf "$old/blue-soc-lite-linux-arm64.tar.gz" bin/bluesoc
tar -C "$pg/legacy" -xzf "$old/blue-soc-source.tar.gz" ops/team/backup.mjs ops/team/snapshot.mjs
# Separate bootstrap and application roles share this UID's private socket.
initdb -D "$pg/db" --auth-local=trust --auth-host=reject --encoding=UTF8 --locale=C >/dev/null
pg_ctl -D "$pg/db" -l "$pg/boot.log" \
  -o "-c listen_addresses='' -k $pg -p 5432 -c shared_buffers=24MB -c max_connections=12" -w start
trap 'pg_ctl -D "$pg/db" -m fast -w stop' EXIT
trap 'exit 1' HUP INT TERM
node ops/linux/upgrade.mjs "$pg"
