// No external targets. The CLI, HTTP server and PostgreSQL use one private, temporary directory.
import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { existsSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as pause } from 'node:timers/promises'

assert.ok(process.getuid?.() > 0, 'Run the Team exercise as an ordinary Unix user')
const soak = process.argv[2] === '--ten-minutes'
assert.equal(process.argv.length, soak ? 3 : 2, 'Expected no arguments or --ten-minutes')
const interval = 2000
const rounds = soak ? 300 : 15
const durationMs = rounds * interval
const root = realpathSync(mkdtempSync('/tmp/blue-hundred-'))
const env = { PATH: process.env.PATH, HOME: root, LC_ALL: 'C', PGPASSFILE: '/dev/null' }
const cluster = join(root, 'postgres')
const db = join(root, 'snapshot.db')
const policy = join(root, 'access.json')
const app = join(root, 'bluesoc')
const liteDB = join(root, 'lite.db')
const peerDB = join(root, 'peer.db')
const privateFile = { flag: 'wx', mode: 0o600 }
const sha256 = (value) => createHash('sha256').update(value).digest('hex')
const users = []
const groups = []
const start = performance.now()
const cancel = new AbortController()
const deadline = setTimeout(() => cancel.abort(), durationMs + 120000)
for (const signal of ['SIGINT', 'SIGTERM']) process.on(signal, () => cancel.abort())

function command(tool, args) {
  const result = spawnSync(tool, args, { env, encoding: 'utf8', timeout: 30000 })
  assert.ok(
    !result.error && result.status === 0,
    tool + ' ' + args[0] + ' did not complete successfully',
  )
  return result.stdout.trim()
}

function seed() {
  const examples = readFileSync('internal/readers/testdata/sysmon.jsonl', 'utf8')
    .trim()
    .split('\n')
    .map((s) => JSON.parse(s))
  const guid = (i) => '{ac000000-0000-4000-8000-' + String(i).padStart(12, '0') + '}'
  for (let team = 0; team < 10; team++) {
    cancel.signal.throwIfAborted()
    const source = 'shift-' + team
    const host = 'LAB-SHIFT-' + team
    const file = join(root, source + '.jsonl')
    const ids = [],
      lines = []
    for (let i = 1; i <= 100; i++) {
      const row = structuredClone(i % 2 ? examples[0].Event : examples[1])
      row.System.Computer = host
      row.System.EventRecordID = i
      row.System.TimeCreated.SystemTime = new Date(Date.UTC(2026, 2, 10, 9, 0, 0, i * 400)).toISOString()
      row.EventData.ProcessGuid = guid(i)
      if (i % 2 === 0) row.EventData.ParentProcessGuid = guid(i - 1)
      ids.push('sysmon-' + sha256(host) + '-' + i)
      lines.push(JSON.stringify(row))
    }
    writeFileSync(file, lines.join('\n') + '\n', privateFile)
    const imported = JSON.parse(
      command(app, ['sync', '-db', db, '-file', file, '-source', source, '-format', 'sysmon', '-apply']),
    )
    assert.ok(
      imported.committed && imported.through === ids.length && imported.pending === 0,
      'incomplete page',
    )
    const group = { source, host, ids, workspace: imported.workspace, analysts: [], decisions: [] }
    groups.push(group)
    for (let member = 0; member < 10; member++) {
      const id = source + '-' + member
      const role = member < 2 ? 'analyst' : 'viewer'
      const token = randomBytes(32).toString('hex')
      if (role === 'analyst') group.analysts.push(id)
      users.push({ id, role, group, token })
    }
  }
  assert.equal(new Set(groups.map((g) => g.workspace)).size, 10)
  assert.equal(new Set(users.map((u) => u.id)).size, 100)
  assert.equal(new Set(users.map((u) => u.token)).size, 100)
  writeFileSync(
    policy,
    JSON.stringify(
      users.map(({ id, role, group, token }) => ({
        id,
        role,
        workspaces: [group.workspace],
        token_sha256: sha256(token),
      })),
    ),
    privateFile,
  )
}

function database() {
  command('initdb', [
    '-D',
    cluster,
    '-U',
    'bootstrap',
    '--auth-local=trust',
    '--auth-host=reject',
    '--encoding=UTF8',
    '--locale=C',
    '--no-instructions',
  ])
  command('pg_ctl', [
    '-D',
    cluster,
    '-l',
    join(root, 'db.log'),
    '-o',
    "-h '' -k " + root + ' -p 15437 -B 2048 -N 24',
    '-w',
    'start',
  ])
  const sql = (q) =>
    command('psql', [
      '-XAtw',
      '-h',
      root,
      '-p',
      '15437',
      '-U',
      'bootstrap',
      '-d',
      'postgres',
      '-v',
      'ON_ERROR_STOP=1',
      '-c',
      q,
    ])
  sql('CREATE ROLE bluesoc LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE')
  sql('CREATE DATABASE bluesoc OWNER bluesoc')
  return sql('SHOW server_version').split(' ')[0]
}

const running = new Set()
let primary
async function launch(path = db, profile = 'team') {
  const pg = profile === 'team' ? ['-pg-socket', root] : []
  const server = spawn(
    app,
    ['serve', '-profile', profile, '-db', path, ...pg, '-access', policy, '-port', '0'],
    { env, stdio: ['ignore', 'pipe', 'ignore'] },
  )
  const site = { server, profile, closed: once(server, 'close') }
  running.add(site)
  let output = ''
  server.stdout.setEncoding('utf8')
  server.stdout.on('data', (data) => {
    output = (output + data).slice(-2048)
  })
  for (let attempt = 0; attempt < 300; attempt++) {
    const found = /Blue SOC (Team|Lite) · (http:\/\/127\.0\.0\.1:\d+)\r?\n/.exec(output)
    if (found) {
      assert.equal(found[1].toLowerCase(), profile)
      site.origin = found[2]
      return site
    }
    assert.ok(server.exitCode === null && !server.signalCode, 'Team server failed to start')
    await pause(100, undefined, { signal: cancel.signal })
  }
  throw Error('Timed out starting Team')
}
async function stop(site) {
  const { server, closed } = site
  if (server.exitCode === null && !server.signalCode) server.kill('SIGTERM')
  const timer = setTimeout(() => server.kill('SIGKILL'), 10000)
  try {
    const [code] = await closed
    running.delete(site)
    assert.equal(code, 0, 'Team did not shut down cleanly')
  } finally {
    clearTimeout(timer)
  }
}

const timings = {}
let errors = 0
function record(key, ts) {
  ;(timings[key] ??= []).push(performance.now() - ts)
}
function stats(values) {
  const sorted = [...values].sort((a, b) => a - b)
  const quantile = (q) => Number(sorted[Math.ceil(q * sorted.length) - 1].toFixed(2))
  return { n: sorted.length, p50_ms: quantile(0.5), p95_ms: quantile(0.95), max_ms: quantile(1) }
}
function headers(user) {
  return { Authorization: 'Bearer ' + user.token, 'X-Workspace': user.group.workspace }
}
async function api(user, route, { body, allowConflict = false, site = primary, metric } = {}) {
  const { origin } = site
  const ts = performance.now()
  const name = metric ?? (body ? 'edit' : route.startsWith('cases/') ? 'history' : route.split('?')[0])
  try {
    const response = await fetch(origin + '/api/v1/' + route, {
      redirect: 'error',
      headers: { ...headers(user), Origin: origin, 'Content-Type': 'application/json' },
      method: body ? 'PATCH' : 'GET',
      body: JSON.stringify(body),
      signal: AbortSignal.any([cancel.signal, AbortSignal.timeout(15000)]),
    })
    const data = await response.json()
    if (allowConflict && response.status === 409) {
      record('conflict', ts)
      return null
    }
    assert.equal(response.status, 200, 'unexpected HTTP ' + response.status + ' on ' + name)
    record(name, ts)
    return data
  } catch (error) {
    errors++
    throw error
  }
}
async function state(user, version, site = primary, metric) {
  const s = await api(user, 'state', { site, metric })
  const g = user.group
  assert.ok(
    s.actor === user.id &&
      s.role === user.role &&
      s.profile === site.profile &&
      s.workspace === g.workspace &&
      s.source === g.source &&
      s.count === 100,
    'unexpected state',
  )
  assert.deepEqual(s.workspaces, [g.workspace])
  assert.equal(s.cases.length, 1, 'expected one incident')
  const c = s.cases[0]
  assert.equal(c.version, version)
  if (version === 1) assert.equal(c.notes?.length ?? 0, 0)
  assert.equal(c.alerts.length, 50)
  if (!g.route) g.route = 'cases/' + encodeURIComponent(c.id)
  assert.equal(g.route, 'cases/' + encodeURIComponent(c.id))
  if (version === 3)
    assert.deepEqual(
      c.notes,
      g.decisions.map((x) => x.note),
    )
}
async function history(user) {
  const g = user.group
  const rows = await api(user, g.route + '/history')
  assert.deepEqual(
    rows.map(({ actor, note, version, role }) => ({ actor, note, version, role })),
    g.decisions,
  )
}
async function edit(user, version) {
  const g = user.group
  const note = 'Reviewed by ' + user.id
  const c = await api(user, g.route, { body: { note, version }, allowConflict: version === 1 })
  if (!c) return false
  assert.equal(c.version, version + 1)
  assert.equal(c.notes.at(-1), note)
  g.decisions.push({ actor: user.id, note, version: c.version, role: 'analyst' })
  return true
}

let frames = 0,
  open = 0,
  streamError
const streams = new AbortController()
const watchers = []
async function subscribe(user) {
  const ts = performance.now()
  const g = user.group
  const reply = await fetch(primary.origin + '/api/v1/live', {
    redirect: 'error',
    headers: headers(user),
    signal: AbortSignal.any([cancel.signal, streams.signal]),
  })
  assert.equal(reply.status, 200)
  assert.match(reply.headers.get('content-type'), /^text\/event-stream/)
  let count = 0
  const cursors = new Set()
  const read = async () => {
    let pending = ''
    for await (const text of reply.body.pipeThrough(new TextDecoderStream())) {
      pending += text
      const parts = pending.split('\n\n')
      pending = parts.pop()
      for (const part of parts) {
        if (part.startsWith('retry: ')) continue
        if (part === ': keep-alive') {
          user.heartbeats++
          continue
        }
        const match = /^id: (.+)\nevent: telemetry\ndata: (.+)$/.exec(part)
        assert.ok(match, 'unexpected SSE frame')
        const { event, cursor } = JSON.parse(match[2])
        assert.ok(cursor === match[1] && !cursors.has(cursor), 'duplicate or wrong cursor')
        cursors.add(cursor)
        assert.ok(
          event.id === g.ids[count] && event.workspace === g.workspace && event.host === g.host,
          'unexpected SSE evidence',
        )
        frames++
        if (++count === g.ids.length) {
          record('stream_replay', ts)
          user.ready = true
        }
      }
    }
    throw Error('unexpected stream closure')
  }
  open++
  user.heartbeats = 0
  watchers.push(
    read()
      .catch((error) => {
        if (!streams.signal.aborted) streamError ??= error
      })
      .finally(() => open--),
  )
}

async function wave(work) {
  cancel.signal.throwIfAborted()
  if (streamError) throw streamError
  const results = await Promise.allSettled(users.map(work))
  for (const result of results) if (result.status === 'rejected') throw result.reason
}
async function exercise(lite, peer) {
  // Alternate order after one warm-up wave per profile, before any writes or streams.
  const sites = [lite, primary]
  for (const site of sites) await wave((user) => state(user, 1, site, 'warmup'))
  for (let round = 0; round < 3; round++) {
    for (const site of round % 2 ? [primary, lite] : sites)
      await wave((user) => state(user, 1, site, site.profile + '_read'))
  }
  await wave((user) => state(user, 1))
  const started = performance.now()
  await wave(subscribe)
  while (users.some((u) => !u.ready)) {
    if (streamError) throw streamError
    assert.ok(performance.now() - started < 30000, 'SSE catch-up deadline exceeded')
    await pause(25, undefined, { signal: cancel.signal })
  }
  assert.ok(performance.now() - started < 30000, 'SSE catch-up deadline exceeded')
  assert.equal(open, 100)
  assert.equal(frames, 10000)
  const steady = performance.now()
  await wave(async (user) => {
    if (user.role === 'analyst') user.stale = !(await edit(user, 1))
    else await api(user, 'session').then((s) => assert.equal(s.actor, user.id))
  })
  for (const g of groups) assert.equal(g.decisions.length, 1)
  assert.equal(timings.conflict?.length, 10)
  await wave(async (user) => {
    if (user.stale) {
      await state(user, 2)
      assert.ok(await edit(user, 2))
    } else {
      const s = await api(user, 'session')
      assert.equal(s.actor, user.id)
    }
  })
  for (const g of groups) assert.deepEqual(g.decisions.map((d) => d.actor).sort(), g.analysts)
  const operations = [
    (user) => state(user, 3),
    async (user, i) => {
      const { events } = await api(user, 'events?id=' + user.group.ids[i])
      assert.equal(events.length, 1)
      assert.equal(events[0].id, user.group.ids[i])
      assert.equal(events[0].workspace, user.group.workspace)
    },
    async (user, i) => {
      const { event, raw } = await api(user, 'events/detail?id=' + user.group.ids[i])
      assert.equal(event.id, user.group.ids[i])
      assert.equal(event.host, user.group.host)
      assert.ok(raw.includes(user.group.host))
    },
    history,
    async (user) => {
      const s = await api(user, 'session')
      assert.ok(s.actor === user.id && s.role === user.role && s.workspace === user.group.workspace)
    },
  ]
  for (let round = 0; round < rounds; round++) {
    const due = steady + round * interval
    await pause(Math.max(0, due - performance.now()), undefined, { signal: cancel.signal })
    assert.equal(open, 100)
    await wave((user, i) => operations[(i + round) % operations.length](user, (i + round) % 100))
    assert.ok(performance.now() - due < interval, 'missed two-second wave deadline')
  }
  await pause(Math.max(0, steady + durationMs - performance.now()), undefined, { signal: cancel.signal })
  if (streamError) throw streamError
  assert.equal(open, 100)
  assert.ok(
    users.every((u) => u.heartbeats >= durationMs / 10000 - 1),
    'missing SSE heartbeat',
  )
  const overlap = performance.now() - steady
  streams.abort()
  await Promise.all(watchers)
  // Distinct snapshots were sealed before the case edits. Only Team shares the journal.
  await wave((user) => state(user, 3, peer, 'peer_read'))
  await wave((user) => state(user, 1, lite, 'lite_unchanged'))
  await stop(primary)
  primary = await launch()
  await wave((user) => state(user, 3))
  await wave(history)
  return overlap
}

let result
try {
  writeFileSync(app, readFileSync('bin/bluesoc'), { flag: 'wx', mode: 0o700 })
  seed()
  assert.ok(!existsSync(db + '-wal') && !existsSync(db + '-journal'), 'input snapshot still open')
  const snapshot = readFileSync(db)
  for (const file of [liteDB, peerDB]) writeFileSync(file, snapshot, privateFile)
  const pg = database()
  const lite = await launch(liteDB, 'lite')
  primary = await launch()
  const peer = await launch(peerDB)
  const duration = await exercise(lite, peer)
  const metrics = Object.fromEntries(Object.entries(timings).map(([key, v]) => [key, stats(v)]))
  result = {
    status: 'PASS',
    node: process.version,
    postgres: pg,
    platform: process.platform,
    arch: process.arch,
    server_sha256: sha256(readFileSync(app)),
    users: users.length,
    rounds,
    workspaces: groups.length,
    frames,
    concurrent_ms: Math.round(duration),
    errors,
    metrics,
  }
} finally {
  clearTimeout(deadline)
  streams.abort()
  cancel.abort()
  await Promise.allSettled(watchers)
  try {
    const stopped = await Promise.allSettled([...running].map(stop))
    for (const res of stopped) if (res.status === 'rejected') throw res.reason
  } finally {
    if (existsSync(join(cluster, 'postmaster.pid')))
      command('pg_ctl', ['-D', cluster, '-m', 'fast', '-w', 'stop'])
    assert.ok(
      !running.size && !existsSync(join(cluster, 'postmaster.pid')),
      'shutdown incomplete, keeping disposable files',
    )
    rmSync(root, { recursive: true, force: true })
  }
}
console.log(JSON.stringify({ ...result, total_ms: Math.round(performance.now() - start) }))
