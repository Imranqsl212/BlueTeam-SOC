// Cross-version Team test. Pass three server paths with their independently
// trusted digests, then --linux-setup ARCH FILE SHA AGENT_SHA COLLECTOR_SHA.
// All evidence lives on disposable local storage. Only the networkless
// containers run a collector. No arguments select a database or a URL.
import assert from 'node:assert/strict'
import { spawn, spawnSync, execFileSync } from 'node:child_process'
import { once } from 'node:events'
import { randomBytes } from 'node:crypto'
import { cp, mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { snapshot, sha256 } from '../fleetdirect/inputs.mjs'
import { agent, isolatedDevices, pinnedInstaller, until } from '../fleetlab/linux.mjs'

process.umask(0o077)
assert.notEqual(process.getuid(), 0)
assert(!process.env.BLUE_DOCKER_CONTEXT || process.env.BLUE_DOCKER_CONTEXT === 'desktop-linux')
const args = process.argv.slice(2)
const targets = []
while (targets.length < 3) {
  const bytes = snapshot(args.shift())
  const digest = args.shift()
  assert.equal(sha256(bytes), digest)
  targets.push({ bytes, digest })
}
assert.equal(
  new Set(targets.map((v) => v.digest)).size,
  3,
  'Three distinct executable versions required',
)
const kit = pinnedInstaller(args)
const devices = isolatedDevices(kit)
const tmp = await mkdtemp('/tmp/blue-versions-')
const env = { HOME: tmp, PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: tmp + '/no-password-file' }
const run = (file, ...argv) =>
  execFileSync(file, argv, { cwd: tmp, env, encoding: 'utf8', timeout: 20000 }).trim()
const pg = ['-h', tmp, '-p', '15393', '-U', 'version_lab']
const ws = 'fleet-evolution'
const rule = resolve('tests/fleetlab/benign.yml')
const tokens = {}
const policy = Object.entries({ manager: 'admin', analyst: 'analyst', former: 'viewer' }).map(
  ([id, role]) => {
    tokens[id] = randomBytes(32).toString('hex')
    return { id, role, token_sha256: sha256(tokens[id]), workspaces: [ws] }
  },
)
let db = 'postgres',
  place = 'original',
  listener = 0,
  primary,
  origin,
  started = false
const sql = (query) => run('psql', '-XAt', '-v', 'ON_ERROR_STOP=1', ...pg, '-d', db, '-c', query)
const begin = performance.now(),
  lap = () => Math.round(performance.now() - begin)
const report = {
  started: new Date().toISOString(),
  servers: targets.map((v) => v.digest),
  agent: kit.transport,
  collector: kit.companion,
  arch: kit.arch,
  stages: [],
}

function serverArgs(approval) {
  return [
    'serve',
    '-profile',
    'team',
    '-team-fleet',
    '-fleet-workspace',
    ws,
    '-access',
    tmp + '/accounts',
    '-pg-socket',
    tmp,
    '-pg-port',
    '15393',
    '-pg-user',
    'version_lab',
    '-pg-database',
    db,
    '-db',
    tmp + '/' + place + '/view.db',
    '-port',
    '0',
    '-fleet-listen',
    '127.0.0.1:' + listener,
    '-fleet-dir',
    tmp + '/' + place + '/registry',
    '-fleet-rule',
    rule,
    ...(approval ? ['-team-approval', approval] : []),
  ]
}

async function boot(index, approval) {
  assert(!primary)
  const args = serverArgs(approval)
  const launch = lap()
  const child = spawn(tmp + '/server-' + index, args, {
    cwd: tmp,
    env: { HOME: tmp, PATH: '/nonexistent' },
  })
  primary = child
  let text = ''
  for (const fd of [child.stdout, child.stderr]) fd.on('data', (b) => (text += b))
  origin = await until(() => {
    if (child.exitCode !== null || child.signalCode)
      throw Error('Version ' + index + ' startup failed ' + text.slice(-400))
    return text.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
  }, 'version ' + index)
  const found = Number(text.match(/https:\/\/127\.0\.0\.1:(\d+)/)?.[1])
  assert(found && (!listener || listener === found))
  listener = found
  const health = await fetch(origin + '/health', {
    signal: AbortSignal.timeout(3000),
    redirect: 'error',
  })
  assert.equal((await health.json()).profile, 'team')
  report.stages.push({ index, storage: place, ready_ms: lap() - launch })
}
async function stop() {
  const child = primary
  if (!child) return
  if (child.exitCode === null && child.signalCode === null) {
    const closed = once(child, 'close')
    child.kill('SIGTERM')
    const timer = setTimeout(() => child.kill('SIGKILL'), 7000)
    try {
      await closed
    } finally {
      clearTimeout(timer)
    }
  }
  primary = undefined
  assert.equal(child.exitCode, 0, 'controlled shutdown')
}

async function api(path, body, actor = 'manager', status = 200, method = body ? 'POST' : 'GET') {
  const response = await fetch(origin + '/api/v1/' + path, {
    method,
    redirect: 'error',
    signal: AbortSignal.timeout(8000),
    body: body ? JSON.stringify(body) : undefined,
    headers: {
      'X-Workspace': ws,
      Authorization: 'Bearer ' + tokens[actor],
      Origin: origin,
      'Content-Type': 'application/json',
    },
  })
  assert.equal(
    response.status,
    status,
    actor + ' ' + method + ' ' + path.split('?')[0] + ' HTTP ' + response.status,
  )
  return response.json()
}
const grant = async (alias, profile) =>
  JSON.stringify(
    await api('fleet/grants', {
      alias,
      os: 'linux',
      arch: kit.arch,
      profile,
      group: 'test',
      tags: ['versions'],
    }),
  )
const accessHash = () =>
  sha256(
    sql(
      'SELECT id,workspace,actor,old_role,new_role,operator,action,reason,at FROM bluesoc_team.grant_audit ORDER BY id',
    ),
  )
// Each server has its own ingestion timestamps. Compare stable positions,
// event IDs and hashes of the exact envelopes stored by PostgreSQL.
const journal = () =>
  sql("SELECT position,event_id,encode(digest,'hex') FROM bluesoc_live.events ORDER BY position")
const evidenceHash = () => sha256(journal())
const eventCount = () => Number(sql('SELECT count(*) FROM bluesoc_live.events'))

// Fork only the stopped synthetic client inside its private, networkless guest.
// Each branch gets its own pre-acknowledgement replay. The client directories
// stay in the guest and always use the original address and pinned receiver.
async function forkBacklog(client, deviceID) {
  assert(!primary)
  const original = client.command('queue').at(-1)
  assert.equal(original, '/tmp/device')
  const command = (state, action) => client.exec([agent, action, '-state', state])
  const queue = async (state) => {
    const status = JSON.parse(await command(state, 'queue'))
    assert.equal(status.approximate, false, 'the synthetic sender must be stopped')
    return status
  }
  const initial = await queue(original)
  assert(initial.pending_records > 0)
  const spool = await client.exec(['cat', original + '/collector/spool.jsonl'])
  const rows = []
  for (const raw of spool.split('\n')) {
    const { sequence, device_id } = JSON.parse(raw)
    assert(device_id === deviceID && Number.isSafeInteger(sequence) && sequence > 0)
    if (sequence > initial.acknowledged_through)
      rows.push({ sequence, id: deviceID + ':' + sequence, raw })
  }
  assert.equal(rows.length, initial.pending_records)
  const through = rows.at(-1).sequence
  const root = await client.exec(['mktemp', '-d', '/tmp/recovery.XXXXXXXX'])
  assert.match(root, /^\/tmp\/recovery\.[a-zA-Z0-9]{8}$/)
  async function clone(name) {
    const target = root + '/' + name
    await client.exec(['cp', '-a', '--', original, target])
    return target
  }
  const branches = {
    original: { sender: original, replay: await clone('original-replay'), database: 'postgres' },
    restored: {
      sender: await clone('restored'),
      replay: await clone('restored-replay'),
      database: 'verified_copy',
    },
  }
  async function flush(state, repeat) {
    assert.deepEqual(await queue(state), initial)
    // Time the older client's full invocation, including container exec and TLS.
    const start = lap()
    const output = await command(state, 'flush')
    const ms = lap() - start
    let accepted = 0,
      duplicates = 0,
      ack = 0
    for (const line of output.split('\n')) {
      const fields = /^Committed through (\d+), (\d+) new, (\d+) duplicates$/.exec(line)
      assert(fields, 'missing older agent delivery receipt')
      ack = Number(fields[1])
      accepted += Number(fields[2])
      duplicates += Number(fields[3])
      assert.equal(ack, rows[accepted + duplicates - 1]?.sequence)
    }
    assert.equal(accepted, repeat ? 0 : rows.length)
    assert.equal(duplicates, repeat ? rows.length : 0)
    assert.equal(ack, through)
    const after = await queue(state)
    assert.equal(after.pending_records, 0)
    assert.equal(after.acknowledged_through, through)
    return {
      ms,
      accepted,
      duplicates,
      acknowledged_through: ack,
      pending_records: after.pending_records,
    }
  }
  return { branches, rows, flush, command }
}

const timeout = setTimeout(() => {
  primary?.kill('SIGTERM')
  void devices.close()
}, 160000)
try {
  await mkdir(tmp + '/' + place)
  await writeFile(tmp + '/accounts', JSON.stringify(policy), { flag: 'wx', mode: 0o600 })
  for (const [i, t] of targets.entries())
    await writeFile(tmp + '/server-' + i, t.bytes, { flag: 'wx', mode: 0o700 })
  run(
    'initdb',
    '-D',
    'pg',
    '-U',
    'version_lab',
    '--auth-local=trust',
    '--auth-host=reject',
    '--encoding=UTF8',
    '--locale=C',
    '--no-instructions',
  )
  run(
    'pg_ctl',
    '-D',
    'pg',
    '-l',
    'out.log',
    '-o',
    "-h '' -k " + tmp + ' -p 15393 -B 1024 -N 15 -c jit=off -c max_wal_size=64MB -c min_wal_size=32MB',
    '-w',
    '-t',
    '10',
    'start',
  )
  started = true
  assert.equal(sql("SELECT current_setting('listen_addresses')=''"), 't')
  await boot(0)
  const a = await devices.linux(listener)
  await a.enroll(await grant('sample-active', 'standard'))
  const b = await devices.linux(listener)
  await b.enroll(await grant('sample-retired', 'minimal'))
  const inventory = async () => (await api('fleet')).devices
  const enrolled = await inventory()
  const retired = enrolled.find((d) => d.alias === 'sample-retired')
  const active = enrolled.find((d) => d.alias === 'sample-active')
  assert(retired && !retired.revoked)
  assert(active && !active.revoked)
  a.run()
  await until(
    async () => (await inventory()).some((d) => d.alias === 'sample-active' && d.readings.length >= 2),
    'agent warmup',
  )
  await a.trigger()
  const incident = await until(
    async () =>
      (await api('state')).cases.find((c) => c.alerts.some((x) => x.rule_id === 'lab-controlled-sleep')),
    'controlled event',
  )
  const eventID = incident.alerts[0].event_id
  const eventPath = 'events/detail?id=' + encodeURIComponent(eventID)
  const detail = await api(eventPath)
  assert.equal(detail.event.kind, 'process_start')
  assert.equal(detail.event.attrs.name, 'sleep')
  assert.equal(sha256(detail.raw), detail.event.hash)
  report.envelope_sha256 = detail.event.hash
  await until(
    async () => (await api('ingestion/health?recent=60')).recent.some((e) => e.kind === 'process_exit'),
    'controlled exit',
  )
  a.pause()
  await delay(2000)
  await a.stop()
  const pending = async () => JSON.parse(await a.exec(a.command('queue'))).pending_records
  report.queue_before = await pending()
  assert(report.queue_before > 0)
  const state = await api('state')
  const c = state.cases.find((c) => c.id === incident.id)
  const notes = await api(
    'cases/' + c.id,
    { version: c.version, note: 'Preserve the controlled record' },
    'analyst',
    200,
    'PATCH',
  )
  const candidate = state.rule_a.replace('name: sleep', 'name|endswith: sleep')
  const preview = await api('preview', { case_id: c.id, rule: candidate }, 'analyst')
  const saved = await api(
    'tests',
    {
      case_id: c.id,
      rule: candidate,
      snapshot: preview.candidate.snapshot,
      positive: [eventID],
      negative: [],
    },
    'analyst',
  )
  const test = 'tests/' + saved.id + '/run'
  assert((await api(test, {}, 'analyst')).pass)
  const before = evidenceHash(),
    count = eventCount()
  report.before_rows = count
  await stop()
  const backlog = await forkBacklog(a, active.id)
  assert.equal(backlog.rows.length, report.queue_before)
  run('pg_dump', ...pg, '-Fc', '-f', 'initial.dump', db)
  await cp(tmp + '/original', tmp + '/initial', { recursive: true })
  const oldAccess = accessHash()

  // Advance the authority after that recovery point while keeping the
  // stopped pair unchanged. Recovery must never expose its stale approvals.
  await boot(0)
  const member = (await api('team/grants')).find((m) => m.actor === 'former')
  await api('team/grants', {
    actor: 'former',
    role: 'revoked',
    revision: member.revision,
    reason: 'Completed evaluation',
  })
  await api('fleet/revoke', { id: retired.id })
  await api('state', undefined, 'former', 403)
  await stop()
  const approved = accessHash()
  const currentAccess = run(
    tmp + '/server-2',
    'team-checkpoint',
    '-profile',
    'team',
    '-pg-socket',
    tmp,
    '-pg-port',
    '15393',
    '-pg-user',
    'version_lab',
    '-pg-database',
    db,
    '-access',
    tmp + '/accounts',
    '-fleet-dir',
    tmp + '/original/registry',
  )
  assert.match(currentAccess, /^[a-f0-9]{64}$/)
  const rejectStale = () => {
    const rejected = spawnSync(tmp + '/server-2', serverArgs(currentAccess), {
      cwd: tmp,
      env,
      encoding: 'utf8',
      timeout: 5000,
    })
    assert.equal(rejected.status, 2)
    assert.match(rejected.stderr, /restored access differs/)
    assert.equal(rejected.stdout, '')
  }
  assert.notEqual(oldAccess, approved)
  assert.equal(before, evidenceHash())
  run('pg_dump', ...pg, '-Fc', '-f', 'approved.dump', db)
  await cp(tmp + '/original', tmp + '/approved', { recursive: true })

  async function validate() {
    assert.equal(evidenceHash(), before)
    assert.equal(accessHash(), approved)
    assert.equal(eventCount(), count)
    assert.deepEqual(await api(eventPath), detail)
    assert.deepEqual((await api('state')).cases.find((x) => x.id === c.id).notes, notes.notes)
    assert((await api(test, {}, 'analyst')).pass)
    const members = await inventory()
    assert.equal(members.find((d) => d.alias === 'sample-retired').revoked, true)
    assert.equal(members.find((d) => d.alias === 'sample-active').revoked, false)
    await api('state', undefined, 'former', 403)
    await b.exec(b.command('verify'), undefined, false)
    assert.equal(await pending(), report.queue_before)
  }

  async function checkDelivered() {
    const entries = journal().split('\n')
    assert.equal(entries.length, count + backlog.rows.length)
    assert.equal(sha256(entries.slice(0, count).join('\n')), before)
    // Compare each source line to the SQLite projection, then bind its exact
    // converted envelope to the PostgreSQL journal position and digest.
    for (const [i, queued] of backlog.rows.entries()) {
      const { event, raw } = await api('events/detail?id=' + encodeURIComponent(queued.id))
      assert(event.id === queued.id && event.attrs.original === queued.raw, 'queued row changed')
      assert.equal(event.attrs.original_sha256, sha256(queued.raw))
      assert(JSON.parse(raw).original === queued.raw, 'stored original differs from the spool')
      assert.equal(event.hash, sha256(raw))
      assert(
        entries[count + i] === [count + i + 1, queued.id, event.hash].join('|'),
        'journal and projection differ',
      )
    }
    const projected = await api('state')
    assert.equal(projected.workspace, ws)
    assert.equal(projected.team_live, true)
    assert.equal(projected.count, entries.length)
    const matches = projected.cases.filter((x) => x.alerts.some((y) => y.event_id === eventID))
    assert.equal(matches.length, 1)
    assert.equal(matches[0].id, c.id)
    assert.deepEqual(matches[0].notes, notes.notes)
    assert.deepEqual(await api(eventPath), detail)
    assert.equal(accessHash(), approved)
    await api('state', undefined, 'former', 403)
    const members = await inventory()
    assert(members.some((d) => d.id === retired.id && d.revoked))
    assert(members.some((d) => d.id === active.id && !d.revoked))
    return sha256(entries.join('\n'))
  }

  async function deliver(target) {
    const { sender, replay, database } = backlog.branches[target]
    assert(primary && place === target && db === database)
    assert.equal(sql('SELECT current_database()'), database)
    assert.equal(evidenceHash(), before)
    a.resume()
    try {
      const first = await backlog.flush(sender, false)
      const committed = await checkDelivered()
      // An empty flush is a heartbeat. Separately replay the untouched cold
      // state to reproduce a lost receipt without modifying an ack file.
      await backlog.command(sender, 'flush')
      assert.equal(evidenceHash(), committed)
      const repeated = await backlog.flush(replay, true)
      assert.equal(await checkDelivered(), committed)
      const after = eventCount()
      assert.equal(after, count + report.queue_before)
      return {
        before_rows: count,
        after_rows: after,
        pending_before: backlog.rows.length,
        first,
        replay: repeated,
        journal_sha256: committed,
      }
    } finally {
      a.pause()
    }
  }

  for (const version of [1, 2]) {
    await boot(version)
    await validate()
    await stop()
  }
  const recoveryStart = lap()
  function recover(label, name) {
    assert(!primary)
    run('createdb', ...pg, name)
    run('pg_restore', ...pg, '-d', name, '--exit-on-error', label + '.dump')
    db = name
    return accessHash() === approved && evidenceHash() === before
  }
  assert.equal(recover('initial', 'stale_copy'), false)
  assert.equal(accessHash(), oldAccess)
  place = 'initial'
  rejectStale()
  place = 'approved'
  rejectStale()
  assert.equal(recover('approved', 'verified_copy'), true)
  place = 'initial'
  rejectStale()
  report.stale_snapshot = 'server denied stale grants, stale registry and both together before listen'
  await cp(tmp + '/approved', tmp + '/restored', { recursive: true })
  place = 'restored'
  await boot(2, currentAccess)
  await validate()
  report.recovered_and_checked_ms = lap() - recoveryStart
  report.delivery = { restored: await deliver('restored') }
  await stop()
  assert.equal(evidenceHash(), report.delivery.restored.journal_sha256)
  assert.equal(await pending(), report.queue_before, 'original sender changed during recovery')

  const rollbackStart = lap()
  assert.equal(recover('approved', 'rollback'), true)
  await cp(tmp + '/approved', tmp + '/rollback', { recursive: true })
  place = 'rollback'
  await boot(0)
  await validate()
  report.rollback_verified_ms = lap() - rollbackStart
  await stop()

  db = 'postgres'
  place = 'original'
  await boot(2)
  await validate()
  report.delivery.original = await deliver('original')
  assert.equal(report.delivery.original.journal_sha256, report.delivery.restored.journal_sha256)
  report.same_journal_after_replay = true
  // Preserve the original report fields for consumers of earlier exercises.
  report.drain_ms = report.delivery.original.first.ms
  report.queue_after = await pending()
  assert.equal(report.queue_after, 0)
  report.after_rows = report.delivery.original.after_rows
  a.resume()
  await a.exec(a.command('verify'))
  assert(eventCount() > report.after_rows)
  await stop()
  report.timed_ms = lap()
  report.status = 'PASS'
} finally {
  clearTimeout(timeout)
  try {
    await stop()
  } finally {
    await devices.close()
    if (started) run('pg_ctl', '-D', 'pg', '-m', 'fast', '-w', '-t', '10', 'stop')
    await rm(tmp, { force: true, recursive: true })
  }
}
console.log(JSON.stringify(report, null, 2))
