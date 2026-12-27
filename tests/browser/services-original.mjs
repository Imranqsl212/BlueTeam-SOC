// Continue the private daily-service fixture only after its 32-record rule checks.
import assert from 'node:assert/strict'
import { appendFile } from 'node:fs/promises'

const path = (response) => new URL(response.url()).pathname
const logs = '/api/v1/services/site/events'

async function refreshOperations(page, inputs, ru, event) {
  const stream = page.locator('.ops-stream')
  await stream.getByText(ru ? 'Поток подключён' : 'Live', { exact: true }).waitFor()
  const cursor = stream.locator('dd').first()
  const before = await cursor.innerText()
  const input = inputs.find((item) => item.source === 'backend')
  // A new position well outside the incident window. Keep the original
  // case, request pair and receiver history intact during the live refresh.
  const row = {
    id: 'app-basket-live-return',
    route: event.attrs.route,
    method: 'GET',
    request_id: 'fa'.repeat(16),
    ts: new Date(Date.parse(event.ts) - 3600000).toISOString(),
    latency_ms: 21,
    status: 200,
  }
  const [receipt, refresh] = await Promise.all([
    page.waitForResponse((r) => path(r) === '/api/v1/services/site/trace/read'),
    page.waitForResponse((r) => path(r) === '/api/v1/state' && r.request().method() === 'GET'),
    appendFile(input.path, JSON.stringify(row) + '\n'),
  ])
  assert.equal(receipt.status(), 200)
  assert.deepEqual(await receipt.json(), { confirmed: 1 })
  assert.equal(refresh.status(), 200)
  const state = await refresh.json()
  assert.equal(state.workspace, event.workspace)
  assert.equal(state.count, 33)
  const after = await cursor.innerText()
  assert.notEqual(after, before)
  assert.deepEqual(receipt.request().postDataJSON(), { cursors: [after] })
  const latest = page.locator('.ops-events tbody tr').first()
  await latest.getByText(/To browser |До браузера /).waitFor()
}

export async function investigateOriginal(page, site, ru, incident, edgeID) {
  const t = (en, russian) => (ru ? russian : en)
  const button = (base, name) => base.getByRole('button', { name, exact: true })
  const services = button(page.locator('#main-navigation'), t('Services', 'Сервисы'))
  const svc = page.locator('.svc')
  const select = (name) => svc.getByRole('combobox', { name, exact: true })
  const environment = select(t('Environment', 'Среда'))
  const service = select(t('Service', 'Сервис'))
  const period = select(t('Period', 'Период'))
  const pairResponse = () =>
    page.waitForResponse((r) => path(r) === logs && new URL(r.url()).searchParams.has('request_id'))
  await services.press('Enter')
  await environment.selectOption('')
  await service.selectOption('spare')
  await service.selectOption('site')
  await environment.selectOption('production')
  // One wide chart bucket contains all three 503s regardless of minute boundaries.
  await period.selectOption('360')
  await button(svc, t('Technical details', 'Технические детали')).press('Enter')
  await button(svc, t('Inspect 5xx peak', 'Проверить пик 5xx')).press('Enter')
  const record = (id) => svc.locator('.svc-records [data-event-id="' + id + '"] button')
  const context = svc.locator('.svc-context')
  await record(edgeID).filter({ hasText: 'edge' }).press('Enter')
  await context.locator('.svc-values').getByText(edgeID, { exact: true }).waitFor()
  const [pair] = await Promise.all([
    pairResponse(),
    button(context, t('Follow request', 'Проследить запрос')).press('Enter'),
  ])
  const query = new URL(pair.url()).searchParams
  assert.ok(query.get('from') && query.get('to') && query.get('request_id'))
  const { events } = await pair.json()
  assert.equal(events.length, 2)
  assert.equal(events.find((e) => e.attrs.source_id === 'edge').id, edgeID)
  const backend = events.find((e) => e.attrs.source_id === 'backend')
  assert.equal(backend.attrs.status, 503)
  assert.equal(backend.attrs.request_id, query.get('request_id'))
  assert.ok(incident.event_ids.includes(backend.id))
  assert.notEqual(incident.alerts.at(-1).event_id, backend.id)

  // Select the application half by identity, independent of the tie order
  // of the two records at the same timestamp.
  const row = record(backend.id).filter({ hasText: 'backend' })
  const selected = context.locator('.svc-values').getByText(backend.id, { exact: true })
  await row.press('Enter')
  await selected.waitFor()
  const open = button(context, t('Open incident', 'Открыть инцидент'))
  assert.equal(await open.getAttribute('data-case-entry'), incident.id)
  await open.press('Enter')
  await button(page.getByRole('dialog'), t('Investigate', 'Расследовать')).press('Enter')
  const drawer = page.locator('.inv-evidence')
  await drawer.locator('.inv-identity').getByText(backend.id, { exact: true }).waitFor()
  const link = drawer.getByRole('link', {
    name: t('Open original in Operations', 'Открыть оригинал в мониторинге'),
    exact: true,
  })
  const ref = new URLSearchParams({
    workspace: backend.workspace,
    event: backend.id,
    hash: backend.hash,
  })
  assert.equal(await link.getAttribute('href'), '#operations?' + ref)
  await link.press('Enter')
  const detail = page.locator('.ops-event-detail')
  await detail.locator('.ops-details').getByText(backend.id, { exact: true }).waitFor()
  const original = JSON.parse(await detail.getByTestId('raw-evidence').innerText())
  assert.equal(original.id, backend.id)
  assert.equal(original.source_id, 'backend')
  assert.equal(original.request_id, query.get('request_id'))
  await refreshOperations(page, site.inputs, ru, backend)

  const [resumed] = await Promise.all([pairResponse(), services.press('Enter')])
  assert.deepEqual(Object.fromEntries(new URL(resumed.url()).searchParams), Object.fromEntries(query))
  await selected.waitFor()
  assert.equal(await row.getAttribute('aria-current'), 'true')
  assert.equal(await service.inputValue(), 'site')
  assert.equal(await environment.inputValue(), 'production')
  assert.equal(await period.inputValue(), '360')
}
