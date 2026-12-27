// Disposable private Team provider for the protection exercise. Never
// borrows the user's server, policy, role, credentials or socket directory.
import { mkdirSync, writeFileSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { join } from 'node:path'
import { createHash, randomBytes } from 'node:crypto'
import { child, environment, until } from './processes.mjs'

export function provision(root) {
  const credentials = join(root, 'credentials')
  mkdirSync(credentials, { mode: 0o700 })
  const policy = join(root, 'policy.json')
  const subjects = [
    ['admin', 'admin'],
    ['analyst', 'analyst'],
    ['approver', 'approver'],
    ['viewer', 'viewer'],
    ['other', 'admin'],
  ]
  const tokens = new Map()
  const accounts = subjects.map(([id, role]) => {
    const token = randomBytes(32).toString('hex')
    writeFileSync(join(credentials, id + '.token'), token + '\n', { flag: 'wx', mode: 0o600 })
    tokens.set(id, token)
    return {
      id,
      role,
      workspaces: [id === 'other' ? 'svc-other' : 'svc-lab'],
      token_sha256: createHash('sha256').update(token).digest('hex'),
    }
  })
  writeFileSync(policy, JSON.stringify(accounts), { flag: 'wx', mode: 0o600 })
  const directory = join(root, 'pg')
  const socket = join(root, 'sock')
  mkdirSync(socket, { mode: 0o700 })
  const init = spawnSync(
    'initdb',
    [
      '-D',
      directory,
      '-U',
      'bluesoc',
      '--no-locale',
      '--encoding=UTF8',
      '--auth-local=trust',
      '--auth-host=reject',
    ],
    { env: environment(), stdio: 'pipe', timeout: 45000 },
  )
  if (init.status !== 0)
    throw new Error('Cannot initialize the isolated PostgreSQL database. Check initdb on PATH.')
  return { tokens, credentials, policy, directory, socket }
}

export async function postgres(lab) {
  const { directory, socket } = lab.team
  const server = child('Private PostgreSQL', 'postgres', [
    '-D',
    directory,
    '-k',
    socket,
    '-p',
    '15437',
    '-c',
    'listen_addresses=',
    '-c',
    'shared_buffers=24MB',
    '-c',
    'max_connections=14',
    '-c',
    'unix_socket_permissions=0700',
  ])
  lab.children.set('postgres', server)
  await until(
    () => {
      server.running()
      return (
        spawnSync(
          'pg_isready',
          ['-q', '-t', '1', '-h', socket, '-p', '15437', '-U', 'bluesoc', '-d', 'postgres'],
          { env: environment(), stdio: 'pipe', timeout: 1800 },
        ).status === 0
      )
    },
    'private PostgreSQL',
    20000,
  )
}
