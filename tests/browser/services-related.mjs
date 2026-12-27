// Current cases can cite evidence outside the overview's recent list.
// All case and record identities here are synthetic and scoped to one service.
import assert from 'node:assert/strict'

const cases = '/services/shop/cases'
const events = '/services/shop/events'
const id = (number) => 'case-' + number.toString(16).padStart(24, '0')
const cursor = 'b'.repeat(64)

function relationships(model, count = 1) {
  const event = model.activity[0].id
  const other = model.activity[1].id
  const rows = Array.from({ length: count }, (_, i) => id(i + 1))
  const scenario = { event, other, rows, invalid: false, detached: false, foreign: false }
  const data = model.data
  function copy(seed, index) {
    const key = rows[index]
    const stale = scenario.detached || scenario.foreign
    return {
      ...seed,
      id: key,
      example: false,
      reason: 'Related record ' + (index + 1),
      route: '/api/example-' + (index + 1),
      case: {
        ...seed.case,
        id: key,
        owner: 'duty-' + (index + 1),
        event_ids: stale ? [other] : [event],
        alerts: [{ event_id: stale ? other : event }],
        notes: ['Scoped analyst note ' + (index + 1)],
      },
    }
  }
  model.data = (name, params, body, method) => {
    const result = data(name, params, body, method)
    if (name === events && params.has('context')) {
      const ids = params.get('context') === event ? rows : []
      const related = { case_ids: ids.slice(0, 50), total: ids.length }
      return { ...result, related: scenario.invalid ? { case_ids: ['unknown'], total: 1 } : related }
    }
    if (name === cases && params.has('event_id')) {
      assert.equal(params.get('event_id'), event)
      assert.ok(['all', 'open'].includes(params.get('state')))
      if (params.get('scope') === 'training') return { total: 0, cases: [] }
      if (params.has('cursor')) assert.equal(params.get('cursor'), cursor)
      const offset = params.has('cursor') ? 50 : 0
      const seed = result.cases[0] || data(cases, new URLSearchParams()).cases[0]
      const values = rows.slice(offset, offset + 50).map((_, n) => copy(seed, offset + n))
      return {
        cases: values,
        total: rows.length,
        ...(offset === 0 && rows.length > 50 ? { next: cursor } : {}),
      }
    }
    if (name.startsWith(cases + '/')) {
      const index = rows.indexOf(name.slice(cases.length + 1))
      if (index >= 0) return copy(result, index)
    }
    return result
  }
  return scenario
}
const current = (page, event) => page.locator('[data-event-id="' + event + '"] button')
const linkedRequests = (model) => model.calls.filter((c) => c.path === cases && c.params.event_id)
const focused = async (locator) => {
  await locator.waitFor()
  const target = await locator.elementHandle()
  try {
    await locator.page().waitForFunction((el) => el === document.activeElement, target)
  } finally {
    await target.dispose()
  }
}

export async function referencedIncident(ctx, { open, pick }) {
  const { page, model } = await open(ctx, { role: 'viewer' })
  const ref = relationships(model)
  await pick(page, 'Open logs').click()
  await current(page, ref.event).click()
  const inspect = pick(page, 'Open incident')
  await inspect.press('Enter')
  const dialog = page.getByRole('dialog')
  await dialog.getByText('Scoped analyst note 1', { exact: true }).waitFor()
  assert.equal(model.calls.filter((c) => c.path === cases + '/' + ref.rows[0]).length, 1)
  assert.equal(linkedRequests(model).length, 0)
  assert.equal(await dialog.getByText('Review the correlated pair.', { exact: true }).count(), 0)
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await focused(inspect)
  // An explicit empty list overrides the recent-incident fallback.
  await current(page, ref.other).click()
  await page.getByText(/No current incident cites this record/).waitFor()
  assert.equal(await inspect.count(), 0)
  await current(page, ref.event).click()
  // The case stopped citing this record after the context was read.
  ref.detached = true
  await inspect.click()
  await dialog.getByText(/incident is unavailable/).waitFor()
  assert.ok(!(await dialog.innerText()).includes('Scoped analyst note'))
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

export async function relatedPages(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer' })
  const ref = relationships(model, 51)
  // The full incident queue and record references use independent filters.
  await page.getByRole('button', { name: /^Incidents\s*1$/ }).click()
  const filter = page.getByRole('combobox', { name: 'Case scope' })
  await filter.selectOption('training')
  await pick(page, 'Log Explorer').click()
  const status = page.getByLabel('HTTP status', { exact: true })
  await status.fill('401')
  await pick(page, 'Apply filters').click()
  const row = current(page, ref.event)
  await row.click()
  const panel = page.getByRole('complementary', { name: 'Event context' })
  const expand = pick(panel, 'Related incidents · 51')
  await expand.waitFor()
  assert.equal(linkedRequests(model).length, 0)
  const logs = () => model.calls.filter((c) => c.path === events && !c.params.context)
  const before = logs().length
  await expand.press('Enter')
  const linked = panel.getByRole('region', { name: 'Cases citing this record' })
  await linked.getByText('Matching cases · 51 · Page 1').waitFor()
  assert.equal(await linked.locator('[data-case-entry]').count(), 50)
  assert.deepEqual(linkedRequests(model).at(-1).params, {
    state: 'all',
    scope: 'all',
    event_id: ref.event,
  })
  await linked.getByRole('combobox', { name: 'Incident state' }).selectOption('open')
  await filter.selectOption('service')
  const more = pick(linked, 'More incidents')
  await more.press('Enter')
  await linked.getByText('Matching cases · 51 · Page 2').waitFor()
  assert.deepEqual(linkedRequests(model).at(-1).params, {
    state: 'open',
    scope: 'service',
    event_id: ref.event,
    cursor,
  })
  const last = linked.locator('[data-case-entry="' + ref.rows[50] + '"]')
  await layout(page, 'linked-page-two')
  await last.press('Enter')
  const dialog = page.getByRole('dialog')
  await dialog.getByText('Scoped analyst note 51', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await focused(last)
  assert.equal(await status.inputValue(), '401')
  assert.equal(await row.getAttribute('aria-current'), 'true')
  assert.equal(await filter.inputValue(), 'service')
  assert.equal(logs().length, before)
  const paused = logs().at(-1).params
  await last.press('Enter')
  await pick(dialog, 'Inspect trigger record').press('Enter')
  await panel.locator('.svc-values').getByText(ref.event, { exact: true }).waitFor()
  await pick(panel, 'Back to incident').press('Enter')
  await dialog.getByText('Scoped analyst note 51', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await focused(last)
  await linked.getByText('Matching cases · 51 · Page 2').waitFor()
  assert.equal(await filter.inputValue(), 'service')
  assert.equal(await status.inputValue(), '401')
  assert.equal(await row.getAttribute('aria-current'), 'true')
  assert.deepEqual(logs().at(-1).params, paused)
  assert.deepEqual(linkedRequests(model).at(-1).params, {
    state: 'open',
    scope: 'service',
    event_id: ref.event,
    cursor,
  })
  await pick(linked, 'Previous incidents').press('Enter')
  await linked.getByText('Matching cases · 51 · Page 1').waitFor()
  model.expired = (name, params) => name === cases && params.has('cursor')
  await more.click()
  await linked.getByText(/case list changed/).waitFor()
  assert.equal(await linked.locator('[data-case-entry]').count(), 0)
  await pick(linked, 'Refresh incidents').click()
  await linked.getByText('Matching cases · 51 · Page 1').waitFor()
  assert.deepEqual(linkedRequests(model).at(-1).params, {
    state: 'open',
    scope: 'service',
    event_id: ref.event,
  })
  await linked.getByRole('button').first().focus()
  await page.keyboard.press('Escape')
  await focused(expand)
  assert.equal(await linked.count(), 0)
  await pick(panel, 'Close').click()
  await focused(row)
  await pick(page, 'Resume live').waitFor()
  await page.getByRole('button', { name: /^Incidents\s*1$/ }).click()
  assert.equal(await filter.inputValue(), 'training')
  assert.ok(!page.url().includes(cursor))
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

export async function relatedScope(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { lang: 'ru', theme: 'light', width: 390, role: 'analyst' })
  const ref = relationships(model, 2)
  ref.invalid = true
  await page.locator('.svc-tools select').selectOption('logs')
  await current(page, ref.event).click()
  const panel = page.getByRole('complementary', { name: 'Контекст записи' })
  await panel.getByText(/Не удалось проверить связи/).waitFor()
  assert.equal(await pick(panel, 'Открыть инцидент').count(), 0)
  ref.invalid = false
  ref.foreign = true
  await pick(panel, 'Повторить').click()
  const expand = pick(panel, 'Связанные инциденты · 2')
  await expand.click()
  const linked = panel.getByRole('region', { name: 'Дела со ссылкой на запись' })
  await linked.getByText(/Инциденты недоступны/).waitFor()
  assert.equal(await linked.locator('[data-case-entry]').count(), 0)
  ref.foreign = false
  await pick(linked, 'Повторить').click()
  await linked.getByText('Дел в выборке · 2 · Страница 1').waitFor()
  await layout(page, 'linked-mobile-ru')
  await linked.getByRole('combobox', { name: 'Тип данных' }).selectOption('training')
  await linked.getByText(/В выборке нет инцидентов/).waitFor()
  await current(page, ref.other).click()
  await panel.getByText(/Сейчас ни один инцидент/).waitFor()
  assert.equal(await panel.locator('[data-case-entry]').count(), 0)
  await current(page, ref.event).click()
  await expand.waitFor()
  assert.equal(await expand.getAttribute('aria-expanded'), 'false')
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}
