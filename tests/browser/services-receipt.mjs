import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

// Use exactly the two synthetic records in both quickstarts. The fixtures
// below are fixed. Nothing from the instructions is executed.
const lines = {
  nginx:
    '{"ts":"2026-03-10T11:01:09Z","id":"edge-1","request_id":"11112222333344445555666677778888","method":"GET","route":"/api/orders","status":200,"request_time":0.024}',
  app: '{"ts":"2026-03-10T11:01:08.999Z","id":"app-1","request_id":"11112222333344445555666677778888","method":"GET","route":"/api/orders","status":200,"latency_ms":18}',
}
const requestID = JSON.parse(lines.app).request_id
const route = '/api/orders'
const root = '/services/shop'
// Place the fixture clock after the historical pair in the guides.
const windowStart = '2026-12-20T09:45:00.000000000Z'
const windowEnd = '2026-12-20T10:00:00.000000000Z'
const eventID = (i) => 'a'.repeat(32) + ':svc-' + i.toString(16).padStart(64, '0')
const card = (page, id) => page.getByRole('article', { name: id, exact: true })
const listed = (page) => page.locator('.svc-records li[data-event-id]')
const sent = (model) => model.calls.filter((c) => c.path.endsWith('/import'))
const pages = (model) => model.calls.filter((c) => c.path === root + '/events' && !c.params.context)
const last = (model) => pages(model).at(-1).params
const tFor = (ru) => (en, local) => (ru ? local : en)

function stored(format, index, ts, kind, attrs) {
  return {
    id: eventID(index),
    workspace: 'svc-lab',
    ts,
    ingested: windowEnd,
    source: 'service-journal',
    product: 'bluesoc-service',
    kind,
    attrs: {
      service: 'shop',
      environment: 'production',
      source_id: format + '-file',
      reader: format + '/1',
      resource: format + '-node',
      ...attrs,
    },
  }
}

const observation = (format, i, ts, latency) =>
  stored(format, i, ts, 'http_request', {
    method: 'GET',
    route,
    status: 200,
    latency_ms: latency,
    request_id: requestID,
  })

// A receipt and a journal page are independent. Select a row only after a
// successful import and filter fixture times in the server's canonical UTC
// representation. This catches one-nanosecond shifts or a reset to the live period.
function server(model, examples) {
  const read = model.data
  const rows = []
  model.data = (path, params, body) => {
    const result = read(path, params, body)
    if (path === root) {
      result.from = windowStart
      result.to = windowEnd
      result.buckets = [
        { ...result.buckets[0], from: windowStart, to: '2026-12-20T09:54:59.999999999Z' },
        { ...result.buckets[1], from: '2026-12-20T09:55:00.000000000Z', to: windowEnd },
      ]
    }
    if (model.state.role === 'viewer' && result.capabilities) {
      return {
        ...result,
        capabilities: { ...result.capabilities, manage: false, notify: false },
        connectors: [],
      }
    }
    if (path.endsWith('/import')) {
      const key = path.split('/').at(-2)
      const item = examples[key]
      assert.ok(item)
      assert.deepEqual(body, { data: item.data })
      rows.push(...item.rows)
      return { ...result, accepted: item.rows.length }
    }
    if (
      path === root &&
      rows.length === 2 &&
      rows.every((r) => r.ts >= result.from && r.ts <= result.to && r.attrs.request_id === requestID)
    ) {
      // The current-time example has one paired request in the server's
      // traffic view, and two retained rows in its separate event journal.
      return {
        ...result,
        events: rows,
        traffic: {
          ...result.traffic,
          requests: 1,
          paired: 1,
          success: 1,
          p95_ms: 24,
          by_route: { [route]: 1 },
          by_status: { 200: 1 },
          by_method: { GET: 1 },
        },
        buckets: result.buckets.map((b, i) => ({
          ...b,
          requests: i === result.buckets.length - 1 ? 1 : 0,
        })),
      }
    }
    if (path !== root + '/events') return result
    if (params.has('context')) {
      const id = params.get('context')
      return { events: rows.filter((e) => e.id === id), related: { case_ids: [], total: 0 } }
    }
    const events = rows.filter(
      (e) =>
        e.ts >= params.get('from') &&
        e.ts <= params.get('to') &&
        (!params.has('kind') || params.get('kind') === e.kind) &&
        (!params.has('source_id') || params.get('source_id') === e.attrs.source_id) &&
        (!params.has('request_id') || params.get('request_id') === e.attrs.request_id),
    )
    return { events, truncated: false }
  }
}

async function select(article, input, t) {
  await article.getByLabel(t('Sanitized JSONL', 'Очищенный JSONL'), { exact: true }).setInputFiles({
    name: 'approved-example.jsonl',
    mimeType: 'application/jsonl',
    buffer: Buffer.from(input + '\n'),
  })
}

async function upload(page, article, data, pick, ru = false) {
  const t = tFor(ru)
  await select(article, data, t)
  const submit = pick(article, t('Import reviewed records', 'Импортировать проверенные записи'))
  await submit.waitFor()
  assert.ok(await submit.isDisabled())
  await article.getByLabel(ru ? /удалил секреты/ : /removed secrets/).check()
  await submit.press('Enter')
  const link = pick(article, t('Open file interval', 'Открыть период файла'))
  await link.waitFor()
  assert.ok(await link.evaluate((button) => document.activeElement === button))
  assert.ok(!(await article.innerText()).includes(requestID))
  await article
    .getByText(
      ru
        ? /Принято \d+.*повторы 0.*ошибки 0.*конфликты 0/
        : /Accepted \d+.*duplicates 0.*invalid 0.*conflicts 0/,
    )
    .waitFor()
  assert.equal(await article.locator('input[type="file"]').evaluate((e) => e.files.length), 0)
  assert.equal(
    await page.locator('input[type="file"]').evaluateAll((fields) => fields.some((f) => f.files.length)),
    false,
  )
}

async function register(page, format, ru, pick) {
  const t = tFor(ru)
  await pick(page, t('Add Infrastructure', 'Добавить инфраструктуру')).press('Enter')
  const setup = page.locator('.svc-setup')
  await setup.getByRole('radio', { name: format === 'nginx' ? /Nginx/ : /API ·/ }).check()
  await setup
    .getByRole('combobox', { name: t('What can you access?', 'К чему у вас есть доступ?'), exact: true })
    .selectOption('import')
  if (format === 'app')
    await setup.getByRole('combobox', { name: t('Service', 'Сервис'), exact: true }).selectOption('shop')
  await pick(setup, t('Review connection', 'Проверить подключение')).press('Enter')
  if (format === 'nginx') {
    await setup.getByLabel(t('Service name', 'Название сервиса'), { exact: true }).fill('Storefront')
    await setup.getByLabel(t('Service ID', 'ID сервиса'), { exact: true }).fill('shop')
    await setup
      .getByRole('textbox', {
        name: t('Route templates, one per line', 'Шаблоны маршрутов по одному в строке'),
        exact: true,
      })
      .fill(route)
  }
  await setup.getByLabel(t('Resource alias', 'Псевдоним узла'), { exact: true }).fill(format + '-node')
  const trust = setup.getByLabel(ru ? /Шлюз заменяет входящие/ : /gateway replaces incoming/)
  assert.equal(await trust.isChecked(), false)
  await trust.check()
  await setup.getByLabel(ru ? /есть разрешение на сбор/ : /I have permission to collect/).check()
  await pick(setup, t('Register file source', 'Зарегистрировать источник')).press('Enter')
  const article = card(page, format + '-file')
  await article.waitFor()
  return article
}

async function privateState(page) {
  // Check the synthetic markers inside the page. Never copy session
  // details into the test process or print storage values on failure.
  const clean = await page.evaluate((id) => {
    const persisted = JSON.stringify([
      location.href,
      history.state,
      document.cookie,
      Object.entries(localStorage),
      Object.entries(sessionStorage),
      [...document.links].map((a) => a.href),
    ])
    return !persisted.includes(id) && !/approved-example|request_time|edge-1|app-1/.test(persisted)
  }, requestID)
  assert.ok(clean, 'An import marker reached a link, browser history or persistent storage')
}

export async function documentedPair(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const file = ru ? '../../docs/service-input-pair.ru.md' : '../../docs/service-input-pair.md'
    const guide = readFileSync(new URL(file, import.meta.url), 'utf8')
    for (const sample of Object.values(lines))
      assert.ok(guide.includes(sample), 'Update the synthetic pair test with the documented example')
    const t = tFor(ru)
    const { page, model } = await open(ctx, {
      empty: true,
      fleet: true,
      width: 390,
      lang: t('en', 'ru'),
      theme: t('dark', 'light'),
      ...(ru ? { profile: 'team', role: 'admin' } : {}),
    })
    const at = '2026-03-10T11:01:08.999000000Z'
    const same = { from: at, to: at }
    server(model, {
      'nginx-file': {
        data: lines.nginx,
        rows: [observation('nginx', 1, '2026-03-10T11:01:09.000000000Z', 24)],
      },
      'app-file': { data: lines.app, rows: [observation('app', 2, at, 18)] },
    })
    for (const format of ['nginx', 'app']) {
      const article = await register(page, format, ru, pick)
      await upload(page, article, lines[format], pick, ru)
      assert.equal(pages(model).length, 0, 'A receipt cannot start an automatic search')
      await privateState(page)
    }
    assert.equal(sent(model).length, 2)
    assert.deepEqual(
      model.services[0].sources.map((s) => [s.id, s.mode, s.trusted_request_id]),
      [
        ['nginx-file', 'import', true],
        ['app-file', 'import', true],
      ],
    )
    await layout(page, t('pair-receipt', 'pair-receipt-ru'))
    await page.keyboard.press('Enter')
    const items = listed(page)
    await items.first().waitFor()
    assert.equal(await items.count(), 1)
    assert.deepEqual(last(model), { ...same, source_id: 'app-file', kind: 'http_request' })
    assert.equal(await items.first().locator('time').textContent(), '11:01:08.999')
    assert.equal(await items.first().locator('time').getAttribute('datetime'), at)
    assert.ok(
      await items
        .first()
        .getByRole('button')
        .evaluate((el) => el === document.activeElement),
    )
    await page.keyboard.press('Enter')
    const near = pick(page, t('Same ID · ±5 min', 'Тот же ID · ±5 мин'))
    await near.waitFor()
    assert.equal(
      await page.locator('.svc-context .svc-list button[aria-current="true"] time').textContent(),
      '11:01:08.999',
    )
    await page
      .getByText(ru ? /Поиск заменит текущие фильтры/ : /search replaces the current filters/)
      .waitFor()
    // Opening context can reconcile the now-paused page. It must never
    // issue a broader request ID search until the operator chooses one.
    assert.ok(pages(model).length > 0)
    for (const pageRead of pages(model))
      assert.deepEqual(pageRead.params, { ...same, source_id: 'app-file', kind: 'http_request' })
    await privateState(page)
    await layout(page, t('pair-pivot', 'pair-pivot-ru'))

    // The existing action stays in the single-record interval.
    const follow = pick(page, t('Follow request', 'Проследить запрос'))
    await follow.press('Enter')
    await page.getByText(ru ? /Одинаковый ID сам по себе/ : /Matching IDs alone/).waitFor()
    await items.first().waitFor()
    assert.equal(await items.count(), 1)
    assert.deepEqual(last(model), { ...same, request_id: requestID })

    // Widen the search explicitly. Both timestamps are out of the rolling window.
    await items.first().getByRole('button').press('Enter')
    await near.press('Enter')
    await items.nth(1).waitFor()
    assert.deepEqual(last(model), {
      from: '2026-03-10T10:56:08.999000000Z',
      to: '2026-03-10T11:06:08.999000000Z',
      request_id: requestID,
    })
    assert.deepEqual(await items.evaluateAll((nodes) => nodes.map((e) => e.dataset.eventId)), [
      eventID(1),
      eventID(2),
    ])
    assert.deepEqual(await items.locator('time').allTextContents(), ['11:01:09', '11:01:08.999'])
    await page.getByText(ru ? /Одинаковый ID сам по себе/ : /Matching IDs alone/).waitFor()
    await layout(page, t('pair-results', 'pair-results-ru'))
    await items.nth(1).getByRole('button').press('Enter')
    await follow.waitFor()
    assert.equal(await near.count(), 0, 'Do not offer an already covered search')
    await privateState(page)
    assert.equal(sent(model).length, 2)

    if (ru) {
      model.state.role = 'viewer'
      await page.evaluate(() => window.changeSession({ ...window.fixture, role: 'viewer' }))
      const tools = page.locator('label.svc-tools select')
      await page.locator('label.svc-tools select:has(option[value="overview"]:checked)').waitFor()
      await tools.selectOption('infrastructure')
      await card(page, 'app-file').waitFor()
      assert.equal(await page.locator('input[type=file]').count(), 0)
      assert.equal(await page.getByText(/Открыть период файла/).count(), 0)
      const refreshed = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/events'))
      await tools.selectOption('logs')
      await refreshed
      assert.deepEqual(last(model), { from: windowStart, to: windowEnd })
      assert.ok(!(await page.locator('body').innerText()).includes(requestID))
      assert.equal(sent(model).length, 2)
    }
    await page.close()
  }
}

function filesOnly(model) {
  model.activity.splice(0)
  const service = model.services[0]
  service.sources = service.sources.map((s) => ({
    ...s,
    status: 'waiting',
    accepted: 0,
    last_at: '',
    first_at: '',
    checked_at: '',
    mode: 'import',
    trusted_request_id: false,
    id: s.format + '-file',
    resource: s.format + '-node',
  }))
}

export async function receiptBounds(ctx, { open, pick, layout }) {
  for (const format of ['nginx', 'app', 'linux']) {
    const { page, model } = await open(ctx, { width: 390, fleet: true, profile: 'team', role: 'admin' })
    filesOnly(model)
    const t = tFor(false)
    const source = format + '-file'
    const start = format === 'app' ? '2025-12-31T23:59:59.999999999Z' : '2026-01-01T00:00:00.007000000Z'
    const end = '2026-01-01T00:00:00.000000000Z'
    const http = { method: 'GET', route, status: 200, latency_ms: 18 }
    const examples = {
      'nginx-file': {
        data: '{"ts":"2026-01-01T06:00:00+06:00","msec":1767225600.007,"method":"GET","route":"/api/orders","status":200,"request_time":0.018}',
        rows: [stored('nginx', 1, start, 'http_request', http)],
      },
      'app-file': {
        data: [JSON.stringify({ ts: end, ...http }), JSON.stringify({ ts: start, kind: 'deploy' })].join(
          '\n',
        ),
        rows: [stored('app', 2, end, 'http_request', http), stored('app', 3, start, 'deploy', {})],
      },
      'linux-file': {
        data: JSON.stringify({ ts: start, kind: 'service_stop', unit: 'orders.service' }),
        rows: [stored('linux', 4, start, 'service_stop', { unit: 'orders.service' })],
      },
    }
    server(model, examples)
    await pick(page, 'Refresh services').press('Enter')
    await page.locator('label.svc-tools select').selectOption('infrastructure')
    const article = card(page, source)
    await article.waitFor()
    const bad = ['plain text sample', '{"ts":"bad","kind":"heartbeat"}']
    if (format === 'nginx') bad.push(lines.nginx, examples[source].data.replace('.007,', '.0071,'))
    if (format === 'app') bad.push(lines.app)
    for (const line of bad) {
      await select(article, line, t)
      await article.getByText(/Check line 1/).waitFor()
      assert.equal(await pick(article, 'Import reviewed records').count(), 0)
      assert.equal(await pick(article, 'Open file interval').count(), 0)
    }
    assert.equal(sent(model).length, 0)
    await upload(page, article, examples[source].data, pick)
    await page.keyboard.press('Enter')
    const items = listed(page)
    await items.first().waitFor()
    const count = examples[source].rows.length
    assert.equal(await items.count(), count)
    const params = { source_id: source, from: start, to: format === 'app' ? end : start }
    if (format !== 'app') params.kind = format === 'nginx' ? 'http_request' : 'service_stop'
    assert.deepEqual(last(model), params)
    if (format === 'app') {
      const times = items.locator('time')
      assert.deepEqual(await times.evaluateAll((nodes) => nodes.map((t) => t.dateTime)), [end, start])
      assert.match(await times.nth(0).textContent(), /2026-01-01\s*00:00:00$/)
      assert.match(await times.nth(1).textContent(), /2025-12-31\s*23:59:59\.999999999$/)
    } else {
      assert.equal(await items.first().locator('time').textContent(), '00:00:00.007')
    }
    await items.first().getByRole('button').press('Enter')
    await page.getByRole('link', { name: 'Open record in a new tab' }).waitFor()
    assert.equal(await pick(page, 'Same ID · ±5 min').count(), 0)
    assert.equal(await pick(page, 'Follow request').count(), 0)
    await privateState(page)
    await layout(page, format + '-import-interval')
    assert.equal(sent(model).length, 1)
    await page.close()
  }
}

// Use the fixture's current minute. Cover both the whole seconds produced by
// date -u and the seven fractional digits in PowerShell's UTC round-trip form.
export async function currentPair(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const t = tFor(ru)
    const { page, model } = await open(ctx, {
      empty: true,
      fleet: true,
      width: ru ? 390 : 1366,
      lang: t('en', 'ru'),
      theme: t('light', 'dark'),
    })
    const ts = ru ? '2026-12-20T09:59:30.1234567Z' : '2026-12-20T09:59:30Z'
    const stamp = ru ? '2026-12-20T09:59:30.123456700Z' : '2026-12-20T09:59:30.000000000Z'
    const examples = {}
    for (const format of ['nginx', 'app']) {
      const data = JSON.stringify({ ...JSON.parse(lines[format]), ts })
      examples[format + '-file'] = {
        data,
        rows: [observation(format, format === 'nginx' ? 1 : 2, stamp, format === 'nginx' ? 24 : 18)],
      }
    }
    server(model, examples)
    for (const format of ['nginx', 'app']) {
      const article = await register(page, format, ru, pick)
      await upload(page, article, examples[format + '-file'].data, pick, ru)
      await article.getByText(ru ? /Принято 1.*повторы 0/ : /Accepted 1.*duplicates 0/).waitFor()
    }
    assert.deepEqual(model.services[0].routes, [route])
    assert.equal(model.services[0].sources.length, 2)
    assert.ok(model.services[0].sources.every((s) => s.trusted_request_id))
    assert.equal(sent(model).length, 2)
    for (const call of sent(model)) {
      const imported = JSON.parse(call.body.data)
      assert.equal(imported.ts, ts)
      assert.equal(imported.request_id, requestID)
    }
    await pick(page, t('Service overview', 'К обзору сервиса')).press('Enter')
    await page
      .getByText(ru ? /Связанные запросы учтены один раз · 1/ : /Paired requests counted once · 1/)
      .waitFor()
    assert.equal(await page.locator('.svc-metrics dd').first().textContent(), '1')
    const routeEntry = page.locator('.svc-groups button').filter({ hasText: route })
    assert.equal(await routeEntry.locator('span').textContent(), '1')
    await layout(page, t('current-pair', 'current-pair-ru'))
    await pick(page, t('Open logs', 'Открыть журнал')).press('Enter')
    await listed(page).nth(1).waitFor()
    assert.equal(await listed(page).count(), 2)
    assert.deepEqual(last(model), { from: windowStart, to: windowEnd })
    assert.equal(await listed(page).filter({ hasText: 'nginx-file' }).count(), 1)
    assert.equal(await listed(page).filter({ hasText: 'app-file' }).count(), 1)
    await privateState(page)
    assert.equal(sent(model).length, 2)
    await page.close()
  }
}

export async function receiptFocus(ctx, { open, pick, layout }) {
  for (const variant of ['delayed', 'moved', 'empty', 'unavailable', 'reduced']) {
    const ru = variant === 'moved' || variant === 'empty'
    const t = tFor(ru)
    const { page, model } = await open(ctx, {
      width: 390,
      fleet: true,
      profile: 'team',
      role: 'admin',
      lang: t('en', 'ru'),
      theme: t('dark', 'light'),
    })
    filesOnly(model)
    const source = 'linux-file'
    const stamp = '2026-01-01T00:00:00.007000001Z'
    const data = JSON.stringify({ ts: stamp, kind: 'heartbeat' })
    server(model, { [source]: { data, rows: [stored('linux', 1, stamp, 'heartbeat', {})] } })
    await pick(page, t('Refresh services', 'Обновить сервисы')).press('Enter')
    await page.locator('label.svc-tools select').selectOption('infrastructure')
    const article = card(page, source)
    await article.waitFor()
    await upload(page, article, data, pick, ru)
    const hold = Promise.withResolvers()
    const raw = model.data
    const events = (path) => path === root + '/events'
    model.data = async (path, params, body) => {
      const reply = raw(path, params, body)
      if (!events(path)) return reply
      await hold.promise
      return variant === 'empty' ? { events: [], truncated: false } : reply
    }
    if (variant === 'unavailable') model.fail = events
    const started = page.waitForRequest((r) => new URL(r.url()).pathname.endsWith('/events'))
    let moved
    try {
      await page.keyboard.press('Enter')
      await started
      if (variant !== 'unavailable') {
        await page.getByText(t('Loading logs…', 'Загружаем журнал…'), { exact: true }).waitFor()
        assert.equal(await page.evaluate(() => document.activeElement.id), 'main')
      }
      if (variant === 'reduced') {
        // The old role started an exact historical read. The new grant must
        // cancel that read and start with fresh filters and no upload state.
        model.state.role = 'viewer'
        await Promise.all([
          page.waitForEvent('requestfailed', {
            predicate: (req) =>
              new URL(req.url()).pathname.endsWith('/events') && req.method() === 'GET',
          }),
          page.evaluate((state) => window.changeSession(state), model.state),
        ])
        await page.locator('label.svc-tools select:has(option[value="overview"]:checked)').waitFor()
      }
      if (variant === 'moved') {
        await page.keyboard.press('Tab')
        moved = await page.evaluateHandle(() => document.activeElement)
        assert.ok(await moved.evaluate((e) => e !== document.body && e.id !== 'main'))
      }
    } finally {
      hold.resolve()
    }
    const items = listed(page)
    if (variant === 'reduced') {
      const views = page.locator('label.svc-tools select')
      await views.selectOption('infrastructure')
      await article.waitFor()
      assert.equal(await page.locator('input[type=file]').count(), 0)
      assert.equal(await pick(page, 'Open file interval').count(), 0)
      const next = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/events'))
      await views.selectOption('logs')
      await next
      await page.getByText(/No records match this interval/).waitFor()
      assert.deepEqual(last(model), { from: windowStart, to: windowEnd })
      assert.equal(await items.count(), 0)
      assert.ok(!(await page.locator('body').innerText()).includes(stamp))
    } else if (variant === 'empty' || variant === 'unavailable') {
      const heading = page.getByRole('heading', {
        name: variant === 'empty' ? 'В журнале нет подходящих записей' : 'Log results unavailable',
        exact: true,
      })
      await heading.waitFor()
      assert.ok(await heading.evaluate((el) => el === document.activeElement))
      assert.equal(await items.count(), 0)
      if (variant === 'unavailable') {
        const alert = page.getByRole('alert').filter({ hasText: 'Logs are unavailable' })
        await pick(alert, 'Retry').waitFor()
      }
    } else {
      await items.first().waitFor()
      if (moved) {
        assert.ok(
          await moved.evaluate((el) => el === document.activeElement),
          'Do not steal focus after Tab',
        )
        await moved.dispose()
      } else {
        assert.ok(
          await items
            .first()
            .getByRole('button')
            .evaluate((el) => el === document.activeElement),
        )
        await page.keyboard.press('Enter')
        await page.getByRole('heading', { name: 'Event context', exact: true }).waitFor()
      }
    }
    await layout(page, 'focus-file-' + variant)
    assert.equal(sent(model).length, 1, 'Reading results cannot resubmit an import')
    await page.close()
  }
}

export { register, upload, privateState, lines }
