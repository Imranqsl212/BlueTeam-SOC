// Run with node tests/fleetlab/sources.mjs. Only a locally cached image and
// a local Docker Desktop socket are allowed. No native host collector is run.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { lstatSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const image = 'rust:1.88-slim-bookworm'
const user = '12000:12000'
const source = fileURLToPath(new URL('../../endpoint/', import.meta.url))
const project = '/tmp/collector'
const lab = '/tmp/lab'

function docker(args, input) {
  return execFileSync('docker', ['--context', 'desktop-linux', ...args], {
    input,
    encoding: 'utf8',
    timeout: 90000,
    maxBuffer: 4 * 1024 * 1024,
    stdio: ['pipe', 'pipe', 'pipe'],
  }).trim()
}

// This root process has exactly one child in its selected tree. The shell,
// collector and PID 1 all remain outside it. Both TCP ends live here.
const fixture = String.raw`
use std::{fs, io, net::{TcpListener, TcpStream}, path::Path, process::Command, thread, time::Duration};

fn wait_for(signal: &str) {
    for _ in 0..1800 {
        if Path::new(signal).exists() { return; }
        thread::sleep(Duration::from_millis(25));
    }
    panic!("fixture deadline reached");
}

fn main() -> io::Result<()> {
    fs::write("ready", b"")?;
    wait_for("open");
    let listener = TcpListener::bind(("127.0.0.1", 0))?;
    let client = TcpStream::connect(listener.local_addr()?)?;
    let (server, _) = listener.accept()?;
    let mut child = Command::new("/bin/sleep").arg("60").env("TEST_ONLY", "EXCLUDED_ENV").spawn()?;
    fs::write("pending", format!("{} {} {} {}", std::process::id(), child.id(),
        client.local_addr()?.port(), server.local_addr()?.port()))?;
    fs::rename("pending", "active")?;
    wait_for("close");
    child.kill()?;
    child.wait()?;
    drop((client, server, listener));
    wait_for("finish");
    Ok(())
}
`

// The marker files form a barrier between real events and the poller, avoiding
// sleeps that rely on compilation time or on the speed of Docker Desktop.
const exercise = String.raw`
set -eu
umask 077
test "$(id -u)" = 12000 || { echo "Unexpected fixture UID" >&2; exit 1; }
# A networkless namespace can still contain dormant kernel tunnel devices.
# Refuse any non-loopback interface with IFF_UP or a non-loopback route.
for file in /sys/class/net/*/flags; do
    flags=$(cat "$file")
    if [ "$file" = /sys/class/net/lo/flags ]; then
        test "$((flags & 1))" = 1
    elif [ "$((flags & 1))" != 0 ]; then
        echo "Unexpected active network device" >&2
        exit 1
    fi
done
awk 'NR > 1 && $1 != "lo" {exit 1}' /proc/net/route
if test -r /proc/net/ipv6_route; then
    awk '$NF != "lo" {exit 1}' /proc/net/ipv6_route
fi
test "$(awk '/^CapEff:/ {print $2}' /proc/self/status)" = 0000000000000000 || { echo "Unexpected capabilities" >&2; exit 1; }
bin=/tmp/build/debug/bluesoc-endpoint
"$bin" --init --state state --device-alias synthetic-node
"$bin" --verify --reliable --state state
"$bin" --once --reliable --state state
printf 'first fixture revision\n' > watched
cat > selected.log <<'LOG'
sshd[42]: Failed password for invalid user EXCLUDED_ACCOUNT from 192.0.2.45 port 3401 ssh2
kernel: audit: type=1400 apparmor="DENIED" name="EXCLUDED_LABEL"
systemd[1]: Started lab-indexer.service - EXCLUDED_LABEL
LOG
printf 'sshd[42]: Accepted publickey for EXCLUDED_ACCOUNT from 2001:db8::5' >> selected.log
package() {
    printf 'Package: %s\nStatus: install ok installed\nArchitecture: arm64\nVersion: %s\nDescription: EXCLUDED_PACKAGE\n\n' "$1" "$2"
}
{ package lab-indexer 1.0; package lab-old 1.0; } > status
./scope-fixture &
root=$!
until test -f ready; do kill -0 "$root"; sleep 0.05; done
"$bin" --run --interval-ms 500 --state state --profile advanced --process-scope "pid:$root" \
    --network --system-log selected.log --watch-file watched --package-db status --reliable \
    > collector.out 2> collector.err &
collector=$!
wait_event() {
    n=0
    until grep -qF "$1" state/spool.jsonl; do
        if ! kill -0 "$collector" || ! kill -0 "$root" || [ "$n" -ge 100 ]; then
            echo "Collector did not produce $1" >&2
            cat collector.err >&2
            exit 1
        fi
        sleep 0.1
        n=$((n+1))
    done
}
wait_event '"kind":"process_observed"'
wait_event '"kind":"file_integrity_observation"'
wait_event '"result":"failure"'
wait_event '"package":"lab-old"'
touch open
printf 'second fixture revision\n' > replacement
mv replacement watched
printf ' port 3402 ssh2\nsystemd[1]: Stopped lab-indexer.service.\n' >> selected.log
{ package lab-indexer 2.0; package lab-new 1.0; } > replacement
mv replacement status
wait_event '"kind":"process_start"'
wait_event '"change":"opened"'
wait_event '"kind":"file_integrity_change"'
wait_event '"result":"success"'
wait_event '"change":"updated"'
touch close
wait_event '"kind":"process_exit"'
wait_event '"change":"closed"'
kill -TERM "$collector"
wait "$collector"
grep -qF '"state":"stopped"' collector.out
"$bin" --once --reliable --state state --profile standard --process-scope "pid:$root"
touch finish
wait "$root"
printf "systemd[1]: lab-indexer.service: Failed with result 'exit-code'.\n" >> selected.log
"$bin" --once --state state --reliable --profile custom --system-log selected.log
cp state/spool.jsonl before.jsonl
# Test-only durable receipt. The authenticated receiver has a separate journey.
printf '2\n' > state/ack
"$bin" --verify --reliable --state state
test "$(stat -c '%a' state/spool.jsonl)" = 600
test "$(stat -c '%a' state/log.cursor)" = 600
test ! -e state/log.pending
`

function verify(raw, after, active) {
  assert(!raw.includes('EXCLUDED_'), 'a private fixture field was retained')
  const rows = raw.split('\n').map((line) => JSON.parse(line))
  const retained = after.split('\n')
  assert.deepEqual(retained.slice(0, -1), raw.split('\n').slice(2))
  const marker = JSON.parse(retained.at(-1))
  assert.equal(marker.kind, 'connection_test')
  assert.equal(marker.sequence, rows.length + 1)
  const [root, child, client, server] = active.split(' ').map(Number)
  assert([root, child, client, server].every((n) => n > 1))
  const select = (kind) => rows.filter((row) => row.kind === kind)
  const one = (kind, match = () => true) => {
    const hits = select(kind).filter(match)
    assert.equal(hits.length, 1, 'expected exactly one matching ' + kind)
    return hits[0]
  }
  const registration = one('endpoint_registration')
  assert.equal(registration.os, 'linux')
  one('connection_test')
  for (const [i, row] of rows.entries()) {
    assert.equal(row.schema, 1)
    assert.equal(row.sequence, i + 1)
    assert.equal(row.device_id, registration.device_id)
    assert.equal(row.host_alias, 'synthetic-node')
    assert(Number.isSafeInteger(row.observed_unix_ms) && row.observed_unix_ms > 0)
    for (const key of [
      'argv',
      'command_line',
      'environment',
      'payload',
      'user',
      'username',
      'password',
      'raw',
    ]) {
      assert(!(key in row), 'unexpected telemetry field ' + key)
    }
  }
  const health = select('endpoint_health')
  assert.deepEqual(
    [...new Set(health.map((r) => r.collection_profile))],
    ['minimal', 'advanced', 'standard', 'custom'],
  )
  for (const row of health) {
    assert.equal(row.collector_resource_visibility, 'available')
    assert(row.collector_max_rss_bytes > 0 && row.logical_cpus > 0)
    assert(row.collector_cpu_user_ms >= 0 && row.collector_cpu_system_ms >= 0)
    assert.equal(row.process_error, null)
    if (['minimal', 'custom'].includes(row.collection_profile)) {
      assert.equal(row.process_visibility, 'disabled')
      assert.equal(row.process_count, 0)
      assert.equal(row.metrics_visibility, 'disabled')
      assert.equal(row.network_visibility, 'disabled')
      assert(!('cpu_total_ticks' in row))
      continue
    }
    assert.equal(row.process_scope, 'tree')
    assert.equal(row.process_visibility, 'polling')
    assert([1, 2].includes(row.process_count))
    assert.equal(row.metrics_visibility, 'available')
    for (const [total, remaining] of [
      ['cpu_total_ticks', 'cpu_idle_ticks'],
      ['memory_total_bytes', 'memory_available_bytes'],
      ['disk_total_bytes', 'disk_available_bytes'],
    ])
      assert(row[total] > 0 && row[remaining] >= 0 && row[remaining] <= row[total], total)
    for (const key of ['network_visibility', 'security_event_visibility', 'software_visibility']) {
      assert.equal(row[key], row.collection_profile === 'advanced' ? 'polling' : 'disabled')
    }
  }
  const baseline = select('process_observed')
  assert.equal(baseline.length, 2)
  assert(
    baseline.every((r) => r.pid === root && r.ppid === 0 && !r.parent && r.name === 'scope-fixture'),
  )
  const start = one('process_start')
  const exit = one('process_exit')
  assert.equal(start.name, 'sleep')
  assert.equal(start.pid, child)
  assert.equal(start.ppid, root)
  assert.equal(start.parent, baseline[0].proc)
  assert.equal(start.process_start_clock, 'boot_ticks')
  assert.equal(start.proc, exit.proc)
  assert(start.sequence < exit.sequence)
  const connections = select('network_connection')
  assert(
    connections.every(
      (r) => r.protocol === 'tcp' && r.src_ip === '127.0.0.1' && r.dst_ip === '127.0.0.1',
    ),
  )
  for (const change of ['opened', 'closed']) {
    one(
      'network_connection',
      (r) => r.change === change && r.src_port === client && r.dst_port === server,
    )
  }
  for (const [kind, contents] of [
    ['file_integrity_observation', 'first fixture revision\n'],
    ['file_integrity_change', 'second fixture revision\n'],
  ]) {
    const row = one(kind)
    assert.equal(row.path, 'watched')
    assert.equal(row.bytes, Buffer.byteLength(contents))
    assert.equal(row.sha256, createHash('sha256').update(contents).digest('hex'))
    assert(!raw.includes(contents.trim()))
  }
  assert.deepEqual(
    select('login').map((r) => [r.result, r.src_ip]),
    [
      ['failure', '192.0.2.45'],
      ['success', '2001:db8::5'],
    ],
  )
  assert.deepEqual(
    select('service_change').map((r) => r.change),
    ['started', 'stopped', 'failed'],
  )
  assert.equal(one('security_event').action, 'apparmor_denied')
  assert.deepEqual(
    select('software_inventory').map((r) => [r.package, r.version, r.change]),
    [
      ['lab-indexer', '1.0', 'observed'],
      ['lab-old', '1.0', 'observed'],
      ['lab-indexer', '2.0', 'updated'],
      ['lab-new', '1.0', 'installed'],
      ['lab-old', '1.0', 'removed'],
    ],
  )
  return {
    status: 'PASS',
    os: registration.os,
    arch: registration.arch,
    container: { network: 'none', mounts: 0, privileged: false, non_root: true },
    live: {
      process_starts: 1,
      process_exits: 1,
      loopback_tcp_transitions: connections.length,
      file_integrity_records: 2,
      health: health.length,
    },
    synthetic: {
      logins: 2,
      service_changes: 3,
      security_events: 1,
      software_records: 5,
      acknowledged_prefix: 2,
    },
    total_before_test_ack: rows.length,
    record_count_after_test_ack_and_marker: retained.length,
    log_restart_verified: true,
    remote_delivery_tested: false,
  }
}

let id
try {
  const host = docker(['context', 'inspect', 'desktop-linux', '--format', '{{.Endpoints.docker.Host}}'])
  assert(host.startsWith('unix:///'), 'a local Docker Desktop Unix socket is required')
  id = docker([
    'run',
    '--detach',
    '--rm',
    '--pull',
    'never',
    '--network',
    'none',
    '--user',
    user,
    '--cap-drop',
    'ALL',
    '--security-opt',
    'no-new-privileges',
    '--cpus',
    '1',
    '--memory',
    '768m',
    '--memory-swap',
    '768m',
    '--pids-limit',
    '96',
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
    image,
    'sleep',
    '180',
  ])
  assert.match(id, /^[a-f0-9]{64}$/)
  const limits = docker([
    'inspect',
    '--format',
    '{{.HostConfig.NetworkMode}}:{{len .Mounts}}:{{len .NetworkSettings.Ports}}:{{.HostConfig.Privileged}}:{{.Config.User}}:{{.HostConfig.PidMode}}',
    id,
  ])
  assert.match(limits, /^none:0:0:false:12000:12000:(private)?$/)
  const exec = (argv, input) => docker(['exec', '-i', id, ...argv], input)
  exec(['mkdir', '-p', project + '/src', lab])
  for (const name of [
    'Cargo.toml',
    'Cargo.lock',
    'src/lib.rs',
    'src/main.rs',
    'src/linux.rs',
    'src/policy.rs',
    'src/poll.rs',
    'src/reliable.rs',
    'src/sources.rs',
  ]) {
    assert(lstatSync(source + name).isFile())
    docker(['cp', source + name, id + ':' + project + '/' + name])
  }
  exec(['cargo', 'build', '--offline', '--locked', '--manifest-path', project + '/Cargo.toml'])
  exec(['rustc', '--edition=2021', '-o', lab + '/scope-fixture', '-'], fixture)
  exec(['sh', '-es'], 'cd ' + lab + '\n' + exercise)
  const read = (name) => exec(['cat', lab + '/' + name])
  const result = verify(read('before.jsonl'), read('state/spool.jsonl'), read('active'))
  console.log(JSON.stringify(result))
} finally {
  if (id && /^[a-f0-9]{64}$/.test(id)) docker(['stop', '--time', '1', id])
}
