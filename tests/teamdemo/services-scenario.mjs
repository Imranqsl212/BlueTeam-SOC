import assert from 'node:assert/strict'
import { appendFileSync } from 'node:fs'
import { join } from 'node:path'
import { serviceAccounts } from '../../ops/team/services.mjs'
import { until } from '../../ops/protection/processes.mjs'

export const shift = '/services/workspaces/current/shift'
export const shop = '/services/shop'
export const orders = '/services/orders'
export const notifications = '/notifications'
export function add(dir, source, records) {
  appendFileSync(
    join(dir, 'exports', source + '.jsonl'),
    records.map((x) => JSON.stringify(x) + '\n').join(''),
  )
}
export function rows() {
  const login = []
  const proxy = []
  for (let i = 0; i < 9; i++) {
    const denied = i < 6
    const request = {
      ts: new Date(Date.now() - 2000 + i).toISOString(),
      request_id: (i + 1).toString(16).padStart(32, '0'),
      method: i === 8 ? 'GET' : 'POST',
      route: i === 8 ? '/api/orders' : '/api/login',
      status: denied ? 401 : 200,
    }
    login.push({
      ...request,
      id: 'api-' + i,
      latency_ms: 5,
      ...(i < 8 ? { auth: denied ? 'denied' : 'success' } : {}),
    })
    proxy.push({ ...request, id: 'proxy-' + i, request_time: 0.009, decision: 'PASSED' })
  }
  return { proxy, login }
}

export async function register(site) {
  for (const [actor, role, spaces] of serviceAccounts) {
    for (const space of spaces) {
      const session = await site.as(actor, space)('/session')
      assert.equal(session.actor, actor)
      assert.equal(session.role, role)
      assert.equal(session.workspace, space)
    }
  }
  const manage = site.as('admin')
  const catalog = await manage('/services')
  assert.deepEqual(catalog.workspaces, ['svc-ops'])
  assert.equal(catalog.connectors.length, 3)
  assert.equal(catalog.capabilities.lab, false)
  assert.equal((await site.as('viewer')('/services')).connectors.length, 0)
  assert.equal((await site.as('stage-owner', 'svc-stage')(shift)).services.length, 0)
  await site.as('analyst', 'fleet-main')('/session', undefined, 403)
  await site.as('admin', 'svc-stage')(shift, undefined, 403)
  await site.as('stage-owner')(shift, undefined, 403)
  await site.as('approver')('/services', {}, 403)
  for (const id of ['shop', 'orders']) {
    const path = '/services/' + id
    await manage('/services', {
      id,
      name: id,
      environment: 'production',
      owner: 'retail',
      routes: ['/api/login', '/api/orders'],
      domain: id + '.test',
    })
    for (const b of catalog.connectors.filter((c) => c.service === id)) {
      await manage(path + '/sources', {
        id: b.source,
        format: b.format,
        resource: b.resource,
        mode: 'live',
        trusted_request_id: id === 'shop',
      })
    }
    const options = { enabled: true, receiver: 'duty', min_severity: 'medium' }
    const review = await manage(path + notifications + '/preview', options)
    await manage(path + notifications + '/configure', { ...options, revision: review.revision })
    assert.equal((await manage(path + '/protection')).available, false)
  }
}

export async function traffic(site) {
  const { proxy, login } = rows()
  const admin = site.as('admin')
  const read = site.as('viewer')
  add(site.dir, 'orders-api', [login[8]])
  add(site.dir, 'shop-edge', proxy)
  add(site.dir, 'shop-api', login)
  const issue = await until(async () => {
    const view = await read(shop)
    return view.traffic.paired === 9 && view.cases.length === 1 && view.cases[0]
  }, 'paired Shop evidence')
  assert.equal(issue.rule, 'auth_denials')
  assert.equal(issue.confidence, 'paired')
  assert.ok(!issue.example)
  const delivery = await until(async () => {
    const report = await admin(shop + notifications)
    return report.accepted === 1 && report.deliveries[0]
  }, 'local delivery')
  assert.equal(delivery.case_id, issue.id)
  assert.equal(site.list('shop')[0].delivery_id, delivery.id)
  assert.deepEqual(site.list('orders'), [])
  const peer = await read(orders)
  assert.equal(peer.traffic.requests, 1)
  assert.equal(peer.cases.length, 0)
  const note = 'Checked successful orders on the other service.'
  const decision = await site.as('analyst')(
    '/cases/' + issue.id,
    { version: issue.case.version, owner: 'ops', disposition: 'investigating', note },
    200,
    'PATCH',
  )
  assert.equal(decision.version, issue.case.version + 1)
  const summary = await read(shift)
  assert.deepEqual(
    summary.services.map((x) => x.service),
    ['orders', 'shop'],
  )
  assert.deepEqual(
    summary.services.map((x) => x.cases.open),
    [0, 1],
  )
  assert.equal(summary.services[1].cases.unassigned, 0)
  assert.equal(summary.services[1].cases.first_case_id, issue.id)
  assert.equal(summary.services[1].cases.unacknowledged, 1)
  assert.ok(!JSON.stringify(summary).includes(note))
  await admin(orders + '/sources/api/pause', {})
  add(site.dir, 'orders-api', [{ ...login[8], id: 'extra' }])
  assert.equal((await read(orders)).traffic.requests, 1)
  await admin(orders + '/sources/api/resume', {})
  await until(async () => (await read(orders)).traffic.requests === 2, 'resumed Orders reader')
  return { id: issue.id, delivery: delivery.id, note }
}
