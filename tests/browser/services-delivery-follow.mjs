import assert from 'node:assert/strict'
import { timed } from './services-availability.mjs'

const path = '/services/shop/notifications'
const receiptID = 'f'.repeat(64)
const received = '2026-01-14T12:00:01Z'
const summary = (page) => page.locator('[data-test-delivery]')

function deliveryPage(model, filter, status) {
  const current = model.deliveries.at(-1)
  const row = current && {
    ...current,
    status,
    accepted_at: status === 'accepted' ? received : '',
    attempts: current.attempts + Number(status === 'sending' || status === 'accepted'),
  }
  const pending = row && ['queued', 'sending', 'retrying'].includes(status)
  const visible = row && (filter === 'all' || (filter === 'pending' ? pending : filter === status))
  return {
    routes: [model.route],
    deliveries: visible ? [row] : [],
    total: current ? 1 : 0,
    matching: visible ? 1 : 0,
    visible: visible ? 1 : 0,
    pending: pending ? 1 : 0,
    accepted: row && status === 'accepted' ? 1 : 0,
    failed: row && status === 'failed' ? 1 : 0,
    paused: 0,
    unavailable: pending && ['receiver_unavailable', 'receiver_busy'].includes(row.reason) ? 1 : 0,
    dropped: 0,
    oldest_pending_at: pending ? row.created_at : '',
    oldest_pending_seconds: 0,
    next_before: '',
  }
}

// Isolated browser time lets us distinguish one normal reconciliation,
// follow-ups after each completed response and the normal idle interval.
async function scenario(ctx, api, { kind, ru = false, filter = 'all' }, exercise) {
  await timed(ctx, async (isolated) => {
    await isolated.clock.pauseAt(new Date('2032-01-01T00:01:00Z'))
    const { page, model } = await api.open(isolated, {
      role: 'admin',
      profile: 'team',
      width: 390,
      lang: ru ? 'ru' : 'en',
      theme: ru ? 'light' : 'dark',
    })
    const t = (en, local) => (ru ? local : en)
    const test = kind === 'test'
    model.route.enabled = !test
    if (!test) model.deliveries.push(api.failedDelivery({ kind, id: receiptID }))
    const journal = []
    page.on('request', (request) => {
      const url = new URL(request.url())
      if (url.pathname === '/api/v1' + path) journal.push(url.search)
      else if (url.pathname.startsWith('/api/v1' + path + '/')) journal.push(request.method())
    })
    const reads = () => journal.slice(1 + journal.indexOf('POST')).filter((entry) => entry !== 'POST')
    let active = 0,
      maximum = 0
    const source = { status: 'failed' }
    const data = model.data
    model.data = async (name, params, body) => {
      const answer = data(name, params, body)
      if (model.state.role === 'viewer' && answer.capabilities)
        return { ...answer, capabilities: { ...answer.capabilities, manage: false, notify: false } }
      if (name === path + '/test') {
        assert.ok(test)
        Object.assign(model.deliveries.at(-1), {
          id: receiptID,
          status: 'queued',
          case_id: '',
          reason: '',
          accepted_at: '',
          attempts: 0,
        })
        source.status = 'queued'
        return { id: receiptID }
      }
      if (name === path + '/retry') {
        assert.ok(!test)
        source.status = 'queued'
        // Only GET may supply a visible delivery. The write response is
        // deliberately different from the first page returned afterwards.
        return deliveryPage(model, 'all', 'accepted')
      }
      if (name !== path) return answer
      active++
      maximum = Math.max(active, maximum)
      try {
        const snapshot = deliveryPage(model, params.get('state') || 'all', source.status)
        if (source.hold) await source.hold.promise
        return snapshot
      } finally {
        active--
      }
    }
    const views = page.locator('label.svc-tools select')
    const filterMenu = page.getByRole('combobox', {
      name: t('Delivery state', 'Статус доставки'),
      exact: true,
    })
    const severity = page.getByRole('combobox', {
      name: t('Minimum severity', 'Минимальная важность'),
      exact: true,
    })
    const row = page.locator('[data-delivery-id="' + receiptID + '"]')
    const status = (label) => row.locator('strong').filter({ hasText: label })
    const queued = t('Queued', 'В очереди')
    const accepted = t('Accepted by channel', 'Принято каналом')
    const next = (ms) => isolated.clock.runFor(ms)
    const send = api.pick(page, t('Send test notification', 'Отправить тестовое уведомление'))
    const empty = page.getByText(
      t(
        'No deliveries on this page match the filter.',
        'Нет доставок по выбранному фильтру на этой странице.',
      ),
      { exact: true },
    )
    await views.selectOption('notifications')
    await filterMenu.waitFor()
    await severity.selectOption('medium')
    if (filter !== 'all') {
      const response = page.waitForResponse((r) => new URL(r.url()).searchParams.get('state') === filter)
      await filterMenu.selectOption(filter)
      await response
    }
    if (test) await send.press('Enter')
    else {
      await api.pick(page, t('Review retry', 'Проверить перед повтором')).press('Enter')
      await api.pick(page.getByRole('dialog'), t('Confirm retry', 'Подтвердить повтор')).press('Enter')
    }
    if (filter === 'failed') await empty.waitFor()
    else await status(queued).waitFor()
    if (test && filter !== 'failed') {
      await summary(page)
        .getByText(t('Test · Queued', 'Проверка · В очереди'), { exact: true })
        .waitFor()
      assert.equal(await summary(page).locator('time').textContent(), '2026-01-14 12:00:00 UTC')
    } else assert.equal(await summary(page).count(), 0)
    assert.equal(await status(accepted).count(), 0)
    assert.deepEqual(reads(), [filter === 'all' ? '' : '?state=' + filter])
    assert.equal(await severity.inputValue(), 'medium')
    try {
      await exercise({
        page,
        model,
        next,
        source,
        reads,
        status,
        accepted,
        empty,
        views,
        severity,
        filterMenu,
        send,
      })
    } finally {
      source.hold?.resolve()
    }
    assert.equal(maximum, 1, 'Notification reads overlapped')
    assert.equal(journal.filter((entry) => entry === 'POST').length, 1)
    assert.deepEqual(
      model.calls.filter((call) => call.body).map(({ path, body }) => [path, body]),
      [
        test
          ? [path + '/test', { receiver: 'test-inbox' }]
          : [path + '/retry', { id: receiptID, attempts: 4 }],
      ],
    )
    await page.close()
  })
}

export async function deliveryFollow(ctx, api) {
  for (const kind of ['incident', 'test', 'recovery']) {
    const ru = kind === 'test'
    await scenario(
      ctx,
      api,
      { kind, ru },
      async ({ page, source, next, status, accepted, reads, severity }) => {
        await next(299)
        assert.equal(reads().length, 1)
        source.status = 'sending'
        await next(1)
        await status(ru ? 'Отправляется' : 'Sending').waitFor()
        if (ru) await summary(page).getByText('Проверка · Отправляется', { exact: true }).waitFor()
        assert.equal(reads().length, 2)
        await next(599)
        assert.equal(reads().length, 2)
        source.status = 'accepted'
        await next(1)
        await status(accepted).waitFor()
        if (ru) {
          await page.getByText(/Тест поставлен в очередь\. Текущий статус/).waitFor()
          assert.equal(await page.getByText(/Тест в очереди/).count(), 0)
          const result = summary(page)
          await result.getByText('Проверка · Принято каналом', { exact: true }).waitFor()
          await result.getByText(/не подтверждает, что человек прочитал сообщение/).waitFor()
          assert.equal(await result.locator('time').getAttribute('datetime'), received)
          assert.equal(await result.locator('time').textContent(), '2026-01-14 12:00:01 UTC')
        } else {
          assert.equal(await summary(page).count(), 0)
          await page.getByText(/current status of this ID in Delivery history/).waitFor()
        }
        await next(2999)
        assert.deepEqual(reads(), ['', '', ''])
        assert.equal(await severity.inputValue(), 'medium')
        await api.layout(page, 'follow-' + kind)
      },
    )
  }
}

export async function deliveryWait(ctx, api) {
  await scenario(ctx, api, { kind: 'test' }, async ({ page, source, next, model, reads }) => {
    const row = model.deliveries.at(-1)
    const result = summary(page)
    row.reason = 'receiver_unavailable'
    await next(300)
    await result.getByText('Test · Receiver unavailable', { exact: true }).waitFor()
    source.status = 'retrying'
    row.reason = 'receiver_busy'
    row.next_at = '2026-01-14T12:00:03Z'
    await next(3000)
    await result.getByText('Test · Retry scheduled', { exact: true }).waitFor()
    assert.match(await result.textContent(), /Next attempt 2026-01-14 12:00:03 UTC/)
    source.status = 'failed'
    row.reason = 'receiver_rejected'
    row.next_at = ''
    await next(3000)
    await result.getByText('Test · Delivery failed', { exact: true }).waitFor()
    await result.getByText(/receiver declined the delivery/).waitFor()
    assert.match(await result.textContent(), /Created 2026-01-14 12:00:00 UTC/)
    assert.equal(reads().length, 4)
  })
  await scenario(ctx, api, { kind: 'test' }, async ({ page, source, next, reads, status, accepted }) => {
    source.status = 'sending'
    source.hold = Promise.withResolvers()
    const started = page.waitForRequest(
      (request) => new URL(request.url()).pathname === '/api/v1' + path,
    )
    await next(300)
    await started
    await next(5000)
    assert.equal(reads().length, 2)
    source.hold.resolve()
    await status('Sending').waitFor()
    source.status = 'accepted'
    await next(2999)
    assert.equal(reads().length, 2)
    await next(1)
    await status(accepted).waitFor()
    assert.equal(reads().length, 3)
  })
  await scenario(ctx, api, { kind: 'incident' }, async ({ page, model, next, reads }) => {
    model.fail = (name) => name === path
    await next(300)
    await page.getByText(/Delivery state unavailable/).waitFor()
    model.fail = undefined
    await next(2999)
    assert.equal(reads().length, 2)
  })
  await scenario(ctx, api, { kind: 'test' }, async ({ page, next, reads }) => {
    await page.evaluate(() => {
      Object.defineProperty(document, 'hidden', { configurable: true, value: true })
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await next(3001)
    assert.equal(reads().length, 1)
  })
}

export async function deliveryScope(ctx, api) {
  await scenario(
    ctx,
    api,
    { kind: 'incident', filter: 'failed' },
    async ({ next, reads, filterMenu }) => {
      await next(2500)
      assert.deepEqual(reads(), ['?state=failed'])
      assert.equal(await filterMenu.inputValue(), 'failed')
    },
  )
  await scenario(
    ctx,
    api,
    { kind: 'test', filter: 'pending' },
    async ({ page, source, next, reads, filterMenu, empty }) => {
      source.status = 'accepted'
      await next(300)
      await empty.waitFor()
      // The retained acceptance counter is one, but the row left this filter.
      assert.equal(await summary(page).count(), 0)
      await page.getByText(/Test queued/).waitFor()
      await next(2500)
      assert.deepEqual(reads(), ['?state=pending', '?state=pending'])
      assert.equal(await filterMenu.inputValue(), 'pending')
    },
  )
  await scenario(ctx, api, { kind: 'test' }, async ({ page, model, source, next, reads }) => {
    // Each page has one accepted delivery. Neither a different test nor an
    // unrelated receiver or incident may supply this test's status.
    const row = model.deliveries.at(-1)
    const original = { ...row }
    source.status = 'accepted'
    const other = 'a'.repeat(64)
    for (const patch of [{ id: other }, { receiver: 'other-inbox' }, { kind: 'incident' }]) {
      Object.assign(row, original, patch)
      await next(patch.id ? 300 : 3000)
      const entry = page.locator('[data-delivery-id="' + row.id + '"]')
      await entry
        .getByRole('heading', {
          name: (patch.kind ? 'Incident' : 'Test') + ' · ' + row.receiver,
          exact: true,
        })
        .waitFor()
      await entry.getByText('Accepted by channel', { exact: true }).waitFor()
      assert.equal(await summary(page).count(), 0)
      assert.equal(await page.locator('[role=status] code').textContent(), receiptID)
    }
    assert.equal(reads().length, 4)
  })
  await scenario(ctx, api, { kind: 'test' }, async ({ next, filterMenu, empty, reads, severity }) => {
    await filterMenu.selectOption('accepted')
    await empty.waitFor()
    await next(2500)
    assert.deepEqual(reads(), ['', '?state=accepted'])
    assert.equal(await severity.inputValue(), 'medium')
  })
  await scenario(
    ctx,
    api,
    { kind: 'test' },
    async ({ page, model, next, reads, views, send, severity }) => {
      model.state.role = 'viewer'
      await page.evaluate((state) => window.changeSession(state), model.state)
      await page.locator('label.svc-tools select:has(option[value="overview"]:checked)').waitFor()
      await views.selectOption('notifications')
      await page.locator('[data-delivery-id="' + receiptID + '"]').waitFor()
      assert.equal(await send.count(), 0)
      assert.equal(await severity.count(), 0)
      assert.equal(await page.getByText(/Test queued/).count(), 0)
      assert.equal(await summary(page).count(), 0)
      await next(2500)
      assert.equal(reads().length, 2)
    },
  )
}
