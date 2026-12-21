import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import { readFileSync, writeFileSync, mkdtempSync, lstatSync, existsSync } from 'node:fs'
import { randomBytes, createHash } from 'node:crypto'
import { join } from 'node:path'
import { userInfo, networkInterfaces } from 'node:os'
import assert from 'node:assert/strict'
process.umask(0o077)
// Called by upgrade.sh in its own disconnected disposable Linux container.
// Only a fresh private socket, synthetic users and generated credentials.
assert(existsSync('/.dockerenv') && process.getuid() === 1000)
assert(
  Object.values(networkInterfaces())
    .flat()
    .every((a) => a.internal),
)
const pg = process.argv[2]
assert(/^\/tmp\/bluesoc-pg\.[A-Za-z0-9]+$/.test(pg))
const info = lstatSync(pg)
assert(info.isDirectory() && info.uid === process.getuid() && !(info.mode & 0o077))
const dir = mkdtempSync(join(pg, 'fixture-'))
const env = { PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: '/dev/null', PGCONNECT_TIMEOUT: '5' }
const admin = userInfo().username
const name = 'owner_' + randomBytes(8).toString('hex')
const [source, migrated, fresh] = [1, 2, 3].map(() => 'drill_' + randomBytes(10).toString('hex'))
const cli = ['--host', pg, '--port', '5432', '--no-password']
const socket = ['--socket', pg, '--port', '5432', '--user', name]
const run = (tool, args) => {
  const res = spawnSync(tool, args, { encoding: 'utf8', timeout: 30000, env })
  if (res.error || res.status !== 0) throw new Error('Failure in ' + tool)
  return res.stdout.trim()
}
const sql = (db, query, user = name) =>
  run('psql', [
    ...cli,
    '--username',
    user,
    '-XAt',
    '--set=ON_ERROR_STOP=1',
    '--dbname',
    db,
    '--command',
    query,
  ])
sql('postgres', 'CREATE ROLE ' + name + ' LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE', admin)
run('createdb', [...cli, '--username', admin, '--owner', name, source])
const space = 'demo-third-export'
const policy = join(dir, 'access.json')
const tokens = {}
writeFileSync(
  policy,
  JSON.stringify(
    ['analyst', 'viewer', 'admin'].map((role) => {
      const token = randomBytes(32).toString('hex')
      tokens[role] = token
      return {
        id: role,
        role,
        workspaces: [space],
        token_sha256: createHash('sha256').update(token).digest('hex'),
      }
    }),
  ),
)
const file = (area) => join(dir, area, 'evidence.db')
const original = join(dir, 'source.db')
async function serve(binary, database, evidence, exercise) {
  const approval = []
  if (existsSync(evidence + '.review-required')) {
    const prior = database === migrated ? source : migrated
    approval.push(
      '-team-approval',
      run('bin/bluesoc', [
        'team-checkpoint',
        '-profile',
        'team',
        '-access',
        policy,
        '-pg-socket',
        pg,
        '-pg-port',
        '5432',
        '-pg-user',
        name,
        '-pg-database',
        prior,
      ]),
    )
  }
  const app = spawn(
    binary,
    [
      'serve',
      ...approval,
      '-profile',
      'team',
      '-db',
      evidence,
      '-access',
      policy,
      '-pg-socket',
      pg,
      '-pg-port',
      '5432',
      '-pg-database',
      database,
      '-pg-user',
      name,
      '-port',
      '0',
    ],
    { env, stdio: ['ignore', 'pipe', 'ignore'] },
  )
  const done = once(app, 'close')
  try {
    const [chunk] = await Promise.race([
      once(app.stdout, 'data', { signal: AbortSignal.timeout(10000) }),
      done.then(() => [null]),
    ])
    const origin = chunk?.toString().match(/http:\/\/127\.0\.0\.1:[0-9]+/)?.[0]
    assert(origin, 'app did not start')
    async function call(path, role = 'admin', body, status = 200) {
      const r = await fetch(origin + '/api/v1/' + path, {
        method: !body ? 'GET' : path.startsWith('cases/') ? 'PATCH' : 'POST',
        redirect: 'error',
        signal: AbortSignal.timeout(10000),
        headers: {
          Origin: origin,
          Authorization: 'Bearer ' + tokens[role],
          'Content-Type': 'application/json',
          'X-Workspace': space,
        },
        body: body && JSON.stringify(body),
      })
      assert.equal(r.status, status, path + ' status ' + r.status)
      return await r.json()
    }
    await exercise(call)
  } finally {
    app.kill('SIGTERM')
    assert.equal((await done)[0], 0)
  }
}
function restore(from, into, db) {
  run('node', [
    'ops/team/restore.mjs',
    ...socket,
    '--admin',
    admin,
    '--from',
    join(dir, from),
    '--out',
    join(dir, into),
    '--target-db',
    db,
  ])
}
function backup(script, into, db, evidence) {
  run('node', [script, ...socket, '--db', db, '--evidence', evidence, '--out', join(dir, into)])
  return JSON.parse(readFileSync(join(dir, into, 'manifest.json')))
}
function compare(src, dst, all) {
  const names = ['meta', 'evidence', 'grants', 'decisions', 'history']
  if (all) names.push('grant_audit', 'retention_audit')
  for (const t of names) {
    const q = 'SELECT to_jsonb(t) FROM bluesoc_team.' + t + ' t ORDER BY 1'
    assert(sql(src, q) === sql(dst, q), 'mismatch for ' + t)
  }
}
let casePath, version, history, notes
await serve(join(pg, 'legacy/bin/bluesoc'), source, original, async (call) => {
  const s = await call('state')
  assert.equal(s.count, 8)
  const c = s.cases[0]
  casePath = 'cases/' + c.id
  version = c.version
  for (const note of ['Synthetic one', 'Synthetic two']) {
    const updated = await call(casePath, 'analyst', { version, note })
    assert.equal(updated.version, ++version)
    notes = updated.notes
  }
  history = await call(casePath + '/history')
  assert.equal(history.length, 2)
})
sql(source, "DELETE FROM bluesoc_team.grants WHERE actor='viewer'")
assert.equal(backup(join(pg, 'legacy/ops/team/backup.mjs'), 'old', source, original).version, 1)
restore('old', 'upgraded', migrated)
compare(source, migrated, false)
console.log('PASS real v1 binary and backup -> current restore · all 5 tables, 2 attributed decisions')
const newer = async (call) => {
  const s = await call('state')
  assert.equal(s.count, 8)
  const c = s.cases[0]
  assert.equal(c.version, version)
  assert.deepEqual(c.notes, notes)
  await call('state', 'viewer', undefined, 403)
}
await serve('bin/bluesoc', migrated, file('upgraded'), async (call) => {
  await newer(call)
  assert.deepEqual(await call(casePath + '/history'), history)
  assert.equal(sql(migrated, 'SELECT version FROM bluesoc_team.meta'), '2')
  assert.equal(
    sql(migrated, "SELECT count(*) FROM bluesoc_team.grant_audit WHERE action='baseline'"),
    '2',
  )
  console.log(
    'PASS migration to v2 · baseline for 2 grants, revoked viewer still denied, notes and history exact',
  )
  const change = (role, revision) =>
    call('team/grants', 'admin', { actor: 'viewer', role, revision, reason: 'Synthetic drill' })
  const viewer = await change('viewer', '0')
  await call('state', 'viewer')
  await change('revoked', viewer.revision)
  await call('state', 'viewer', undefined, 403)
  sql(migrated, "UPDATE bluesoc_team.history SET at=now()-INTERVAL '60 days' WHERE version=2")
  const opts = { keep_days: 30, keep_latest: 1 }
  const preview = await call('team/retention', 'admin', opts)
  assert.equal(preview.eligible, 1)
  const applied = await call('team/retention', 'admin', {
    ...opts,
    confirm: preview.digest,
    cutoff: preview.cutoff,
  })
  assert.equal(applied.removed, 1)
})
const snap = backup('ops/team/backup.mjs', 'updated', migrated, file('upgraded'))
assert.equal(snap.version, 2)
assert.deepEqual(snap.counts, [1, 1, 2, 1, 1, 4, 1])
restore('updated', 'restored', fresh)
compare(migrated, fresh, true)
await serve('bin/bluesoc', fresh, file('restored'), async (call) => {
  await newer(call)
  assert.deepEqual(await call(casePath + '/history'), history.slice(-1))
  assert.equal((await call('team/audit?stream=grants')).entries.length, 4)
  assert.equal((await call('team/audit?stream=retention')).entries.length, 1)
  const viewer = (await call('team/grants')).find((g) => g.actor === 'viewer')
  const updated = await call('team/grants', 'admin', {
    actor: 'viewer',
    role: 'viewer',
    revision: viewer.revision,
    reason: 'Synthetic post-restore check',
  })
  assert.equal(updated.revision, '5')
})
console.log(
  'PASS v2 pair · 7 tables match, 4 grant audits, 1 retention audit, revoked viewer denied, next grant ID 5',
)
console.log(
  'PASS separate bootstrap role, application owner NOSUPERUSER NOCREATEDB, app instances stopped',
)
