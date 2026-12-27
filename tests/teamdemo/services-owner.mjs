import assert from 'node:assert/strict'
import { test } from 'node:test'
import { appendFileSync } from 'node:fs'
import { join } from 'node:path'
import { until } from '../../ops/protection/processes.mjs'
import { browse, withBrowser } from '../protection/browser.mjs'
import { command, deployment } from './services-runner.mjs'

const notifications = '/services/shop/notifications'

function inbox(site, action, ...args) {
  const dir = join(site.dir, 'inbox-shop')
  return JSON.parse(command(site.env, 'bin/blue-inbox', [action, '-dir', dir, ...args]))
}

function standaloneTest(site) {
  assert.deepEqual(site.list('shop'), [])
  const receipt = inbox(site, 'test')
  assert.match(receipt.delivery_id, /^[0-9a-f]{64}$/)
  assert.equal(receipt.kind, 'test')
  assert.ok(!receipt.checked_at)
  assert.deepEqual(site.list('shop'), [receipt])
  assert.deepEqual(site.list('orders'), [])
}

// Read the same ID in the queued response, visible delivery details, local
// journal and sender history. The route remains in its original state.
async function channelTest(site, ui, enabled) {
  const { page, service, button } = ui
  const previous = site.list('shop')
  const queued = page.waitForResponse(
    (r) =>
      r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith(notifications + '/test'),
  )
  await button('Send test notification').click()
  const { id } = await (await queued).json()
  assert.match(id, /^[0-9a-f]{64}$/)
  assert.ok(previous.every((record) => record.delivery_id !== id))
  const row = service.locator('[data-delivery-id="' + id + '"]')
  await row.getByText('Accepted by channel', { exact: true }).waitFor()
  await row.getByText('Delivery ID', { exact: true }).click()
  await row.getByText(id, { exact: true }).waitFor()
  const admin = site.as('admin')
  const history = await admin(notifications)
  assert.equal(history.routes[0].enabled, enabled)
  const entry = history.deliveries[0]
  assert.equal(entry.id, id)
  assert.equal(entry.kind, 'test')
  assert.equal(entry.status, 'accepted')
  assert.equal(entry.attempts, 1)
  assert.ok(entry.accepted_at && !entry.acknowledged_by && !entry.acknowledged_at)
  const [received, ...earlier] = site.list('shop')
  assert.equal(received.delivery_id, id)
  assert.ok(!received.checked_at)
  assert.deepEqual(earlier, previous)
  let expected = received
  if (!enabled) {
    // Follow the first-receipt guide while incident updates remain off.
    expected = inbox(site, 'checkout', '-id', id)
    assert.ok(expected.checked_at)
    assert.deepEqual(expected, { ...received, checked_at: expected.checked_at })
    const refreshed = await page.waitForResponse(
      (r) => r.request().method() === 'GET' && new URL(r.url()).pathname.endsWith(notifications),
      { timeout: 20000 },
    )
    assert.deepEqual((await refreshed.json()).deliveries, history.deliveries)
  }
  await row.getByText('No human acknowledgement', { exact: true }).waitFor()
  await button('Acknowledge', row).click()
  await row.getByText(/Acknowledged by admin/).waitFor()
  const after = await admin(notifications)
  assert.ok(after.deliveries[0].acknowledged_at)
  assert.deepEqual(after.deliveries, [
    { ...entry, acknowledged_by: 'admin', acknowledged_at: after.deliveries[0].acknowledged_at },
    ...history.deliveries.slice(1),
  ])
  // On the second pass an unread local receipt must stay unread.
  assert.deepEqual(site.list('shop'), [expected, ...previous])
  assert.deepEqual(site.list('orders'), [])
  return after
}

function append(site, source, value) {
  appendFileSync(join(site.dir, 'exports', source + '.jsonl'), JSON.stringify(value) + '\n')
}

async function add(ui, id) {
  const { service, page, button, label } = ui
  const shop = id === 'shop'
  await button('Add Infrastructure').click()
  await service.getByRole('radio', { name: shop ? /Website · Nginx/ : /API · application/ }).check()
  const choose = (name) => service.getByRole('combobox', { name, exact: true })
  await choose('What can you access?').selectOption('live')
  await choose('Service and source').selectOption({
    label: id + ' · production · ' + (shop ? 'edge' : 'api'),
  })
  await button('Review connection').click()
  await label('Service name').fill(shop ? 'Shop' : 'Orders')
  await label('Team alias (optional)').fill('retail')
  await service
    .getByRole('textbox', { name: /Route templates, one per line/ })
    .fill(shop ? '/api/orders\n/api/login' : '/api/orders')
  if (shop) {
    await service.getByLabel(/API · application · api · store-api/).check()
    const trust = service.getByLabel(/The gateway replaces incoming request IDs/)
    assert.ok(!(await trust.isChecked()))
    await trust.check()
  }
  assert.ok(await button('Connect sources').isDisabled())
  await service.getByLabel(/I have permission/).check()
  await button('Connect sources').click()
  await page.getByText(/Waiting for the first accepted record/).waitFor()
  assert.equal(await button('Send test request').count(), 0)
}

async function registerAndRead(site, ui) {
  const { page, button, service, label } = ui
  await add(ui, 'shop')
  const record = {
    id: 'store01',
    ts: new Date().toISOString(),
    request_id: '11112222333344445555666677778888',
    method: 'GET',
    route: '/api/orders',
    status: 200,
  }
  append(site, 'shop-edge', { ...record, request_time: 0.012 })
  append(site, 'shop-api', { ...record, id: 'app01', latency_ms: 8 })
  await button('Inspect record').waitFor()
  await button('Service overview').click()
  await page.getByText(/Paired requests counted once · 1/).waitFor()
  assert.equal(await service.locator('.svc-metrics dd').first().textContent(), '1')
  const admin = site.as('admin')
  const route = await admin(notifications)
  assert.equal(route.routes[0].enabled, false)
  assert.equal(route.total, 0)
  await button('Notifications').click()
  const reviewed = await channelTest(site, ui, false)
  await service.getByRole('combobox', { name: 'Minimum severity', exact: true }).selectOption('medium')
  await label('Send incident updates').check()
  await button('Preview route').click()
  const plan = service.getByRole('region', { name: 'Route preview', exact: true })
  await plan.getByRole('heading', { name: 'What would qualify' }).waitFor()
  const before = await admin(notifications)
  assert.equal(before.pending, 0)
  assert.equal(before.accepted, 1)
  assert.deepEqual(before.deliveries, reviewed.deliveries)
  assert.equal(before.routes[0].enabled, false)
  // Editing a reviewed selection must invalidate its exact snapshot.
  const minimum = service.getByRole('combobox', { name: 'Minimum severity', exact: true })
  await minimum.selectOption('high')
  assert.ok(await button('Save route').isDisabled())
  await minimum.selectOption('medium')
  assert.ok(await button('Save route').isDisabled())
  await button('Preview route').click()
  await plan.getByRole('heading', { name: 'What would qualify' }).waitFor()
  const sent = page.waitForRequest(
    (r) => r.method() === 'POST' && new URL(r.url()).pathname.endsWith(notifications + '/configure'),
  )
  await button('Save route').click()
  assert.ok(/^[0-9a-f]{64}$/.test((await sent).postDataJSON().revision))
  await service.getByText(/Routing on/).waitFor()
  const confirmed = await channelTest(site, ui, true)
  assert.equal(confirmed.total, 2)
  assert.equal(confirmed.accepted, 2)
  assert.deepEqual(confirmed.deliveries.slice(1), reviewed.deliveries)
  await add(ui, 'orders')
  append(site, 'orders-api', {
    id: 'api01',
    ts: new Date().toISOString(),
    method: 'GET',
    route: '/api/orders',
    status: 200,
    latency_ms: 5,
  })
  await button('Inspect record').waitFor()
  const source = service.getByRole('article', { name: 'api', exact: true })
  await button('Pause reader', source).click()
  await button('Resume', source).waitFor()
  append(site, 'orders-api', {
    id: 'api02',
    ts: new Date().toISOString(),
    method: 'GET',
    route: '/api/orders',
    status: 200,
    latency_ms: 4,
  })
  assert.equal((await admin('/services/orders')).traffic.requests, 1)
  await button('Resume', source).click()
  await until(
    async () => (await admin('/services/orders')).traffic.requests === 2,
    'two Orders requests',
  )
  await button('Revoke source', source).click()
  await button('Confirm revocation', source).click()
  await source.getByText('Revoked', { exact: true }).waitFor()
  assert.equal((await admin('/services/orders')).traffic.requests, 2)
  const view = await admin('/services/shop')
  assert.equal(view.traffic.requests, 1)
  assert.equal(view.traffic.paired, 1)
  assert.equal(view.capabilities.lab, false)
  assert.equal(view.capabilities.approve, false)
  return confirmed.deliveries
}

test(
  'an operator connects two services, reads a real pair, tests a local inbox and withdraws the other reader',
  { timeout: 120000 },
  async (t) => {
    const { launch } = await deployment(t)
    const site = await launch()
    let deliveries, receipts
    try {
      standaloneTest(site)
      await withBrowser(async (browser) => {
        const options = { workspace: 'svc-ops', browser }
        deliveries = await browse(site, 'admin', (ui) => registerAndRead(site, ui), options)
        await browse(
          site,
          'viewer',
          async ({ page, button }) => {
            await page.getByText(/Paired requests counted once · 1/).waitFor()
            assert.equal(await button('Add Infrastructure').count(), 0)
            await page
              .getByRole('combobox', { name: 'Service tools', exact: true })
              .selectOption('notifications')
            for (const { id } of deliveries) {
              const row = page.locator('[data-delivery-id="' + id + '"]')
              await row.getByText(/Acknowledged by admin/).waitFor()
            }
            assert.equal(await button('Send test notification').count(), 0)
          },
          { ...options, id: 'shop', width: 390, height: 844 },
        )
        await browse(
          site,
          'stage-owner',
          async ({ service, button }) => {
            await button('Add Infrastructure').waitFor()
            assert.ok(!/Store|Shop|Orders|store-api|retail/.test(await service.innerText()))
          },
          { workspace: 'svc-stage', browser },
        )
      })
      receipts = site.list('shop')
      assert.equal(receipts.length, 3)
      assert.equal(inbox(site, 'status').unread, 2)
    } finally {
      await site.stop()
    }
    const restarted = await launch()
    try {
      const after = await restarted.as('admin')(notifications)
      assert.deepEqual(after.deliveries, deliveries)
      assert.deepEqual(restarted.list('shop'), receipts)
      assert.deepEqual(restarted.list('orders'), [])
      assert.deepEqual(inbox(restarted, 'checkout', '-id', deliveries[1].id), receipts[1])
      assert.equal(inbox(restarted, 'status').unread, 2)
      assert.deepEqual((await restarted.as('admin')(notifications)).deliveries, deliveries)
    } finally {
      await restarted.stop()
    }
  },
)
