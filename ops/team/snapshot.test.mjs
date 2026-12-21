import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomBytes } from 'node:crypto'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import {
  appendFileSync,
  existsSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const cwd = fileURLToPath(new URL('../..', import.meta.url))
const dsn = process.env.BLUESOC_TEST_POSTGRES
function run(tool, args, success = true) {
  const res = spawnSync(tool, args, {
    cwd,
    encoding: 'utf8',
    timeout: 30000,
    env: { PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: '/dev/null', PGCONNECT_TIMEOUT: '5' },
  })
  if (res.error || res.status !== (success ? 0 : 1))
    assert.fail(tool + ' did not return the expected status.')
  return res.stdout.trim()
}

test('recovery requires explicit arguments and a private local socket', () => {
  run(process.execPath, ['ops/team/backup.mjs'], false)
  run(process.execPath, ['ops/team/restore.mjs'], false)
})

function setup(t) {
  const config =
    /^host=(\/[A-Za-z0-9_./-]+) port=([0-9]{1,5}) user=([A-Za-z0-9_-]+) dbname=postgres sslmode=disable$/.exec(
      dsn,
    )
  if (!config) assert.fail('Use the private disposable Unix socket from docs/team-store.md.')
  const [, host, port, user] = config
  const root = mkdtempSync(join(tmpdir(), 'bluesoc-pair-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const cli = ['--host', host, '--port', port, '--username', user, '--no-password']
  const socket = ['--socket', host, '--port', port, '--user', user]
  const pg = (db, query, success = true) =>
    run('psql', [...cli, '--dbname', db, '-XAt', '--set=ON_ERROR_STOP=1', '--command', query], success)
  const sqlDB = join(root, 'source.db')
  const sync = JSON.parse(
    run('bin/bluesoc', [
      'sync',
      '-db',
      sqlDB,
      '-format',
      'sysmon',
      '-source',
      'example',
      '-file',
      'internal/readers/testdata/sysmon.jsonl',
      '-apply',
    ]),
  )
  assert.ok(sync.committed && sync.summary.accepted > 0)
  const search = (path) => run('bin/bluesoc', ['search', '-db', path, '-workspace', sync.workspace])
  const original = search(sqlDB)
  assert.ok(original.includes('LAB-WIN-09'))
  writeFileSync(join(root, 'access.json'), 'synthetic placeholder', { mode: 0o600 })
  const src = 'pair_src_' + randomBytes(12).toString('hex')
  const dst = 'pair_dst_' + randomBytes(12).toString('hex')
  run('createdb', [...cli, '--maintenance-db=postgres', src])
  const cleanup = (db) => t.after(() => run('dropdb', [...cli, '--maintenance-db=postgres', db]))
  cleanup(src)
  const snap = join(root, 'snapshot')
  const backup = ['ops/team/backup.mjs', ...socket, '--db', src, '--evidence', sqlDB, '--out', snap]
  const restore = (out, db) => [
    'ops/team/restore.mjs',
    ...socket,
    '--admin',
    user,
    '--from',
    snap,
    '--out',
    join(root, out),
    '--target-db',
    db,
  ]
  return {
    root,
    host,
    port,
    user,
    src,
    dst,
    snap,
    sqlDB,
    cli,
    pg,
    backup,
    restore,
    cleanup,
    search,
    original,
  }
}

test(
  'offline pair restores synthetic evidence and decisions into unused targets only',
  { skip: !dsn },
  async (t) => {
    const fixture = setup(t)
    const { root, src, dst, snap, sqlDB, cli, pg, backup, restore, cleanup, search, original } = fixture
    // v2 preserves the original five v1 tables. On this disposable source only,
    // remove the additions while keeping a real pin matching the SQLite evidence.
    await initialize(fixture, src, sqlDB, false, true)
    pg(
      src,
      `BEGIN;
  SET LOCAL search_path=bluesoc_team;
  DROP TRIGGER grant_changes ON grants;
  DROP TRIGGER grant_no_truncate ON grants;
  DROP FUNCTION audit_grant();
  DROP TABLE grant_audit,retention_audit;
  UPDATE meta SET version=1;
  INSERT INTO decisions(workspace,case_id,evidence,version,notes)
    VALUES ('demo-third-export','c1',decode(repeat('ab',32),'hex'),2,'["example note"]');
  INSERT INTO history(workspace,case_id,version,actor,role,note)
    VALUES ('demo-third-export','c1',2,'analyst1','analyst','example note');
  CREATE TABLE unrelated(value text);
  COMMIT;`,
    )
    const reject = (path) => {
      run(process.execPath, [...backup.slice(0, -1), join(root, path)], false)
      assert.ok(!existsSync(join(root, path)))
    }
    pg(src, 'ALTER TABLE bluesoc_team.history DROP CONSTRAINT history_workspace_case_id_fkey')
    reject('missing-fk')
    pg(
      src,
      'ALTER TABLE bluesoc_team.history ADD FOREIGN KEY (workspace,case_id) REFERENCES bluesoc_team.decisions',
    )
    pg(src, 'ALTER TABLE bluesoc_team.history DROP CONSTRAINT history_pkey')
    reject('missing-pk')
    pg(src, 'ALTER TABLE bluesoc_team.history ADD PRIMARY KEY (workspace,case_id,version)')
    pg(src, 'ALTER TABLE bluesoc_team.decisions RENAME owner TO other')
    reject('missing-owner')
    pg(src, 'ALTER TABLE bluesoc_team.decisions RENAME other TO owner')
    const session = spawn('psql', [...cli, '--dbname', src, '-XAt'], {
      env: { PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: '/dev/null', PGCONNECT_TIMEOUT: '5' },
      stdio: ['pipe', 'pipe', 'ignore'],
    })
    const closed = once(session, 'close')
    try {
      session.stdin.write('SELECT 1;\n')
      await once(session.stdout, 'data', { signal: AbortSignal.timeout(8000) })
      run(process.execPath, backup, false)
      assert.ok(!existsSync(snap))
    } finally {
      session.stdin.end()
      await closed
    }
    run(process.execPath, backup)
    assert.deepEqual(readdirSync(snap).sort(), ['evidence.db', 'manifest.json', 'team.dump'])
    assert.equal(statSync(snap).mode & 0o777, 0o700)
    for (const name of readdirSync(snap)) assert.equal(statSync(join(snap, name)).mode & 0o777, 0o600)
    run(process.execPath, backup, false)
    run(process.execPath, restore('snapshot', dst), false)
    run(process.execPath, restore('fresh', dst))
    cleanup(dst)
    assert.ok(existsSync(join(root, 'fresh', 'ready.json')))
    for (const table of ['meta', 'grants', 'evidence', 'decisions', 'history']) {
      const query = 'SELECT to_jsonb(t) FROM bluesoc_team.' + table + ' t'
      assert.ok(pg(src, query) === pg(dst, query))
    }
    assert.ok(pg(dst, "SELECT to_regclass('bluesoc_team.unrelated') IS NULL") === 't')
    assert.equal(pg(dst, 'SELECT version FROM bluesoc_team.meta'), '1')
    const restored = join(root, 'fresh', 'evidence.db')
    await initialize(fixture, dst, restored, 'legacy')
    assert.ok(search(restored) === original)
    await initialize(fixture, dst, restored)
    assert.equal(pg(dst, 'SELECT version FROM bluesoc_team.meta'), '2')
    assert.equal(
      pg(
        dst,
        `SELECT count(*) FROM bluesoc_team.grant_audit
       WHERE action='baseline' AND actor='analyst1' AND workspace='demo-third-export' AND new_role='analyst'`,
      ),
      '1',
    )
    for (const table of ['grants', 'evidence', 'decisions', 'history']) {
      const query = 'SELECT to_jsonb(t) FROM bluesoc_team.' + table + ' t'
      assert.ok(pg(src, query) === pg(dst, query))
    }
    run(process.execPath, restore('occupied', src), false)
    assert.ok(!existsSync(join(root, 'occupied', 'ready.json')))
    assert.ok(search(sqlDB) === original)
    appendFileSync(join(snap, 'team.dump'), 'invalid')
    run(process.execPath, restore('damaged', src), false)
    assert.ok(!existsSync(join(root, 'damaged')))
  },
)

// Start the production migration path on an isolated database. Use no demo
// policy, default file, user-provided address, or network client.
async function initialize(fixture, database, evidence, reconciliationMode = '', includeAdmin = false) {
  const { root, host, port, user, pg } = fixture
  const policy = join(root, 'access.json')
  writeFileSync(
    policy,
    JSON.stringify(
      [
        {
          id: 'analyst1',
          role: 'analyst',
          token_sha256: 'a'.repeat(64),
          workspaces: ['demo-third-export'],
        },
        ...(reconciliationMode || includeAdmin
          ? [
              {
                id: 'restore-admin',
                role: 'admin',
                token_sha256: createHash('sha256')
                  .update(createHash('sha256').update('restore-admin').digest('hex'))
                  .digest('hex'),
                workspaces: ['demo-third-export'],
              },
            ]
          : []),
      ],
      null,
      2,
    ),
    { mode: 0o600 },
  )
  const common = [
    '-profile',
    'team',
    '-access',
    policy,
    '-pg-socket',
    host,
    '-pg-port',
    port,
    '-pg-user',
    user,
    '-pg-database',
  ]
  const proposed = ['serve', '-db', evidence, '-port', '0', ...common, database]
  const approval = []
  if (existsSync(evidence + '.review-required')) {
    const digest = run('bin/bluesoc', ['team-checkpoint', ...common, fixture.src])
    assert.match(digest, /^[a-f0-9]{64}$/)
    const reject = (args, message) => {
      const res = spawnSync('bin/bluesoc', args, {
        cwd,
        encoding: 'utf8',
        timeout: 5000,
        env: { PATH: process.env.PATH, LC_ALL: 'C' },
      })
      assert.equal(res.status, 2)
      assert.equal(res.stdout, '')
      assert.match(res.stderr, message)
      assert.ok(existsSync(evidence + '.review-required'))
    }
    reject(['serve', '-db', evidence, '-port', '0'], /restore is locked/)
    reject(proposed, /restore is locked/)
    reject(['search', '-db', evidence], /restore is locked/)
    reject([...proposed, '-team-approval', '0'.repeat(64)], /restored access differs/)
    approval.push('-team-approval', digest)
    appendFileSync(policy, ' ')
    reject([...proposed, ...approval], /restored access differs/)
    writeFileSync(policy, readFileSync(policy, 'utf8').trimEnd())
  }
  const app = spawn('bin/bluesoc', [...proposed, ...approval], {
    cwd,
    env: { PATH: process.env.PATH, LC_ALL: 'C' },
    stdio: ['ignore', 'pipe', 'ignore'],
  })
  const finished = once(app, 'close')
  try {
    const [ready] = await Promise.race([
      once(app.stdout, 'data', { signal: AbortSignal.timeout(15000) }),
      finished.then(() => [null]),
    ])
    assert.ok(ready && ready.toString().startsWith('Blue SOC Team'))
    if (approval.length) {
      assert.equal(existsSync(evidence + '.review-required'), false)
      assert.equal(existsSync(evidence + '.reviewed'), true)
    }
    if (reconciliationMode) {
      const origin = /http:\/\/127\.0\.0\.1:[0-9]+/.exec(ready.toString())?.[0]
      assert.ok(origin, 'Team recovery server did not report its loopback URL')
      const response = await fetch(origin + '/api/v1/team/reconcile', {
        headers: {
          Authorization: 'Bearer ' + createHash('sha256').update('restore-admin').digest('hex'),
          'X-Workspace': 'demo-third-export',
        },
      })
      assert.equal(response.status, 200)
      const report = await response.json()
      assert.equal(report.schema_version, 2)
      assert.equal(
        report.completeness,
        reconciliationMode === 'legacy' ? 'baseline_incomplete' : 'complete',
      )
      assert.equal(report.grant_count, 2)
      if (reconciliationMode === 'legacy') {
        assert.equal(report.findings.length, 2)
        assert.ok(report.findings.every((finding) => finding.kind === 'baseline_incomplete'))
      } else {
        assert.deepEqual(report.findings, [])
        assert.equal(pg(database, "SELECT count(*) FROM bluesoc_team.grants WHERE actor='retired'"), '0')
        assert.equal(
          pg(
            database,
            "SELECT action FROM bluesoc_team.grant_audit WHERE actor='retired' ORDER BY id DESC LIMIT 1",
          ),
          'revoke',
        )
      }
    }
  } finally {
    app.kill('SIGTERM')
    const [exit] = await finished
    assert.equal(exit, 0)
  }
}

test('snapshot-only backup refuses a live Team database before creating output', { skip: !dsn }, (t) => {
  const { src, snap, pg, backup } = setup(t)
  pg(src, 'CREATE SCHEMA bluesoc_live')
  const result = spawnSync(process.execPath, backup, {
    cwd,
    encoding: 'utf8',
    timeout: 30000,
    env: { PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: '/dev/null' },
  })
  assert.equal(result.status, 1)
  assert.match(result.stderr, /Team live evidence requires a coordinated backup/)
  assert.ok(!existsSync(snap))
})

test(
  'v2 pair preserves audit rows, identity state and both grant triggers',
  { skip: !dsn },
  async (t) => {
    const fixture = setup(t)
    const { root, src, dst, snap, sqlDB, pg, backup, restore, cleanup, search, original } = fixture
    await initialize(fixture, src, sqlDB, '', true)
    assert.equal(pg(src, 'SELECT version FROM bluesoc_team.meta'), '2')
    pg(
      src,
      `BEGIN;
       SELECT set_config('bluesoc.operator','fixture-admin',true),set_config('bluesoc.reason','retired before backup',true);
       INSERT INTO bluesoc_team.grants(actor,workspace,role) VALUES ('retired','demo-third-export','viewer');
       DELETE FROM bluesoc_team.grants WHERE actor='retired' AND workspace='demo-third-export';
       COMMIT;`,
    )
    const insert = `INSERT INTO bluesoc_team.retention_audit(workspace,operator,cutoff,keep_days,keep_latest,removed,digest)
          VALUES ('demo-third-export','example',now(),30,1,1,repeat('ab',32))`
    pg(src, insert)
    // Force a gap beyond the exact JS number range. Capture one called and
    // one uncalled sequence; neither can be reconstructed from row counts.
    const reject = (path) => {
      run(process.execPath, [...backup.slice(0, -1), join(root, path)], false)
      assert.ok(!existsSync(join(root, path)))
    }
    pg(src, "SELECT setval('bluesoc_team.grant_audit_id_seq',1,false)")
    reject('reused-id')
    pg(src, "SELECT setval('bluesoc_team.grant_audit_id_seq',9007199254740993,false)")
    pg(src, 'CREATE FUNCTION bluesoc_team.unrelated() RETURNS int LANGUAGE sql AS $$ SELECT 1 $$')
    reject('foreign-function')
    pg(src, 'DROP FUNCTION bluesoc_team.unrelated()')
    pg(src, 'CREATE TABLE bluesoc_team.unrelated(v int)')
    reject('foreign-table')
    pg(src, 'DROP TABLE bluesoc_team.unrelated')
    pg(src, 'ALTER TABLE bluesoc_team.grants DISABLE TRIGGER grant_changes')
    reject('inactive-hook')
    pg(src, 'ALTER TABLE bluesoc_team.grants ENABLE TRIGGER grant_changes')
    const replaceTrigger = (update) =>
      pg(
        src,
        `DROP TRIGGER grant_changes ON bluesoc_team.grants;
       CREATE TRIGGER grant_changes AFTER INSERT OR ${update} OR DELETE ON bluesoc_team.grants
       FOR EACH ROW EXECUTE FUNCTION bluesoc_team.audit_grant()`,
      )
    replaceTrigger('UPDATE OF role')
    reject('restricted-hook')
    replaceTrigger('UPDATE')
    run(process.execPath, backup)
    const meta = JSON.parse(readFileSync(join(snap, 'manifest.json'), 'utf8'))
    assert.equal(meta.version, 2)
    assert.equal(meta.counts.length, 7)
    assert.deepEqual(meta.sequences, [
      ['9007199254740993', false],
      ['1', true],
    ])
    run(process.execPath, restore('fresh', dst))
    cleanup(dst)
    const restored = join(root, 'fresh', 'evidence.db')
    assert.equal(JSON.parse(readFileSync(join(root, 'fresh', 'ready.json'), 'utf8')).version, 2)
    await initialize(fixture, dst, restored, 'v2')
    assert.ok(search(restored) === original)
    for (const name of [
      'meta',
      'grants',
      'evidence',
      'decisions',
      'history',
      'grant_audit',
      'retention_audit',
    ]) {
      const query = 'SELECT to_jsonb(t) FROM bluesoc_team.' + name + ' t ORDER BY 1'
      assert.ok(pg(src, query) === pg(dst, query))
    }
    pg(
      dst,
      `BEGIN;
      SELECT set_config('bluesoc.operator','test',true),set_config('bluesoc.reason','fixture',true);
      UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='analyst1';
      COMMIT;`,
    )
    assert.equal(
      pg(
        dst,
        `SELECT id FROM bluesoc_team.grant_audit WHERE action='change'
        AND operator='test' AND reason='fixture' AND old_role='analyst' AND new_role='viewer'`,
      ),
      '9007199254740993',
    )
    pg(dst, 'TRUNCATE bluesoc_team.grants', false)
    assert.equal(pg(dst, 'SELECT count(*) FROM bluesoc_team.grants'), '2')
    pg(dst, insert)
    assert.equal(pg(dst, 'SELECT max(id) FROM bluesoc_team.retention_audit'), '2')
  },
)
