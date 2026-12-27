// Private lab only. Run the Linux endpoint inside a networkless guest with a
// fixed process scope. There is no host-collector or network fallback.
import { spawnSync } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import {
  closeSync,
  constants,
  fstatSync,
  fsyncSync,
  lstatSync,
  openSync,
  readSync,
  writeSync,
} from 'node:fs'
import { dirname, extname, isAbsolute, normalize } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { parseArgs } from 'node:util'
import { environment } from '../protection/processes.mjs'

const image = 'debian:bookworm-slim'
const maxOutput = 2 << 20
const lifetime = 3600

class LabError extends Error {}
function requireLab(ok, message) {
  if (!ok) throw new LabError(message)
}

function docker(context, args, input) {
  const result = spawnSync('docker', ['--context', context, ...args], {
    input,
    env: environment(),
    timeout: 20000,
    maxBuffer: 64 << 10,
    stdio: [input ? 'pipe' : 'ignore', 'pipe', 'pipe'],
  })
  requireLab(
    result.status === 0,
    'Local Linux guest failed during ' + args[0] + '. Check Docker and the cached Debian image.',
  )
  return result.stdout.toString('utf8').trim()
}

function localContext() {
  const ctx =
    process.env.BLUE_DOCKER_CONTEXT || (process.platform === 'darwin' ? 'desktop-linux' : 'default')
  requireLab(['desktop-linux', 'default'].includes(ctx), 'Use a local Docker context.')
  const address = docker(ctx, ['context', 'inspect', ctx, '--format', '{{.Endpoints.docker.Host}}'])
  requireLab(address.startsWith('unix:///'), 'Use a local Docker socket.')
  return ctx
}

function binary(file) {
  requireLab(isAbsolute(file), 'Supply an absolute path to the Linux collector.')
  const fd = openSync(file, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK)
  try {
    const stat = fstatSync(fd)
    requireLab(
      stat.isFile() && stat.size > 64 && stat.size <= 16 << 20,
      'Expected a small Linux collector executable.',
    )
    const data = Buffer.alloc(stat.size)
    for (let used = 0; used < data.length; ) {
      const n = readSync(fd, data, used, data.length - used, used)
      requireLab(n > 0, 'Incomplete guest collector.')
      used += n
    }
    requireLab(
      fstatSync(fd).size === stat.size &&
        data.readUInt32BE(0) === 0x7f454c46 &&
        data[4] === 2 &&
        data[5] === 1,
      'Expected a Linux ELF64 collector.',
    )
    const arch = { 183: 'arm64', 62: 'amd64' }[data.readUInt16LE(18)]
    requireLab(arch, 'Only Linux x64 and ARM64 collectors can run in the lab.')
    return { data, arch, digest: createHash('sha256').update(data).digest('hex') }
  } finally {
    closeSync(fd)
  }
}

function checkFile(file, fd) {
  const st = fstatSync(fd)
  const current = lstatSync(file)
  requireLab(
    st.isFile() &&
      st.nlink === 1 &&
      st.ino === current.ino &&
      st.dev === current.dev &&
      st.uid === process.getuid() &&
      (st.mode & 0o777) === 0o600 &&
      st.size <= maxOutput,
    'Select a private, single-link lab file no larger than 2 MiB.',
  )
  return st.size
}

export function openLabOutput(file) {
  requireLab(
    isAbsolute(file) && normalize(file) === file && extname(file) === '.jsonl',
    'Choose an absolute lab JSONL path.',
  )
  const dir = lstatSync(dirname(file))
  requireLab(
    dir.isDirectory() && dir.uid === process.getuid() && (dir.mode & 0o077) === 0,
    'Choose a private lab directory.',
  )
  const fd = openSync(
    file,
    constants.O_RDWR |
      constants.O_APPEND |
      constants.O_CREAT |
      constants.O_NOFOLLOW |
      constants.O_NONBLOCK,
    0o600,
  )
  try {
    const size = checkFile(file, fd)
    if (size) {
      const head = Buffer.alloc(80)
      const last = Buffer.alloc(1)
      readSync(fd, head, 0, head.length, 0)
      readSync(fd, last, 0, 1, size - 1)
      requireLab(
        /^\{"id":"lab-node-[0-9a-f-]{36}-[0-9]+",/.test(head.toString('utf8')) && last[0] === 10,
        'Use an empty file or a complete output from this lab.',
      )
    }
    return fd
  } catch (err) {
    closeSync(fd)
    throw err
  }
}

// Only the initial observation of the fixed PID and a synthetic unit change
// accompany the first heartbeat. Each later one-shot poll must still see PID 1.
export function project(rows, run, previous, pollMs = 0) {
  const healthIndex = rows.findLastIndex((r) => r.kind === 'endpoint_health')
  const health = rows[healthIndex]
  requireLab(
    health?.schema === 1 &&
      health.os === 'linux' &&
      health.host_alias === 'lab-worker' &&
      health.collection_profile === 'custom' &&
      health.process_scope === 'single' &&
      health.metrics_visibility === 'disabled' &&
      health.network_visibility === 'disabled' &&
      health.security_event_visibility === 'polling' &&
      health.process_visibility === 'polling' &&
      health.process_error === null &&
      health.process_count === 1 &&
      Number.isSafeInteger(health.observed_unix_ms) &&
      health.observed_unix_ms > 0,
    'The guest did not confirm a fresh, scoped collection.',
  )
  const sample = rows.slice(healthIndex)
  requireLab(
    Number.isSafeInteger(pollMs) &&
      pollMs >= 0 &&
      pollMs <= 20000 &&
      sample.length === (previous ? 2 : 3) &&
      sample.at(-1).kind === 'process_observed' &&
      (previous || sample[1].kind === 'service_change'),
    'The isolated poll did not return exactly the expected sample.',
  )
  // In the Rust poller the unit log is read first, then health and process
  // share a second clock read. Preserve the unit timestamp. Allow only the
  // measured duration of this one docker exec, never an adjacent poll.
  // The registration is sequence 1 and is not part of the projected sample.
  let sequence = previous || 1
  for (const r of sample) {
    const early = health.observed_unix_ms - r.observed_unix_ms
    requireLab(
      r.schema === 1 &&
        r.host_alias === 'lab-worker' &&
        r.device_id === health.device_id &&
        Number.isSafeInteger(r.observed_unix_ms) &&
        r.observed_unix_ms > 0 &&
        (early === 0 || (r.kind === 'service_change' && early > 0 && early <= pollMs)) &&
        Number.isSafeInteger(r.sequence) &&
        r.sequence === sequence + 1,
      'Guest sample identity, sequence or time changed unexpectedly.',
    )
    sequence = r.sequence
  }
  const processRow = sample.find(
    (r) => r.kind === 'process_observed' && r.name === 'sleep' && r.pid === 1,
  )
  const unit = sample.find(
    (r) => r.kind === 'service_change' && r.change === 'started' && r.service === 'fixture-api.service',
  )
  requireLab(processRow && (previous || unit), 'Expected the guest process and initial sample unit.')
  const record = (r, kind, extra) => ({
    id: 'lab-node-' + run + '-' + r.sequence,
    ts: new Date(r.observed_unix_ms).toISOString(),
    kind,
    ...extra,
  })
  const events = [record(health, 'heartbeat')]
  if (!previous) {
    events.push(record(unit, 'service_start', { unit: unit.service }))
    events.push(record(processRow, 'process_observed', { process: processRow.name }))
  }
  return { events, sequence }
}

const initialize = `
  umask 077
  test "$(id -u)" = 12000
  test "$(awk '/^CapEff:/ { print $2 }' /proc/self/status)" = 0000000000000000
  awk 'NR > 1 && $1 != "lo" {exit 1}' /proc/net/route
  mkdir /tmp/lab
  cd /tmp/lab
  cat > endpoint
  printf '%s  endpoint\\n' "$1" | sha256sum -c - >/dev/null
  chmod 700 endpoint
  ./endpoint --init --device-alias lab-worker --state state >/dev/null
  printf '%s\\n' 'systemd[1]: Started fixture-api.service - Synthetic fixture' > sample.log
`

const collect = `
  cd /tmp/lab
  ./endpoint --once --state state --max-bytes 8192 --profile custom \\
    --process-scope single:1 --system-log /tmp/lab/sample.log >/dev/null
  tail -n 4 state/spool.jsonl
`

function resolveGuest(file) {
  const { data, arch, digest } = binary(file)
  const ctx = localContext()
  const [imageID, cached, volumes] = docker(ctx, [
    'image',
    'inspect',
    image,
    '--format',
    '{{.Id}} {{.Os}}/{{.Architecture}} {{json .Config.Volumes}}',
  ]).split(' ')
  requireLab(
    /^sha256:[a-f0-9]{64}$/.test(imageID) &&
      cached === 'linux/' + arch &&
      ['null', '{}'].includes(volumes),
    'Use the matching cached Debian image without volumes.',
  )
  return { data, arch, digest, ctx, imageID }
}

// Inspect the approved binary and cached image without writing a file or
// spawning a guest. Startup repeats these checks and pins its image by ID.
export function checkLinuxGuest(file) {
  const { arch, imageID } = resolveGuest(file)
  return { arch, imageID }
}

async function main() {
  const { values } = parseArgs({
    options: {
      output: { type: 'string' },
      collector: { type: 'string' },
      once: { type: 'boolean' },
    },
  })
  requireLab(
    values.output && values.collector,
    'Use --output ABSOLUTE_JSONL --collector ABSOLUTE_LINUX_ELF [--once].',
  )
  const { data, digest, ctx, imageID } = resolveGuest(values.collector)
  const fd = openLabOutput(values.output)
  const run = randomUUID()
  const stop = new AbortController()
  const requestStop = () => stop.abort()
  process.on('SIGINT', requestStop)
  process.on('SIGTERM', requestStop)
  let id
  try {
    id = docker(ctx, [
      'run',
      '--pull',
      'never',
      '-d',
      '--rm',
      '--label',
      'io.bluesoc.service-lab=' + run,
      '--network',
      'none',
      '--read-only',
      '--cap-drop',
      'ALL',
      '--security-opt',
      'no-new-privileges',
      '--memory',
      '96m',
      '--memory-swap',
      '96m',
      '--cpus',
      '0.5',
      '--pids-limit',
      '24',
      '--tmpfs',
      '/tmp:rw,exec,nosuid,nodev,size=32m,mode=1777',
      '--user',
      '12000:12000',
      '--log-driver',
      'none',
      '--entrypoint',
      '/bin/sleep',
      imageID,
      String(lifetime),
    ])
    requireLab(/^[a-f0-9]{64}$/.test(id), 'Docker did not identify the new guest.')
    docker(ctx, ['exec', '-i', id, 'sh', '-eu', '-c', initialize, 'lab', digest], data)
    let sequence = 0
    while (!stop.signal.aborted) {
      const started = performance.now()
      const spool = docker(ctx, ['exec', id, 'sh', '-eu', '-c', collect])
      const pollMs = Math.ceil(performance.now() - started)
      const sample = project(
        spool.split('\n').map((line) => JSON.parse(line)),
        run,
        sequence,
        pollMs,
      )
      const block = Buffer.from(sample.events.map((e) => JSON.stringify(e) + '\n').join(''))
      requireLab(checkFile(values.output, fd) + block.length <= maxOutput, 'Lab JSONL reached 2 MiB.')
      requireLab(writeSync(fd, block) === block.length, 'Lab file write was incomplete.')
      fsyncSync(fd)
      if (!sequence)
        console.log('Linux guest ready. Wrote heartbeat, fixture unit and process observation.')
      sequence = sample.sequence
      if (values.once) break
      try {
        await delay(5000, undefined, { signal: stop.signal })
      } catch (error) {
        if (!stop.signal.aborted) throw error
      }
    }
  } finally {
    try {
      if (/^[a-f0-9]{64}$/.test(id)) docker(ctx, ['stop', '-t', '1', id])
    } finally {
      closeSync(fd)
      process.off('SIGINT', requestStop)
      process.off('SIGTERM', requestStop)
    }
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  main().catch((err) => {
    console.error(
      err instanceof LabError
        ? err.message
        : 'Guest collection stopped. Check the approved paths, permissions and guest sample.',
    )
    process.exitCode = 1
  })
}
