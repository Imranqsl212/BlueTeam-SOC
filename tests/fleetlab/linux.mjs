// Shared, disposable Linux lab. The relay forwards opaque TLS over Docker
// stdio. Each collector can see only its own networkless PID namespace.
import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { once } from 'node:events'
import { readFile } from 'node:fs/promises'
import net from 'node:net'
import { setTimeout as delay } from 'node:timers/promises'
import { approved, options, sha256, snapshot } from '../fleetdirect/inputs.mjs'

// In archive mode all product files are pinned by the caller. Only the
// transport relay and harmless detection rule come from the test checkout.
export function pinnedProducts(args) {
  if (args.length) {
    assert.equal(args[0], '--darwin')
    assert.equal(args[2], '--darwin-sha256')
    const darwin = snapshot(args[1])
    assert.equal(sha256(darwin), args[3])
    assert.equal(darwin.readUInt32LE(0), 0xfeedfacf)
    assert.equal(darwin.readUInt32LE(4), 0x0100000c)
    const req = options(args.slice(4))
    assert.equal(req.mode, 'from')
    return { darwin, ...approved(req) }
  }
}

// Only the verified setup executable enters the networkless container.
// Check both installed payloads before starting either one.
export function pinnedInstaller(args) {
  const [flag, arch, path, digest, transport, companion] = args
  assert.equal(flag, '--linux-setup')
  assert.equal(args.length, 6)
  assert(['arm64', 'amd64'].includes(arch))
  assert([digest, transport, companion].every((v) => /^[a-f0-9]{64}$/.test(v)))
  const setup = snapshot(path)
  assert.equal(sha256(setup), digest)
  assert(setup.length >= 64)
  assert([2, 3].includes(setup.readUInt16LE(16)))
  assert.equal(setup.readUInt32LE(20), 1)
  assert.equal(setup.readUInt32BE(0), 0x7f454c46)
  assert.equal(setup[4], 2)
  assert.equal(setup[5], 1)
  assert.equal(setup.readUInt16LE(18), arch === 'amd64' ? 62 : 183)
  return { setup, arch, transport, companion }
}

const context = process.env.BLUE_DOCKER_CONTEXT || 'desktop-linux'
const docker = (...args) => spawn('docker', ['--context', context, ...args], { stdio: 'pipe' })
async function run(args, input, success = true) {
  const c = docker(...args)
  let out = '',
    err = ''
  c.stdout.on('data', (b) => (out += b))
  c.stderr.on('data', (b) => (err += b))
  c.stdin.on('error', () => {})
  c.stdin.end(input)
  const [code] = await once(c, 'close')
  if ((code === 0) !== success) throw Error('Unexpected Docker exit ' + code + ' ' + err.slice(-600))
  return out.trim()
}
export async function until(test, why, ms = 20000) {
  const stop = Date.now() + ms
  do {
    const result = await test()
    if (result) return result
    await delay(100)
  } while (Date.now() < stop)
  throw Error('Timeout waiting for ' + why)
}
export const agent = '/tmp/target/debug/bluesoc-agent'
export function isolatedDevices(supplied) {
  const owned = [],
    clients = []
  const idDir = '/tmp/device'
  async function linux(port) {
    const id = await run([
      'run',
      '--pull',
      'never',
      '-d',
      '--rm',
      '--network',
      'none',
      '--read-only',
      '--cap-drop',
      'ALL',
      '--security-opt',
      'no-new-privileges',
      '--cpus',
      '2',
      '--memory',
      '1g',
      '--tmpfs',
      '/tmp:rw,exec,size=512m,mode=1777',
      '--pids-limit',
      '128',
      '--user',
      '1000:1000',
      '-e',
      'HOME=/tmp',
      '-e',
      'CARGO_HOME=/tmp/cargo',
      'rust:1.88-slim-bookworm',
      'sh',
      '-c',
      'mkfifo /tmp/trigger; while read word </tmp/trigger; do if [ "$word" = mark ]; then /bin/sleep 4; fi; done',
    ])
    assert.match(id, /^[0-9a-f]{64}$/)
    owned.push(id)
    const exec = (args, input, success) => run(['exec', '-i', id, ...args], input, success)
    if (supplied?.setup) {
      await exec(['mkdir', '-m', '700', '/tmp/target'])
      await exec(['sh', '-c', 'cat > /tmp/setup && chmod 700 /tmp/setup'], supplied.setup)
      for (const action of ['install', 'verify'])
        await exec(['/tmp/setup', action, '-dir', '/tmp/target/debug'])
      for (const [name, hash] of [
        ['bluesoc-agent', supplied.transport],
        ['bluesoc-endpoint', supplied.companion],
      ]) {
        const file = '/tmp/target/debug/' + name
        assert.equal(await exec(['sha256sum', file]), hash + '  ' + file)
      }
    } else if (supplied) {
      await exec(['mkdir', '-p', '/tmp/target/debug'])
    } else {
      const sources = execFileSync(
        'tar',
        ['-cf', '-', '-C', 'endpoint', 'src', 'Cargo.toml', 'Cargo.lock'],
        { env: { ...process.env, COPYFILE_DISABLE: '1', LC_ALL: 'C' }, maxBuffer: 4 << 20 },
      )
      await exec(['tar', '-xf', '-', '-C', '/tmp'], sources)
      await exec(['sh', '-c', 'cd /tmp && cargo build --offline --locked'])
    }
    const files = [['lab-loopback', '/tmp/bridge']]
    if (!supplied?.setup) files.push(['bluesoc-agent', agent])
    if (supplied && !supplied.setup)
      files.push(['bluesoc-endpoint', '/tmp/target/debug/bluesoc-endpoint'])
    for (const [file, target] of files) {
      await exec(
        ['sh', '-c', 'cat > ' + target + ' && chmod 700 ' + target],
        supplied?.[file] || (await readFile('.work/fleet-lab/' + file)),
      )
    }
    const pipe = docker('exec', '-i', id, '/tmp/bridge', String(port))
    let ready = false,
      buf = Buffer.alloc(0),
      socket,
      online = true
    const frame = (b = Buffer.alloc(0)) => {
      if (pipe.stdin.destroyed) return
      const header = Buffer.alloc(4)
      header.writeUInt32BE(b.length)
      pipe.stdin.write(Buffer.concat([header, b]))
    }
    pipe.stdin.on('error', () => {})
    pipe.stderr.on('data', (b) => console.error('Bridge', String(b).slice(-140)))
    pipe.stdout.on('data', (chunk) => {
      buf = Buffer.concat([buf, chunk])
      while (buf.length >= 4 && buf.length >= 4 + buf.readUInt32BE()) {
        const n = buf.readUInt32BE(),
          data = buf.subarray(4, 4 + n)
        buf = buf.subarray(4 + n)
        if (!ready) {
          assert.equal(n, 0)
          ready = true
          continue
        }
        if (!n) {
          socket?.end()
          socket = null
          continue
        }
        if (!socket) {
          const current = (socket = new net.Socket())
          current.on('data', frame)
          current.on('error', () => current.destroy())
          current.on('close', () => frame())
          if (online) current.connect(port, '127.0.0.1')
          else current.destroy()
        }
        if (!socket.destroyed) socket.write(data)
      }
    })
    await until(() => ready, 'container loopback')
    let runner,
      done,
      logs = ''
    const command = (action, ...args) => [agent, action, '-state', idDir, ...args]
    const device = {
      exec,
      enroll: async (grant) => {
        assert.match(await exec([agent, 'check', '-grant', '-'], grant), /Receiver TLS verified/)
        await exec(command('enroll', '-grant', '-'), grant)
        await exec(command('verify'))
        if (supplied?.setup) {
          const flags = JSON.parse(grant).profile === 'minimal' ? [] : ['-process-scope', 'pid:1']
          assert.match(
            await exec(command('run', '-dry-run', ...flags)),
            /No process inventory|No command lines/,
          )
        }
      },
      run: (minimal = false) => {
        runner = docker(
          'exec',
          id,
          'sh',
          '-c',
          'echo $$ >/tmp/agent.pid; exec ' +
            command('run', '-interval', '500ms').join(' ') +
            (minimal ? '' : ' -process-scope pid:1'),
        )
        runner.stdout.on('data', (b) => (logs += b))
        runner.stderr.on('data', (b) => (logs += b))
        done = once(runner, 'close')
      },
      command,
      logs: () => logs,
      stop: async () => {
        if (runner.exitCode === null) await exec(['sh', '-c', 'kill -TERM "$(cat /tmp/agent.pid)"'])
        await done
      },
      queue: async () => JSON.parse(await exec(command('queue'))),
      pauseAgent: async () => {
        assert.match(await exec(command('pause')), /Agent paused/)
        await until(() => runner.exitCode !== null, 'local pause')
        assert.equal((await done)[0], 0)
      },
      remove: async () => {
        assert(supplied?.setup, 'removal needs the verified installer')
        assert.match(
          await exec(['/tmp/setup', 'remove', '-dir', '/tmp/target/debug']),
          /Removed the matching binaries/,
        )
        await exec([
          'sh',
          '-c',
          'test ! -e /tmp/target/debug && test -s /tmp/device/identity.json && test -s /tmp/device/collector/ack',
        ])
      },
      // Only interrupt the relay. Keep the process sampling into its queue.
      pause: () => {
        online = false
        socket?.destroy()
      },
      resume: () => {
        online = true
      },
      trigger: () => exec(['sh', '-c', 'echo mark >/tmp/trigger']),
    }
    clients.push(device)
    return device
  }

  return {
    linux,
    clients,
    close: () => Promise.all(owned.map((id) => run(['kill', id]).catch(() => {}))),
  }
}
