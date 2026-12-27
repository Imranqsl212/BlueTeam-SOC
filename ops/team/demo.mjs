// Single-user machine, private development cluster. Never connect to a
// system service or silently replace a lost database, policy or credential.
import { createHash, randomBytes } from 'node:crypto'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import { existsSync, lstatSync, mkdirSync, realpathSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { setTimeout as pause } from 'node:timers/promises'
import {
  exclusive,
  openInboxes,
  planServices,
  serviceAccounts,
  readLayout,
  privateEntry,
} from './services.mjs'

process.umask(0o077)
const env = { PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: '/dev/null', PGCONNECT_TIMEOUT: '2' }
const checkpoint = process.argv[2] === '--services-checkpoint'
const stopServices = process.argv[2] === '--services-stop'
const selector = process.argv[2] === '--services-model'
const origin = selector ? process.env.OLLAMA_ORIGIN : undefined
const services = process.argv[2] === '--services' || checkpoint || stopServices || selector
const live = process.argv[2] === '--fleet' || services
const root = resolve(
  services
    ? process.env.BLUE_TEAM_SERVICES_ROOT || '.data/team-services'
    : live
      ? process.env.BLUE_TEAM_FLEET_ROOT || '.data/team-fleet'
      : process.env.BLUE_TEAM_ROOT || '.data/team',
)
const port = '15437'
const space = live ? 'fleet-main' : 'demo-third-export'
const policy = join(root, 'access.json')
const credentials = join(root, 'credentials')
const cluster = join(root, 'pgdata')
const db = join(root, 'evidence.db')
const databaseOnly = process.argv[2] === '--db-only'
let stopping = false
let app
let pg

function directory(path) {
  mkdirSync(path, { mode: 0o700, recursive: true })
  const info = lstatSync(path)
  if (!info.isDirectory() || info.uid !== process.getuid() || info.mode & 0o077)
    throw new Error('Expected a private owner-only directory at ' + path)
  return realpathSync(path)
}
function run(tool, args) {
  const cmd = spawnSync(tool, args, { env, encoding: 'utf8', timeout: 60000 })
  if (cmd.error || cmd.status !== 0)
    throw new Error(tool + ' failed. Check PATH, PostgreSQL version and the private Team directory.')
  return cmd.stdout.trim()
}
function provision() {
  const file = { mode: 0o600, flag: 'wx' }
  directory(credentials)
  const identities = live
    ? ['admin', 'analyst', 'analyst2', 'viewer']
    : ['admin', 'analyst', 'approver', 'viewer']
  const users = services
    ? serviceAccounts
    : identities.map((id) => [id, id === 'analyst2' ? 'analyst' : id, [space]])
  const accounts = users.map(([id, role, workspaces]) => {
    const token = randomBytes(32).toString('hex')
    writeFileSync(join(credentials, id + '.token'), token + '\n', file)
    return {
      id,
      role,
      workspaces,
      token_sha256: createHash('sha256').update(token).digest('hex'),
    }
  })
  writeFileSync(policy, JSON.stringify(accounts, null, 2) + '\n', file)
}
function launch(tool, args) {
  const child = spawn(tool, args, { env, stdio: 'inherit' })
  const finished = once(child, 'exit')
    .then(([code]) => code)
    .catch(() => 1)
  return { child, finished }
}
function stop() {
  stopping = true
  if (app) app.child.kill('SIGTERM')
  else if (pg) pg.child.kill('SIGINT')
}
process.on('SIGINT', stop)
process.on('SIGTERM', stop)

async function main() {
  if (process.getuid() === 0) throw new Error('Run Team from an unprivileged user account.')
  if (process.argv.length !== (databaseOnly || live ? 3 : 2)) throw new Error('Unexpected argument.')
  if (selector) {
    const suffix = /^http:\/\/127\.0\.0\.1:([1-9]\d{0,4})$/.exec(origin)?.[1]
    if (!suffix || Number(suffix) > 65535)
      throw Error('Expected an explicit OLLAMA_ORIGIN of http://127.0.0.1:PORT.')
  }
  if (live && process.env.TEAM_OLLAMA)
    throw new Error(
      'Use the explicit serve command to configure inference. The Team Fleet launcher is local and model-free.',
    )
  if (stopServices) {
    privateEntry(root, true)
    readLayout(realpathSync(root))
    const ctl = join(root, 'app.sock')
    const s = lstatSync(ctl)
    if (!s.isSocket() || s.uid !== process.getuid())
      throw Error('No private Team Services control socket.')
    run('bin/bluesoc', ['stop', '-control', ctl])
    for (let i = 0; i < 180; i++) {
      if (!existsSync(join(root, '.team-services-busy'))) return
      await pause(100)
    }
    throw Error('Check the supervisor. Shutdown could not be confirmed.')
  }
  if (checkpoint && !existsSync(root)) throw Error('Select a stopped Team Services installation.')
  const canonical = directory(root)
  if (services && (process.env.TEAM_FLEET_RULE || process.env.TEAM_FLEET_LISTEN))
    throw Error(
      'Team Services uses its own fixed Fleet settings. Clear TEAM_FLEET_RULE and TEAM_FLEET_LISTEN.',
    )
  if (!services && existsSync(join(root, 'services-layout.json')))
    throw Error('Use the Team Services launcher for this root.')
  const release = services && exclusive(canonical)
  try {
    const site = services && (await planServices(canonical, checkpoint, process.env))
    if (stopping) return
    await start(site)
  } finally {
    if (release) release()
  }
}
async function start(site) {
  const socket = directory(join(root, 'socket'))
  if (Buffer.byteLength(join(socket, '.s.PGSQL.' + port)) >= 104 || /[\r\n,]/.test(socket))
    throw new Error('Use a shorter, simple BLUE_TEAM_ROOT path for the PostgreSQL socket.')
  const fresh = !existsSync(cluster)
  if (site && site.fresh !== fresh) throw Error('The Team Services installation changed during setup.')
  const receiver = join(root, 'receiver')
  if (live && (fresh === existsSync(receiver) || (!fresh && !existsSync(join(receiver, 'registry.db')))))
    throw new Error('Restore the complete Team Fleet directory or select a fresh BLUE_TEAM_FLEET_ROOT.')
  if (fresh) {
    if (databaseOnly || [policy, credentials, db].some(existsSync))
      throw new Error('Missing PostgreSQL cluster. Restore the matching Team snapshot.')
    run('initdb', [
      '-D',
      cluster,
      '-U',
      'bluesoc_bootstrap',
      '--auth-local=trust',
      '--auth-host=reject',
      '--encoding=UTF8',
      '--locale=C',
      '--no-instructions',
    ])
    provision()
    if (site) site.provision(run)
  }
  if (site) site.verify(run)
  if (stopping) return
  directory(cluster)
  if (!existsSync(join(cluster, 'PG_VERSION')) || (!databaseOnly && !existsSync(policy)))
    throw new Error('Incomplete Team setup. Check the cluster and private policy.')
  if (!fresh && !databaseOnly && !existsSync(db))
    throw new Error('Missing evidence database. Restore the matching Team snapshot.')
  const client = ['-h', socket, '-p', port, '-U', 'bluesoc_bootstrap', '-d', 'postgres']
  let inboxes
  pg = launch('postgres', [
    '-D',
    cluster,
    '-k',
    socket,
    '-h',
    '',
    '-p',
    port,
    '-N',
    '24',
    '-B',
    '2048',
    '-c',
    'log_min_messages=warning',
  ])
  try {
    let ready = false
    for (let attempt = 0; attempt < 120; attempt++) {
      if ((await Promise.race([pg.finished, pause(100, 'next')])) !== 'next' || stopping)
        throw new Error('PostgreSQL stopped during startup.')
      const probe = spawnSync('pg_isready', [...client, '-q', '-t', '1'], { env, timeout: 1500 })
      if (probe.status === 0) {
        ready = true
        break
      }
    }
    if (!ready) throw new Error('Private PostgreSQL startup timed out.')
    const sql = (statement) =>
      run('psql', [...client, '-XAtw', '-v', 'ON_ERROR_STOP=1', '-c', statement])
    const pid = sql("SELECT split_part(pg_read_file('postmaster.pid'), E'\\n', 1)")
    if (pid !== String(pg.child.pid)) throw new Error('Unexpected PostgreSQL instance.')
    if (fresh) {
      sql('CREATE ROLE bluesoc LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE')
      sql('CREATE DATABASE bluesoc OWNER bluesoc')
    }
    if (checkpoint) {
      const digest = run('bin/bluesoc', [
        'team-checkpoint',
        '-profile',
        'team',
        '-pg-socket',
        socket,
        '-pg-port',
        port,
        '-access',
        policy,
        '-fleet-dir',
        receiver,
      ])
      if (!/^[0-9a-f]{64}$/.test(digest))
        throw Error('An independent access checkpoint could not be obtained.')
      console.log(digest)
      return
    }
    if (databaseOnly) {
      console.log('Private PostgreSQL ready for offline Team maintenance. Press Ctrl-C to stop.')
      await pg.finished
      if (!stopping) throw new Error('PostgreSQL stopped.')
      return
    }
    const args = [
      'serve',
      '-profile',
      'team',
      '-pg-socket',
      socket,
      '-pg-port',
      port,
      '-db',
      db,
      '-access',
      policy,
      '-port',
      site ? String(site.ui) : process.env.TEAM_PORT || '8124',
      '-control',
      join(root, 'app.sock'),
    ]
    if (live) {
      args.push(
        '-team-fleet',
        '-fleet-workspace',
        space,
        '-fleet-dir',
        receiver,
        '-fleet-listen',
        site ? site.listen : process.env.TEAM_FLEET_LISTEN || '127.0.0.1:9443',
      )
      if (process.env.TEAM_FLEET_RULE) args.push('-fleet-rule', process.env.TEAM_FLEET_RULE)
      if (site) {
        args.push('-service-inputs', site.config)
        if (selector) {
          args.push(
            '-ollama',
            origin,
            '-model',
            'qwen2.5-coder:1.5b',
            '-model-workspace',
            'svc-ops',
            '-service-model-only',
          )
          console.log(
            'Local case selection enabled only for svc-ops. Ask from a case summary to use it.',
          )
        }
        if (site.approval) args.push('-team-approval', site.approval)
        inboxes = await openInboxes(site, env)
        if (stopping) return
        console.log(
          'Open svc-ops as admin for Shop and Orders. Use fleet-main for devices and svc-stage for the separate stage owner.',
        )
      } else
        console.log(
          'Workspace ' +
            space +
            ' · use admin to enroll, analyst and analyst2 in separate browser sessions to investigate.',
        )
    }
    if (process.env.TEAM_OLLAMA)
      args.push(
        '-ollama',
        process.env.TEAM_OLLAMA,
        '-model',
        'qwen2.5-coder:1.5b',
        '-model-workspace',
        space,
      )
    console.log('Private demo token files in ' + credentials)
    app = launch('bin/bluesoc', args)
    const result = await Promise.race([
      app.finished,
      pg.finished.then(() => 'lost'),
      ...(inboxes ? [inboxes.lost] : []),
    ])
    if (result === 'lost' || result === 'inbox') {
      app.child.kill('SIGTERM')
      await app.finished
      if (!stopping)
        throw new Error(
          result === 'inbox'
            ? 'Local inbox stopped. Check the private Team Services installation.'
            : 'PostgreSQL stopped unexpectedly.',
        )
    } else if (result !== 0 && !stopping) throw new Error('Team process failed.')
  } finally {
    if (inboxes) await inboxes.stop()
    pg.child.kill('SIGINT')
    await pg.finished
  }
}
main().catch((err) => {
  console.error(err.message)
  process.exitCode = 1
})
