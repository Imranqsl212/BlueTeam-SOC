#!/bin/sh
# A new cluster each run, separate from the Team demo and system PostgreSQL.
set -eu
test "$(id -u)" != 0 || { echo 'Run as an unprivileged user.' >&2; exit 1; }
for tool in initdb pg_ctl pg_controldata pg_isready psql createdb dropdb pg_dump pg_restore; do
  command -v "$tool" >/dev/null || { echo "Missing PostgreSQL command on PATH: $tool" >&2; exit 1; }
done
unset PGHOST PGHOSTADDR PGUSER PGPORT PGSERVICE PGSERVICEFILE PGOPTIONS PGPASSWORD PGDATABASE
export PGPASSFILE=/dev/null
original=$(umask)
umask 077
dir=$(mktemp -d /tmp/bluesoc-check.XXXXXXXX)
echo "Isolated PostgreSQL check in $dir"
initdb -D "$dir/db" -U bluesoc_test --auth-local=trust --auth-host=reject \
  --encoding=UTF8 --locale=C --no-instructions > "$dir/setup.log"
pg_ctl -D "$dir/db" -l "$dir/server.log" \
  -o "-h '' -k $dir -p 15329 -B 2048 -N 24" -w start
cleanup() {
  # Keep the temporary cluster if shutdown failed. Never accept a caller's path.
  pg_ctl -D "$dir/db" -m fast -w stop || return 1
  case "$dir" in
    /tmp/bluesoc-check.????????) test ! -L "$dir" && node -e "require('node:fs').rmSync(process.argv[1], { recursive: true })" "$dir" ;;
  esac
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
export BLUESOC_TEST_POSTGRES="host=$dir port=15329 user=bluesoc_test dbname=postgres sslmode=disable"
umask "$original"
make verify
if [ -n "${BLUESOC_TEST_OLLAMA:-}" ] && [ -n "${BLUESOC_TEST_MODEL:-}" ]; then
  make verify-profiles
else
  go test -race -p 2 -count=1 . ./internal/team ./internal/localmodel ./internal/app ./tests/teamapi
fi
make team-services-tools
BLUESOC_TEST_ADMIN_BROWSER=1 node --test --test-concurrency=1 tests/teamdemo/*.test.mjs tests/teamdemo/services-owner.mjs tests/teamdemo/services-handoff.mjs tests/teamdemo/services-api.mjs tests/teamdemo/services-edge.mjs tests/browser/impact-team.mjs
