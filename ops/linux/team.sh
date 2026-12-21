#!/bin/sh
# Run inside the isolated Linux verifier. This is a separate private cluster
# from the database used by the Go and snapshot tests.
set -eu
test -f /.dockerenv && test "$(id -u)" = 1000 || exit 2
unset TEAM_OLLAMA BLUESOC_TEST_POSTGRES
root=$(mktemp -d "$PWD/.work/team.XXXXXX")
export BLUE_TEAM_ROOT="$root" TEAM_PORT=0
make team > "$root/startup.log" 2>&1 &
demo=$!
stop_demo() {
  if [ -S "$root/app.sock" ]; then
    make team-stop
  fi
  wait "$demo"
}
trap stop_demo EXIT
trap 'exit 1' HUP INT TERM
for attempt in $(seq 1 300); do
  origin=$(sed -n 's|^Blue SOC Team .*\(http://127\.0\.0\.1:[0-9][0-9]*\)$|\1|p' "$root/startup.log")
  [ -z "$origin" ] || break
  if ! kill -0 "$demo" 2>/dev/null; then
    echo 'make team exited during startup' >&2
    exit 1
  fi
  sleep 0.2
done
if [ -z "$origin" ]; then
  echo 'make team startup timed out' >&2
  kill -TERM "$demo" 2>/dev/null || true
  exit 1
fi
node tests/browser/team.mjs --origin "$origin" --credentials "$root/credentials"
node tests/browser/administration.mjs --origin "$origin" --credentials "$root/credentials"
trap - EXIT
stop_demo
test ! -e "$root/app.sock"
test ! -e "$root/pgdata/postmaster.pid"
echo 'PASS make team and make team-stop as unprivileged user'
