// Contract checks for an optional, read-only delivery comparison. The fixture
// never contacts a receiver. Tests and configuration writes are counted apart.
import assert from 'node:assert/strict'

const path = '/services/shop/notifications'
const initial = { receiver: 'test-inbox', min_severity: 'high', enabled: false }
const selection = { ...initial, enabled: true }
const revision = 'cd'.repeat(32)
const nextRevision = 'ef'.repeat(32)

function setup(model) {
  const control = { revision, compares: [], writes: [], patch: {} }
  const data = model.data
  model.data = (name, params, body, method) => {
    if (name === path + '/preview') {
      assert.equal(method, 'POST')
      assert.deepEqual(Object.keys(body).sort(), ['enabled', 'min_severity', 'receiver'])
      assert.equal(body.receiver, initial.receiver)
      control.compares.push(body)
      const { enabled } = body
      const medium = enabled && body.min_severity !== 'high'
      const rules = [
        { rule: 'auth_denials', severity: 'high', eligible: enabled },
        { rule: 'availability_failed', severity: 'medium', eligible: medium },
      ]
      const examples = [
        {
          ...rules[0],
          training: true,
          case_id: model.state.cases[0].id,
          action: 'opened',
          reason: enabled ? 'above_threshold' : 'paused',
        },
        {
          ...rules[1],
          training: false,
          case_id: 'case-' + 'a'.repeat(24),
          action: 'recovered',
          severity: 'low',
          reason: enabled ? 'prior_incident' : 'paused',
          eligible: enabled,
        },
        {
          ...rules[0],
          training: false,
          case_id: 'case-' + 'e'.repeat(24),
          action: 'corrected',
          reason: 'update_only',
          eligible: false,
        },
        {
          ...rules[1],
          training: false,
          case_id: 'case-' + 'b'.repeat(24),
          action: 'recovered',
          severity: 'low',
          reason: enabled ? 'no_prior_incident' : 'paused',
          eligible: false,
        },
        {
          ...rules[1],
          training: false,
          case_id: 'case-' + 'f'.repeat(24),
          action: 'opened',
          reason: !enabled ? 'paused' : medium ? 'above_threshold' : 'below_threshold',
        },
      ].map((item, n) => ({ ...item, at: `2026-01-14T11:5${9 - n}:05Z` }))
      return {
        service: 'shop',
        workspace: model.state.workspace,
        from: '2026-01-13T12:00:00Z',
        to: '2026-01-14T11:59:59.999999999Z',
        current: { ...model.route },
        proposed: { ...body, channel: 'webhook' },
        revision: control.revision,
        rules,
        examples,
        pending: 4,
        capacity: 256,
        waiting: 1,
        sending: 0,
        training: 1,
        eligible_training: enabled ? 1 : 0,
        reviewed: 5,
        eligible: examples.filter((e) => e.eligible).length,
        truncated: false,
        ...control.patch,
      }
    }
    if (name === path + '/configure') {
      assert.equal(method, 'POST')
      control.writes.push(body)
      const { revision: review, ...settings } = body
      assert.equal(review, control.revision)
      return data(name, params, settings, method)
    }
    if (name === path + '/test') {
      data(name, params, body, method)
      const id = '73'.repeat(32)
      model.deliveries.at(-1).id = id
      return { id }
    }
    return data(name, params, body, method)
  }
  return control
}

const receipt = (page) => page.getByRole('region', { name: 'Route preview', exact: true })

export async function notificationPreview(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'admin', profile: 'team', fleet: true })
  const plan = setup(model)
  await pick(page, 'Notifications').click()
  const save = pick(page, 'Save route')
  const preview = pick(page, 'Preview route')
  const threshold = page.getByRole('combobox', { name: 'Minimum severity', exact: true })
  const view = receipt(page)
  await page.getByRole('checkbox', { name: 'Send incident updates' }).check()
  await preview.focus()
  await page.keyboard.press('Enter')
  await view.getByRole('heading', { name: 'What would qualify' }).waitFor()
  assert.deepEqual(plan.compares, [selection])
  assert.deepEqual(plan.writes, [])
  assert.equal(model.route.enabled, false)
  assert.equal(model.deliveries.length, 0)
  assert.deepEqual(await view.locator('.svc-facts dd').allTextContents(), ['1 / 4', '1 / 1', '4 / 256'])
  await view.getByText(/prior alert is pending/).waitFor()
  await view.getByText(/No pending or accepted alert/).waitFor()
  await view.getByText(/Updates alone/).waitFor()
  await view.getByText(/Below the minimum/).waitFor()
  await view.getByText(/Rules at initial severity/).click()
  await view.locator('details').getByText('Excluded', { exact: true }).waitFor()
  await layout(page, 'notification-review')
  const linked = view.locator('[data-case-entry]').first()
  await linked.focus()
  await page.keyboard.press('Enter')
  await page
    .getByRole('dialog')
    .getByRole('heading', { name: /Training · Sign-in refusals/ })
    .waitFor()
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'detached' })
  assert.ok(await linked.evaluate((el) => el === document.activeElement))
  assert.deepEqual(plan.writes, [])
  // Editing and then restoring a setting does not revive an old review.
  await threshold.selectOption('medium')
  await view.waitFor({ state: 'detached' })
  await threshold.selectOption('high')
  assert.ok(await save.isDisabled())
  await threshold.selectOption('medium')
  await preview.click()
  await view.waitFor()
  assert.deepEqual(await view.locator('.svc-facts dd').allTextContents(), ['2 / 4', '1 / 1', '4 / 256'])
  assert.equal(model.deliveries.length, 0)
  await save.click()
  await page.getByText(/Routing on/).waitFor()
  assert.deepEqual(plan.writes, [{ ...selection, min_severity: 'medium', revision }])
  assert.equal(model.deliveries.length, 0)
  assert.ok(await save.isDisabled())
  assert.equal(await view.count(), 0)
  await pick(page, 'Send test notification').click()
  await page.getByText(/Test queued/).waitFor()
  assert.equal(model.deliveries.length, 1)
  assert.equal(model.deliveries[0].kind, 'test')
  const status = page.locator('[data-test-delivery]')
  await status.getByText('Test · Accepted by channel', { exact: true }).waitFor()
  await status.getByText(/does not confirm that a person read the message/).waitFor()
  assert.equal(await status.locator('time').getAttribute('datetime'), model.deliveries[0].accepted_at)
  const lookup = page.locator('[data-test-delivery] + .svc-inbox-lookup')
  await lookup.locator('summary').click()
  assert.equal(
    await lookup.locator('pre').first().textContent(),
    'sh one-site.sh receipt ' + model.deliveries[0].id,
  )
  assert.equal(plan.writes.length, 1)
  assert.ok(
    !(await page.evaluate(
      (key) =>
        location.href.includes(key) ||
        [localStorage, sessionStorage].some((store) =>
          JSON.stringify(Object.entries(store)).includes(key),
        ),
      revision,
    )),
  )
  // The synthetic fixture deliberately shares its receiver and history
  // between services. Only the service that sent the test owns the receipt.
  await page.getByRole('combobox', { name: 'Service', exact: true }).selectOption('second')
  await pick(page, 'Notifications').click()
  await page.locator('[data-delivery-id="' + model.deliveries[0].id + '"]').waitFor()
  assert.equal(await status.count(), 0)
  assert.equal(await page.getByText(/Test queued/).count(), 0)
  await page.close()
}

export async function notificationConflict(ctx, { open, pick }) {
  const { page, model } = await open(ctx)
  const plan = setup(model)
  await pick(page, 'Notifications').click()
  const preview = pick(page, 'Preview route')
  const save = pick(page, 'Save route')
  const view = receipt(page)
  await page.getByRole('checkbox', { name: 'Send incident updates' }).check()
  plan.patch = { workspace: 'svc-other' }
  await preview.click()
  await page.getByText(/Settings changed or could not be verified/).waitFor()
  assert.equal(await view.count(), 0)
  assert.ok(await save.isDisabled())
  plan.patch = {}
  await preview.click()
  await view.waitFor()
  const submitted = []
  model.conflict = (name, body) => {
    if (name !== path + '/configure') return false
    submitted.push(body)
    return true
  }
  await save.click()
  await page.getByText(/Preview the route again/).waitFor()
  assert.deepEqual(submitted, [{ ...selection, revision }])
  assert.ok(await save.isDisabled())
  assert.equal(await view.count(), 0)
  assert.equal(model.route.enabled, false)
  model.conflict = undefined
  plan.revision = nextRevision
  await preview.click()
  await view.waitFor()
  model.interrupt = (name) => name === path + '/configure'
  await save.click()
  await page.getByText(/could not confirm the result/).waitFor()
  await page.getByText(/Routing on/).waitFor()
  assert.ok(await save.isDisabled())
  assert.deepEqual(plan.writes, [{ ...selection, revision: nextRevision }])
  assert.equal(model.deliveries.length, 0)
  await page.close()

  const readOnly = await open(ctx, { role: 'analyst', profile: 'team' })
  await pick(readOnly.page, 'Notifications').click()
  await readOnly.page.getByText(/New incident deliveries paused/).waitFor()
  assert.equal(await pick(readOnly.page, 'Preview route').count(), 0)
  assert.equal(await pick(readOnly.page, 'Save route').count(), 0)
  assert.equal(await pick(readOnly.page, 'Send test notification').count(), 0)
  assert.ok(!readOnly.model.calls.some((c) => c.body))
  await readOnly.page.close()
}

export async function notificationPause(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { lang: 'ru', width: 390, theme: 'light' })
  model.route.enabled = true
  const plan = setup(model)
  plan.patch = { pending: 256, waiting: 7, sending: 1, reviewed: 100, truncated: true }
  await page.getByRole('combobox', { name: 'Раздел сервиса', exact: true }).selectOption('notifications')
  const view = page.getByRole('region', { name: 'Предпросмотр маршрута', exact: true })
  const preview = pick(page, 'Проверить условия')
  const save = pick(page, 'Сохранить маршрут')
  await page.getByRole('checkbox', { name: 'Отправлять изменения по инцидентам' }).uncheck()
  await preview.click()
  await view.getByText(/Начатые отправки могут завершиться/).waitFor()
  await view.getByText(/Очередь заполнена/).waitFor()
  await view.getByText(/последние 100/).waitFor()
  assert.deepEqual(await view.locator('.svc-facts dd').allTextContents(), [
    '0 / 99',
    '0 / 1',
    '256 / 256',
  ])
  assert.deepEqual(plan.compares, [initial])
  assert.equal(model.route.enabled, true)
  await layout(page, 'notification-pause-ru')
  // A poll changing the current route invalidates a preview without a write.
  model.route.min_severity = 'medium'
  await pick(page, 'Обновить сервисы').click()
  await page.getByText(/Условия изменились или не подтверждены/).waitFor()
  assert.ok(await save.isDisabled())
  assert.equal(await view.count(), 0)
  model.route.min_severity = 'high'
  await pick(page, 'Обновить сервисы').click()
  await page.getByText(/Маршрутизация включена.*Только высокая/).waitFor()
  assert.ok(await save.isDisabled())
  assert.equal(await view.count(), 0)
  plan.patch = {
    pending: 0,
    waiting: 0,
    sending: 0,
    reviewed: 0,
    eligible: 0,
    training: 0,
    eligible_training: 0,
    examples: [],
  }
  await preview.click()
  await view.getByText(/За последние сутки/).waitFor()
  assert.deepEqual(await view.locator('.svc-facts dd').allTextContents(), ['—', '0 / 256'])
  await save.click()
  await page.getByText(/Доставка новых инцидентов на паузе/).waitFor()
  assert.deepEqual(plan.writes, [{ ...initial, revision }])
  assert.equal(model.deliveries.length, 0)
  await page.close()
}
