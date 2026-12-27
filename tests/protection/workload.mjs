// A reproducible mixed file feed. No HTTP generation and no collector.
// Event timestamps are synthetic. Use writtenAt from the driver to time
// observations and never compare those values to source timestamps.
import { createHash } from 'node:crypto'
import {
  constants,
  closeSync,
  fstatSync,
  fsyncSync,
  lstatSync,
  openSync,
  realpathSync,
  renameSync,
  writeFileSync,
} from 'node:fs'
import { basename, dirname, isAbsolute, join, normalize, sep } from 'node:path'

export const mixedProfile = Object.freeze({ groups: 30, periodMs: 4500, requestsPerGroup: 120 })
const sources = ['nginx', 'app', 'linux']
const scope = ['svc-lab', 'shop', 'production']
const hash = (parts) => createHash('sha256').update(JSON.stringify(parts)).digest('hex')
const prefix = hash(['bluesoc/service/1', ...scope]).slice(0, 32) + ':svc-'
export const eventID = (name, id) => prefix + hash([...scope, 'stream-' + name, id])
const iso = (ms) => new Date(ms).toISOString()

// The late observation was emitted at the start of the group. The repeated
// records are byte-identical to records already confirmed in the first phase.
export function mixPlan(index, epochMs) {
  if (
    !Number.isInteger(index) ||
    index < 0 ||
    index >= mixedProfile.groups ||
    !Number.isSafeInteger(epochMs) ||
    epochMs < 946684800000 ||
    epochMs > 4102444800000
  )
    throw new Error('Invalid mixed group')
  const label = 'blue-' + String(index + 1).padStart(3, '0')
  const unit = label + '.service'
  const at = epochMs + index * mixedProfile.periodMs
  const nginx = [],
    app = []
  for (let i = 0; i < mixedProfile.requestsPerGroup; i++) {
    const when = at - 2000 + i * 15
    const id = hash(['mixed/1', epochMs, index, i]).slice(0, 32)
    const login = i % 5 === 4
    const shared = {
      id,
      request_id: id,
      method: login ? 'POST' : 'GET',
      route: login ? '/api/login' : '/api/orders',
      status: 200,
    }
    nginx.push({ ...shared, ts: iso(when), request_time: 0.021, decision: login ? 'PASSED' : '-' })
    app.push({ ...shared, ts: iso(when - 1), latency_ms: 18, ...(login ? { auth: 'success' } : {}) })
  }
  const heartbeat = { id: label + '-heart', ts: iso(at - 100), kind: 'heartbeat' }
  const observation = {
    id: label + '-process',
    ts: iso(at - 50),
    kind: 'process_observed',
    process: 'server',
  }
  const stop = { id: label + '-stop', ts: iso(at), kind: 'service_stop', unit }
  const start = { id: label + '-start', ts: iso(at + 1), kind: 'service_start', unit }
  return {
    index,
    unit,
    stopID: eventID('linux', stop.id),
    startID: eventID('linux', start.id),
    stopTime: stop.ts,
    startTime: start.ts,
    requestID: nginx.at(-1).request_id,
    lateRequestID: nginx[0].request_id,
    begin: { nginx, app: app.slice(1), linux: [heartbeat, observation, stop] },
    recover: { nginx: [nginx[1]], app: [app[1], app[0]], linux: [heartbeat, start] },
  }
}

// Make an ordinary, minimized Lite event from the synthetic record. Both
// binaries receive exactly the same bytes, including the repeated rows.
export function normalizedLine(type, row) {
  const data = {
    id: eventID(type, row.id),
    host: 'shop',
    service: 'shop',
    environment: 'production',
    product: 'bluesoc-service',
    source_id: 'stream-' + type,
    resource: 'input-' + type,
    reader: type + '/1',
    ts: row.ts,
    kind: row.kind || 'http_request',
  }
  for (const key of ['method', 'route', 'status', 'request_id', 'auth', 'unit', 'process'])
    if (row[key] !== undefined) data[key] = row[key]
  if (type === 'nginx') {
    data.latency_ms = Math.round(row.request_time * 1000)
    if (row.decision !== '-') data.decision = row.decision
  } else if (type === 'app') data.latency_ms = row.latency_ms
  return JSON.stringify(data, Object.keys(data).sort())
}

function counts(groups, opened = false) {
  const started = groups + Number(opened)
  const source = (accepted) => ({ raw: accepted + groups, accepted, duplicates: groups })
  return {
    raw: 247 * groups + 242 * Number(opened),
    accepted: 244 * groups + 242 * Number(opened),
    duplicates: 3 * groups,
    requests: 120 * started,
    paired: 120 * groups + 119 * Number(opened),
    late: groups,
    bySource: {
      'stream-nginx': source(120 * started),
      'stream-app': source(120 * groups + 119 * Number(opened)),
      'stream-linux': source(4 * groups + 3 * Number(opened)),
    },
  }
}

function recoveredDelta() {
  return {
    raw: 5,
    accepted: 2,
    duplicates: 3,
    requests: 0,
    paired: 1,
    late: 1,
    bySource: {
      'stream-nginx': { raw: 1, accepted: 0, duplicates: 1 },
      'stream-app': { raw: 2, accepted: 1, duplicates: 1 },
      'stream-linux': { raw: 2, accepted: 1, duplicates: 1 },
    },
  }
}

function check(condition) {
  if (!condition) throw new Error('Expected exclusively owned mixed lab files')
}
function directory(path) {
  const info = lstatSync(path)
  check(info.isDirectory() && info.uid === process.getuid() && (info.mode & 0o777) === 0o700)
}
function verify(file, path = file.path) {
  check(realpathSync(path) === path)
  const stat = lstatSync(path)
  const fd = fstatSync(file.fd)
  for (const info of [stat, fd]) {
    check(
      info.isFile() &&
        info.uid === process.getuid() &&
        (info.mode & 0o777) === 0o600 &&
        info.nlink === 1 &&
        info.dev === file.dev &&
        info.ino === file.ino &&
        info.size === file.size,
    )
  }
}
function attach(root, path) {
  check(
    typeof path === 'string' &&
      isAbsolute(path) &&
      normalize(path) === path &&
      path.startsWith(root + sep) &&
      path.endsWith('.jsonl') &&
      realpathSync(path) === path,
  )
  for (let dir = dirname(path); dir !== root; dir = dirname(dir)) directory(dir)
  const info = lstatSync(path)
  check(
    info.isFile() &&
      info.size === 0 &&
      info.nlink === 1 &&
      info.uid === process.getuid() &&
      (info.mode & 0o777) === 0o600,
  )
  const fd = openSync(
    path,
    constants.O_WRONLY | constants.O_APPEND | constants.O_NOFOLLOW | constants.O_NONBLOCK,
  )
  const file = { fd, path, dev: info.dev, ino: info.ino, size: 0 }
  try {
    verify(file)
    return file
  } catch (error) {
    closeSync(fd)
    throw error
  }
}

function absent(path) {
  check(!lstatSync(path, { throwIfNoEntry: false }))
}

// Open only empty files already created by this lab. A changed inode or
// another writer invalidates the profile. Never truncate a source.
export async function createWorkload(lab, { epochMs = Date.now() } = {}) {
  const root = lab.root
  check(
    typeof process.getuid === 'function' &&
      process.getuid() !== 0 &&
      constants.O_NOFOLLOW &&
      typeof root === 'string' &&
      dirname(root) === realpathSync('/tmp') &&
      /^bluelab-[a-zA-Z0-9]{6}$/.test(basename(root)) &&
      realpathSync(root) === root &&
      lab.mixed === true &&
      lab.stream &&
      sources.every((name) => lab.stream[name] === join(root, 'guest', 'stream-' + name + '.jsonl')),
  )
  directory(root)
  const files = {}
  let index = 0,
    pending,
    broken = false,
    closed = false,
    paused = false
  async function close() {
    if (closed) return
    check(!paused)
    closed = true
    for (const file of Object.values(files)) closeSync(file.fd)
  }
  try {
    for (const name of sources) files[name] = attach(root, lab.stream[name])
  } catch (error) {
    await close()
    throw error
  }

  function emit(i, recover) {
    check(!closed && !broken && !paused && i === index && !!pending === recover)
    const group = pending ?? mixPlan(i, epochMs)
    const { begin: initial, recover: later, ...markers } = group
    const rows = recover ? later : initial
    broken = true
    directory(root)
    for (const file of Object.values(files)) verify(file)
    const writingAt = performance.now()
    for (const name of sources) {
      const file = files[name]
      const bytes = Buffer.from(rows[name].map((row) => JSON.stringify(row) + '\n').join(''))
      writeFileSync(file.fd, bytes)
      file.size += bytes.length
      fsyncSync(file.fd)
    }
    const writtenAt = performance.now()
    for (const file of Object.values(files)) verify(file)
    pending = recover ? undefined : group
    if (recover) index++
    broken = false
    return {
      ...markers,
      writingAt,
      writtenAt,
      phase: recover ? recoveredDelta() : counts(0, true),
      totals: counts(index, !recover),
    }
  }

  async function outage(observe) {
    check(!closed && !paused && !broken && !pending && index > 0 && typeof observe === 'function')
    const file = files.linux
    const hidden = file.path + '.paused'
    directory(root)
    verify(file)
    absent(hidden)
    renameSync(file.path, hidden)
    paused = true
    try {
      return await observe()
    } finally {
      paused = false
      broken = true
      directory(root)
      verify(file, hidden)
      absent(file.path)
      renameSync(hidden, file.path)
      verify(file)
      broken = false
    }
  }

  return { begin: async (i) => emit(i, false), recover: async (i) => emit(i, true), outage, close }
}
