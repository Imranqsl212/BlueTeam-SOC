import assert from 'node:assert/strict'
import { timed } from './services-availability.mjs'

const proposed = ['/api/items/{id}', '/orders/:order']
const panel = (page) => page.locator('.svc-routes')
const field = (page) => panel(page).locator('textarea')
const consent = (page) => panel(page).getByRole('checkbox')
const view = async (page, pick, section = 'Infrastructure') => pick(page, section).click()

// Mirror the append-only contract without network access or real operations.
// Keep approvals in this page's fixture only.
function plans(model) {
  const base = model.data
  const state = { previews: 0, applies: 0 }
  model.data = (path, params, body) => {
    const match = path.match(/^\/services\/([^/]+)\/routes\/(preview|apply)$/)
    if (!match) return base(path, params, body)
    const service = model.services.find((s) => s.id === match[1])
    assert.ok(service)
    assert.deepEqual([...params.keys()], [])
    model.calls.push({ path, params: {}, body })
    if (match[2] === 'preview') {
      assert.deepEqual(Object.keys(body), ['add'])
      const plan = {
        service: service.id,
        environment: service.environment,
        current: [...service.routes],
        add: body.add,
        preview_id: (++state.previews).toString(16).padStart(64, '0'),
        generated_at: '2026-01-14T12:00:00.123456789Z',
        expires_at: '2026-01-14T12:05:00.123456789Z',
        readers: service.sources
          .filter(
            (s) =>
              ['app', 'nginx'].includes(s.format) &&
              s.status !== 'revoked' &&
              !s.id.startsWith('example-'),
          )
          .map((s) => ({ id: s.id, format: s.format, mode: s.mode, paused: s.status === 'paused' }))
          .reverse(),
      }
      state.plan = plan
      return state.alter ? state.alter(plan) : plan
    }
    const plan = state.plan
    assert.ok(plan)
    assert.deepEqual(body, { add: plan.add, preview_id: plan.preview_id, confirm: true })
    assert.equal(service.id, plan.service)
    state.applies++
    state.plan = undefined
    service.routes.push(...body.add)
    return service
  }
  return state
}

async function compare(page, pick, add = proposed) {
  await pick(page, 'Add route templates').click()
  await field(page).fill(add.join('\n'))
  await pick(page, 'Compare templates').click()
  await consent(page).waitFor()
  assert.ok(!(await consent(page).isChecked()))
  assert.ok(await pick(page, 'Confirm route additions').isDisabled())
}

export async function routeApproval(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'admin', fleet: true })
  const state = plans(model)
  const shop = model.services[0]
  const original = shop.routes.slice()
  shop.sources[0].status = 'paused'
  Object.assign(shop.sources[1], { mode: 'import', status: 'imported' })
  await pick(page, 'Refresh services').click()
  await view(page, pick)
  const toggle = pick(page, 'Add route templates')
  await toggle.focus()
  await page.keyboard.press('Enter')
  await field(page).waitFor()
  assert.ok(await field(page).evaluate((n) => n === document.activeElement))
  for (const bad of ['/', 'path', '/search?x=1', '/item\n/item']) {
    await field(page).fill(bad)
    await panel(page).getByRole('alert').waitFor()
    assert.ok(await pick(page, 'Compare templates').isDisabled())
  }
  assert.equal(state.previews, 0)
  await field(page).fill(proposed.join('\n'))
  await pick(page, 'Compare templates').click()
  const review = page.locator('.svc-route-review')
  await review.getByText('app · Application · Import', { exact: true }).waitFor()
  await review.getByText('nginx · Nginx · Live · paused', { exact: true }).waitFor()
  await review.getByText(/Previously rejected rows/).waitFor()
  assert.deepEqual(
    model.calls.filter((c) => c.body).map((c) => c.body),
    [{ add: proposed }],
  )
  assert.equal(await page.getByText(state.plan.preview_id, { exact: false }).count(), 0)
  await consent(page).check()
  await field(page).fill('/different')
  assert.equal(await consent(page).count(), 0)
  assert.equal(await pick(page, 'Confirm route additions').count(), 0)
  await field(page).press('Escape')
  assert.ok(await toggle.evaluate((n) => n === document.activeElement))
  await compare(page, pick)
  await layout(page, 'routes-reviewed')
  await consent(page).check()
  await pick(page, 'Confirm route additions').click()
  await page.getByText(/Route templates added for future/).waitFor()
  await page.getByText(proposed[1], { exact: true }).first().waitFor()
  assert.deepEqual(shop.routes, [...original, ...proposed])
  assert.equal(state.applies, 1)
  assert.equal(await consent(page).count(), 0)
  assert.deepEqual(
    model.calls.filter((c) => c.body).map((c) => c.path),
    ['/services/shop/routes/preview', '/services/shop/routes/preview', '/services/shop/routes/apply'],
  )
  await page.close()
}

export async function routeScope(ctx, { open, pick }) {
  const { page, model } = await open(ctx, { role: 'local', fleet: true })
  const state = plans(model)
  const change = page.getByRole('combobox', { name: 'Service', exact: true })
  await view(page, pick)
  await compare(page, pick)
  await consent(page).check()
  await change.selectOption('second')
  await view(page, pick)
  await pick(page, 'Add route templates').waitFor()
  assert.equal(await field(page).count(), 0)
  assert.equal(await consent(page).count(), 0)
  await change.selectOption('shop')
  await view(page, pick)
  await pick(page, 'Add route templates').click()
  assert.equal(await field(page).inputValue(), '')
  await pick(panel(page), 'Cancel').click()

  const changed = page.getByText(/service, readers or approval changed/)
  state.alter = (plan) => ({ ...plan, environment: 'unrelated', current: ['/foreign'] })
  await pick(page, 'Add route templates').click()
  await field(page).fill('/new')
  await pick(page, 'Compare templates').click()
  await changed.waitFor()
  assert.equal(await page.getByText('/foreign').count(), 0)
  assert.equal(await consent(page).count(), 0)
  await pick(page, 'Refresh route list').click()
  state.alter = undefined
  await compare(page, pick)
  await consent(page).check()
  model.services[0].sources[0].status = 'paused'
  await pick(page, 'Refresh services').click()
  await changed.waitFor()
  assert.equal(await pick(page, 'Confirm route additions').count(), 0)
  await pick(page, 'Refresh route list').click()
  await compare(page, pick)
  await consent(page).check()
  let conflicts = 0
  model.conflict = (path) => {
    if (path.endsWith('/routes/apply')) {
      conflicts++
      return true
    }
    return false
  }
  await pick(page, 'Confirm route additions').click()
  await changed.waitFor()
  assert.equal(await pick(page, 'Confirm route additions').count(), 0)
  assert.equal(conflicts, 1)
  assert.equal(state.applies, 0)
  await pick(page, 'Refresh route list').click()
  model.conflict = undefined
  await compare(page, pick)
  await consent(page).check()
  model.interrupt = (path) => path.endsWith('/routes/apply')
  await pick(page, 'Confirm route additions').click()
  await page.getByText(/save was not confirmed/).waitFor()
  await page.getByText(proposed[1], { exact: true }).first().waitFor()
  assert.equal(await pick(page, 'Confirm route additions').count(), 0)
  assert.equal(await page.getByText(/Route templates added for future/).count(), 0)
  assert.equal(state.applies, 1)
  await page.close()
}

export async function routeLimits(ctx, { open, pick, layout }) {
  for (const [role, fleet] of [
    ['admin', false],
    ['viewer', true],
    ['analyst', true],
  ]) {
    const { page, model } = await open(ctx, { role, fleet })
    await view(page, pick)
    await page.getByRole('article', { name: 'nginx', exact: true }).waitFor()
    assert.equal(await pick(page, 'Add route templates').count(), 0)
    assert.equal(model.calls.filter((c) => c.body).length, 0)
    await page.close()
  }
  await timed(ctx, async (isolated) => {
    const { page, model } = await open(isolated, {
      role: 'admin',
      fleet: true,
      lang: 'ru',
      theme: 'light',
      width: 390,
    })
    const state = plans(model)
    const shop = model.services[0]
    shop.routes = Array.from({ length: 31 }, (_, i) => '/v1/' + i)
    shop.sources = []
    await pick(page, 'Обновить сервисы').click()
    await page.locator('.svc-tools select').selectOption('infrastructure')
    const toggle = pick(page, 'Добавить шаблоны маршрутов')
    await toggle.click()
    await field(page).fill(proposed.join('\n'))
    await panel(page)
      .getByText(/Можно добавить шаблонов/)
      .waitFor()
    assert.ok(await pick(page, 'Сравнить шаблоны').isDisabled())
    const last = '/' + 'a'.repeat(95)
    await field(page).fill(last)
    await pick(page, 'Сравнить шаблоны').click()
    await panel(page)
      .getByText(/Источники HTTP ещё не подключены/)
      .waitFor()
    await consent(page).check()
    await layout(page, 'routes-capacity-ru')
    await page.clock.fastForward(301000)
    await panel(page)
      .getByText(/Время подтверждения истекло/)
      .waitFor()
    assert.equal(await pick(page, 'Подтвердить добавление').count(), 0)
    assert.equal(state.applies, 0)
    await pick(page, 'Сравнить шаблоны').click()
    await consent(page).waitFor()
    assert.ok(!(await consent(page).isChecked()))
    await consent(page).check()
    await pick(page, 'Подтвердить добавление').click()
    await panel(page)
      .getByText(/Шаблоны добавлены для новых/)
      .waitFor()
    await toggle.waitFor({ state: 'detached' })
    assert.equal(shop.routes.length, 32)
    assert.equal(state.previews, 2)
    assert.equal(state.applies, 1)
    await page.close()
  })
}
