// Exercise a freshly built Lite app with a disposable private home and
// loopback TLS receiver. This check never invokes a monitor or a provider.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

assert.equal(process.argv.length, 3, 'Pass the newly built Lite binary')
const exe = resolve(process.argv[2])
const root = await mkdtemp(join(tmpdir(), 'blue-lite-check-'))
const home = join(root, 'Synthetic workspace #1')
const env = {
  PATH: process.env.PATH,
  HOME: root,
  LOCALAPPDATA: root,
  USERPROFILE: root,
  TMP: root,
  TEMP: root,
}
if (process.platform === 'win32') env.SystemRoot = process.env.SystemRoot
const label = 'setup-test'
let nextGrant
try {
  for (const step of ['create', 'reopen']) {
    const args = ['start', '-home', home, '-fleet-indexed', '-fleet-listen', '127.0.0.1:0']
    const p = spawn(exe, args, { env, cwd: root, stdio: ['ignore', 'pipe', 'pipe'] })
    const done = once(p, 'close')
    let log = '',
      err = ''
    p.stdout.on('data', (buf) => (log += buf.toString()))
    p.stderr.on('data', (buf) => (err += buf.toString()))
    try {
      const deadline = Date.now() + 15000
      while (!log.includes('/#start') && p.exitCode === null && Date.now() < deadline) await delay(40)
      const base = log.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
      assert(base && log.includes('Fleet receiver'), 'Startup failed: ' + err.slice(-250))
      const get = async (route, body, code = 200) => {
        const r = await fetch(base + route, {
          method: body ? 'POST' : 'GET',
          body: body && JSON.stringify(body),
          redirect: 'error',
          signal: AbortSignal.timeout(4000),
          headers: { 'X-Workspace': 'fleet-main', Origin: base, 'Content-Type': 'application/json' },
        })
        assert.equal(r.status, code, route)
        if (code === 200) return r.json()
      }
      assert.deepEqual(await get('/health'), { profile: 'lite', status: 'ready' })
      const fleet = await get('/api/v1/fleet?limit=1')
      assert.deepEqual(fleet.devices, [])
      assert.match(fleet.origin, /^https:\/\/127\.0\.0\.1:\d+$/)
      if (step === 'create') {
        const grant = await get('/api/v1/fleet/grants', {
          alias: label,
          os: 'windows',
          arch: 'amd64',
          profile: 'minimal',
        })
        assert(grant.token && grant.ca_pem && grant.origin === fleet.origin)
        nextGrant = grant.ca_pem
      } else {
        const grant = await get('/api/v1/fleet/grants', {
          alias: 'setup-reopen',
          os: 'linux',
          arch: 'amd64',
          profile: 'minimal',
        })
        assert(grant.ca_pem === nextGrant, 'Receiver identity changed after restart')
      }
    } finally {
      if (p.exitCode === null) p.kill('SIGTERM')
      await done
    }
  }
  console.log('PASS Lite launch, indexed Fleet, grants and restart. Zero devices enrolled.')
} finally {
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
