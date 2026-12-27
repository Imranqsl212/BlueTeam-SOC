// Small isolated Team deployment. Use the same team-fleet process, indexed
// device registry, Services readers and per-service inboxes as the CLI.
import { once } from 'node:events'
import { spawn } from 'node:child_process'
import { createServer, isIPv4 } from 'node:net'
import {
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmdirSync,
  writeFileSync,
} from 'node:fs'
import { join, resolve } from 'node:path'
import { isDeepStrictEqual } from 'node:util'

export const serviceAccounts = [
  ['admin', 'admin', ['fleet-main', 'svc-ops']],
  ['backup-admin', 'admin', ['fleet-main', 'svc-ops']],
  ['analyst', 'analyst', ['svc-ops']],
  ['approver', 'approver', ['svc-ops']],
  ['viewer', 'viewer', ['svc-ops']],
  ['stage-owner', 'admin', ['svc-stage']],
  ['stage-backup', 'admin', ['svc-stage']],
]
const services = ['shop', 'orders']
const format = 'blue-team-services/1'
const layout = 'services-layout.json'
const config = 'service-inputs.json'
const writeOptions = { mode: 0o600, flag: 'wx' }

function check(
  condition,
  message = 'Incomplete Team Services pair. Keep it stopped and verify a complete copy.',
) {
  if (!condition) throw Error(message)
}
export function privateEntry(path, folder = false) {
  const stat = lstatSync(path)
  check(
    stat.uid === process.getuid() &&
      !(stat.mode & 0o077) &&
      (folder ? stat.isDirectory() : stat.isFile() && stat.nlink === 1),
    'Expected a private owner-only ' +
      (folder ? 'directory' : 'regular file') +
      ' in the Team Services installation.',
  )
  return stat
}
export function readJSON(path) {
  check(privateEntry(path).size <= 1 << 20)
  try {
    return JSON.parse(readFileSync(path, 'utf8'))
  } catch {
    throw Error('Unreadable Team Services configuration.')
  }
}
export function createJSON(path, value) {
  writeFileSync(path, JSON.stringify(value, null, 2) + '\n', writeOptions)
}

function number(text, ephemeral = false) {
  const n = Number(text)
  check(
    String(n) === text && Number.isInteger(n) && ((ephemeral && n === 0) || (n >= 1024 && n <= 65535)),
    'Use a numeric port between 1024 and 65535.',
  )
  return n
}

function binding(endpoint, boxes) {
  const [host, port, ...extra] = endpoint.split(':')
  check(
    extra.length === 0 &&
      isIPv4(host) &&
      (host === '127.0.0.1' || /^(?:10\.|192\.168\.|172\.(?:1[6-9]|2[0-9]|3[01])\.)/.test(host)),
    'The Team Services receiver needs loopback or a dedicated private IPv4 interface.',
  )
  const fleet = number(port)
  const ports = boxes.split(',').map((v) => number(v))
  check(
    ports.length === 2 && new Set([fleet, ...ports]).size === 3,
    'Use separate ports for the two local inboxes and the Fleet receiver.',
  )
  return { host, fleet, ports }
}

export function readLayout(root, expected = root) {
  const settings = readJSON(join(root, layout))
  check(
    settings.format === format && settings.root === expected,
    'Use the original Team Services root. Move a stopped set through the cold restore procedure.',
  )
  return binding(settings.listen, settings.inboxes)
}

function targets(ports) {
  return services.map((service, i) => ({
    workspace: 'svc-ops',
    service,
    id: 'duty',
    port: ports[i],
    channel: 'webhook',
  }))
}

export function defaultConfig(root, ports) {
  const inputs = [
    ['shop', 'edge', 'nginx', 'front'],
    ['shop', 'api', 'app', 'store-api'],
    ['orders', 'api', 'app', 'order-api'],
  ].map(([service, source, format, resource]) => ({
    workspace: 'svc-ops',
    service,
    source,
    environment: 'production',
    format,
    resource,
    path: join(root, 'exports', service + '-' + source + '.jsonl'),
  }))
  return { workspaces: ['svc-ops', 'svc-stage'], inputs, receivers: targets(ports) }
}

export function verifyConfig(root, ports, original = root) {
  const actual = readJSON(join(root, config))
  const defaults = defaultConfig(original, ports)
  check(
    isDeepStrictEqual(actual.workspaces, defaults.workspaces) &&
      isDeepStrictEqual(actual.receivers, defaults.receivers) &&
      Array.isArray(actual.inputs) &&
      !actual.lab &&
      isDeepStrictEqual(actual.inputs.slice(0, defaults.inputs.length), defaults.inputs) &&
      actual.inputs
        .slice(defaults.inputs.length)
        .every(
          (b) =>
            b?.format === 'linux' &&
            b.fleet &&
            !b.path &&
            !b.local_check &&
            b.fleet.workspace === 'fleet-main' &&
            b.workspace === 'svc-ops' &&
            services.includes(b.service),
        ),
    'Keep the original local readers and inboxes. Add only reviewed Fleet sources or use an explicit serve deployment.',
  )
  return actual
}

export function exclusive(root) {
  const path = join(root, '.team-services-busy')
  try {
    mkdirSync(path, { mode: 0o700 })
  } catch {
    throw Error(
      'Team Services is busy. After an interruption, verify every writer has stopped before removing the empty lock directory.',
    )
  }
  return () => rmdirSync(path)
}

async function checkPort(host, port) {
  if (!port) return
  const listener = createServer()
  try {
    listener.listen(port, host)
    await once(listener, 'listening')
  } catch {
    throw Error(
      'Port ' +
        port +
        ' is unavailable. Check the selected interface and stop conflicting services before setup.',
    )
  } finally {
    if (listener.listening) await new Promise((done) => listener.close(done))
  }
}

export async function planServices(root, checkpoint, env) {
  privateEntry(root, true)
  check(root === realpathSync(root))
  const fresh = readdirSync(root).every((name) => name === '.team-services-busy')
  const stored = fresh ? null : readLayout(root)
  check(!fresh || !checkpoint, 'An initialized, stopped Team Services pair is required.')
  const listen = env.BLUE_TEAM_SERVICES_FLEET ?? '127.0.0.1:9544'
  const inboxes = env.BLUE_TEAM_SERVICES_INBOXES ?? '18545,18546'
  const { host, fleet, ports } = binding(listen, inboxes)
  if (!fresh) {
    check(
      isDeepStrictEqual(stored, { host, fleet, ports }),
      'Use the same Fleet interface and both original inbox ports on every start.',
    )
    for (const entry of [
      'pgdata',
      'credentials',
      'receiver',
      'exports',
      'socket',
      'inbox-shop',
      'inbox-orders',
    ]) {
      privateEntry(join(root, entry), true)
    }
    for (const entry of [
      'access.json',
      'pgdata/PG_VERSION',
      'evidence.db',
      'receiver/registry.db',
      'receiver/registry.json',
      'receiver/authority.pem',
      'inbox-shop/inbox.json',
      'inbox-orders/inbox.json',
    ]) {
      check(privateEntry(join(root, entry)).size > 0)
    }
    check(!existsSync(join(root, 'pgdata', 'postmaster.pid')) && !existsSync(join(root, 'app.sock')))
    const settings = verifyConfig(root, ports)
    for (const b of settings.inputs) if (b.path) privateEntry(b.path)
  }
  const pending = existsSync(join(root, 'evidence.db.review-required'))
  const reviewFile = env.BLUE_TEAM_SERVICES_APPROVAL
  check(
    !pending || (!checkpoint && reviewFile),
    'Restored pair is locked. Verify the latest policy, assignments and device revocations, then provide the independent approval file.',
  )
  let approval
  if (reviewFile) {
    check(
      pending &&
        !checkpoint &&
        resolve(reviewFile) === reviewFile &&
        !realpathSync(reviewFile).startsWith(root + '/') &&
        privateEntry(reviewFile).size <= 65,
      'Use an independent owner-only approval file only on the first start of a restored pair.',
    )
    approval = readFileSync(reviewFile, 'utf8').trim()
    check(/^[0-9a-f]{64}$/.test(approval))
  }
  const ui = number(env.TEAM_PORT ?? '8126', true)
  check(![fleet, ...ports].includes(ui), 'Give the console a separate loopback port.')
  if (!checkpoint) {
    await checkPort(host, fleet)
    for (const port of [...ports, ui]) await checkPort('127.0.0.1', port)
  }
  return {
    fresh,
    listen,
    ui,
    approval,
    config: join(root, config),
    boxes: targets(ports).map((target) => ({ target, dir: join(root, 'inbox-' + target.service) })),
    provision(run) {
      mkdirSync(join(root, 'exports'), { mode: 0o700 })
      const settings = defaultConfig(root, ports)
      for (const b of settings.inputs) writeFileSync(b.path, '', writeOptions)
      createJSON(join(root, config), settings)
      for (const { target: t, dir } of this.boxes) {
        run('bin/blue-inbox', [
          'init',
          '-dir',
          dir,
          '-workspace',
          t.workspace,
          '-service',
          t.service,
          '-receiver',
          t.id,
          '-port',
          String(t.port),
        ])
      }
      createJSON(join(root, layout), { format, root, listen, inboxes })
    },
    verify(run) {
      for (const { target, dir } of this.boxes) {
        const { target: actual } = JSON.parse(run('bin/blue-inbox', ['status', '-dir', dir]))
        check(isDeepStrictEqual(actual, target), 'The local inbox belongs to another recipient.')
      }
    },
  }
}

// Wait for successful bind in both dedicated recipients before the panel
// can dequeue anything. A lost recipient takes down this small supervisor,
// leaving outstanding work in the same SQLite queue for the next launch.
export async function openInboxes(site, env) {
  const running = []
  async function stop() {
    for (const { proc } of running)
      if (proc.exitCode === null && proc.signalCode === null) proc.kill('SIGTERM')
    await Promise.all(running.map((s) => s.done))
  }
  try {
    for (const { dir } of site.boxes) {
      const proc = spawn('bin/blue-inbox', ['serve', '-dir', dir], {
        env,
        stdio: ['ignore', 'pipe', 'inherit'],
      })
      const done = new Promise((resolve) => {
        proc.once('error', () => resolve(false))
        proc.once('close', () => resolve(false))
      })
      running.push({ proc, done })
      let timer
      try {
        const ready = new Promise((resolve) => {
          let output = ''
          proc.stdout.setEncoding('utf8')
          proc.stdout.on('data', (text) => {
            output = (output + text).slice(-512)
            if (output.includes('Blue Inbox ready on local loopback\n')) resolve(true)
          })
          timer = setTimeout(() => resolve(false), 6000)
        })
        check(
          await Promise.race([ready, done]),
          'A local Team Services inbox did not start. Check its private files and port.',
        )
      } finally {
        clearTimeout(timer)
      }
    }
    return { stop, lost: Promise.race(running.map((s) => s.done)).then(() => 'inbox') }
  } catch (error) {
    await stop()
    throw error
  }
}
