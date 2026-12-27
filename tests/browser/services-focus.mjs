// Verify the focused controls after React has remounted an evidence origin.
// Every navigation uses keyboard events, including the native modal Escape.
import assert from 'node:assert/strict'

async function press(page, target) {
  await target.focus()
  await page.keyboard.press('Enter')
}

async function focused(page, target) {
  await target.waitFor()
  const handle = await target.elementHandle()
  try {
    await page.waitForFunction((el) => {
      if (el !== document.activeElement) return false
      const rect = el.getBoundingClientRect()
      return rect.bottom > 0 && rect.top < innerHeight && rect.width > 0
    }, handle)
  } finally {
    await handle.dispose()
  }
}

async function visibleClose(dialog) {
  const visible = await dialog.evaluate((dialog) => {
    dialog.scrollTop = dialog.scrollHeight
    const button = dialog.querySelector('header button').getBoundingClientRect()
    const bounds = dialog.getBoundingClientRect()
    return button.top >= bounds.top && button.bottom <= bounds.bottom
  })
  assert.equal(visible, true)
}

export async function keyboardTriage(ctx, { open, pick }) {
  for (const width of [390, 1366]) {
    const { page, model } = await open(ctx, { role: 'viewer', width })
    await page.setViewportSize({ width, height: width > 400 ? 768 : 844 })
    const incident = pick(page, 'Open incident')
    const trigger = pick(page, 'Inspect trigger record')
    const dialog = page.getByRole('dialog')
    const row = page.locator('.svc-records li button').first()
    const context = page.getByRole('complementary', { name: 'Event context' })
    const close = async () => {
      await page.keyboard.press('Escape')
      await dialog.waitFor({ state: 'hidden' })
    }
    await press(page, incident)
    await focused(page, pick(dialog, 'Close'))
    await trigger.waitFor()
    await visibleClose(dialog)
    await close()
    await focused(page, incident)
    await press(page, incident)
    await press(page, trigger)
    await focused(page, context)
    await context.locator('.svc-values').waitFor()
    await page.keyboard.press('Escape')
    await trigger.waitFor()
    await focused(page, pick(dialog, 'Close'))
    await visibleClose(dialog)
    await close()
    await focused(page, incident)

    await press(page, pick(page, 'Open logs'))
    await press(page, row)
    await focused(page, context)
    await page.keyboard.press('Escape')
    await focused(page, row)
    await press(page, row)
    await press(page, incident)
    await trigger.waitFor()
    await close()
    await focused(page, incident)
    await press(page, incident)
    await press(page, pick(dialog, 'Incident report'))
    const title = page.getByRole('heading', { name: 'Incident report', exact: true })
    await focused(page, title)
    await press(page, page.getByText(/Evidence references/))
    const reference = page.locator('[data-report-entry]').last()
    await press(page, reference)
    await focused(page, context)
    await page.keyboard.press('Escape')
    await focused(page, reference)
    assert.equal(model.calls.filter((c) => c.path.endsWith('/report')).length, 1)
    assert.ok(!model.calls.some((c) => c.body))
    await page.close()
  }
}

// Simulate the independently scrolling shell and a long case. The selected
// log row differs from the exact supporting record inspected in the dialog.
export async function evidenceReturn(ctx, { open, pick }) {
  const { page, model } = await open(ctx, { role: 'viewer' })
  await page.setViewportSize({ width: 1366, height: 768 })
  await page.locator('#main').evaluate((el) => {
    el.style.height = '100dvh'
  })
  const data = model.data
  const base = model.state.cases[0]
  let version = base.version
  const rows = Array.from({ length: 42 }, (_, i) => {
    const template = model.activity[i % 2]
    return { ...template, id: template.id.slice(0, -64) + (i + 1).toString(16).padStart(64, '0') }
  })
  const file = () => ({ ...base, event_ids: rows.map((r) => r.id), version })
  model.activity.splice(0, model.activity.length, ...rows)
  model.data = (name, params, body) => {
    const result = data(name, params, body)
    if (name === '/services/shop') return { ...result, cases: [{ ...result.cases[0], case: file() }] }
    if (name === '/services/shop/cases/' + base.id) return { ...result, case: file() }
    if (name === '/services/shop/events' && params.has('context'))
      return { ...result, events: rows.filter((r) => r.id === params.get('context')) }
    return result
  }
  const dialog = page.getByRole('dialog')
  const route = page.getByRole('combobox', { name: 'Route', exact: true })
  const status = page.getByLabel('HTTP status', { exact: true })
  const incident = pick(page, 'Open incident')
  const context = page.locator('.svc-context .svc-values')
  const record = page.locator('.svc-records li button').nth(20)
  const group = dialog.getByText(/Supporting events/)
  const evidence = dialog.getByRole('button', { name: rows[33].id, exact: true })
  const scroll = (locator) => locator.evaluate((el) => el.scrollTop)
  const main = page.locator('#main')
  await pick(page, 'Log Explorer').click()
  await route.selectOption('/api/login')
  await status.fill('401')
  await pick(page, 'Apply filters').click()
  await pick(page, 'Pause live updates').click()
  await record.click()
  await context.getByText(rows[20].id, { exact: true }).waitFor()
  await press(page, incident)
  await press(page, group)
  const offset = await scroll(main)
  assert.ok(offset > 100)
  await evidence.focus()
  const inside = await scroll(dialog)
  assert.ok(inside > 100)
  await page.keyboard.press('Enter')
  await context.getByText(rows[33].id, { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await focused(page, evidence)
  assert.ok(Math.abs((await scroll(dialog)) - inside) <= 2, 'The disclosure position should be retained')
  await page.waitForFunction(
    (top) => Math.abs(document.getElementById('main').scrollTop - top) <= 2,
    offset,
  )
  await page.keyboard.press('Escape')
  await incident.waitFor()
  await focused(page, incident)
  assert.equal(await record.getAttribute('aria-current'), 'true')
  assert.equal(await status.inputValue(), '401')
  assert.equal(await route.inputValue(), '/api/login')
  await pick(page, 'Resume live').waitFor()
  assert.ok(Math.abs((await scroll(main)) - offset) <= 2, 'The original log position should be retained')
  await press(page, incident)
  await press(page, group)
  await press(page, evidence)
  await context.getByText(rows[33].id, { exact: true }).waitFor()
  version++
  await page.keyboard.press('Escape')
  await group.waitFor()
  await focused(page, pick(dialog, 'Close'))
  assert.equal(await evidence.count(), 0, 'A changed case requires a fresh review')
  assert.ok(!model.calls.some((call) => call.body))
  await page.close()
}
