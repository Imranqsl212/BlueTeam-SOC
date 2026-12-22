// Opt-in, on a fresh Windows runner only. Use the released Lite, with an
// endpoint setup built from the matching release source. No host sampling.
import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

assert(process.env.GITHUB_ACTIONS === 'true' && process.platform === 'win32' && process.arch === 'x64')
const app = resolve('.work/kit/app')
const lite = join(app, 'bluesoc.exe')
const setup = resolve('.work/src/installer/bluesoc-setup.exe')
assert.equal(
  (await readFile(join(app, 'SOURCE_REVISION'), 'ascii')).trim(),
  '080669dc3fc9591f64a8bee89be3b62099e86e7b',
)
assert(existsSync(setup))
const root = await mkdtemp(join(tmpdir(), 'Blue SOC private '))
const agent = join(root, 'tools/bluesoc-agent.exe')
const env = {
  SystemRoot: process.env.SystemRoot,
  PATH: join(process.env.SystemRoot, 'System32'),
  USERPROFILE: root,
  LOCALAPPDATA: root,
  HOME: root,
  TEMP: root,
  TMP: root,
}
const opts = { env, cwd: root, windowsHide: true }
let stage = 'setup'
function command(exe, args, input, rejected = false) {
  const result = spawnSync(exe, args, { ...opts, input, timeout: 20000, encoding: 'utf8' })
  assert(!result.error && Number.isInteger(result.status))
  assert(rejected ? result.status !== 0 : result.status === 0)
  return result.stdout
}

function queue(through, pending) {
  const state = JSON.parse(command(agent, ['queue', '-state', 'device']))
  assert(
    state.acknowledged_through === through && state.pending_records === pending && !state.approximate,
  )
}

async function withReceiver(listen, test) {
  const p = spawn(
    lite,
    ['start', '-home', 'data', '-port', '0', '-fleet-listen', listen, '-control', 'ctl.sock'],
    { ...opts, stdio: ['ignore', 'pipe', 'ignore'] },
  )
  let log = ''
  p.stdout.on('data', (b) => {
    if (log.length < 8192) log += b.toString()
  })
  const done = once(p, 'close')
  try {
    const end = Date.now() + 15000
    while (!log.includes('/#start') && p.exitCode === null && Date.now() < end) await delay(40)
    const origin = log.match(/http:\/\/127\.0\.0\.1:\d+(?=\/#start)/)?.[0]
    assert(origin && log.includes('Fleet receiver'))
    const api = async (route, body) => {
      const r = await fetch(origin + '/api/v1/' + route, {
        method: body ? 'POST' : 'GET',
        body: body && JSON.stringify(body),
        headers: { 'X-Workspace': 'fleet-main', Origin: origin, 'Content-Type': 'application/json' },
        signal: AbortSignal.timeout(5000),
        redirect: 'error',
      })
      assert(r.status === 200)
      return r.json()
    }
    await test(api)
    stage = 'graceful shutdown'
    command(lite, ['stop', '-control', 'ctl.sock'])
    const [code] = await done
    assert(code === 0)
  } finally {
    if (p.exitCode === null && p.signalCode === null) p.kill()
    await done
  }
}

// Keep all one-time grant data on stdin. Do not print child output, payloads,
// paths or identifiers, even on a failed assertion.
try {
  command(setup, ['install', '-dir', 'tools'])
  command(setup, ['verify', '-dir', 'tools'])
  let id, address, original
  const evidence = async (api) => {
    const rows = (await api('ingestion/health?recent=10')).recent
    assert(rows.length === 2)
    const details = []
    for (const row of rows) {
      assert(row.id.startsWith(id + ':'))
      const d = await api('events/detail?id=' + encodeURIComponent(row.id))
      assert(d.event.source === 'authenticated-endpoint')
      details.push([row.id, d.event.kind, d.raw])
    }
    assert.deepEqual(details.map((x) => x[1]).sort(), ['connection_test', 'endpoint_registration'])
    return details
  }
  stage = 'Lite startup'
  await withReceiver('127.0.0.1:0', async (api) => {
    stage = 'grant'
    const initial = await api('fleet')
    assert(initial.devices.length === 0 && /^https:\/\/127\.0\.0\.1:\d+$/.test(initial.origin))
    address = new URL(initial.origin).host
    const grant = await api('fleet/grants', {
      alias: 'test-windows',
      os: 'windows',
      arch: 'amd64',
      profile: 'minimal',
    })
    id = grant.expected_device_id
    assert(grant.token && grant.origin === initial.origin && /^[a-f0-9]{32}$/.test(id))
    stage = 'TLS check'
    command(agent, ['check', '-grant', '-'], JSON.stringify(grant))
    assert((await api('fleet')).devices.length === 0)
    stage = 'enrollment'
    command(agent, ['enroll', '-state', 'device', '-grant', '-'], JSON.stringify(grant))
    queue(1, 0)
    stage = 'verify'
    command(agent, ['verify', '-state', 'device'])
    queue(2, 0)
    stage = 'confirmed evidence'
    const devices = (await api('fleet')).devices
    assert(devices.length === 1 && devices[0].id === id && !devices[0].revoked)
    assert(devices[0].events === 2 && devices[0].verified_at && !devices[0].last_process_start)
    assert(!devices[0].readings?.length)
    original = await evidence(api)
  })
  stage = 'restart on the original port'
  await withReceiver(address, async (api) => {
    stage = 'reopen evidence'
    assert.deepEqual(await evidence(api), original)
    const before = (await api('fleet')).devices[0]
    assert(before.id === id && before.events === 2 && !before.revoked)
    stage = 'revoke'
    await api('fleet/revoke', { id })
    stage = 'delivery after revocation'
    command(agent, ['verify', '-state', 'device'], undefined, true)
    queue(2, 1)
    const after = (await api('fleet')).devices[0]
    assert(after.id === id && after.revoked && after.events === 2)
    assert.deepEqual(await evidence(api), original)
  })
  stage = 'uninstall'
  command(setup, ['remove', '-dir', 'tools'])
  assert(!existsSync(join(root, 'tools')))
  assert((await readFile(join(root, 'device/collector/ack'), 'ascii')).trim() === '2')
  console.log(
    'PASS Windows RC2 Lite, TLS, enrollment, two receipts, restart, revocation and preserved evidence. No process sampling.',
  )
} catch {
  throw new Error('Windows RC2 receiver failed at ' + stage)
} finally {
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
