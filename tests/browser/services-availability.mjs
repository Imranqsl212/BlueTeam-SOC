import assert from 'node:assert/strict'

const now = '2026-01-14T12:00:00Z'
const check = {
  service: 'shop',
  environment: 'production',
  source: 'shop-ready',
  resource: 'app-node',
  format: 'availability',
  via: 'local-check',
  lab: false,
}
const second = { ...check, source: 'next-ready' }
const registration = {
  id: check.source,
  format: check.format,
  resource: check.resource,
  mode: 'live',
  trusted_request_id: false,
  confirm_local_check: true,
}
const ready = {
  source_id: check.source,
  status: 'up',
  reason: '',
  checked_at: now,
  last_ok_at: now,
  http_status: 204,
  latency_ms: 8,
  failures: 0,
  interval_seconds: 30,
}
function monitor(model) {
  const shop = model.services[0]
  const source = {
    ...shop.sources[0],
    id: check.source,
    format: check.format,
    resource: check.resource,
    trusted_request_id: false,
    version: 'availability/1',
  }
  shop.sources.push(source)
  shop.availability = { ...ready }
  return { source, shop }
}
const writes = (model) => model.calls.filter((c) => c.body)
const agree = (page) => page.getByRole('checkbox', { name: /I have permission/ })
const authorize = (page) => page.getByRole('checkbox', { name: /I authorize the recurring/ })

// Isolate simulated clock changes from every other browser journey. Deliberately
// keep the client's wall clock years ahead of these synthetic server timestamps.
export async function timed(ctx, exercise) {
  const isolated = await ctx.browser().newContext({ serviceWorkers: 'block', reducedMotion: 'reduce' })
  try {
    await isolated.clock.install({ time: new Date('2032-01-01T00:00:00Z') })
    await exercise(isolated)
  } finally {
    await isolated.close()
  }
}

export async function localSetup(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    role: 'admin',
    fleet: true,
    checks: [check, second],
    width: 390,
  })
  const shop = model.services[0]
  const data = model.data
  model.data = (path, params, body) => {
    const value = data(path, params, body)
    if (body && path.endsWith('/sources')) {
      value.checked_at = ''
      shop.availability = {
        ...ready,
        status: 'waiting',
        checked_at: '',
        last_ok_at: '',
        http_status: 0,
        latency_ms: 0,
      }
    }
    if (path.endsWith('/resume')) {
      value.status = 'waiting'
      value.checked_at = ''
      shop.availability = { ...ready, status: 'waiting', checked_at: '', http_status: 0, latency_ms: 0 }
    }
    return value
  }
  await pick(page, 'Add local check').click()
  const format = page.getByRole('radio', { name: /Local application check/ })
  assert.ok(await format.isChecked())
  const access = page.getByRole('combobox', { name: 'What can you access?' })
  assert.ok(await access.isDisabled())
  assert.deepEqual(await access.locator('option').allTextContents(), ['Approved local check'])
  await pick(page, 'Review connection').click()
  await page.getByText('X-Blue-SOC-Service: svc-lab/shop/production').waitFor()
  assert.equal(await page.locator('input[type=file], input[type=url], input[type=number]').count(), 0)
  assert.equal(await page.getByText(/next-ready/).count(), 0)
  assert.ok(await page.getByLabel('Source ID', { exact: true }).evaluate((n) => n.readOnly))
  assert.ok(await page.getByLabel('Resource alias', { exact: true }).evaluate((n) => n.readOnly))
  const connect = pick(page, 'Connect sources')
  await agree(page).check()
  assert.ok(await connect.isDisabled())
  assert.ok(!(await authorize(page).isChecked()))
  await authorize(page).check()
  assert.ok(await connect.isEnabled())
  await pick(page, 'Back').click()
  await pick(page, 'Review connection').click()
  assert.ok(!(await authorize(page).isChecked()))
  assert.ok(!(await agree(page).isChecked()))
  await authorize(page).check()
  await agree(page).check()
  await layout(page, 'local-check-approval-mobile')
  assert.equal(writes(model).length, 0)
  await connect.click()
  const article = page.getByRole('article', { name: check.source, exact: true })
  const card = article.locator('.svc-local-check')
  await card.getByText('Waiting for the first check', { exact: true }).waitFor()
  assert.deepEqual(
    writes(model).map((c) => c.body),
    [registration],
  )
  assert.equal(await article.locator('input[type=file]').count(), 0)
  assert.equal(await article.getByText(/JSONL/).count(), 0)
  const reader = shop.sources.find((s) => s.id === check.source)
  Object.assign(reader, { accepted: 1, status: 'healthy', first_at: now, last_at: now, checked_at: now })
  shop.availability = { ...ready }
  await pick(page, 'Refresh services').click()
  await card.getByText('Application ready', { exact: true }).waitFor()
  await pick(article, 'Pause checks').click()
  await card.getByText('Checks paused', { exact: true }).waitFor()
  await pick(article, 'Resume').click()
  assert.ok(await pick(article, 'Cancel').evaluate((n) => n === document.activeElement))
  await page.keyboard.press('Escape')
  assert.ok(await pick(article, 'Resume').evaluate((n) => n === document.activeElement))
  assert.equal(writes(model).length, 2)
  await pick(article, 'Resume').click()
  await article.getByText(/waits 30 seconds/).waitFor()
  await pick(article, 'Confirm recurring checks').click()
  await card.getByText('Waiting for a new check', { exact: true }).waitFor()
  await card.getByText('Last confirmed ready · 2026-01-14 12:00:00 UTC').waitFor()
  assert.equal(await card.getByText('Application ready', { exact: true }).count(), 0)
  await pick(article, 'Revoke source').click()
  await pick(article, 'Confirm revocation').click()
  await article.getByText('Revoked', { exact: true }).waitFor()
  await pick(page, 'Add Infrastructure').click()
  await page.getByRole('radio', { name: /Local application check/ }).check()
  const choices = page.getByRole('combobox', { name: 'Service and source' }).locator('option')
  assert.deepEqual(await choices.allTextContents(), ['shop · production · next-ready'])
  assert.deepEqual(
    writes(model)
      .slice(1)
      .map((c) => [c.path.split('/').at(-1), c.body]),
    [
      ['pause', {}],
      ['resume', {}],
      ['revoke', {}],
    ],
  )
  await page.close()
}

export async function localConsent(ctx, { open, pick }) {
  await timed(ctx, async (isolated) => {
    const { page, model } = await open(isolated, {
      role: 'local',
      fleet: true,
      empty: true,
      checks: [check, second],
    })
    const data = model.data
    let available = true
    model.data = (path, params, body) => {
      const result = data(path, params, body)
      if (path === '/services' && !body && !available)
        return { ...result, connectors: result.connectors.filter((c) => c.source !== check.source) }
      return result
    }
    await pick(page, 'Add Infrastructure').click()
    await pick(page, 'Review connection').click()
    const include = page.getByRole('checkbox', { name: /Local application check · shop-ready/ })
    const alternative = page.getByRole('checkbox', { name: /Local application check · next-ready/ })
    const submit = pick(page, 'Connect sources')
    await include.check()
    assert.ok(await alternative.isDisabled())
    await authorize(page).check()
    await agree(page).check()
    await page.getByLabel('Service name', { exact: true }).fill('Store')
    assert.ok(!(await agree(page).isChecked()) && !(await authorize(page).isChecked()))
    await agree(page).check()
    await authorize(page).check()
    await page.getByLabel(/gateway replaces/).check()
    assert.ok(await submit.isDisabled())
    assert.ok(!(await authorize(page).isChecked()))
    await include.uncheck()
    assert.equal(await authorize(page).count(), 0)
    await include.check()
    await agree(page).check()
    await authorize(page).check()
    available = false
    await page.clock.fastForward(13000)
    await page.getByText(/reader list changed/).waitFor()
    assert.ok(await submit.isDisabled())
    available = true
    await page.clock.fastForward(13000)
    await page.getByText(/reader list changed/).waitFor({ state: 'hidden' })
    assert.ok(!(await agree(page).isChecked()) && !(await authorize(page).isChecked()))
    assert.equal(writes(model).length, 0)
    await agree(page).check()
    await authorize(page).check()
    // Lose the response after the simulated store accepted the last binding.
    model.interrupt = (path) => path.endsWith('/sources') && model.services[0]?.sources.length === 2
    await submit.click()
    await page.getByText(/Some registrations succeeded/).waitFor()
    assert.ok(await submit.isDisabled())
    assert.ok(!(await authorize(page).isChecked()))
    const posted = writes(model)
      .filter((c) => c.path.endsWith('/sources'))
      .map((c) => c.body)
    assert.deepEqual(posted, [
      { id: 'nginx', format: 'nginx', mode: 'live', resource: 'nginx-1', trusted_request_id: true },
      registration,
    ])
    assert.equal('confirm_local_check' in writes(model)[0].body, false)
    await page.close()
  })
}

export async function localResults(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    role: 'viewer',
    fleet: true,
    width: 390,
    lang: 'ru',
    theme: 'light',
  })
  const { shop, source } = monitor(model)
  const record = {
    ...model.activity[0],
    id: model.activity[0].id.slice(0, -1) + 'c',
    kind: 'availability',
    ts: now,
    ingested: now,
    attrs: {
      service: shop.id,
      environment: shop.environment,
      reader: 'availability/1',
      resource: source.resource,
      source_id: source.id,
      outcome: 'identity',
      status: 200,
      latency_ms: 9,
    },
  }
  model.activity.push(record)
  const card = page.locator('.svc-local-check')
  const refresh = async () => pick(page, 'Обновить сервисы').click()
  await refresh()
  await card.getByText('Приложение готово', { exact: true }).waitFor()
  assert.equal(await page.locator('.svc-metrics dd').first().textContent(), '1')
  assert.equal(await pick(page, 'Добавить инфраструктуру').count(), 0)
  shop.availability = {
    ...ready,
    last_ok_at: '2026-01-14T11:57:00Z',
    failures: 2,
    status: 'unknown',
    reason: 'identity',
    http_status: 200,
    latency_ms: 9,
  }
  await refresh()
  await card.getByText('Готовность неизвестна').waitFor()
  await card.getByText(/Метка приложения не подтверждена/).waitFor()
  await card.getByText(/Неудачных подряд 2/).waitFor()
  assert.equal(await card.getByText('Приложение готово', { exact: true }).count(), 0)
  await layout(page, 'local-check-identity-ru')
  await pick(card, 'Результаты проверок').click()
  const rows = page.locator('.svc-records li')
  await rows.first().getByText('Метка приложения не подтверждена · 200').waitFor()
  assert.equal(await rows.count(), 1)
  const selection = model.calls.filter((c) => c.path.endsWith('/events')).at(-1)
  assert.equal(selection.params.source_id, check.source)
  assert.equal(selection.params.kind, 'availability')
  await rows.first().getByRole('button').first().click()
  await page
    .locator('.svc-context .svc-values')
    .getByText('Метка приложения не подтверждена', { exact: true })
    .waitFor()
  await page.locator('.svc-context .svc-values').getByText('9 мс', { exact: true }).waitFor()
  assert.equal(
    await page
      .locator('.svc-context')
      .getByText(/healthz|127\.0\.0\.1/)
      .count(),
    0,
  )
  await page.locator('.svc-tools select').selectOption('reports')
  const snapshot = page.getByRole('region', { name: 'Локальная проверка на момент отчёта' })
  await snapshot.getByText('Готовность неизвестна', { exact: true }).waitFor()
  await snapshot.getByText(/Метка приложения не подтверждена/).waitFor()
  assert.equal(await snapshot.getByRole('button').count(), 0)
  await layout(page, 'local-check-snapshot-ru')
  await page.locator('.svc-tools select').selectOption('infrastructure')
  const article = page.getByRole('article', { name: check.source, exact: true })
  await article.getByText('Проверки выполняются').waitFor()
  assert.equal(await pick(article, 'Приостановить проверки').count(), 0)
  assert.equal(await article.locator('input[type=file]').count(), 0)
  await page.getByRole('combobox', { name: 'Сервис', exact: true }).selectOption('second')
  await page.locator('.svc-local-check').waitFor({ state: 'detached' })
  assert.equal(await page.getByText(/shop-ready/).count(), 0)
  assert.equal(writes(model).length, 0)
  await page.close()
}

export async function localFreshness(ctx, { open, pick }) {
  await timed(ctx, async (isolated) => {
    const { page, model } = await open(isolated, { role: 'admin', fleet: true })
    const { shop, source } = monitor(model)
    const refresh = () => pick(page, 'Refresh services').click()
    const card = page.locator('.svc-local-check')
    const success = card.getByText('Application ready', { exact: true })
    const checked = '2026-01-14T11:58:46.500000001Z'
    source.checked_at = checked
    shop.availability = { ...ready, checked_at: checked, last_ok_at: checked }
    await refresh()
    await success.waitFor()
    const reads = () => model.calls.filter((c) => c.path === '/services/shop').length
    const before = reads()
    await page.clock.fastForward(2000)
    // The old reading has expired even before the next service response.
    await card.getByText('Readiness unknown', { exact: true }).waitFor()
    await card.getByText(/75 seconds old/).waitFor()
    assert.equal(reads(), before)
    source.checked_at = now
    shop.availability = {
      ...ready,
      status: 'down',
      reason: 'timeout',
      last_ok_at: checked,
      failures: 2,
      http_status: 0,
      latency_ms: 2000,
    }
    await refresh()
    await card.getByText('Readiness check failed', { exact: true }).waitFor()
    await card.getByText(/No response within 2 seconds/).waitFor()
    shop.availability = { ...ready, status: 'unknown', reason: 'configuration' }
    await refresh()
    await card.getByText(/verify the source binding/).waitFor()
    shop.availability = { ...ready }
    source.status = 'offline'
    await refresh()
    await card.getByText(/Check the source and storage/).waitFor()
    assert.equal(await success.count(), 0)
    source.status = 'healthy'
    await refresh()
    await success.waitFor()
    await pick(page, 'Infrastructure').click()
    const article = page.getByRole('article', { name: check.source, exact: true })
    source.mode = 'import'
    await refresh()
    await article.getByText(/verify the source binding/).waitFor()
    assert.equal(await article.locator('input[type=file]').count(), 0)
    assert.equal(await article.getByText(/JSONL/).count(), 0)
    assert.equal(writes(model).length, 0)
    await page.close()
  })
}

export async function monitorWithoutLogs(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    role: 'admin',
    width: 390,
    empty: true,
    checks: [{ ...check, lab: true }],
  })
  const original = model.data
  model.data = (path, params, body) => {
    const value = original(path, params, body)
    const shop = model.services[0]
    if (path === '/services/shop/sources' && body?.format === 'availability') {
      Object.assign(value, {
        status: 'healthy',
        accepted: 1,
        checked_at: now,
        last_at: now,
        first_at: now,
      })
      shop.availability = { ...ready }
      model.activity.push({
        id: 'a'.repeat(32) + ':svc-' + 'b'.repeat(64),
        workspace: model.state.workspace,
        ts: now,
        ingested: now,
        kind: 'availability',
        source: 'service-journal',
        product: 'bluesoc-service',
        attrs: {
          service: 'shop',
          environment: 'production',
          reader: 'availability/1',
          resource: check.resource,
          source_id: check.source,
          outcome: 'up',
          status: 204,
          latency_ms: 8,
        },
      })
    }
    if (path === '/services/shop/report')
      return {
        ...value,
        traffic: { ...value.traffic, requests: 0, training_requests: 0, success: 0, errors: 0 },
      }
    return value
  }
  await pick(page, 'Add Infrastructure').click()
  await page.getByRole('radio', { name: /Local application check/ }).check()
  await pick(page, 'Review connection').click()
  await authorize(page).check()
  await agree(page).check()
  await pick(page, 'Connect sources').click()
  const connect = pick(page, 'Connect HTTP logs')
  const tools = page.locator('.svc-tools select')
  await connect.waitFor()
  await page.locator('.svc-local-check').getByText('Application ready', { exact: true }).waitFor()
  assert.equal(await pick(page, 'Send test request').count(), 0)
  assert.deepEqual(
    model.services[0].sources.map((s) => s.format),
    ['availability'],
  )
  await connect.focus()
  await page.keyboard.press('Enter')
  const selected = page.getByRole('radio', { name: /Website · Nginx/ })
  await selected.waitFor()
  assert.ok(await selected.evaluate((n) => n.checked && n === document.activeElement))
  assert.match(
    await page
      .getByRole('combobox', { name: 'Service and source' })
      .locator('option:checked')
      .innerText(),
    /shop · production · nginx/,
  )
  await pick(page, 'Close').click()
  await tools.selectOption('overview')
  await page.getByText('Live readers responding · 0', { exact: true }).waitFor()
  assert.deepEqual(await page.locator('.svc-metrics dd').allTextContents(), Array(5).fill('—'))
  assert.equal(await page.locator('.svc-chart').count(), 0)
  await page.getByText(/no traffic measurement/).waitFor()
  await layout(page, 'local-check-without-logs')
  await tools.selectOption('reports')
  await page.getByText(/Request counts are unavailable/).waitFor()
  await page
    .getByRole('region', { name: 'Local check at report time' })
    .getByText('Application ready', { exact: true })
    .waitFor()
  await tools.selectOption('overview')
  await connect.click()
  await pick(page, 'Review connection').click()
  await agree(page).check()
  await pick(page, 'Connect sources').click()
  await page.getByRole('article', { name: 'nginx', exact: true }).waitFor()
  const edge = model.services[0].sources.find((s) => s.id === 'nginx')
  Object.assign(edge, {
    status: 'quiet',
    accepted: 1,
    first_at: '2026-01-14T09:00:00Z',
    last_at: '2026-01-14T09:00:00Z',
  })
  await pick(page, 'Refresh services').click()
  await tools.selectOption('overview')
  await page.getByText(/Live HTTP readers responding/).waitFor()
  assert.equal(await connect.count(), 0)
  assert.deepEqual(await page.locator('.svc-metrics dd').allTextContents(), ['0', '0', '—', '0', '0'])
  assert.deepEqual(
    writes(model).map((c) => c.path),
    ['/services', '/services/shop/sources', '/services/shop/sources'],
  )
  await page.close()
}

// An optional recurring check for Shop should not be the first choice when
// the operator has a second site ready to connect. Neither path creates a
// binding until its own review is confirmed.
export async function nextSite(ctx, { open, pick }) {
  const { page, model } = await open(ctx, { role: 'admin', checks: [{ ...check, lab: true }] })
  const secondOption = page
    .getByRole('combobox', { name: 'Service', exact: true })
    .locator('option[value="second"]')
  await secondOption.waitFor({ state: 'attached' })
  model.services.splice(1, 1)
  await pick(page, 'Refresh services').click()
  await secondOption.waitFor({ state: 'detached' })
  await pick(page, 'Add Infrastructure').click()
  const application = page.getByRole('radio', { name: /Local application check/ })
  const website = page.getByRole('radio', { name: /Website · Nginx/ })
  const access = page.getByRole('combobox', { name: 'What can you access?' })
  const choice = page.getByRole('combobox', { name: 'Service and source' }).locator('option:checked')
  assert.ok(await website.isChecked())
  assert.ok(await access.isEnabled())
  assert.equal(await access.inputValue(), 'live')
  assert.match(await choice.innerText(), /second · production · nginx/)
  await pick(page, 'Review connection').click()
  assert.equal(await page.getByLabel('Service ID', { exact: true }).inputValue(), 'second')
  await pick(page, 'Close').click()
  await pick(page, 'Add local check').click()
  assert.ok(await application.isChecked())
  assert.ok(await access.isDisabled())
  assert.match(await choice.innerText(), /shop · production · shop-ready/)
  assert.equal(writes(model).length, 0)
  await page.close()
}
