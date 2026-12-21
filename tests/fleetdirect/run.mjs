// node tests/fleetdirect/run.mjs [desktop-linux|default] [--save NAME]
// node tests/fleetdirect/run.mjs [desktop-linux|default] --from DIR \
//   --server-sha256 HEX --agent-sha256 HEX --endpoint-sha256 HEX
// Run from the project root with the pinned local image and Go archive.
// Only source builds need web/dist and the Go module cache. --from reads
// exactly three files with independently approved digests. No host mounts.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { isIPv4 } from 'node:net'
import { join } from 'node:path'
import {
  approved,
  committedFixtures,
  destination,
  productSources,
  validateInputs,
  options,
  products,
  saveVerified,
  sha256,
  snapshot,
  verifyBinary,
} from './inputs.mjs'

const request = options(process.argv.slice(2))
const { context, mode } = request
const supplied = mode === 'from' ? approved(request) : null
if (mode === 'save') {
  const dir = destination(request.name)
  for (const name of products) {
    execFileSync('git', ['check-ignore', '--quiet', '--', join(dir, name)])
  }
}
const image = 'rust:1.88-slim-bookworm'
const digest = 'rust@sha256:38bc5a86d998772d4aec2348656ed21438d20fcdce2795b56ca434cf21430d89'
const archive = '.work/linux/go1.26.4.linux-arm64.tar.gz'
const sha = 'ef758ae7c6cf9267c9c0ef080b8965f453d89ab2d25d9eb22de4405925238768'
const user = '12000:12000'
const summary = {
  command:
    'node tests/fleetdirect/run.mjs ' +
    context +
    (mode === 'save'
      ? ' --save NAME'
      : supplied
        ? ' --from DIR --server-sha256 HEX --agent-sha256 HEX --endpoint-sha256 HEX'
        : ''),
  mode,
  harness_revision: execFileSync('git', ['rev-parse', 'HEAD']).toString().trim(),
  product_source: supplied
    ? 'provided files, approved SHA-256'
    : 'working sources, CGO Lite, Cargo release',
  coverage: 'Linux ARM64 containers, production Lite and SQLite, direct mTLS, no model',
  image: digest,
  started: new Date().toISOString(),
}
const containers = new Set()
let network

function docker(args, input, expectedError) {
  const p = spawnSync('docker', ['--context', context, ...args], {
    input,
    timeout: 300000,
    maxBuffer: 96 << 20,
    stdio: ['pipe', 'pipe', 'pipe'],
  })
  if (p.error) throw p.error
  const diagnostic = p.stderr.toString().trim()
  if (expectedError) {
    assert(
      p.status === 1 && diagnostic.includes(expectedError),
      'expected a controlled failure: ' + expectedError,
    )
    return
  }
  if (p.status !== 0) throw new Error('Docker ' + args[0] + ' failed: ' + diagnostic.slice(-1500))
  return p.stdout
}
const text = (args, input) => docker(args, input).toString().trim()
const inside = (id, ...args) => text(['exec', id, ...args])
const shell = (id, script) => inside(id, 'sh', '-ec', script)
const pipe = (id, script, data) => docker(['exec', '-i', id, 'sh', '-ec', 'umask 077; ' + script], data)
const start = (id, script, ...args) =>
  text(['exec', '-d', id, 'sh', '-ec', 'umask 077; ' + script, 'lab', ...args])
function stop(id) {
  docker(['stop', '-t', '1', id])
  containers.delete(id)
}
function cleanup() {
  for (const id of containers) {
    try {
      stop(id)
    } catch {
      console.error('Container cleanup failed. Its lifetime is bounded to 12 minutes.')
      process.exitCode = 1
    }
  }
  if (network) {
    docker(['network', 'rm', network])
    network = undefined
  }
}
for (const signal of ['SIGINT', 'SIGTERM'])
  process.once(signal, () => {
    cleanup()
    process.exit(1)
  })

function launch(imageID, net, builder = false) {
  const memory = builder ? '2500m' : '384m'
  const id = text([
    'run',
    '-d',
    '--rm',
    '--pull=never',
    '--network',
    net,
    '--user',
    user,
    '--read-only',
    '--cap-drop',
    'ALL',
    '--security-opt',
    'no-new-privileges',
    '--pids-limit',
    '160',
    '--cpus',
    '2',
    '--memory',
    memory,
    '--memory-swap',
    memory,
    '--env',
    'HOME=/tmp',
    '--tmpfs',
    '/tmp:rw,exec,nodev,nosuid,uid=12000,gid=12000,mode=0700,size=' + (builder ? '1700m' : '128m'),
    '--workdir',
    '/tmp',
    imageID,
    'sleep',
    '720',
  ])
  assert.match(id, /^[a-f0-9]{64}$/)
  containers.add(id)
  const metadata = JSON.parse(
    text([
      'inspect',
      '--format',
      '[{{json .HostConfig.PortBindings}},{{json .Mounts}},{{json .NetworkSettings.Networks}},{{.HostConfig.Privileged}}]',
      id,
    ]),
  )
  const [ports, mounts, nets, privileged] = metadata
  assert(!privileged && Object.keys(ports || {}).length === 0)
  assert((mounts || []).every((m) => m.Type === 'tmpfs'))
  const [iface] = Object.values(nets)
  assert.equal(Object.keys(nets).length, 1)
  if (!builder) assert.equal(iface.NetworkID, network)
  shell(
    id,
    `test "$(id -u)" = 12000
    grep -Eq '^CapEff:[[:space:]]+0+$' /proc/self/status
    grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status
    awk 'NR>1 && $2=="00000000" {exit 1}' /proc/net/route`,
  )
  return { id, ip: iface.IPAddress }
}

// Transfer only explicit build inputs through stdin. No checkout metadata,
// local databases, configuration directories or host environment files.
function sourceFiles(dir, names) {
  validateInputs(dir, names)
  return execFileSync('tar', ['--format=ustar', '-cf', '-', '--', ...names], {
    cwd: dir,
    env: { PATH: process.env.PATH, COPYFILE_DISABLE: '1', LC_ALL: 'C' },
    maxBuffer: 24 << 20,
  })
}

function buildProducts(id) {
  summary.revision = summary.harness_revision
  const source = productSources()
  const cache = execFileSync('go', ['env', 'GOMODCACHE'], {
    env: { ...process.env, GOPROXY: 'off', GOTOOLCHAIN: 'local' },
  })
    .toString()
    .trim()
  const deps = [
    ...snapshot('go.mod', 256 << 10)
      .toString()
      .matchAll(/^\s+([a-z0-9.-]+\/[a-z0-9./-]+) (v[\d.]+)$/gm),
  ].flatMap(([, mod, version]) =>
    ['info', 'mod', 'zip'].map((ext) => mod + '/@v/' + version + '.' + ext),
  )
  console.log('Building Linux ARM64 Lite with CGO, the Go agent and Rust release collector offline.')
  pipe(id, 'mkdir modules; tar -xf - -C modules', sourceFiles(join(cache, 'cache/download'), deps))
  const inputs = sourceFiles('.', source)
  const inputHash = createHash('sha256').update(inputs)
  pipe(id, 'mkdir src; tar -xf - -C src', inputs)
  pipe(id, 'mkdir -p src/internal/app/lessons src/testdata/third-export')
  for (const [name, bytes] of committedFixtures(summary.revision)) {
    inputHash.update(name + '\0' + sha256(bytes))
    pipe(id, 'cat > src/' + name, bytes)
  }
  summary.input_sha256 = inputHash.digest('hex')
  shell(
    id,
    `umask 077
    export PATH=/tmp/go/bin:$PATH GOPROXY=file:///tmp/modules GOSUMDB=off GOTOOLCHAIN=local GOENV=off
    export GOMAXPROCS=2 CARGO_HOME=/tmp/cargo CARGO_NET_OFFLINE=true
    cd /tmp/src
    CGO_ENABLED=1 go build -mod=readonly -trimpath -buildvcs=false -o /tmp/bluesoc .
    CGO_ENABLED=0 go build -mod=readonly -trimpath -buildvcs=false -o /tmp/bluesoc-agent ./cmd/bluesoc-agent
    cargo build --release --offline --locked --manifest-path endpoint/Cargo.toml --target-dir /tmp/build
    cp /tmp/build/release/bluesoc-endpoint /tmp/bluesoc-endpoint`,
  )
  return products
}

function prepare(imageID) {
  const toolchain = snapshot(archive)
  assert.equal(sha256(toolchain), sha)
  const helper = snapshot('tests/fleetdirect/main.go', 128 << 10)
  summary.dashboard_source_sha256 = sha256(helper)
  const { id } = launch(imageID, 'none', true)
  pipe(id, 'tar -xzf -', toolchain)
  const built = supplied ? [] : buildProducts(id)
  console.log('Building the local dashboard test client separately.')
  pipe(id, 'cat > dashboard.go', helper)
  shell(
    id,
    `umask 077
    export GOENV=off GOTOOLCHAIN=local GO111MODULE=off GOPROXY=off GOSUMDB=off GOMAXPROCS=2
    CGO_ENABLED=0 /tmp/go/bin/go build -trimpath -buildvcs=false -o dashboard dashboard.go`,
  )
  const names = [...built, 'dashboard']
  const hashes = Object.fromEntries(
    inside(id, 'sha256sum', ...names)
      .split('\n')
      .map((line) => line.split(/\s+/).reverse()),
  )
  const binaries = { ...supplied }
  for (const name of names) {
    const bytes = docker(['exec', id, 'cat', name])
    verifyBinary(name, bytes, hashes[name])
    binaries[name] = bytes
  }
  summary.binary_sha256 = Object.fromEntries(
    products.map((name) => [name, supplied ? request.expected[name] : hashes[name]]),
  )
  summary.dashboard_sha256 = hashes.dashboard
  stop(id)
  return binaries
}

function install(id, binaries, names) {
  for (const name of names) {
    const expected = name === 'dashboard' ? summary.dashboard_sha256 : summary.binary_sha256[name]
    verifyBinary(name, binaries[name], expected)
    pipe(id, 'cat > ' + name, binaries[name])
    assert.equal(inside(id, 'sha256sum', name), expected + '  ' + name)
    inside(id, 'chmod', '0500', name)
  }
}

function exercise(imageID, bins) {
  network = text([
    'network',
    'create',
    '--driver',
    'bridge',
    '--internal',
    '--opt',
    'com.docker.network.bridge.gateway_mode_ipv4=isolated',
    'bluesoc-test-' + randomBytes(8).toString('hex'),
  ])
  assert.match(network, /^[a-f0-9]{64}$/)
  assert.equal(text(['network', 'inspect', '--format', '{{.Internal}}', network]), 'true')
  const receiver = launch(imageID, network)
  const one = launch(imageID, network)
  const two = launch(imageID, network)
  const ips = [receiver.ip, one.ip, two.ip]
  assert(ips.every((ip) => isIPv4(ip) && !ip.startsWith('127.')) && new Set(ips).size === 3)
  const server = receiver.id
  install(server, bins, ['bluesoc', 'dashboard'])
  for (const agent of [one, two]) install(agent.id, bins, ['bluesoc-agent', 'bluesoc-endpoint'])
  inside(server, './dashboard', 'init')
  const api = (...args) => JSON.parse(inside(server, './dashboard', ...args))
  const launchServer = () => {
    start(
      server,
      `echo $$ >server.pid
      exec ./bluesoc serve -profile lite -db /tmp/lite.db -access /tmp/policy.json -port 18123 \
      -fleet-workspace fleet-direct -fleet-dir /tmp/receiver \
      -fleet-host "$1" -fleet-listen "$1:19443" >/tmp/receiver.log 2>&1`,
      receiver.ip,
    )
    shell(
      server,
      `for i in $(seq 1 100); do
      if ./dashboard fleet >/dev/null 2>&1; then exit 0; fi
      sleep 0.1
    done; cat receiver.log >&2; exit 1`,
    )
    assert.equal(api('fleet').origin, 'https://' + receiver.ip + ':19443')
  }
  const halt = (crash = false) =>
    shell(
      server,
      `pid=$(cat server.pid)
       test "$pid" -gt 1 && test "$(readlink /proc/"$pid"/exe)" = /tmp/bluesoc || exit 1
       kill -` +
        (crash ? 'KILL' : 'TERM') +
        ` "$pid"
       for i in $(seq 1 100); do kill -0 "$pid" 2>/dev/null || exit 0; sleep 0.05; done; exit 1`,
    )
  const command = (agent, op) => ['exec', '-i', agent.id, './bluesoc-agent', op, '-state', '/tmp/state']
  const ack = (agent) => Number(inside(agent.id, 'cat', 'state/collector/ack'))
  const ready = performance.now()
  let selectedPID
  const enroll = (agent, alias, profile) => {
    const grant = docker(['exec', server, './dashboard', 'grants', alias, profile])
    assert.match(
      docker(['exec', '-i', agent.id, './bluesoc-agent', 'check', '-grant', '-'], grant).toString(),
      /Receiver TLS verified/,
    )
    docker([...command(agent, 'enroll'), '-grant', '-'], grant)
    docker(
      ['exec', '-i', agent.id, './bluesoc-agent', 'enroll', '-state', '/tmp/retry', '-grant', '-'],
      grant,
      'enrollment grant is invalid, expired or already used',
    )
    const state = JSON.parse(text(command(agent, 'status')))
    assert(state.alias === alias && state.profile === profile && state.workspace === 'fleet-direct')
    assert.match(state.id, /^[a-f0-9]{32}$/)
    agent.device = state.id
    agent.alias = alias
    docker(command(agent, 'verify'))
    assert.equal(ack(agent), 2)
  }
  const evidence = (unacknowledged = 0) => {
    const { events, next } = api('events')
    assert(!next && events.length === new Set(events.map((e) => e.id)).size)
    const { devices } = api('fleet')
    assert.equal(devices.length, 2)
    for (const agent of [one, two]) {
      const d = devices.find((v) => v.id === agent.device)
      const rows = events.filter((e) => e.attrs.device_id === agent.device)
      assert(d && d.alias === agent.alias && d.verified_at && d.version && d.events === rows.length)
      assert.equal(rows.length, ack(agent) + (agent === two ? unacknowledged : 0))
      let retired = false
      for (const [i, e] of rows.sort((a, b) => a.attrs.sequence - b.attrs.sequence).entries()) {
        assert(
          e.host === d.alias && e.source === 'authenticated-endpoint' && e.workspace === 'fleet-direct',
        )
        assert.equal(e.id, d.id + ':' + (i + 1))
        if (e.kind.startsWith('file_integrity_')) {
          assert(agent === two && e.attrs.path === '/tmp/lab-input')
          const contents = {
            file_integrity_observation: 'blue fixture',
            file_integrity_change: 'green revision',
          }[e.kind]
          assert(contents && !JSON.stringify(e).includes(contents))
          assert.equal(e.attrs.sha256, createHash('sha256').update(contents).digest('hex'))
        } else if (e.kind === 'process_observed' || e.kind === 'process_exit') {
          retired = e.kind === 'process_exit'
          assert(
            agent === two &&
              e.attrs.name === 'sleep' &&
              e.attrs.pid === selectedPID &&
              e.attrs.ppid === 0,
          )
        } else assert(['endpoint_registration', 'connection_test', 'endpoint_health'].includes(e.kind))
        if (e.kind === 'endpoint_health') {
          if (agent === two) {
            assert.equal(e.attrs.process_scope, 'single')
            assert.equal(e.attrs.process_visibility, retired ? 'error' : 'polling')
            if (retired) {
              assert.equal(e.attrs.process_count, 0)
              assert.equal(
                e.attrs.process_error,
                'selected process retired, restart with a new explicit scope',
              )
            }
            assert([0, 1].includes(e.attrs.process_count))
          } else {
            assert.equal(e.attrs.process_count, 0)
            assert.equal(e.attrs.process_visibility, 'disabled')
          }
          for (const field of ['metrics', 'network', 'software', 'security_event'])
            assert.equal(e.attrs[field + '_visibility'], 'disabled')
        }
      }
      assert.equal(rows[0].kind, 'endpoint_registration')
      assert.equal(rows[1].kind, 'connection_test')
    }
    assert.equal(events.length, ack(one) + ack(two) + unacknowledged)
    return events.map((e) => e.id + '/' + e.hash).sort()
  }
  const investigation = () => {
    const { cases } = api('state')
    assert.equal(cases.length, 1)
    const [incident] = cases
    assert.equal(incident.alerts.length, 1)
    const [alert] = incident.alerts
    assert.equal(alert.rule_id, 'fleet-file-integrity')
    const changed = api('events')
      .events.filter((e) => e.kind.startsWith('file_integrity_'))
      .sort((a, b) => a.attrs.sequence - b.attrs.sequence)
    assert.deepEqual(
      changed.map((e) => e.kind),
      ['file_integrity_observation', 'file_integrity_change'],
    )
    assert.equal(alert.event_id, changed[1].id)
    assert.deepEqual(
      alert.evidence_ids,
      changed.map((e) => e.id),
    )
    const { automatic, mode } = api('journal', incident.id)
    assert.equal(mode, 'investigate')
    assert.equal(automatic.length, 1)
    const [{ report }] = automatic
    assert(report.verified && report.provider === 'deterministic-local' && !report.model)
    assert(report.technical_report && report.executive_report && report.findings.length > 0)
    for (const f of report.findings)
      assert(
        f.verified &&
          f.event_ids.length > 0 &&
          f.event_ids.every((id) => incident.event_ids.includes(id)),
      )
    return createHash('sha256').update(JSON.stringify({ incident, automatic })).digest('hex')
  }
  launchServer()
  api('investigate')
  enroll(one, 'lab-wren', 'minimal')
  enroll(two, 'lab-kite', 'custom')
  assert.notEqual(one.device, two.device)
  assert.equal(evidence().length, 4)
  assert.equal(api('state').cases.length, 0)
  const fingerprint = () => inside(one.id, 'sha256sum', 'state/identity.json')
  const before = fingerprint()
  docker(command(one, 'rotate'))
  assert(before !== fingerprint(), 'rotation must persist a replacement credential')
  console.log(
    'Direct TLS enrollment, single-use grants, two identities, verification and rotation passed.',
  )

  halt()
  for (const agent of [one, two]) {
    docker(command(agent, 'verify'), undefined, 'fleet service temporarily unavailable')
    assert.equal(ack(agent), 2)
  }
  start(
    two.id,
    `printf 'blue fixture' >lab-input
  /bin/sleep 90 & app=$!; echo "$app" >selected.pid
  ./bluesoc-agent run -state /tmp/state -process-scope single:$app -watch-file /tmp/lab-input -interval 500ms >agent.log 2>&1 &
  pid=$!; echo "$pid" >agent.pid; wait "$pid"; touch stopped`,
  )
  shell(
    two.id,
    `wait_row() {
    for i in $(seq 1 100); do
      if grep -qF "$1" state/collector/spool.jsonl; then return 0; fi
      sleep 0.1
    done; cat agent.log >&2; exit 1
  }
  wait_row '"kind":"file_integrity_observation"'
  wait_row '"kind":"process_observed"'
  kill -TERM "$(cat selected.pid)"
  wait_row '"kind":"process_exit"'
  wait_row 'selected process retired'
  printf 'green revision' >replacement; mv replacement lab-input
  wait_row '"kind":"file_integrity_change"'
  kill -TERM "$(cat agent.pid)"
  for i in $(seq 1 100);do test ! -e stopped || exit 0;sleep 0.1;done;exit 1`,
  )
  selectedPID = Number(inside(two.id, 'cat', 'selected.pid'))
  const pending = Number(shell(two.id, 'wc -l <state/collector/spool.jsonl'))
  assert.equal(JSON.parse(text(command(two, 'queue'))).pending_records, pending)
  assert(pending >= 5 && pending < 100 && ack(two) === 2)
  start(
    one.id,
    `./bluesoc-agent run -state /tmp/state -interval 5s >agent.log 2>&1 &
    pid=$!; echo "$pid" >agent.pid; wait "$pid"; touch stopped`,
  )
  shell(
    one.id,
    `for i in $(seq 1 100); do
    if grep -q 'Delivery paused' agent.log && grep -q '"kind":"endpoint_health"' state/collector/spool.jsonl; then exit 0; fi
    sleep 0.1
  done; cat agent.log >&2; exit 1`,
  )
  launchServer()
  shell(
    one.id,
    `for i in $(seq 1 200); do
    if test "$(cat state/collector/ack)" -ge 4; then break; fi
    sleep 0.1
  done
  test "$(cat state/collector/ack)" -ge 4
  kill -TERM "$(cat agent.pid)"
  for i in $(seq 1 100); do test ! -e stopped || exit 0; sleep 0.1; done; exit 1`,
  )
  docker(command(one, 'flush'))
  // Force a real client-side ack write failure after the SQLite commit.
  shell(two.id, 'chmod 0500 state/collector')
  docker(command(two, 'flush'), undefined, 'permission denied')
  assert.equal(ack(two), 2)
  shell(two.id, 'chmod 0700 state/collector')
  const saved = evidence(pending)
  const proc = api('events')
    .events.filter((e) => e.kind.startsWith('process_'))
    .sort((a, b) => a.attrs.sequence - b.attrs.sequence)
  assert.deepEqual(
    proc.map((e) => e.kind),
    ['process_observed', 'process_exit'],
  )
  summary.real_process_lifecycle = proc.map((e) => e.kind)
  summary.launch_to_process_query_including_outage_ms = Math.round(performance.now() - ready)
  const reportHash = investigation()
  halt(true)
  launchServer()
  assert(
    text(command(two, 'flush')).includes(
      'through ' + (2 + pending) + ', 0 new, ' + pending + ' duplicates',
    ),
  )
  assert.equal(JSON.parse(text(command(two, 'queue'))).pending_records, 0)
  assert.deepEqual(evidence(), saved)
  assert.equal(investigation(), reportHash)
  console.log('Offline buffering, automatic reconnection, server restart and idempotent replay passed.')

  api('revoke', one.device)
  docker(command(one, 'verify'), undefined, 'device certificate is no longer active')
  assert.deepEqual(evidence(), saved)
  halt()
  launchServer()
  docker(command(one, 'flush'), undefined, 'device certificate is no longer active')
  assert.equal(api('fleet').devices.find((d) => d.id === one.device).status, 'revoked')
  docker(command(two, 'verify'))
  const final = evidence()
  assert.equal(final.length, saved.length + 1)
  assert(saved.every((x) => final.includes(x)))
  assert.equal(investigation(), reportHash)
  summary.unique_events = final.length
  summary.replayed = pending
  summary.alerts = 1
  summary.automatic_reports = 1
  halt()
  console.log(
    'Persistent revocation and independent delivery passed. Unique SQLite events:',
    final.length,
  )
}

let binaries
try {
  assert(
    text(['context', 'inspect', context, '--format', '{{.Endpoints.docker.Host}}']).startsWith(
      'unix://',
    ),
  )
  const [imageID, os, arch, digests] = JSON.parse(
    text([
      'image',
      'inspect',
      '--format',
      '[{{json .Id}},{{json .Os}},{{json .Architecture}},{{json .RepoDigests}}]',
      image,
    ]),
  )
  assert(os === 'linux' && arch === 'arm64' && digests.includes(digest), 'unexpected Docker image')
  binaries = prepare(imageID)
  exercise(imageID, binaries)
} finally {
  cleanup()
}
assert(!process.exitCode, 'Cleanup failed. No output was saved.')
if (mode === 'save') saveVerified(request.name, binaries, summary.binary_sha256)
console.log(JSON.stringify({ ...summary, completed: new Date().toISOString(), result: 'PASS' }))
