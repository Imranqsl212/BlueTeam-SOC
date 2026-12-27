#!/bin/sh
# Runs as UID 1000 after Docker disconnects the bridge.
set -eu
cd "${SOURCE_DIR:-/work}"
test -f /.dockerenv && test "$(id -u)" = 1000 || exit 2
export GOMAXPROCS=2 GOTOOLCHAIN=local GOPROXY=off npm_config_offline=true GOCACHE="$PWD/.work/go-cache"
export PATH="/opt/go/bin:/opt/node-v24.16.0-linux-arm64/bin:/usr/lib/postgresql/16/bin:$PATH"
export BROWSER_PATH="$(find "$HOME/.cache/ms-playwright/" -name headless_shell -type f -print -quit)"
test -x "$BROWSER_PATH"
grep '^PRETTY_NAME=' /etc/os-release
uname -smr
cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/memory.max
node -e 'const addrs = Object.values(require("node:os").networkInterfaces()).flat(); if (!addrs.length || addrs.some(a=>!a.internal)) process.exit(1); console.log("Loopback only", addrs.map(a=>a.address))'
if grep -q 'github.com/lib/pq' go.mod; then
  cmp third_party/lib-pq.LICENSE "$(go env GOMODCACHE)/github.com/lib/pq@v1.10.9/LICENSE.md"
fi
if [ -d internal/team ]; then
  # Never read the user's connection settings. The socket directory is mode 0700.
  pg=$(mktemp -d /tmp/bluesoc-pg.XXXXXX)
  postgres --version
  initdb -D "$pg/db" --auth-local=peer --auth-host=reject --encoding=UTF8 --locale=C >/dev/null
  pg_ctl -D "$pg/db" -l "$pg/boot.log" \
    -o "-c listen_addresses='' -k $pg -p 5432 -c shared_buffers=32MB -c max_connections=30" -w start
  trap 'pg_ctl -D "$pg/db" -m fast -w stop' EXIT
  trap 'exit 1' HUP INT TERM
  export BLUESOC_TEST_POSTGRES="host=$pg port=5432 user=$(id -un) dbname=postgres sslmode=disable"
fi
make verify
sha256sum --check release/*.sha256
if [ -d internal/team ]; then
  go test -race -p 2 -count=1 -v . ./internal/team ./internal/localmodel ./internal/app ./tests/teamapi
  # Team Services starts the local receiver directly from this clean snapshot.
  make team-services-tools
  node --test tests/teamdemo/*.test.mjs
  sh ops/linux/team.sh
  if [ -d .work/v1-release ]; then
    sh ops/linux/upgrade.sh
  else
    echo 'SKIP v1 upgrade drill (pass the original release directory as the second argument)'
  fi
fi
