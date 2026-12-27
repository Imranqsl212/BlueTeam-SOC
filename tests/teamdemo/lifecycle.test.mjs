// Explicit integration test. Never inherit a demo path, service origin,
// database settings or credentials from the invoking environment.
import { test } from 'node:test'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import {
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
} from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const cwd = fileURLToPath(new URL('../..', import.meta.url))
const workspace = 'demo-third-export'
const roles = ['admin', 'analyst', 'approver', 'viewer']

function check(ok, message) {
  if (!ok) throw new Error(message)
}

async function bounded(promise, seconds, message) {
  let timer
  try {
    return await Promise.race([
      promise,
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error(message)), seconds * 1000)
      }),
    ])
  } finally {
    clearTimeout(timer)
  }
}

test('Team retains access policy and revocations through clean starts and rejects a duplicate', async (t) => {
  const work = join(cwd, '.work')
  mkdirSync(work, { recursive: true, mode: 0o700 })
  check(lstatSync(work).isDirectory(), 'Expected a local .work directory')
  // The admin browser only accepts disposable roots below this checkout.
  // PostgreSQL uses a byte limit for the canonical path, including its file name.
  const parent = realpathSync(work)
  const fits = (prefix) =>
    Buffer.byteLength(join(parent, prefix + 'XXXXXX', 'socket', '.s.PGSQL.15437')) < 104
  const prefix = fits('team-demo-') ? 'team-demo-' : 't'
  check(fits(prefix), 'Use a shorter checkout path for the isolated PostgreSQL socket.')
  const root = mkdtempSync(join(parent, prefix))
  const env = {
    PATH: process.env.PATH,
    LC_ALL: 'C',
    BLUE_TEAM_ROOT: root,
    TEAM_PORT: '0',
    PGPASSFILE: '/dev/null',
    PGCONNECT_TIMEOUT: '3',
  }
  const appSocket = join(root, 'app.sock')
  const pgSocket = join(root, 'socket', '.s.PGSQL.15437')
  const pgPid = join(root, 'pgdata', 'postmaster.pid')
  const children = new Set()

  function launch() {
    const child = spawn(process.execPath, ['ops/team/demo.mjs'], {
      cwd,
      env,
      stdio: ['ignore', 'pipe', 'ignore'],
    })
    const closed = once(child, 'close').then(([code, signal]) => ({ code, signal }))
    const service = { child, closed }
    children.add(service)
    let output = ''
    const ready = new Promise((resolve) => {
      child.stdout.setEncoding('utf8')
      child.stdout.on('data', (text) => {
        output = (output + text).slice(-4096)
        const found = /Blue SOC Team · (http:\/\/127\.0\.0\.1:(\d+))\r?\n/.exec(output)
        if (found) resolve({ origin: found[1], port: Number(found[2]) })
      })
    })
    service.started = Promise.race([ready, closed])
    return service
  }

  async function begin() {
    const service = launch()
    const { origin, port } = await bounded(service.started, 75, 'Demo startup timed out')
    check(
      origin && port > 0 && port <= 65535 && ![8123, 8124, 18434].includes(port),
      'No isolated demo listener',
    )
    check(lstatSync(appSocket).isSocket() && lstatSync(pgSocket).isSocket(), 'Private sockets missing')
    return { ...service, origin }
  }

  function run(tool, args) {
    const res = spawnSync(tool, args, {
      cwd,
      env,
      timeout: 10000,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
    })
    check(!res.error && res.status === 0, tool + ' did not complete successfully')
    return res.stdout.trim()
  }
  function sql(statement) {
    return run('psql', [
      '-XAtw',
      '-v',
      'ON_ERROR_STOP=1',
      '-h',
      join(root, 'socket'),
      '-p',
      '15437',
      '-U',
      'bluesoc',
      '-d',
      'bluesoc',
      '-c',
      statement,
    ])
  }
  function allStopped() {
    return ![appSocket, pgSocket, pgPid].some((file) => existsSync(file))
  }
  async function stop(service) {
    run('make', ['team-stop'])
    const { code, signal } = await bounded(service.closed, 20, 'Demo shutdown timed out')
    check(code === 0 && !signal && allStopped(), 'Demo did not shut down cleanly')
  }
  function privateFile(...parts) {
    const path = join(root, ...parts)
    const stat = lstatSync(path)
    check(
      stat.isFile() && stat.uid === process.getuid() && !(stat.mode & 0o077),
      'Unsafe fixture file permissions',
    )
    return readFileSync(path, 'utf8')
  }
  const credential = (role) => privateFile('credentials', role + '.token').trim()

  t.after(async () => {
    // Only signal children launched here, never a PID read from disk.
    for (const { child, closed } of children) {
      if (child.exitCode === null && !child.signalCode) child.kill('SIGTERM')
      await bounded(closed, 20, 'Could not stop the temporary Team launcher')
    }
    check(allStopped(), 'Temporary service still active. Kept its directory intact.')
    rmSync(root, { recursive: true, force: true })
  })

  const first = await begin()
  const policy = privateFile('access.json')
  const credentials = new Map(roles.map((role) => [role, credential(role)]))
  check(
    new Set(credentials.values()).size === roles.length &&
      [...credentials.values()].every((s) => /^[0-9a-f]{64}$/.test(s)),
    'Expected distinct private credentials',
  )
  async function verify(service, revoked = false) {
    check(privateFile('access.json') === policy, 'Launcher replaced access policy')
    for (const role of roles) {
      const initial = credentials.get(role)
      check(credential(role) === initial, 'Launcher replaced a role credential')
      const response = await fetch(service.origin + '/api/v1/state', {
        headers: { Authorization: 'Bearer ' + initial, 'X-Workspace': workspace },
        signal: AbortSignal.timeout(5000),
        redirect: 'error',
      })
      const denied = revoked && role === 'approver'
      check(response.status === (denied ? 403 : 200), 'Unexpected authorization result for ' + role)
      const state = await response.json().catch(() => null)
      if (denied) check(state && !state.cases && !state.workspaces, 'Denied request returned data')
      else
        check(
          state?.profile === 'team' &&
            state.local_model === '' &&
            state.actor === role &&
            state.role === role &&
            state.workspace === workspace &&
            state.count === 8 &&
            state.cases?.length === 1,
          'Unexpected Team state or active inference',
        )
    }
  }

  await verify(first)
  t.diagnostic('Clean private demo accepted four distinct roles with inference disabled.')
  if (process.env.BLUESOC_TEST_ADMIN_BROWSER === '1') {
    const result = spawnSync(
      process.execPath,
      [
        'tests/browser/administration.mjs',
        '--origin',
        first.origin,
        '--credentials',
        join(root, 'credentials'),
      ],
      {
        cwd,
        env: { ...env, HOME: process.env.HOME, BROWSER_PATH: process.env.BROWSER_PATH },
        stdio: 'inherit',
        timeout: 90000,
      },
    )
    check(!result.error && result.status === 0, 'Administration browser check failed')
    await verify(first)
  }
  const pid = readFileSync(pgPid, 'utf8').split('\n')[0]
  const socketId = lstatSync(appSocket).ino
  const duplicate = launch()
  const result = await bounded(duplicate.started, 20, 'Duplicate launcher did not exit')
  check(result.code === 1 && !result.signal, 'Second launcher must reject an occupied cluster')
  check(
    readFileSync(pgPid, 'utf8').split('\n')[0] === pid && lstatSync(appSocket).ino === socketId,
    'Duplicate launcher replaced the first server',
  )
  await verify(first)
  t.diagnostic(
    'Duplicate refused. Original PostgreSQL PID, control socket and all four roles remained usable.',
  )
  await stop(first)

  const second = await begin()
  await verify(second)
  t.diagnostic('After make team-stop and restart the original credentials still worked.')
  const match = "actor='approver' AND role='approver' AND workspace='demo-third-export'"
  check(
    sql(
      'WITH revoked AS (DELETE FROM bluesoc_team.grants WHERE ' +
        match +
        ' RETURNING 1) SELECT count(*) FROM revoked',
    ) === '1',
    'Expected one revoked test grant',
  )
  await verify(second, true)
  await stop(second)

  const third = await begin()
  check(
    sql('SELECT count(*) FROM bluesoc_team.grants WHERE ' + match) === '0',
    'Revoked grant reappeared',
  )
  await verify(third, true)
  await stop(third)
  t.diagnostic(
    'Revoked actor received HTTP 403 before and after restart. Three retained roles still worked. Private services stopped.',
  )
})
