// Exercise the installed program on its own OS. The online mode is an explicit
// release check. Downloaded installer bytes must match this reviewed checkout.
import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import {
  lstat,
  mkdir,
  mkdtemp,
  readFile,
  readdir,
  rename,
  rm,
  symlink,
  writeFile,
} from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

const rev = '080669dc3fc9591f64a8bee89be3b62099e86e7b'
const tag = 'v0.2.0-rc.2'
const release = 'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/' + tag
const target = process.platform + '-' + (process.arch === 'x64' ? 'amd64' : process.arch)
assert.match(target, /^(linux|darwin)-(amd64|arm64)$/)
const mode = process.argv[2]
const online = mode === '--online'
assert(online ? process.argv.length === 3 : mode === '--archive' && process.argv.length === 4)
const args = online ? [] : [mode, resolve(process.argv[3])]
const script = await readFile(new URL('../../ops/install/lite.sh', import.meta.url))
const digest = (bytes) => createHash('sha256').update(bytes).digest('hex')
assert.equal(digest(script), '615c4df8bf3d089ec0fcd423474ffbbf17c7f9d9283246cceeb25553429e1dbe')
process.umask(0o077)
const home = await mkdtemp(join(tmpdir(), 'Blue SOC sample '))
const tools = join(home, 'tools')
const root = join(home, '.blue-soc')
const binary = join(root, 'app/bin/bluesoc')
const db = join(root, 'data/evidence.db')
const data = join(root, 'data')
const backup = join(home, 'snapshot.db')
const restored = join(home, 'separate')
const setup = join(home, 'install.sh')
const env = { HOME: home, PATH: tools, LC_ALL: 'C', LANG: 'C', TMPDIR: home }
const opts = { cwd: home, env, timeout: 25000, encoding: 'utf8' }
const note = 'Sample analyst note'

async function privateMode(name, mode) {
  assert.equal((await lstat(name)).mode & 0o777, mode)
}
function run(exe, argv, status = 0, reason) {
  const result = spawnSync(exe, argv, opts)
  assert.equal(result.status, status, 'unexpected status for ' + argv[0])
  if (reason) assert(result.stderr.includes(reason), 'expected refusal for ' + argv[0])
  return result.stdout
}
async function session(exe, argv, test) {
  const p = spawn(exe, argv, { cwd: home, env, detached: true, stdio: ['ignore', 'pipe', 'pipe'] })
  const done = once(p, 'close')
  let output = ''
  p.stdout.on('data', (chunk) => {
    if (output.length < 8192) output += chunk.toString()
  })
  p.stderr.resume()
  try {
    const limit = performance.now() + (online ? 350000 : 20000)
    while (!output.includes('/#start') && performance.now() < limit && p.exitCode === null)
      await delay(40)
    const origin = output.match(/http:\/\/127\.0\.0\.1:\d+(?=\/#start)/)?.[0]
    assert(origin, 'expected a loopback Lite URL')
    async function api(path, body, method = body ? 'POST' : 'GET') {
      const response = await fetch(origin + path, {
        method,
        redirect: 'error',
        signal: AbortSignal.timeout(10000),
        headers: {
          Origin: origin,
          'X-Workspace': 'demo-third-export',
          'Content-Type': 'application/json',
        },
        body: body === undefined ? undefined : JSON.stringify(body),
      })
      assert.equal(response.status, 200, method + ' ' + path.split('/').at(-1))
      return response.json()
    }
    const health = await api('/health')
    assert.equal(health.profile, 'lite')
    assert.equal(health.status, 'ready')
    const state = await api('/api/v1/state')
    assert.equal(state.count, 8)
    assert.equal(state.cases[0].alerts.length, 3)
    assert(!state.local_model && !state.fleet_workspace)
    return await test(api, state)
  } finally {
    if (p.exitCode === null && p.signalCode === null) process.kill(-p.pid, 'SIGINT')
    const timer = setTimeout(() => {
      try {
        process.kill(-p.pid, 'SIGKILL')
      } catch {}
    }, 10000)
    const [code, signal] = await done
    clearTimeout(timer)
    assert(code === 0 || code === 130 || signal === 'SIGINT', 'unclean Lite termination')
  }
}
async function saveSample(api, state, started) {
  const c = state.cases[0]
  const preview = await api('/api/v1/preview', { case_id: c.id, rule: state.rule_b })
  assert.deepEqual(preview.removed, ['e03', 'e04'])
  assert.deepEqual(preview.retained, ['e06'])
  const test = await api('/api/v1/tests', {
    case_id: c.id,
    rule: state.rule_b,
    snapshot: preview.candidate.snapshot,
    positive: ['e06'],
    negative: ['e03', 'e04'],
  })
  const id = test.id
  const path = '/api/v1/tests/' + id + '/run'
  const pass = await api(path, {})
  assert(pass.pass)
  assert.deepEqual(pass.matches, ['e06'])
  if (started !== undefined)
    console.log(
      target,
      mode,
      'install to saved test PASS',
      Math.round(performance.now() - started),
      'ms',
    )
  const draft = await api(path, {
    rule: state.rule_b.replace('SheetViewer.exe', 'DifferentParent.exe'),
  })
  assert(!draft.pass)
  assert.deepEqual(draft.missed, ['e06'])
  assert((await api(path, {})).pass)
  await api('/api/v1/cases/' + c.id, { version: c.version, note }, 'PATCH')
  return id
}

async function checkSaved(api, state, id) {
  assert.equal(state.cases[0].notes[0], note)
  assert.equal(state.tests.length, 1)
  assert.equal(state.tests[0].id, id)
  const check = await api('/api/v1/tests/' + id + '/run', {})
  assert(check.pass)
  assert.deepEqual(check.matches, ['e06'])
}
function downloadInstaller(base, file) {
  run('curl', [
    '-q',
    '-fsSL',
    '--proto',
    '=https',
    '--proto-redir',
    '=https',
    '--max-time',
    '20',
    '-o',
    file,
    base + '/install.sh',
  ])
}

// Repeat the documented evidence-only upgrade in a separate install. Neither
// the launcher nor an API test should touch the other version's database.
async function upgrade() {
  const previous = join(home, 'rc1.sh')
  downloadInstaller(
    'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.1',
    previous,
  )
  // The reviewed RC1 script pins its three platform archives before extraction.
  assert.equal(
    digest(await readFile(previous)),
    '163223bc2c261cdf8827792f130aed5fdf4c0bc8412677df0f7d71bfbc386022',
  )
  await rename(root, join(home, 'retained-data'))
  const prior = join(home, '.blue-soc-prior')
  const updated = join(home, '.blue-soc-updated')
  const launcher = join(root, 'start')
  const extra = 'Only stored in the updated copy'
  const { originalEvent, caseID, id } = await session(
    'sh',
    [previous, '--start'],
    async (api, state) => {
      assert.equal(state.tests?.length ?? 0, 0)
      const originalEvent = await api('/api/v1/events/detail?id=e06')
      return { caseID: state.cases[0].id, originalEvent, id: await saveSample(api, state) }
    },
  )
  const oldDB = digest(await readFile(db))
  const oldApp = digest(await readFile(binary))
  const snapshot = join(data, 'backup-01.db')
  run(binary, ['backup', '-db', db, '-file', snapshot])
  await privateMode(snapshot, 0o600)
  const oldBackup = digest(await readFile(snapshot))
  const verifyOriginal = async (dir) => {
    assert.equal(digest(await readFile(join(dir, 'app/bin/bluesoc'))), oldApp)
    assert.equal(digest(await readFile(join(dir, 'data/evidence.db'))), oldDB)
    assert.equal(digest(await readFile(join(dir, 'data/backup-01.db'))), oldBackup)
  }
  await rename(root, prior)
  run('sh', [setup])
  assert(!existsSync(data), 'restore requires a fresh home')
  assert.equal((await readFile(join(root, 'app/SOURCE_REVISION'), 'ascii')).trim(), rev)
  assert.notEqual(digest(await readFile(binary)), oldApp)
  await verifyOriginal(prior)
  const checkRestored = async (api, state, notes) => {
    assert.equal(state.cases[0].id, caseID)
    assert.deepEqual(state.cases[0].notes, notes)
    assert.deepEqual(await api('/api/v1/events/detail?id=e06'), originalEvent)
    await checkSaved(api, state, id)
  }
  await session(
    binary,
    ['start', '-home', data, '-port', '0', '-restore', join(prior, 'data/backup-01.db')],
    async (api, state) => {
      await checkRestored(api, state, [note])
      await api('/api/v1/cases/' + caseID, { version: state.cases[0].version, note: extra }, 'PATCH')
    },
  )
  await session(launcher, [], (api, state) => checkRestored(api, state, [note, extra]))
  const newDB = digest(await readFile(db))
  assert.notEqual(newDB, oldDB)
  await verifyOriginal(prior)
  await rename(root, updated)
  await rename(prior, root)
  // The normal launcher uses the original HOME. Use a read-only CLI replay on
  // rollback because a POST to the test API appends an audit record.
  await session(launcher, [], async (_api, state) => {
    assert.equal(state.cases[0].id, caseID)
    assert.deepEqual(state.cases[0].notes, [note])
    assert.deepEqual(
      state.tests.map((t) => t.id),
      [id],
    )
  })
  const result = JSON.parse(
    run(binary, ['test', '-db', db, '-workspace', 'demo-third-export', '-id', id]),
  )
  assert(result.pass)
  assert.deepEqual(result.matches, ['e06'])
  await verifyOriginal(root)
  assert.equal(digest(await readFile(join(updated, 'data/evidence.db'))), newDB)
  console.log(
    'PASS',
    target,
    'RC1 backup, RC2 restore, e06, independent write, restart and byte-preserving rollback',
  )
}

try {
  await mkdir(tools)
  const commands = [
    'sh',
    'uname',
    'mkdir',
    'mktemp',
    'cat',
    'mv',
    'rm',
    'tar',
    'gzip',
    'chmod',
    process.platform === 'darwin' ? 'shasum' : 'sha256sum',
  ]
  if (online) commands.push('curl')
  for (const cmd of commands) {
    const src = ['/bin', '/usr/bin'].map((dir) => join(dir, cmd)).find(existsSync)
    assert(src, 'missing command ' + cmd)
    await symlink(src, join(tools, cmd))
  }
  if (online) {
    downloadInstaller(release, setup)
    assert((await readFile(setup)).equals(script), 'published installer differs from review')
  } else await writeFile(setup, script)
  const bad = join(home, 'synthetic.tgz')
  await writeFile(bad, 'incorrect')
  run('sh', [setup, '--archive', bad], 1, 'SHA-256 mismatch')
  assert(!existsSync(root))
  const started = performance.now()
  const id = await session('sh', [setup, '--start', ...args], async (api, state) => {
    assert.equal(await readFile(join(root, 'app/SOURCE_REVISION'), 'ascii'), rev + '\n')
    await privateMode(root, 0o700)
    await privateMode(data, 0o700)
    await privateMode(db, 0o600)
    assert(!existsSync(join(data, 'receiver')))
    return saveSample(api, state, started)
  })
  const verifySaved = (api, state) => checkSaved(api, state, id)
  await session(join(root, 'start'), [], verifySaved)
  const busy = createServer()
  busy.listen(0, '127.0.0.1')
  await once(busy, 'listening')
  try {
    run(
      binary,
      ['start', '-home', join(home, 'busy'), '-port', String(busy.address().port)],
      2,
      'Try -port 0',
    )
  } finally {
    busy.close()
  }
  run(binary, ['backup', '-db', db, '-file', backup])
  await privateMode(backup, 0o600)
  const original = digest(await readFile(db))
  const copy = digest(await readFile(backup))
  run('sh', [setup, ...args], 1, 'Left unchanged')
  run(binary, ['backup', '-db', db, '-file', backup], 2, 'already exists')
  run(binary, ['start', '-home', data, '-restore', backup], 2)
  await session(binary, ['start', '-home', restored, '-restore', backup, '-port', '0'], verifySaved)
  await session(binary, ['start', '-home', restored, '-port', '0'], verifySaved)
  await rm(join(root, 'app'), { recursive: true })
  await rm(join(root, 'start'))
  assert.equal(original, digest(await readFile(db)))
  assert.equal(copy, digest(await readFile(backup)))
  assert.deepEqual(
    (await readdir(home)).filter((name) => name.startsWith('.blue-soc-download.')),
    [],
  )
  console.log(
    'PASS pinned installer, sample, restart, refusals, backup, restored test, removal and unchanged originals',
  )
  if (online && target !== 'darwin-amd64') await upgrade()
} finally {
  await rm(home, { recursive: true, force: true })
}
