// Disposable integration environment. Only this supervisor touches Docker.
// The browser and gateway cannot choose paths, a command or a target URL.
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
const execute = promisify(execFile)
import {
  existsSync,
  mkdtempSync,
  mkdirSync,
  realpathSync,
  writeFileSync,
  rmSync,
  lstatSync,
  readFileSync,
} from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { child, environment, port, shutdownServer, until } from './processes.mjs'
import { application } from './applications.mjs'
import { provision, postgres } from './postgres.mjs'

const scripts = fileURLToPath(new URL('.', import.meta.url))
const tools = resolve(scripts, '../../.work/protection-tools')

function binary(path) {
  const full = realpathSync(path)
  const file = lstatSync(full)
  if (!file.isFile() || !(file.mode & 0o100) || file.mode & 0o022)
    throw new Error('Expected an executable that is not writable by other users.')
  return full
}

export function binaries() {
  const bin = resolve(process.env.BLUE_PROTECTION_BIN || tools)
  return {
    panel: binary(join(bin, 'bluesoc')),
    gateway: binary(join(bin, 'blue-lab-gateway')),
    nginx: binary(join(process.env.BLUE_PROTECTION_CACHE || join(tools, 'nginx-cache'), 'nginx')),
    collector: binary(process.env.BLUE_PROTECTION_COLLECTOR || join(bin, 'bluesoc-endpoint')),
  }
}

export class Lab {
  constructor({ team = false, duration = 600, commands = binaries(), mixed = false } = {}) {
    if (!Number.isSafeInteger(duration) || duration < 1 || duration > 600)
      throw new Error('Invalid lease')
    if (typeof process.getuid !== 'function' || process.getuid() === 0)
      throw new Error('Use a regular local account on macOS or Linux')
    this.commands = commands
    this.multi = team
    this.mixed = mixed
    this.duration = duration
    this.children = new Map()
    this.apps = new Map()
    this.root = mkdtempSync(join(realpathSync('/tmp'), 'bluelab-'))
    this.gateway = join(this.root, 'gateway')
    this.sink = join(this.root, 'sink')
    this.linux = join(this.root, 'guest', 'linux.jsonl')
    this.db = join(this.root, 'panel', 'lab.db')
    this.config = join(this.root, 'inputs.json')
  }

  async start() {
    if (this.started || this.closing) throw new Error('Use a fresh lab')
    this.started = true
    mkdirSync(join(this.root, 'panel'), { mode: 0o700 })
    mkdirSync(join(this.root, 'guest'), { mode: 0o700 })
    if (this.multi) {
      this.team = provision(this.root)
      await postgres(this)
    }

    const reserved = new Set()
    for (const id of ['shop', 'second']) {
      const server = await application(id, join(this.root, id + '.jsonl'))
      this.apps.set(id, server)
      reserved.add(server.address().port)
    }
    this.ports = {
      shop: await port(reserved),
      second: await port(reserved),
      receiver: await port(reserved),
      panel: await port(reserved),
    }
    this.origin = 'http://127.0.0.1:' + this.ports.panel
    this.url = this.origin + '/#services?workspace=svc-lab'
    await this.startGateway()
    await this.startReceiver()
    if (this.mixed) {
      this.stream = {}
      for (const format of ['nginx', 'app', 'linux']) {
        const file = join(this.root, 'guest', 'stream-' + format + '.jsonl')
        writeFileSync(file, '', { mode: 0o600, flag: 'wx' })
        this.stream[format] = file
      }
    } else {
      await this.startGuest()
    }
    this.writeConfig()
    await this.startPanel()
    return this
  }

  writeConfig() {
    const workspace = 'svc-lab',
      environment = 'production'
    const inputs = ['shop', 'second'].flatMap((service) => [
      {
        workspace,
        service,
        environment,
        source: 'nginx',
        format: 'nginx',
        resource: 'proxy',
        path: join(this.gateway, service + '.jsonl'),
      },
      {
        workspace,
        service,
        environment,
        source: 'app',
        format: 'app',
        resource: 'app',
        path: join(this.root, service + '.jsonl'),
      },
    ])
    if (this.mixed) {
      for (const [format, path] of Object.entries(this.stream)) {
        inputs.push({
          workspace,
          service: 'shop',
          environment,
          source: 'stream-' + format,
          format,
          resource: 'input-' + format,
          path,
          ...(format === 'linux' ? { expected_processes: ['server'] } : {}),
        })
      }
    } else {
      inputs.push({
        workspace,
        service: 'shop',
        environment,
        source: 'linux',
        format: 'linux',
        resource: 'guest',
        path: this.linux,
      })
      for (const [service, server] of this.apps) {
        inputs.push({
          workspace,
          service,
          environment,
          source: 'readiness',
          format: 'availability',
          resource: 'app',
          local_check: { port: server.address().port },
        })
      }
    }
    const lab = {
      workspace,
      shop_port: this.ports.shop,
      second_port: this.ports.second,
      socket: join(this.gateway, 'control.sock'),
      duration_seconds: this.duration,
      proposers: ['analyst'],
      approvers: ['approver'],
    }
    const receivers = [
      { workspace, service: 'shop', id: 'duty', channel: 'webhook', port: this.ports.receiver },
    ]
    writeFileSync(
      this.config,
      JSON.stringify({ workspaces: [workspace, 'svc-other'], inputs, receivers, lab }),
      { mode: 0o600, flag: 'wx' },
    )
  }

  spawn(id, tool, args) {
    if (this.closing || this.children.has(id)) throw new Error('Cannot start ' + id)
    const proc = child(id, tool, args)
    this.children.set(id, proc)
    return proc
  }
  async startPanel() {
    const args = [
      'serve',
      '-db',
      this.db,
      '-port',
      String(this.ports.panel),
      '-service-inputs',
      this.config,
      '-protection-lab',
    ]
    if (this.team)
      args.push(
        '-profile',
        'team',
        '-pg-socket',
        this.team.socket,
        '-pg-user',
        'bluesoc',
        '-pg-database',
        'postgres',
        '-access',
        this.team.policy,
      )
    const proc = this.spawn('panel', this.commands.panel, args)
    await until(() => proc.running() && proc.state.output.includes(this.origin), 'Blue SOC panel', 20000)
  }
  async startReceiver() {
    const proc = this.spawn('receiver', process.execPath, [
      join(scripts, 'receiver.mjs'),
      '--port',
      String(this.ports.receiver),
      '--dir',
      this.sink,
    ])
    await until(
      () => proc.running() && proc.state.output.includes('receiver ready'),
      'local webhook receiver',
    )
  }
  receipts() {
    const file = join(this.sink, 'receipts.jsonl')
    if (!existsSync(file)) return []
    return readFileSync(file, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => JSON.parse(line))
  }
  async startGuest() {
    const proc = this.spawn('guest', process.execPath, [
      join(scripts, '../service-input/linux-guest.mjs'),
      '--output',
      this.linux,
      '--collector',
      this.commands.collector,
    ])
    await until(
      () => proc.running() && proc.state.output.includes('Linux guest ready.'),
      'isolated Linux guest',
      45000,
    )
  }
  async startGateway() {
    const args = ['serve', '-lab', '-dir', this.gateway, '-nginx', this.commands.nginx]
    for (const [id, server] of this.apps) {
      args.push(
        '-' + id + '-port',
        String(this.ports[id]),
        '-' + id + '-upstream',
        String(server.address().port),
      )
    }
    const proc = this.spawn('gateway', this.commands.gateway, args)
    await until(
      async () =>
        proc.running() &&
        existsSync(join(this.gateway, 'control.sock')) &&
        (await this.inspectGateway())?.verified,
      'independent gateway controls',
      15000,
    )
  }
  async inspectGateway() {
    // Control probes call the two HTTP listeners on this event loop.
    // Never block them while waiting for the executor to answer.
    try {
      const { stdout } = await execute(this.commands.gateway, ['status', '-dir', this.gateway], {
        env: environment(),
        maxBuffer: 16384,
        timeout: 5000,
      })
      return JSON.parse(stdout)
    } catch {
      return null
    }
  }

  async stop(id) {
    const proc = this.children.get(id)
    if (!proc) return
    await proc.stop(id === 'postgres' ? 'SIGINT' : 'SIGTERM', id === 'guest' ? 20000 : 10000)
    this.children.delete(id)
    if (proc.state.code !== 0 && proc.state.signal !== 'SIGTERM')
      throw new Error(id + ' failed to stop cleanly')
  }

  async close() {
    this.closing ??= this.cleanup()
    return this.closing
  }

  async cleanup() {
    const errors = []
    for (const id of [...this.children.keys()].reverse()) {
      try {
        await this.stop(id)
      } catch (e) {
        errors.push(e)
      }
    }
    for (const server of this.apps.values()) {
      try {
        await shutdownServer(server)
      } catch (e) {
        errors.push(e)
      }
    }
    if (errors.length)
      throw new AggregateError(errors, 'Inspect shutdown of ' + errors.map((e) => e.message).join(', '))
    rmSync(this.root, { recursive: true, force: true, maxRetries: 2 })
  }
}
