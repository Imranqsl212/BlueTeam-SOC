import assert from 'node:assert/strict'

const root = '/services/shop'
const reviewed = {
  from: '2026-01-14T11:44:59.123456789Z',
  to: '2026-01-14T11:59:59.123456788Z',
  generated_at: '2026-01-14T11:59:59.123456789Z',
}
const live = { from: '2026-01-14T11:45:00.000000001Z', to: '2026-01-14T12:00:00Z' }
const totals = { decisions: 3, by_action: { block: 2, log: 1 }, by_source: { waf: 2, ratelimit: 1 } }
const filter = (page, label) => page.getByRole('combobox', { name: label, exact: true })
const marker = (row) => 'b'.repeat(32) + ':svc-' + row.toString(16).padStart(64, '0')
const imports = (model) => model.calls.filter((c) => c.path.endsWith('/import'))
const reads = (model) => model.calls.filter((c) => c.path === root + '/report')
const pageParams = (model) =>
  model.calls.filter((c) => c.path.endsWith('/events') && !c.params.context).at(-1).params

function source() {
  return {
    id: 'cloudflare-file',
    format: 'cloudflare',
    mode: 'import',
    resource: 'zone-export',
    trusted_request_id: false,
    accepted: 3,
    status: 'imported',
    duplicates: 0,
    invalid: 0,
    conflicts: 0,
    first_at: '2026-01-14T11:56:05Z',
    last_at: '2026-01-14T11:56:05Z',
    checked_at: '',
    lag_ms: 0,
    version: 'cloudflare/1',
  }
}
function decision(model, service, row, edge_source = 'waf', action = 'block') {
  return {
    id: marker(row),
    workspace: model.state.workspace,
    ts: '2026-01-14T11:56:00.00000000' + row + 'Z',
    ingested: '2026-01-14T11:56:05Z',
    kind: 'edge_decision',
    source: 'service-journal',
    product: 'bluesoc-service',
    attrs: {
      service,
      environment: 'production',
      source_id: 'cloudflare-file',
      resource: 'zone-export',
      reader: 'cloudflare/1',
      action,
      edge_source,
      match_index: row - 1,
    },
  }
}
function project(model) {
  const read = model.data
  const config = { current: totals, report: totals }
  model.services[0].sources.push(source())
  model.activity.push(
    decision(model, 'shop', 1),
    decision(model, 'shop', 2),
    decision(model, 'shop', 3, 'ratelimit', 'log'),
  )
  // A different export also uses the action "log". A WAF link must include kind.
  const other = decision(model, 'shop', 4)
  model.activity.push({
    ...other,
    kind: 'container_log',
    attrs: {
      service: 'shop',
      environment: 'production',
      reader: 'docker/1',
      source_id: 'containers',
      resource: 'containers',
      action: 'log',
    },
  })
  model.services[0].sources.push({
    ...source(),
    format: 'docker',
    id: 'containers',
    resource: 'containers',
    version: 'docker/1',
    accepted: 1,
  })
  model.data = (path, params, body, method) => {
    const raw = read(path, params, body, method)
    if (path === root) return { ...raw, ...live, edge: config.current }
    if (path === root + '/report')
      return {
        ...raw,
        ...reviewed,
        edge: config.report,
        limitations: [...raw.limitations, 'Cloudflare WAF actions are counted separately.'],
        limitation_codes: [...raw.limitation_codes, 'edge_import'],
      }
    return raw
  }
  return config
}

export async function edgeImport(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const t = (en, local) => (ru ? local : en)
    const { page, model } = await open(ctx, {
      empty: true,
      width: 390,
      lang: t('en', 'ru'),
      theme: t('dark', 'light'),
    })
    const review = page.locator('.svc-setup')
    await pick(page, t('Add Infrastructure', 'Добавить инфраструктуру')).press('Enter')
    const access = filter(page, t('What can you access?', 'К чему у вас есть доступ?'))
    assert.equal(await access.inputValue(), 'live')
    await page.getByRole('radio', { name: /Cloudflare Logpush/ }).press('Space')
    assert.ok(await access.isDisabled())
    assert.equal(await access.inputValue(), 'import')
    assert.equal(await access.locator('option').count(), 1)
    const guide = review.locator('.svc-prepare')
    await guide.locator('summary').press('Enter')
    const command = 'bluesoc prepare-export -format cloudflare -file "$PWD/firewall.jsonl.gz"'
    assert.deepEqual(await guide.locator('pre').allTextContents(), [
      command,
      command + ' -out "$PWD/ready.jsonl" -confirm REVIEW_SHA256',
    ])
    await guide
      .getByText(t('docs/service-input-cloudflare.md', 'docs/service-input-cloudflare.ru.md'), {
        exact: true,
      })
      .waitFor()
    await layout(page, t('edge-wizard', 'edge-wizard-ru'))
    await pick(page, t('Review connection', 'Проверить подключение')).press('Enter')
    await review
      .getByText(
        ru ? /В записях Cloudflare нет маршрутов HTTP/ : /Cloudflare records contain no HTTP routes/,
      )
      .waitFor()
    await page.getByLabel(t('Service name', 'Название сервиса'), { exact: true }).fill('Storefront')
    await page.getByLabel(t('Service ID', 'ID сервиса'), { exact: true }).fill('edge')
    await page.getByLabel(t('Resource alias', 'Псевдоним узла'), { exact: true }).fill('zone-export')
    await review
      .getByText(t('Accepted format and data scope', 'Формат и состав данных'), { exact: true })
      .press('Enter')
    const sample = JSON.parse(await review.locator('pre').first().textContent())
    const ts = '2025-11-20T12:20:10.100000009Z'
    const data = JSON.stringify({ ...sample, ts })
    assert.deepEqual(Object.keys(sample), ['action', 'edge_source', 'id', 'kind', 'match_index', 'ts'])
    assert.equal(await review.getByRole('checkbox').count(), 1)
    assert.ok(!model.calls.some((c) => c.body))
    await review.getByRole('checkbox').check()
    await pick(page, t('Register file source', 'Зарегистрировать источник')).press('Enter')
    const file = page.getByLabel(t('Sanitized JSONL', 'Очищенный JSONL'), { exact: true })
    await file.waitFor()
    const { id, format, mode, resource, trusted_request_id } = source()
    assert.deepEqual(model.calls.find((c) => c.path === '/services/edge/sources').body, {
      id,
      format,
      mode,
      resource,
      trusted_request_id,
    })
    const add = (line) =>
      file.setInputFiles({
        name: 'approved.jsonl',
        mimeType: 'application/jsonl',
        buffer: Buffer.from(line),
      })
    const send = pick(page, t('Import reviewed records', 'Импортировать проверенные записи'))
    const consent = page.getByLabel(ru ? /удалил секреты/ : /removed secrets/)
    await add('{"Source":"waf","Action":"block","ClientRequestHost":"private.test"}')
    await page.getByText(ru ? /Проверьте строку 1/ : /Check line 1/).waitFor()
    assert.equal(await send.count(), 0)
    await add(data)
    await consent.check()
    assert.ok(await send.isEnabled())
    await add(data + '\n' + data.replace('"kind":', '"kind":"other","kind":'))
    await page.getByText(ru ? /Проверьте строку 2/ : /Check line 2/).waitFor()
    assert.equal(await send.count(), 0)
    assert.equal(imports(model).length, 0)
    assert.doesNotMatch(await page.locator('body').innerText(), /private\.test/)
    await add(data)
    await send.waitFor()
    assert.ok(await send.isDisabled())
    await consent.check()
    await send.press('Enter')
    await page.getByText(ru ? /Принято 1/ : /Accepted 1/).waitFor()
    assert.equal(imports(model).length, 1)
    assert.deepEqual(imports(model)[0].body, { data })
    assert.doesNotMatch(JSON.stringify(model.calls), /private\.test/)
    const jump = pick(page, t('Open file interval', 'Открыть период файла'))
    await jump.waitFor()
    await page
      .getByText(
        ru ? /Записей из файла нет в этом обзоре/ : /The imported records are outside this preview/,
      )
      .waitFor()
    assert.ok(
      await jump.evaluate((el) => el === document.activeElement),
      'Keyboard focus reaches the file receipt after submission',
    )
    await layout(page, t('edge-imported', 'edge-imported-ru'))
    const activity = { ...decision(model, 'edge', 1), ts }
    model.activity.push(activity)
    await page.keyboard.press('Enter')
    await page.locator('.svc-records li[data-event-id="' + activity.id + '"]').waitFor()
    assert.deepEqual(pageParams(model), { source_id: id, kind: 'edge_decision', from: ts, to: ts })
    assert.equal(imports(model).length, 1)
    await page.close()
  }
}

export async function edgeRecords(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer', profile: 'team', width: 1280 })
  const config = project(model)
  await pick(page, 'Refresh services').click()
  const card = page.locator('.svc-edge')
  await card.locator('summary').press('Enter')
  await card.getByText('Cloudflare · Imported WAF records · 3', { exact: true }).waitFor()
  await page.getByText('Gateway decisions · 1 / 1', { exact: true }).waitFor()
  const http = await page.locator('.svc-metrics dd').allTextContents()
  assert.equal(http[0], '1')
  assert.equal(http[4], '0')
  await layout(page, 'edge-http')
  await card.locator('[data-report-entry="edge:action:log"]').press('Enter')
  await page.getByText('Cloudflare · Log · ratelimit', { exact: true }).first().waitFor()
  assert.deepEqual(pageParams(model), { ...live, kind: 'edge_decision', action: 'log' })
  const rows = page.locator('.svc-records li')
  assert.equal(await rows.count(), 1)
  assert.equal(await rows.first().getAttribute('data-event-id'), marker(3))
  const module = filter(page, 'Cloudflare module')
  await module.selectOption('waf')
  await page.getByLabel('Export action', { exact: true }).fill('block')
  await pick(page, 'Apply filters').press('Enter')
  await rows.nth(1).waitFor()
  assert.deepEqual(pageParams(model), {
    ...live,
    kind: 'edge_decision',
    edge_source: 'waf',
    action: 'block',
  })
  await rows.first().getByRole('button').press('Enter')
  const detail = page.locator('.svc-context')
  await detail.getByText('Cloudflare · Block · waf', { exact: true }).first().waitFor()
  await detail.getByText(/several WAF matches/).waitFor()
  await detail.getByText('Match index', { exact: true }).waitFor()
  const direct = detail.getByRole('link', { name: 'Open record in a new tab' })
  assert.ok(await direct.evaluate((el) => el.getBoundingClientRect().height >= 24))
  await detail.locator('.svc-values').getByText('0', { exact: true }).waitFor()
  assert.equal(await detail.getByText('HTTP latency', { exact: true }).count(), 0)
  await layout(page, 'edge-log')
  config.current = { decisions: 0, by_action: {}, by_source: {} }
  await pick(page, 'Overview').click()
  await pick(page, 'Refresh services').click()
  await card.getByText('Cloudflare · Imported WAF records · 0', { exact: true }).waitFor()
  await card.locator('summary').press('Enter')
  await card.getByText(/No imported Cloudflare records/).waitFor()
  assert.equal(await card.getByRole('button').count(), 0)
  assert.deepEqual(await page.locator('.svc-metrics dd').allTextContents(), http)
  config.current = { ...totals, by_source: { waf: 1 } }
  await pick(page, 'Refresh services').click()
  await page.getByText(/Unable to verify the Cloudflare totals/).waitFor()
  assert.equal(await card.count(), 0)
  await pick(page, 'Overview').click()
  await filter(page, 'Service').selectOption('second')
  await page.getByRole('heading', { name: 'Второй сервис', exact: true }).waitFor()
  assert.equal(await card.count(), 0)
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

async function snapshot(page, button) {
  const output = page.waitForEvent('download')
  await button.press('Enter')
  const file = await output
  try {
    let result = ''
    for await (const chunk of await file.createReadStream()) result += chunk
    return JSON.parse(result)
  } finally {
    await file.delete()
  }
}

export async function edgeReport(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    role: 'viewer',
    profile: 'team',
    width: 390,
    lang: 'ru',
    theme: 'light',
  })
  const config = project(model)
  await pick(page, 'Обновить сервисы').click()
  await page.locator('.svc-edge').waitFor()
  await filter(page, 'Раздел сервиса').selectOption('reports')
  const summary = page.locator('.svc-edge')
  await summary.locator('summary').press('Enter')
  const download = pick(page, 'Скачать отчёт JSON')
  await download.waitFor()
  await page.getByText(/Решения Cloudflare подсчитаны по сохранённым записям импорта/).waitFor()
  const entry = summary.locator('[data-report-entry="edge:edge_source:waf"]')
  await entry.waitFor()
  await layout(page, 'edge-report-mobile')
  await entry.press('Enter')
  const rows = page.locator('.svc-records li')
  await rows.nth(1).waitFor()
  assert.equal(await rows.count(), 2)
  assert.deepEqual(pageParams(model), {
    from: reviewed.from,
    to: reviewed.to,
    kind: 'edge_decision',
    edge_source: 'waf',
  })
  await rows.getByRole('button').first().press('Enter')
  await page
    .locator('.svc-context')
    .getByText('Cloudflare · Блокировка · waf', { exact: true })
    .first()
    .waitFor()
  await page
    .locator('.svc-context')
    .getByText(/Индекс совпадения/)
    .first()
    .waitFor()
  config.report = { decisions: 0, by_source: {}, by_action: {} }
  await pick(page, 'К отчёту').press('Enter')
  await entry.waitFor()
  assert.ok(await entry.evaluate((el) => el === document.activeElement))
  const report = await snapshot(page, download)
  assert.equal(reads(model).length, 1)
  assert.deepEqual(report.edge, totals)
  assert.equal(report.traffic.requests, 1)
  assert.equal(report.to, reviewed.to)
  assert.equal(report.incident, undefined)
  config.report = totals
  const selected = filter(page, 'Область отчёта')
  await selected.selectOption(model.state.cases[0].id)
  await page.getByRole('heading', { name: 'Отчёт по инциденту', exact: true }).waitFor()
  const caseReport = await snapshot(page, download)
  assert.equal(caseReport.incident.id, model.state.cases[0].id)
  assert.deepEqual(caseReport.edge, totals)
  config.report = { ...totals, by_source: { waf: 5 } }
  await pick(page, 'Сформировать заново').click()
  await page.getByText(/Отчёт недоступен в выбранном сервисе/).waitFor()
  assert.equal(await download.count(), 0)
  assert.equal(await summary.count(), 0)
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

export async function edgeOnly(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const { page, model } = await open(ctx, {
      role: 'viewer',
      profile: 'team',
      width: 390,
      lang: ru ? 'ru' : 'en',
      theme: ru ? 'light' : 'dark',
    })
    const config = project(model)
    const action = 'precursorinterstitialpageissuancewithheld'
    const module = 'apishieldsequencemitigation'
    config.current = { decisions: 1, by_action: { [action]: 1 }, by_source: { [module]: 1 } }
    model.services[0].sources = [{ ...source(), status: 'revoked', accepted: 1 }]
    model.activity.splice(0, model.activity.length, decision(model, 'shop', 1, module, action))
    await pick(page, ru ? 'Обновить сервисы' : 'Refresh services').click()
    const card = page.locator('.svc-edge')
    await card.locator('summary').press('Enter')
    await page
      .getByText(ru ? /В Cloudflare один запрос/ : /Cloudflare records can show several rule matches/)
      .waitFor()
    await card.getByText(action, { exact: true }).waitFor()
    await card.getByText(module, { exact: true }).waitFor()
    assert.deepEqual(await page.locator('.svc-metrics dd').allTextContents(), Array(5).fill('—'))
    assert.equal(await page.getByText(/Gateway decisions|Решения шлюза/).count(), 0)
    await layout(page, ru ? 'edge-only-ru' : 'edge-only')
    await card.locator('[data-report-entry="edge:all"]').press('Enter')
    await page.locator('.svc-records li button').first().waitFor()
    assert.deepEqual(pageParams(model), { from: live.from, to: live.to, kind: 'edge_decision' })
    await layout(page, ru ? 'edge-only-log-ru' : 'edge-only-log')
    assert.equal(await page.locator('input[type="file"]').count(), 0)
    assert.ok(!model.calls.some((c) => c.body))
    await page.close()
  }
}

export async function exportIntervals(ctx, { open, pick, layout }) {
  for (const format of ['cloudtrail', 'docker']) {
    const cloud = format === 'cloudtrail'
    const { page, model } = await open(ctx, { role: 'admin', profile: 'team', width: 390 })
    const registered = { ...source(), format, id: 'offline-source', version: format + '/1' }
    model.services[0].sources.push(registered)
    const read = model.data
    let complete = false
    model.data = (path, params, body, method) => {
      const raw = read(path, params, body, method)
      if (!path.endsWith('/import')) return raw
      if (!cloud) return { ...raw, accepted: 2 }
      return {
        ...raw,
        conflicts: 1,
        duplicates: 1,
        issues: complete ? [{ line: 2, kind: 'conflict', message: 'hidden-detail-value' }] : [],
      }
    }
    await pick(page, 'Refresh services').click()
    await filter(page, 'Service tools').selectOption('infrastructure')
    const article = page.getByRole('article', { name: registered.id, exact: true })
    await article.waitFor()
    const file = article.getByLabel('Sanitized JSONL', { exact: true })
    const send = async (data) => {
      await file.setInputFiles({
        name: 'approved.jsonl',
        mimeType: 'application/jsonl',
        buffer: Buffer.from(data),
      })
      await article.getByLabel(/removed secrets/).check()
      await pick(article, 'Import reviewed records').press('Enter')
    }
    const from = '2026-03-10T11:00:09.000000001Z'
    const window = pick(article, 'Open file interval')
    if (cloud) {
      const entry = JSON.stringify({
        eventVersion: '1.10',
        eventID: '07f46df8-e647-47fe-b001-000000000001',
        eventTime: '2026-03-10T16:00:09.000000001+05:00',
        eventCategory: 'Management',
        eventSource: 'iam.amazonaws.com',
        eventName: 'UpdateRole',
        awsRegion: 'us-east-1',
        userIdentity: { type: 'AssumedRole' },
      })
      const earlier = entry.replace('2026-03-10', '2025-12-01')
      const data = [entry, earlier, entry].join('\n')
      await send(data)
      await article.getByText(/could not establish the time range/).waitFor()
      assert.equal(await window.count(), 0)
      assert.ok(
        await article
          .getByText(/Accepted 1.*duplicates 1.*conflicts 1/)
          .evaluate((el) => el === document.activeElement),
      )
      complete = true
      await send(data)
      await article.getByText(/Accepted 1.*duplicates 1.*conflicts 1/).waitFor()
    } else {
      const nanos = BigInt(Date.parse(from)) * 1000000n + 1n
      const start =
        '{"Type":"container","Action":"start","Actor":{"ID":"' +
        '1'.repeat(64) +
        '"},"timeNano":' +
        String(nanos) +
        '}'
      const log = JSON.stringify({
        time: '2026-03-10T11:00:09.000000002Z',
        stream: 'stdout',
        log: '{"level":"info"}',
      })
      await send(log + '\n' + start)
    }
    await window.waitFor()
    await article.getByText(/Other records from this source/).waitFor()
    assert.doesNotMatch(await article.innerText(), /hidden-detail-value/)
    await layout(page, format + '-interval')
    const requested = page.waitForResponse((resp) => new URL(resp.url()).pathname.endsWith('/events'))
    await window.press('Enter')
    await requested
    const expected = {
      from,
      to: cloud ? from : '2026-03-10T11:00:09.000000002Z',
      source_id: registered.id,
    }
    if (cloud) expected.kind = 'cloud_management'
    assert.deepEqual(pageParams(model), expected)
    assert.equal(imports(model).length, cloud ? 2 : 1)
    await page.close()
  }
}
