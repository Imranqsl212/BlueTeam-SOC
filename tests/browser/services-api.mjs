import assert from 'node:assert/strict'

const timeline = 'API timing, 5xx and deployments'
const event = (n) => '2'.repeat(32) + ':svc-' + n.toString(16).padStart(64, '0')
const request = (n) => n.toString(16).padStart(32, '0')

function setup(model) {
  const read = model.data
  const service = '/services/shop'
  const file = model.state.cases[0]
  const path = service + '/cases/' + file.id
  const analysis = path + '/analysis'
  const route = '/api/orders'
  const seed = structuredClone(model.activity[0])
  const end = '2026-01-14T11:59:50.123456789Z'
  const stamp = (seconds) =>
    new Date(Date.parse(end) - seconds * 1000).toISOString().replace('.123Z', '.123456789Z')
  const records = []
  const failures = []
  const requests = [118, 100, 86, 73, 60, 58, 56, 51, 43, 33, 0].map((ago, n) => {
    const ts = stamp(ago)
    const proxy_id = event(2 * n + 1),
      app_id = event(2 * n + 2)
    const status = [5, 7, 9].includes(n) ? 503 : 200
    const latency_ms = [0, 21, 40, 80, 175, 1510, 350, 1310, 320, 920, 18][n]
    if (status >= 500) failures.push(proxy_id, app_id)
    for (const format of ['nginx', 'app']) {
      records.push({
        ...seed,
        id: format === 'nginx' ? proxy_id : app_id,
        ts,
        ingested: ts,
        attrs: {
          service: 'shop',
          environment: 'production',
          source_id: format,
          resource: format + '-1',
          reader: format + '/1',
          request_id: request(n + 1),
          route,
          method: 'GET',
          status,
          latency_ms,
        },
      })
    }
    return { ts, proxy_id, app_id, status, latency_ms }
  })
  const deploy = { ts: stamp(60), event_id: event(23) }
  records.push({
    ...seed,
    id: deploy.event_id,
    kind: 'deploy',
    ts: deploy.ts,
    ingested: deploy.ts,
    attrs: {
      service: 'shop',
      environment: 'production',
      source_id: 'app',
      reader: 'app/1',
      resource: 'app-1',
    },
  })
  records.sort((a, b) => a.ts.localeCompare(b.ts))
  const ids = records.map((row) => row.id)
  const trigger = event(19)
  const issue = {
    id: file.id,
    service: 'shop',
    rule: 'api_errors',
    confidence: 'observed',
    severity: 'medium',
    route,
    count: 6,
    example: false,
    status: 'open',
    reason:
      'Availability signal. 3 of 6 requests returned 5xx. The 95th percentile was 1510.0 ms over 60 seconds. The previous minute had 0 of 5 and 175.0 ms. A recent deployment is a possible explanation.',
    next: 'Check service health and deployment times.',
    started_at: end,
    updated_at: end,
    evidence_at: end,
    case: { ...file, event_ids: ids, alerts: [{ event_id: trigger }] },
  }
  const api = {
    route,
    partial: false,
    requests,
    deployments: [deploy],
    comparison: {
      end,
      previous: { requests: 5, errors: 0, p95_ms: 175 },
      current: { requests: 6, errors: 3, p95_ms: 1510 },
      errors_met: true,
      latency_met: true,
    },
  }
  const overview = {
    workspace: file.workspace,
    service: 'shop',
    case_id: file.id,
    version: file.version,
    provider: 'built-in',
    training: false,
    snapshot: 'a'.repeat(64),
    rule: 'api_errors',
    status: 'open',
    next: 'api_errors',
    unknowns: ['cause', 'impact', 'deployment_cause'],
    facts: [
      { kind: 'records', count: ids.length, event_ids: ids },
      { kind: 'trigger', count: 1, event_ids: [trigger] },
      { kind: 'server_errors', count: 3, event_ids: failures },
      { kind: 'deployments', count: 1, event_ids: [deploy.event_id] },
    ],
    api,
  }
  const state = { overview, issue, requests, deploy, api }
  model.activity.splice(0, model.activity.length, ...records)
  model.data = (name, params, body, method) => {
    const original = read(name, params, body, method)
    if (name === service) return { ...original, cases: [issue] }
    if (name === path) return issue
    if (name === analysis) {
      if (!body) return overview
      assert.ok(overview.model)
      assert.deepEqual(body, {
        question: 'lineage',
        snapshot: overview.snapshot,
        version: overview.version,
      })
      // A response to a model question cannot introduce chart observations.
      return {
        ...overview,
        provider: 'ollama-local',
        question: 'lineage',
        focus: 'evidence',
        usage: { model: overview.model, input_tokens: 60, output_tokens: 3, elapsed_ms: 2, cost: null },
        api: { ...api, route: '/private-other', requests: [{ ...requests[0], latency_ms: 778899 }] },
      }
    }
    return original
  }
  return state
}

function focused(locator) {
  return locator.evaluate((el) => el === document.activeElement)
}

export async function apiTimeline(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer', width: 1280, profile: 'team' })
  const { requests, deploy } = setup(model)
  await pick(page, 'Open incident').click()
  const dialog = page.getByRole('dialog')
  const disclosure = dialog.getByText(timeline, { exact: true })
  await disclosure.waitFor()
  assert.ok(!model.calls.some((c) => c.path.endsWith('/analysis')))
  await disclosure.press('Enter')
  const api = dialog.getByRole('region', { name: 'API evidence' })
  await api.getByText(/Threshold reached · 5xx \+ p95 latency/).waitFor()
  await api.getByText('5xx · 3 / 6', { exact: true }).waitFor()
  await api.getByText('p95 · 175 ms', { exact: true }).waitFor()
  await api.getByText('p95 · 1510 ms', { exact: true }).waitFor()
  const bins = api.locator('.svc-chart button')
  assert.equal(await bins.count(), 6)
  await api.getByText('How to read the intervals', { exact: true }).press('Enter')
  await api
    .getByText('(2026-01-14T11:58:50.123456789Z, 2026-01-14T11:59:50.123456789Z]', { exact: true })
    .waitFor()
  await api.getByText('How to read the intervals', { exact: true }).press('Enter')
  const slow = bins.nth(3)
  assert.match(await slow.getAttribute('aria-label'), /Peak 1510 ms · 5xx 2 \/ 4/)
  const last = bins.last()
  assert.match(await last.getAttribute('aria-label'), /Peak 18 ms/)
  await last.press('Enter')
  await api.getByText('HTTP 200 · 18 ms', { exact: true }).waitFor()
  assert.equal(await api.locator('li').count(), 1)
  await layout(page, 'api-window')
  const pair = api.getByRole('link', { name: 'Application record · ' + requests.at(-1).app_id })
  await pair.press('Enter')
  const detail = page.locator('.svc-context .svc-values')
  await detail.getByText(requests.at(-1).app_id, { exact: true }).waitFor()
  await detail.getByText('18 ms', { exact: true }).waitFor()
  await pick(page, 'Back to incident').press('Enter')
  await pair.waitFor()
  assert.ok(await focused(pair))
  assert.equal(await last.getAttribute('aria-pressed'), 'true')
  await pick(api, '5xx · 3').press('Enter')
  assert.equal(await api.locator('li').count(), 3)
  assert.equal(await api.getByRole('link').count(), 6)
  await api.getByRole('link', { name: 'Gateway record · ' + requests[5].proxy_id }).press('Enter')
  await detail.getByText('1510 ms', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await api.getByText('HTTP 503 · 1510 ms', { exact: true }).waitFor()
  assert.equal(await pick(api, '5xx · 3').getAttribute('aria-pressed'), 'true')
  await pick(api, 'Deployments · 1').press('Enter')
  const deployment = api.getByRole('link', { name: 'Open deployment · ' + deploy.event_id })
  assert.equal(
    await deployment.getAttribute('href'),
    '#services?workspace=svc-lab&service=shop&event=' + encodeURIComponent(deploy.event_id),
  )
  await deployment.press('Enter')
  await detail.getByText(deploy.event_id, { exact: true }).waitFor()
  assert.equal(await detail.getByText('HTTP latency', { exact: true }).count(), 0)
  await page.keyboard.press('Escape')
  await deployment.waitFor()
  assert.ok(await focused(deployment))
  await pick(api, 'All observations · 12').press('Enter')
  await pick(api, 'Later observations').click()
  await api.getByText('Observations 5–8 / 12', { exact: true }).waitFor()
  assert.ok(await focused(api.getByRole('status')))
  await deployment.press('Enter')
  await detail.getByText(deploy.event_id, { exact: true }).waitFor()
  await pick(page, 'Back to incident').click()
  await api.getByText('Observations 5–8 / 12', { exact: true }).waitFor()
  assert.ok(await focused(deployment))
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

export async function apiScope(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'analyst', width: 390, theme: 'light', lang: 'ru' })
  const { api, overview, requests } = setup(model)
  overview.model = 'fixture-selector'
  overview.api = { ...api, route: '/other' }
  await pick(page, 'Открыть инцидент').click()
  const dialog = page.getByRole('dialog')
  const disclosure = dialog.getByText('Задержки API, 5xx и обновления', { exact: true })
  await dialog.getByText(/За предыдущую минуту — 0 из 5, p95 — 175,0 мс/).waitFor()
  await disclosure.press('Enter')
  await dialog.getByText(/Не удалось проверить хронологию API/).waitFor()
  const view = dialog.getByRole('region', { name: 'Данные API' })
  assert.equal(await view.count(), 0)
  assert.equal(await dialog.getByText('/other', { exact: true }).count(), 0)
  await disclosure.click()
  await dialog.getByText(/Не удалось проверить хронологию API/).waitFor({ state: 'detached' })
  overview.api = { ...api, partial: true, comparison: undefined }
  await disclosure.click()
  await view.getByText(/Сравнение исходных минут недоступно/).waitFor()
  assert.equal(await view.locator('.svc-chart').count(), 0)
  await view.getByText(/Наблюдение ограничено/).waitFor()
  await view.getByText('HTTP 200 · 0 мс', { exact: true }).waitFor()
  await disclosure.click()
  await view.waitFor({ state: 'detached' })
  overview.api = {
    ...api,
    partial: true,
    requests: requests.slice(4),
    comparison: { ...api.comparison, previous: undefined, latency_met: false },
  }
  await disclosure.click()
  await view.getByText('Мало запросов', { exact: true }).waitFor()
  const missing = view.locator('.svc-chart button').first()
  assert.match(await missing.getAttribute('aria-label'), /Нет сохранённых запросов/)
  assert.doesNotMatch(await missing.getAttribute('aria-label'), /5xx/)
  await missing.press('Enter')
  await view.getByText(/Нет сохранённых наблюдений/).waitFor()
  await pick(view, '5xx · 3').press('Enter')
  await view.getByText('HTTP 503 · 1510 мс', { exact: true }).waitFor()
  await layout(page, 'api-mobile')
  assert.ok(!model.calls.some((c) => c.body))
  await pick(dialog, 'Спросить локальную модель').click()
  await dialog.getByText(/Проверенный выбор/).waitFor()
  assert.equal(await view.locator('.svc-chart button').count(), 6)
  assert.doesNotMatch(await dialog.innerText(), /private-other|778899/)
  assert.equal(model.calls.filter((c) => c.body).length, 1)
  await page.close()
}
