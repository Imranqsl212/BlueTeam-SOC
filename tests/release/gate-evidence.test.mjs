import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  copyFileSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { candidate, observe } from '../../ops/local/gate-evidence.mjs'

function sample(stdout, stderr = '', status = 0) {
  return { stdout: Buffer.from(stdout), stderr: Buffer.from(stderr), status }
}

test('zero exit alone does not establish a completed check', () => {
  const ok = 'PASS   Two local suites'
  const run = (...args) => observe('rules', sample(...args))
  assert.equal(run(ok).outcome, 'COMPLETED')
  for (const skip of [
    '--- SKIP: TestCoverage (0.1s)',
    'ok suite (cached)',
    'ok suite [no tests to run]',
    'SKIP optional step',
    'OK (skipped=1)',
    'ok 1 # SKIP',
    'ℹ skipped 1',
    'ℹ todo 1',
    '{"status":"NOT_RUN"}',
  ]) {
    assert.equal(run(ok, skip).outcome, 'INCOMPLETE', skip)
  }
  assert.equal(run('unrelated output').outcome, 'INCOMPLETE')
  assert.equal(run(ok, 'FAIL suite').outcome, 'FAILED')
  assert.equal(run(ok, '', 1).outcome, 'FAILED')
  assert.equal(run(ok, 'ℹ skipped 0').outcome, 'COMPLETED')
  const bad = observe('team-load-probe', sample('{"status":"PASS","all_criteria_status":"FAIL"}'))
  assert.equal(bad.outcome, 'FAILED')
})

test('hundred-user reports require the measured population and only expose aggregate fields', () => {
  const op = { n: 100, p95_ms: 42, p50_ms: 30, max_ms: 80, annotation: 'omit detail' }
  const metrics = Object.fromEntries(
    [
      'state',
      'stream_replay',
      'edit',
      'conflict',
      'session',
      'events',
      'events/detail',
      'history',
      'lite_read',
      'team_read',
      'peer_read',
      'lite_unchanged',
    ].map((k) => [k, op]),
  )
  const row = {
    users: 100,
    workspaces: 10,
    status: 'PASS',
    frames: 10000,
    errors: 0,
    server_sha256: 'a'.repeat(64),
    concurrent_ms: 30000,
    total_ms: 31100,
    metrics,
    private: 'omit detail',
  }
  const run = () => observe('hundred', sample(JSON.stringify(row)))
  assert.equal(run().outcome, 'COMPLETED')
  assert.equal(run().metrics.latency.stream_replay.p95_ms, 42)
  assert(!JSON.stringify(run()).includes('omit detail'))
  row.users = 99
  assert.equal(run().outcome, 'INCOMPLETE')
  row.users = 100
  row.errors = 1
  assert.equal(run().outcome, 'INCOMPLETE')
})

function fixture(t) {
  const cwd = mkdtempSync(join(tmpdir(), 'soc-observations-'))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const env = { PATH: process.env.PATH, LC_ALL: 'C', HOME: cwd, GIT_CONFIG_NOSYSTEM: '1' }
  const invoke = (exe, args) =>
    execFileSync(exe, args, { cwd, env, stdio: ['ignore', 'pipe', 'pipe'] })
      .toString()
      .trim()
  const git = (...args) => invoke('git', args)
  const script = 'ops/local/gate-evidence.mjs'
  const input = join(cwd, 'tests/distribution/public-export.mjs')
  for (const dir of ['ops/local', 'release', 'tests/distribution'])
    mkdirSync(join(cwd, dir), { recursive: true })
  copyFileSync(new URL('../../' + script, import.meta.url), join(cwd, script))
  writeFileSync(join(cwd, '.gitignore'), 'release/\n.work/\n')
  writeFileSync(
    input,
    `import {writeFileSync} from 'node:fs'
 console.log(JSON.stringify({result:'PASS'}),process.cwd())
 console.error('temporary marker')
 if(process.env.CHANGE) writeFileSync('.gitignore','changed')
 `,
  )
  git('init', '--quiet')
  git('add', '.')
  git(
    '-c',
    'user.name=Fixture',
    '-c',
    'user.email=fixture@example.invalid',
    'commit',
    '-qm',
    'Synthetic evidence fixture',
  )
  const revision = git('rev-parse', 'HEAD')
  const file = 'release/blue-soc-source.tar.gz'
  const pack = (rev = revision, alter = '') => {
    invoke('python3', [
      '-I',
      '-B',
      '-c',
      `
import io, subprocess, sys, tarfile
with tarfile.open(sys.argv[1], "w:gz", format=tarfile.USTAR_FORMAT) as f:
    for p in subprocess.check_output(["git","ls-files"],text=True).splitlines()+["SOURCE_REVISION"]:
        data = (sys.argv[2]+"\\n").encode() if p=="SOURCE_REVISION" else open(p,"rb").read()
        if p==sys.argv[3]: data+=b"altered"
        h = tarfile.TarInfo(p)
        h.size=len(data)
        f.addfile(h, io.BytesIO(data))
`,
      file,
      rev,
      alter,
    ])
    const digest = createHash('sha256')
      .update(readFileSync(join(cwd, file)))
      .digest('hex')
    writeFileSync(join(cwd, file + '.sha256'), digest + '  ' + file + '\n')
    return 'sha256:' + digest
  }
  const cli = (profile = 'archive', more = {}) =>
    spawnSync(process.execPath, [script, profile], { cwd, env: { ...env, ...more }, encoding: 'utf8' })
  return { cwd, revision, pack, cli, file }
}

test('matches every file against the frozen tree, even when the checksum changes with the archive', (t) => {
  const { cwd, revision, pack, file } = fixture(t)
  const expected = pack()
  assert.deepEqual(candidate(cwd), { source_revision: revision, candidate_digest: expected })
  pack('f'.repeat(40))
  assert.throws(() => candidate(cwd))
  pack(revision, '.gitignore')
  assert.throws(() => candidate(cwd))
  pack()
  writeFileSync(join(cwd, file + '.sha256'), 'invalid')
  assert.throws(() => candidate(cwd))
})

test('stores private command observations and refuses changed or untrusted inputs', (t) => {
  const { cwd, pack, revision, cli } = fixture(t)
  const expected = pack()
  const result = cli()
  assert.equal(result.status, 0, result.stderr)
  const { file, ...receipt } = JSON.parse(result.stdout)
  assert.equal(receipt.candidate_digest, expected)
  assert.equal(receipt.source_revision, revision)
  assert.equal(receipt.outcome, 'COMPLETED')
  assert(!result.stdout.includes(cwd))
  assert(!result.stdout.includes('temporary marker'))
  assert.equal(result.stderr, '')
  const path = join(cwd, '.work/evidence', file)
  assert.equal(lstatSync(path).mode & 0o777, 0o600)
  assert.deepEqual(JSON.parse(readFileSync(path, 'utf8')), receipt)
  assert.equal(cli('not-a-command').status, 2)
  assert.equal(cli('rules').status, 2)
  assert.equal(cli('archive', { CHANGE: '1' }).status, 2)
  assert.equal(cli().status, 2)
})

test('a linked evidence directory is rejected before running the profile', (t) => {
  const { cwd, pack, cli } = fixture(t)
  pack()
  mkdirSync(join(cwd, '.work'))
  symlinkSync(cwd, join(cwd, '.work/evidence'))
  assert.equal(cli('archive', { CHANGE: '1' }).status, 2)
  assert.equal(readFileSync(join(cwd, '.gitignore'), 'utf8'), 'release/\n.work/\n')
})
