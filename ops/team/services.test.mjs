import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  chmodSync,
  existsSync,
  linkSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import {
  createJSON,
  defaultConfig,
  exclusive,
  planServices,
  privateEntry,
  readLayout,
  serviceAccounts,
  verifyConfig,
} from './services.mjs'

function fresh(t) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'blue-service-layout-')))
  chmodSync(root, 0o700)
  t.after(() => rmSync(root, { recursive: true, force: true }))
  return root
}

test('service startup refuses a nonempty root, incomplete checkpoint, other listeners and ambiguous ports', async (t) => {
  const root = fresh(t)
  await assert.rejects(planServices(root, true, {}), /stopped Team/)
  for (const endpoint of [
    '0.0.0.0:9544',
    '198.51.100.1:9443',
    'localhost:9544',
    '127.0.0.1:0',
    '172.32.0.1:9544',
    '10.1.2.3:18545',
    '192.168.1.1:08080',
    '10.0.0.2:9443:9444',
  ]) {
    await assert.rejects(planServices(root, false, { BLUE_TEAM_SERVICES_FLEET: endpoint }))
  }
  for (const ports of ['10000', '12345,12345', '1000,18080', '12345,12346,12347']) {
    await assert.rejects(planServices(root, false, { BLUE_TEAM_SERVICES_INBOXES: ports }))
  }
  const marker = join(root, 'evidence.db')
  writeFileSync(marker, 'prior', { mode: 0o600 })
  await assert.rejects(planServices(root, false, {}))
  assert.equal(readFileSync(marker, 'utf8'), 'prior')
  assert.equal(existsSync(join(root, 'pgdata')), false)
})

test('service layout is bound to the canonical root and never adopts links or shared files', (t) => {
  const root = fresh(t)
  const marker = join(root, 'services-layout.json')
  createJSON(marker, {
    format: 'blue-team-services/1',
    root,
    listen: '10.1.2.3:9544',
    inboxes: '18545,18546',
  })
  assert.deepEqual(readLayout(root), { host: '10.1.2.3', fleet: 9544, ports: [18545, 18546] })
  assert.throws(() => readLayout(root, root + '/copy'))
  const other = join(root, 'other')
  symlinkSync(marker, other)
  assert.throws(() => privateEntry(other))
  unlinkSync(other)
  linkSync(marker, other)
  assert.throws(() => readLayout(root))
  unlinkSync(other)
  chmodSync(marker, 0o640)
  assert.throws(() => readLayout(root))
})

test('two operators can administer both scopes but no viewer or staging owner has Fleet access', () => {
  const scopes = Object.fromEntries(serviceAccounts.map(([id, role, grants]) => [id, { role, grants }]))
  assert.deepEqual(
    Object.keys(scopes).filter((id) => scopes[id].grants.includes('fleet-main')),
    ['admin', 'backup-admin'],
  )
  for (const id of ['admin', 'backup-admin'])
    assert.deepEqual(scopes[id], { role: 'admin', grants: ['fleet-main', 'svc-ops'] })
  for (const id of ['analyst', 'approver', 'viewer'])
    assert.deepEqual(scopes[id], { role: id, grants: ['svc-ops'] })
  for (const id of ['stage-owner', 'stage-backup'])
    assert.deepEqual(scopes[id], { role: 'admin', grants: ['svc-stage'] })
})

test('the startup and offline copy lock is exclusive and is never forcibly broken', (t) => {
  const root = fresh(t)
  const unlock = exclusive(root)
  assert.throws(() => exclusive(root), /busy/)
  assert.throws(() => exclusive(root), /busy/)
  unlock()
  exclusive(root)()
})

test('Team Services accepts additional enrolled sources only within its two managed services', (t) => {
  const root = fresh(t)
  const config = join(root, 'service-inputs.json')
  const ports = [18331, 18332]
  const baseline = defaultConfig(root, ports)
  const read = () => verifyConfig(root, ports)
  for (const change of [
    (x) => (x.inputs[0].path = join(root, 'other.jsonl')),
    (x) => x.inputs.reverse(),
    (x) => x.workspaces.pop(),
    (x) => (x.receivers[0].id = 'other'),
    (x) => (x.lab = {}),
    (x) => x.inputs.push({ ...baseline.inputs[0], format: 'linux', fleet: { workspace: 'fleet-main' } }),
    (x) =>
      x.inputs.push({
        format: 'linux',
        fleet: { workspace: 'other' },
        workspace: 'svc-ops',
        service: 'orders',
      }),
    (x) =>
      x.inputs.push({
        format: 'linux',
        fleet: { workspace: 'fleet-main' },
        workspace: 'svc-stage',
        service: 'orders',
      }),
  ]) {
    const settings = structuredClone(baseline)
    change(settings)
    createJSON(config, settings)
    assert.throws(read)
    unlinkSync(config)
  }
  baseline.inputs.push({
    format: 'linux',
    fleet: { workspace: 'fleet-main' },
    workspace: 'svc-ops',
    service: 'orders',
  })
  createJSON(config, baseline)
  assert.deepEqual(read(), baseline)
})
