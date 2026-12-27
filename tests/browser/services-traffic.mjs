import assert from 'node:assert/strict'

export async function intervalNavigation(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer', width: 390 })
  const original = model.data
  let step = 0
  let truncated = false
  const training = {
    ...model.activity[0],
    attrs: { ...model.activity[0].attrs, source_id: 'example-nginx', status: 200 },
  }
  training.id = training.id.slice(0, -1) + '9'
  model.activity.push(training)
  model.services[0].sources.push({
    ...model.services[0].sources[0],
    mode: 'import',
    id: 'example-nginx',
    status: 'imported',
  })
  model.data = (path, params, body) => {
    const value = original(path, params, body)
    if (path !== '/services/shop' || body) return value
    const ms = Date.parse('2026-01-14T11:45:00Z') + ++step * 1000
    const time = (n) => new Date(ms + n).toISOString()
    const buckets = Array.from({ length: 30 }, (_, i) => ({
      from: time(i * 30000),
      to: time((i + 1) * 30000 - 1).replace('999Z', '999999999Z'),
      requests: i % 4 || i === 0 ? 1 : 0,
      errors: 0,
      limited: 0,
    }))
    const requests = buckets.reduce((sum, row) => sum + row.requests, 0)
    const success = model.activity.filter((event) => event.attrs.status === 200).length
    return {
      ...value,
      from: buckets[0].from,
      to: buckets.at(-1).to,
      buckets,
      truncated,
      traffic: {
        ...value.traffic,
        requests,
        training_requests: 1,
        success,
        by_status: { 200: success, 401: requests - success },
      },
    }
  }
  const toolbar = page.getByRole('toolbar', { name: /Requests per interval/ })
  const bars = toolbar.getByRole('button')
  await pick(page, 'Refresh services').click()
  await bars.nth(4).waitFor()
  assert.ok(await bars.evaluateAll((nodes) => nodes.every((n) => n.getBoundingClientRect().width >= 24)))
  assert.equal(await toolbar.locator('button[tabindex="0"]').count(), 1)
  await page.getByText(/No independent check/).waitFor()
  await layout(page, 'traffic-keyboard')
  model.activity[0].attrs.status = 200
  await pick(page, 'Refresh services').click()
  await page.getByText(/A live reader recorded a 2xx/).waitFor()
  model.services[0].sources[0].status = 'paused'
  await pick(page, 'Refresh services').click()
  await page.getByText(/Some HTTP readers are unavailable/).waitFor()
  await page.getByText(/No independent check/).waitFor()
  truncated = true
  await pick(page, 'Refresh services').click()
  await page.getByText(/Partial sample/).waitFor()
  assert.equal(await page.locator('.svc-metrics dd').nth(1).textContent(), '—')
  await bars.first().focus()
  await page.keyboard.press('End')
  await page.keyboard.press('ArrowLeft')
  const index = (await bars.count()) - 2
  const previous = await bars.nth(index).getAttribute('aria-label')
  assert.ok(await bars.nth(index).evaluate((n) => n === document.activeElement))
  // A moving service window replaces the interval bounds on every update.
  // Trigger the same read while keeping keyboard focus on the chart.
  await pick(page, 'Refresh services').evaluate((el) => el.click())
  await page.waitForFunction(
    ({ index, previous }) =>
      document.querySelectorAll('.svc-chart button')[index]?.getAttribute('aria-label') !== previous,
    { index, previous },
  )
  assert.ok(await bars.nth(index).evaluate((n) => n === document.activeElement))
  await page.keyboard.press('End')
  const count = await bars.count()
  await page.setViewportSize({ width: 320, height: 740 })
  await page.waitForFunction((n) => document.querySelectorAll('.svc-chart button').length < n, count)
  assert.ok(await bars.last().evaluate((n) => n === document.activeElement))
  await page.keyboard.press('Home')
  assert.ok(await bars.first().evaluate((n) => n === document.activeElement))
  const first = await page.locator('.svc-axis time').first().getAttribute('datetime')
  await page.keyboard.press('Enter')
  await pick(page, 'Resume live').waitFor()
  await page.locator('.svc-records li').first().waitFor()
  const selection = model.calls.filter((c) => c.path.endsWith('/events')).at(-1)
  assert.equal(selection.params.from, first)
  assert.match(selection.params.to, /\.999999999Z$/)
  assert.equal(
    model.calls.some((c) => c.body),
    false,
  )
  await page.close()
}

export async function setupInstructions(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'admin', fleet: true })
  const nginx = model.services[0].sources[0]
  nginx.status = 'offline'
  nginx.reason = 'reader_unavailable'
  await pick(page, 'Refresh services').click()
  await pick(page, 'Infrastructure').click()
  const source = page.getByRole('article', { name: 'nginx', exact: true })
  await source.getByText('Using the Lite VPS kit?').click()
  await source.getByText('./bluesoc-vps diagnose "$site"').waitFor()
  await pick(page, 'Add Infrastructure').click()
  await page.getByRole('radio', { name: /Linux server/ }).check()
  await page.getByRole('combobox', { name: 'What can you access?' }).selectOption('live')
  await pick(page, 'Refresh reader list').click()
  await page.getByText('Prepare a live reader').click()
  await page.getByText(/inputs\/linux\.jsonl/).waitFor()
  await page.getByText('--local-agent', { exact: true }).waitFor()
  await page.getByText('fleet-site', { exact: true }).waitFor()
  await layout(page, 'linux-reader-guide')
  await page.getByRole('radio', { name: /Website · Nginx/ }).check()
  await page.getByRole('combobox', { name: 'What can you access?' }).selectOption('import')
  await pick(page, 'Review connection').click()
  await page.getByRole('heading', { name: 'Approved route templates' }).waitFor()
  await page.getByText('/api/orders', { exact: true }).waitFor()
  await pick(page, 'Close').click()
  await page.getByRole('combobox', { name: 'Service', exact: true }).selectOption('second')
  await pick(page, 'Active protection').click()
  await page.getByText('How to verify a gateway in the private lab').click()
  await page.getByText('make protection-lab', { exact: true }).waitFor()
  await page.getByText('make protection-lab-stop', { exact: true }).waitFor()
  assert.equal(await pick(page, 'Propose limit').count(), 0)
  assert.equal(
    model.calls.some((c) => c.body),
    false,
  )
  await page.close()
}

export async function serviceIdentity(ctx, { open, pick, layout }) {
  for (const [width, lang, theme] of [
    [390, 'ru', 'light'],
    [1920, 'en', 'dark'],
  ]) {
    const { page, model } = await open(ctx, { width, lang, theme })
    const shop = model.services[0]
    shop.name = (lang === 'ru' ? 'М' : 'W').repeat(80)
    shop.domain = ['a'.repeat(63), 'b'.repeat(63), 'c'.repeat(63), 'd'.repeat(56), 'test'].join('.')
    shop.owner = (lang === 'ru' ? 'Я' : 'T').repeat(64)
    assert.equal(shop.domain.length, 253)
    await pick(page, lang === 'ru' ? 'Обновить сервисы' : 'Refresh services').click()
    const identity = page.locator('.svc-identity')
    const summary = identity.locator('summary')
    await summary.waitFor()
    assert.match(await page.locator('.svc-head p').first().innerText(), /shop · production/)
    assert.equal(await page.locator('h1').first().textContent(), shop.name)
    const rect = await summary.boundingBox()
    assert.ok(rect.height >= 40 && rect.y + rect.height <= 220)
    await summary.focus()
    await page.keyboard.press('Enter')
    await identity.locator('dd').last().waitFor()
    assert.deepEqual(await identity.locator('dd').allTextContents(), [
      shop.name,
      shop.domain,
      shop.owner,
    ])
    await layout(page, 'identity-' + lang)
    await page.keyboard.press('Enter')
    assert.ok(await summary.evaluate((el) => document.activeElement === el))
    assert.equal(await identity.evaluate((el) => el.open), false)
    assert.ok(!model.calls.some((call) => call.body))
    await page.close()
  }
}
