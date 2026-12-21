// Explicit Docker-only exercise. Run with node endpoint/tests/single-linux.mjs.
// No host binary, inherited platform PID or mounted workspace is used.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { lstatSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const docker = (...args) =>
  execFileSync('docker', ['--context', 'desktop-linux', ...args], {
    encoding: 'utf8',
    timeout: 120000,
    stdio: ['ignore', 'pipe', 'pipe'],
  }).trim()

const exercise = `
set -eu
umask 077
test "$(id -u)" = 12000
test "$(awk '/^CapEff:/ {print $2}' /proc/self/status)" = 0000000000000000
cd /tmp/project
cargo build --offline --locked
cargo test --offline --locked > /tmp/checks
cd /tmp
bin=/tmp/build/debug/bluesoc-endpoint
"$bin" --init --state records --device-alias single-lab >/dev/null
# The known shell stays alive until its known child exits. Neither its
# arguments, environment, parent identity nor child should reach the spool.
EXCLUDED_ENV=EXCLUDED_VALUE /bin/sh -c '
  /bin/sleep 60 &
  child=$!
  echo "$child" > child.pid
  wait "$child"
' EXCLUDED_ARGUMENT 2>/dev/null &
selected=$!
until test -s child.pid; do kill -0 "$selected"; sleep 0.05; done
child=$(cat child.pid)
kill -0 "$child"
"$bin" --run --reliable --state records --interval-ms 500 --profile custom --process-scope "single:$selected" > report &
collector=$!
wait_for() {
  n=0
  until grep -Fq "$1" records/spool.jsonl; do
    test "$n" -lt 100
    kill -0 "$collector"
    n=$((n+1))
    sleep 0.1
  done
}
wait_for '"kind":"process_observed"'
kill -0 "$selected"
kill -TERM "$child"
wait "$selected" || true
wait_for '"kind":"process_exit"'
wait_for '"process_visibility":"error"'
kill -TERM "$collector"
wait "$collector"
grep -q '"state":"stopped"' report

# Force backpressure with a tiny queue and a synthetic receiver watermark.
# The same writer must stay alive, keep the pending rows and resume in place.
"$bin" --init --state queue --device-alias queue-lab >/dev/null
"$bin" --run --reliable --state queue --interval-ms 500 --profile minimal --max-bytes 4096 >status 2>warning &
writer=$!
await_state() {
  n=0
  until grep -Fq "$1" warning; do
    test "$n" -lt 150
    kill -0 "$writer"
    n=$((n+1))
    sleep 0.1
  done
}
await_state 'Sampling paused'
cp queue/spool.jsonl pending
sleep 1.2
cmp pending queue/spool.jsonl
last=$(tail -n 1 pending | cut -d: -f2 | cut -d, -f1)
test "$last" -gt 1
echo "$last" > queue/ack.pending
mv queue/ack.pending queue/ack
await_state 'Sampling resumed'
kill -TERM "$writer"
wait "$writer"
grep -q '"state":"stopped"' status
first=$(head -n 1 queue/spool.jsonl | cut -d: -f2 | cut -d, -f1)
test "$first" -eq "$((last+1))"
echo "$selected"
cat records/spool.jsonl
`

const socket = docker('context', 'inspect', 'desktop-linux', '--format', '{{.Endpoints.docker.Host}}')
assert(socket.startsWith('unix:///'), 'A local Docker Desktop socket is required')
const id = docker(
  'run',
  '--detach',
  '--rm',
  '--pull',
  'never',
  '--network',
  'none',
  '--user',
  '12000:12000',
  '--cap-drop',
  'ALL',
  '--security-opt',
  'no-new-privileges',
  '--cpus',
  '1',
  '--pids-limit',
  '96',
  '--memory',
  '768m',
  '--memory-swap',
  '768m',
  '--workdir',
  '/tmp',
  '--env',
  'HOME=/tmp',
  '--env',
  'CARGO_HOME=/tmp/cargo',
  '--env',
  'CARGO_TARGET_DIR=/tmp/build',
  '--env',
  'CARGO_NET_OFFLINE=true',
  'rust:1.88-slim-bookworm',
  'sleep',
  '180',
)
assert.match(id, /^[a-f0-9]{64}$/)
try {
  const limits = docker(
    'inspect',
    '--format',
    '{{.HostConfig.NetworkMode}}:{{len .Mounts}}:{{.HostConfig.Privileged}}:{{.Config.User}}:{{.HostConfig.PidMode}}',
    id,
  )
  assert.match(limits, /^none:0:false:12000:12000:(private)?$/)
  docker('exec', id, 'mkdir', '-p', '/tmp/project/src', '/tmp/project/tests')
  for (const name of [
    'Cargo.toml',
    'Cargo.lock',
    'src/main.rs',
    'src/lib.rs',
    'src/linux.rs',
    'src/policy.rs',
    'src/poll.rs',
    'src/reliable.rs',
    'src/sources.rs',
    'tests/cli_boundaries.rs',
  ]) {
    const file = fileURLToPath(new URL('../' + name, import.meta.url))
    assert(lstatSync(file).isFile())
    docker('cp', file, id + ':/tmp/project/' + name)
  }
  const raw = docker('exec', id, 'sh', '-c', exercise)
  assert(!raw.includes('EXCLUDED_'))
  const [pid, ...lines] = raw.split('\n')
  const rows = lines.map((line) => JSON.parse(line))
  assert.equal(rows[0].os, 'linux')
  const samples = rows.filter((r) => r.kind === 'endpoint_health')
  for (const r of samples) {
    assert.equal(r.process_scope, 'single')
    assert.equal(r.collection_profile, 'custom')
    assert.equal(r.metrics_visibility, 'disabled')
    assert.equal(r.network_visibility, 'disabled')
    assert([0, 1].includes(r.process_count))
  }
  assert.equal(samples[0].process_count, 1)
  assert.equal(samples.at(-1).process_visibility, 'error')
  const events = rows.filter((r) => r.kind.startsWith('process_'))
  assert.deepEqual(
    events.map((r) => r.kind),
    ['process_observed', 'process_exit'],
  )
  for (const r of events) {
    assert.equal(r.pid, Number(pid))
    assert.equal(r.name, 'sh')
    assert.equal(r.ppid, 0)
    assert.equal(r.parent, '')
    assert.equal(r.proc, events[0].proc)
  }
  const tests = docker('exec', id, 'cat', '/tmp/checks')
    .split('\n')
    .filter((s) => s.startsWith('test result:'))
  assert(tests.length && tests.every((s) => s.startsWith('test result: ok.')))
  console.log(
    JSON.stringify({
      status: 'PASS',
      os: 'linux',
      arch: rows[0].arch,
      network: 'none',
      mounts: 0,
      selected: 1,
      excluded_child: true,
      resumed_after_full_queue: true,
      events: events.length,
      tests,
    }),
  )
} finally {
  docker('stop', '--time', '1', id)
}
