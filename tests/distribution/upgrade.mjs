// node tests/distribution/upgrade.mjs [path/to/trusted/unpacked/bin/bluesoc]
// Only the preserved local Lite preview at 2720487 is a supported starting point.
// Candidate hashes identify tested bytes. The caller supplies a trusted candidate.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import {
  closeSync,
  constants,
  fstatSync,
  mkdtempSync,
  openSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { request } from 'node:http'
import { tmpdir } from 'node:os'
import { basename, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const repo = fileURLToPath(new URL('../../', import.meta.url))
const filename = 'blue-soc-lite-darwin-arm64.tar.gz'
const archive = join(repo, '.work/release-preview-2720487/artifacts', filename)
const pinnedArchive = 'b07e49b7856999f4f291d07b707d91c0386f28afa353c5c5150d81c8c70d69ed'
const pinnedServer = '292416de2a3c4331a9b950effb30c8adc5d367244ebd7e7d506e39be30d4d4c2'
const sha = (bytes) => createHash('sha256').update(bytes).digest('hex')
const candidate = resolve(process.argv[2] ?? join(repo, 'bin/bluesoc'))

function read(file, limit = 64 << 20) {
  const fd = openSync(file, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK)
  try {
    const stat = fstatSync(fd)
    assert(stat.isFile() && stat.size > 0 && stat.size <= limit, 'Expected a bounded regular file')
    const bytes = readFileSync(fd)
    assert.equal(bytes.length, stat.size, 'Input changed while reading')
    return bytes
  } finally {
    closeSync(fd)
  }
}

function preview() {
  const sidecar = read(archive + '.sha256', 256)
  assert(
    sidecar.equals(Buffer.from(pinnedArchive + '  release/' + filename + '\n')),
    'Unknown preview checksum',
  )
  const bytes = read(archive, 16 << 20)
  assert.equal(sha(bytes), pinnedArchive, 'Local preview does not match 2720487')
  return bytes
}

function install(file, bytes, digest) {
  assert.equal(sha(bytes), digest, 'Unexpected executable digest')
  // Reject accidental selection of a collector, another platform or a wrapper script.
  assert(
    bytes.readUInt32LE(0) === 0xfeedfacf &&
      bytes.readUInt32LE(4) === 0x0100000c &&
      bytes.includes('bluesoc/internal/app') &&
      bytes.includes('Blue SOC %s · http://%s'),
    'Expected a native darwin-arm64 Lite executable',
  )
  writeFileSync(file, bytes, { flag: 'wx', mode: 0o700 })
  assert.equal(sha(read(file)), digest, 'Private executable copy differs from source')
  return { file, digest }
}

function ready(child) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('Loopback server startup timed out')), 10000)
    let message = ''
    child.once('error', (error) => {
      clearTimeout(timer)
      reject(error)
    })
    child.once('exit', () => {
      clearTimeout(timer)
      reject(new Error('Lite stopped before publishing its loopback address'))
    })
    child.stdout.on('data', (data) => {
      message = (message + data).slice(-2048)
      const match = message.match(/^Blue SOC Lite · http:\/\/127\.0\.0\.1:([1-9]\d{0,4})\r?\n/)
      if (match && Number(match[1]) <= 65535) {
        clearTimeout(timer)
        resolve(Number(match[1]))
      }
    })
  })
}

function api(port) {
  return async (workspace, route, body, method = body ? 'POST' : 'GET') => {
    const req = request({
      hostname: '127.0.0.1',
      port,
      path: '/api/v1/' + route,
      method,
      agent: false,
      signal: AbortSignal.timeout(5000),
      headers: {
        'Content-Type': 'application/json',
        Origin: 'http://127.0.0.1:' + port,
        'X-Workspace': workspace,
      },
    })
    const result = once(req, 'response')
    req.end(JSON.stringify(body))
    const [res] = await result
    assert.equal(res.statusCode, 200, 'Unexpected response for ' + route)
    let text = ''
    for await (const chunk of res.setEncoding('utf8')) {
      text += chunk
      assert(text.length < 1 << 20, 'Oversized synthetic response')
    }
    return JSON.parse(text)
  }
}

async function withServer(binary, db, options, run) {
  assert.equal(sha(read(binary.file)), binary.digest, 'Private executable changed')
  const child = spawn(binary.file, ['serve', '-port', '0', '-db', db], {
    ...options,
    stdio: ['ignore', 'pipe', 'ignore'],
  })
  try {
    const port = await ready(child)
    return await run(api(port))
  } finally {
    if (child.pid && child.exitCode === null && child.signalCode === null) {
      const stopped = once(child, 'exit')
      child.kill('SIGTERM')
      const timer = setTimeout(() => child.kill('SIGKILL'), 5000)
      try {
        assert.equal((await stopped)[0], 0, 'Unclean Lite shutdown')
      } finally {
        clearTimeout(timer)
      }
    }
  }
}

const source = { source: 'synthetic-upgrade', product: 'windows', host: 'fixture-node' }
const events = ['before', 'after'].map((id, index) =>
  JSON.stringify({
    id,
    ts: '2026-08-01T09:0' + index + ':00Z',
    kind: 'process_start',
    user: 'synthetic-account',
    proc: id,
    Image: 'C:\\Training\\' + (index ? 'Context.exe' : 'LedgerExport.exe'),
    ParentImage: 'C:\\Training\\SheetViewer.exe',
  }),
)
const notes = ['Synthetic review before upgrade', 'Synthetic decision after upgrade']

async function inspect(call, w, count) {
  const state = await call(w, 'state')
  assert.equal(state.profile, 'lite')
  assert.equal(state.workspace, w)
  assert.equal(state.source, source.source)
  assert.equal(state.count, count)
  assert.equal(state.cases.length, 1)
  const incident = state.cases[0]
  assert.equal(incident.owner, 'fixture-analyst')
  assert.equal(incident.disposition, count === 1 ? 'investigating' : 'closed')
  assert.deepEqual(incident.notes, notes.slice(0, count))
  assert.deepEqual(
    incident.alerts.map((a) => a.event_id),
    ['before'],
  )
  const evidence = []
  for (const raw of events.slice(0, count)) {
    const { id } = JSON.parse(raw)
    const detail = await call(w, 'events/detail?id=' + id)
    assert.equal(detail.raw, raw)
    assert.equal(detail.event.id, id)
    assert.equal(detail.event.workspace, w)
    assert.equal(detail.event.hash, sha(raw))
    evidence.push(detail.event)
  }
  return { incident, evidence, rule: state.rule_a, digest: state.active_digest }
}

async function update(call, w) {
  const index = w ? 1 : 0
  const result = await call(w ?? 'demo-third-export', 'imports', {
    ...source,
    data: events[index],
    append: Boolean(w),
  })
  assert.equal(result.summary.accepted, 1)
  assert.match(result.workspace, /^local-[0-9a-f]{12}$/)
  if (w) assert.equal(result.workspace, w)
  w = result.workspace
  const [incident] = (await call(w, 'state')).cases
  const saved = await call(
    w,
    'cases/' + encodeURIComponent(incident.id),
    {
      version: incident.version,
      owner: 'fixture-analyst',
      note: notes[index],
      disposition: index ? 'closed' : 'investigating',
    },
    'PATCH',
  )
  assert.equal(saved.version, incident.version + 1)
  return inspect(call, w, index + 1)
}

// Lite keeps patch history in SQLite. Inspect only our stopped, disposable fixture.
function history(db, options) {
  const sql = 'PRAGMA integrity_check; SELECT w,case_id,stamp,data FROM history ORDER BY rowid;'
  const output = execFileSync(
    '/usr/bin/sqlite3',
    ['-init', '/dev/null', '-batch', '-readonly', db, sql],
    {
      ...options,
      encoding: 'utf8',
      timeout: 5000,
    },
  )
  const [integrity, ...rows] = output.trim().split('\n')
  assert.equal(integrity, 'ok')
  return rows
}

async function exercise(dir) {
  const options = { cwd: dir, env: { HOME: dir, TMPDIR: dir, LC_ALL: 'C', PATH: '/nonexistent' } }
  // Feed the verified bytes directly to tar. No member paths are written to disk.
  const lite = execFileSync('/usr/bin/tar', ['-xzOf', '-', 'bin/bluesoc'], {
    ...options,
    input: preview(),
    maxBuffer: 32 << 20,
    timeout: 10000,
  })
  const old = install(join(dir, 'preview'), lite, pinnedServer)
  const bytes = read(candidate)
  const next = install(join(dir, 'candidate'), bytes, sha(bytes))
  assert.notEqual(next.digest, old.digest, 'Candidate must differ from the preview')
  const db = join(dir, 'upgrade.db')
  const backup = join(dir, 'backup.db')
  const restored = join(dir, 'restored.db')
  const snapshot = (cmd, target) => {
    assert.equal(sha(read(old.file)), old.digest)
    execFileSync(old.file, [cmd, '-db', target, '-file', backup], { ...options, timeout: 10000 })
  }

  const before = await withServer(old, db, options, update)
  const w = before.incident.workspace
  const prior = history(db, options)
  assert.equal(prior.length, 1)
  assert(prior[0].includes(notes[0]))
  const initialHash = sha(read(db))
  snapshot('backup', db)
  assert.equal(sha(read(db)), initialHash)
  const backupHash = sha(read(backup))
  assert.deepEqual(history(backup, options), prior)

  const upgraded = await withServer(next, db, options, async (call) => {
    assert.deepEqual(await inspect(call, w, 1), before, 'Preview evidence changed on upgrade')
    return update(call, w)
  })
  assert.deepEqual(upgraded.evidence[0], before.evidence[0])
  assert.equal(upgraded.incident.id, before.incident.id)
  assert(upgraded.incident.version > before.incident.version)
  assert.notEqual(sha(read(db)), initialHash)
  const restarted = await withServer(next, db, options, (call) => inspect(call, w, 2))
  assert.deepEqual(restarted, upgraded, 'Candidate writes did not survive restart')
  const after = history(db, options)
  assert.equal(after.length, 2)
  assert.equal(after[0], prior[0])
  assert(after[1].includes(notes[1]))
  const upgradedHash = sha(read(db))

  // Old tools restore into a fresh file. Never open the upgraded DB with old code.
  assert.equal(sha(read(backup)), backupHash)
  snapshot('restore', restored)
  const rollback = await withServer(old, restored, options, (call) => inspect(call, w, 1))
  assert.deepEqual(rollback, before, 'Backup failed to restore the preview')
  const recovered = history(restored, options)
  assert.deepEqual(recovered, prior)
  assert.equal(sha(read(backup)), backupHash)
  assert.equal(sha(read(db)), upgradedHash)
  assert.equal(sha(read(old.file)), old.digest)
  assert.equal(sha(read(next.file)), next.digest)
  assert.equal(sha(read(candidate)), next.digest)
  preview()
  return {
    scope: 'Known local 2720487 Lite darwin-arm64 preview only',
    archiveSHA256: pinnedArchive,
    previewSHA256: old.digest,
    candidateSHA256: next.digest,
    eventCounts: [before, restarted, rollback].map((s) => s.evidence.length),
    caseRevisions: [prior.length, after.length, recovered.length],
    restart: 'passed',
    backupRollback: 'passed',
  }
}

assert.equal(process.platform + '-' + process.arch, 'darwin-arm64', 'Requires native darwin-arm64')
assert(
  process.argv.length <= 3 && basename(candidate) === 'bluesoc',
  'Usage: node tests/distribution/upgrade.mjs [path/to/bluesoc]',
)
process.umask(0o077)
const dir = mkdtempSync(join(tmpdir(), 'bluesoc-upgrade-'))
let result
try {
  result = await exercise(dir)
} finally {
  rmSync(dir, { recursive: true, force: true })
}
console.log(JSON.stringify({ ...result, temporaryFiles: 'removed' }))
