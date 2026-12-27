// A two-row page exposes navigation, retention and post-write refresh without
// sending real notifications or waiting for a queue to fill.
import assert from 'node:assert/strict'

const path = '/services/shop/notifications'
const key = (n) => n.toString(16).padStart(64, '0')
const now = '2026-01-14T12:00:00Z'

function setup(model, failedDelivery) {
  model.route.enabled = true
  const entry = (index, status, reason = '') =>
    failedDelivery({
      id: key(index),
      status,
      reason,
      attempts: 3,
      retryable: status === 'failed',
      accepted_at: status === 'accepted' ? now : '',
    })
  model.deliveries.push(
    entry(1, 'accepted'),
    entry(2, 'retrying', 'paused'),
    entry(3, 'failed', 'receiver_storage_unavailable'),
    entry(4, 'queued'),
    entry(5, 'retrying', 'receiver_storage_unavailable'),
    entry(6, 'accepted'),
  )
  const data = model.data
  model.data = (name, params, body) => {
    const value = data(name, params, body)
    if (name !== path || body) return value
    const { deliveries } = value
    const sets = {
      all: deliveries,
      pending: deliveries.filter((d) => ['queued', 'retrying', 'sending'].includes(d.status)),
      failed: deliveries.filter((d) => d.status === 'failed'),
      accepted: deliveries.filter((d) => d.status === 'accepted'),
    }
    sets.unavailable = sets.pending.filter((d) => d.reason === 'receiver_storage_unavailable')
    sets.paused = sets.pending.filter((d) => d.reason === 'paused')
    const state = params.get('state') || 'all'
    assert.ok(Object.hasOwn(sets, state))
    const list = sets[state]
    const cursor = params.get('before')
    const start = cursor ? 1 + list.findIndex((d) => d.id === cursor) : 0
    if (cursor) assert.ok(start > 0)
    const rows = list.slice(start, start + 2)
    return {
      ...value,
      deliveries: rows,
      total: deliveries.length,
      visible: rows.length,
      matching: list.length,
      paused: sets.paused.length,
      unavailable: sets.unavailable.length,
      pending: sets.pending.length,
      failed: sets.failed.length,
      accepted: sets.accepted.length,
      dropped: 6,
      oldest_pending_at: '2026-01-14T11:56:00Z',
      oldest_pending_seconds: 240,
      next_before: start + rows.length < list.length ? rows.at(-1).id : '',
    }
  }
}

export async function deliveryHistory(ctx, { open, pick, layout, failedDelivery }) {
  const { page, model } = await open(ctx, { role: 'admin' })
  setup(model, failedDelivery)
  const revisions = () => model.calls.filter((c) => c.path === path).map((c) => c.params)
  const status = page.getByRole('combobox', { name: 'Delivery state' })
  const threshold = page.getByRole('combobox', { name: 'Minimum severity' })
  const older = pick(page, 'Older deliveries')
  const newer = pick(page, 'Newer deliveries')
  const row = (n) => page.locator('[data-delivery-id="' + key(n) + '"]')
  await pick(page, 'Notifications').click()
  await page.getByText(/Oldest pending cycle · 4 min/).waitFor()
  await page.getByText('Shown · 2 / 6').waitFor()
  assert.deepEqual(revisions().at(-1), {})
  await threshold.selectOption('medium')
  await older.click()
  await row(3).waitFor()
  assert.equal(await row(1).count(), 0)
  assert.equal(await threshold.inputValue(), 'medium')
  assert.deepEqual(revisions().at(-1), { before: key(2) })
  await newer.click()
  await row(1).waitFor()
  assert.deepEqual(revisions().at(-1), {})
  await status.selectOption('pending')
  await page.getByText('Shown · 2 / 3').waitFor()
  await row(4).waitFor()
  assert.deepEqual(revisions().at(-1), { state: 'pending' })
  await older.click()
  await row(5).waitFor()
  assert.ok(await older.isDisabled())
  assert.deepEqual(revisions().at(-1), { state: 'pending', before: key(4) })
  model.expired = (name, params) => name === path && params.has('before')
  await pick(page, 'Refresh services').click()
  await page.getByText(/The saved page expired/).waitFor()
  await row(4).waitFor()
  assert.equal(await status.inputValue(), 'pending')
  assert.deepEqual(revisions().at(-1), { state: 'pending' })
  model.expired = undefined
  for (const [state, n] of [
    ['accepted', 6],
    ['paused', 2],
    ['unavailable', 5],
    ['failed', 3],
  ]) {
    await status.selectOption(state)
    await row(n).waitFor()
    assert.deepEqual(revisions().at(-1), { state })
  }
  assert.equal(await threshold.inputValue(), 'medium')
  await page.getByText(/inbox capacity/).waitFor()
  assert.ok(!model.calls.some((c) => c.body))
  await pick(page, 'Review retry').click()
  await pick(page, 'Confirm retry').click()
  await page.getByText(/No deliveries on this page/).waitFor()
  assert.deepEqual(revisions().at(-1), { state: 'failed' })
  assert.deepEqual(
    model.calls.filter((c) => c.body).map((c) => [c.path, c.body]),
    [[path + '/retry', { id: key(3), attempts: 3 }]],
  )
  assert.equal(await threshold.inputValue(), 'medium')
  assert.ok(!page.url().includes(key(4)))
  await page.close()

  const mobile = await open(ctx, { role: 'viewer', lang: 'ru', theme: 'light', width: 390 })
  setup(mobile.model, failedDelivery)
  await mobile.page.locator('.svc-tools select').selectOption('notifications')
  await mobile.page.getByRole('combobox', { name: 'Статус доставки' }).selectOption('unavailable')
  await mobile.page.getByText(/Проверьте свободное место/).waitFor()
  await mobile.page.getByText('Показано · 1 / 1').waitFor()
  await layout(mobile.page, 'delivery-ru-mobile')
  assert.ok(!mobile.model.calls.some((c) => c.body))
  await mobile.page.close()
}
