// Single-user machine, private development cluster. Never connect to a
// system service or silently replace a lost database, policy or credential.
import { createHash, randomBytes } from 'node:crypto'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import { existsSync, lstatSync, mkdirSync, realpathSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { setTimeout as pause } from 'node:timers/promises'

process.umask(0o077)
const env = { PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: '/dev/null', PGCONNECT_TIMEOUT: '2' }
const live = process.argv[2] === '--fleet'
const root = resolve(
  live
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
  const accounts = identities.map((id) => {
    const role = id === 'analyst2' ? 'analyst' : id
    const token = randomBytes(32).toString('hex')
    writeFileSync(join(credentials, id + '.token'), token + '\n', file)
    return {
      id,
      role,
      workspaces: [space],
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
  if (live && process.env.TEAM_OLLAMA)
    throw new Error(
      'Use the explicit serve command to configure inference. The Team Fleet launcher is local and model-free.',
    )
  directory(root)
  const socket = directory(join(root, 'socket'))
  if (Buffer.byteLength(join(socket, '.s.PGSQL.' + port)) >= 104 || /[\r\n,]/.test(socket))
    throw new Error('Use a shorter, simple BLUE_TEAM_ROOT path for the PostgreSQL socket.')
  const fresh = !existsSync(cluster)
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
  }
  directory(cluster)
  if (!existsSync(join(cluster, 'PG_VERSION')) || (!databaseOnly && !existsSync(policy)))
    throw new Error('Incomplete Team setup. Check the cluster and private policy.')
  if (!fresh && !databaseOnly && !existsSync(db))
    throw new Error('Missing evidence database. Restore the matching Team snapshot.')
  const client = ['-h', socket, '-p', port, '-U', 'bluesoc_bootstrap', '-d', 'postgres']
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
      process.env.TEAM_PORT || '8124',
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
        process.env.TEAM_FLEET_LISTEN || '127.0.0.1:9443',
      )
      if (process.env.TEAM_FLEET_RULE) args.push('-fleet-rule', process.env.TEAM_FLEET_RULE)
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
    const result = await Promise.race([app.finished, pg.finished.then(() => 'lost')])
    if (result === 'lost') {
      app.child.kill('SIGTERM')
      await app.finished
      if (!stopping) throw new Error('PostgreSQL stopped unexpectedly.')
    } else if (result !== 0 && !stopping) throw new Error('Team process failed.')
  } finally {
    pg.child.kill('SIGINT')
    await pg.finished
  }
}
main().catch((err) => {
  console.error(err.message)
  process.exitCode = 1
})
