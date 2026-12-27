// Two live file readers, Team, a browser with viewer permissions and a
// restart. Use fixed event-time boundaries relative to the private test.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { until } from '../../ops/protection/processes.mjs'
import { browse } from '../protection/browser.mjs'
import { deployment } from './services-runner.mjs'
import { add, orders, register, shift, shop } from './services-scenario.mjs'

function recordPeriod(site, end, phase) {
  const edge = []
  const app = []
  const spike = phase === 1
  if (spike)
    app.push({
      ts: new Date(end - 40000).toISOString(),
      kind: 'deploy',
      id: 'store-change',
      note: 'PRIVATE-CHANGE-DESCRIPTION',
    })
  for (let i = 0; i < 8; i++) {
    // The final request in the first batch belongs to the previous
    // minute even though it falls exactly on the left boundary.
    const request = {
      ts: new Date(end - 4000 * (7 - i)).toISOString(),
      request_id: (phase * 8 + 1 + i).toString(16).padStart(32, '0'),
      route: '/api/orders',
      method: 'GET',
      status: spike && i < 3 ? 502 : 200,
    }
    const ms = spike && i === 0 ? 1650 : 40
    const id = phase + '-' + i
    edge.push({ ...request, id: 'edge-' + id, request_time: ms / 1000, decision: 'PASSED' })
    app.push({ ...request, id: 'app-' + id, latency_ms: ms - 5 })
  }
  add(site.dir, 'shop-edge', edge)
  add(site.dir, 'shop-api', app)
}

async function paired(site, count) {
  return until(async () => {
    const view = await site.as('viewer')(shop)
    return view.traffic.paired === count && view
  }, 'both readers caught up')
}

function verifyComparison(review, end) {
  assert.equal(review.rule, 'api_errors')
  assert.equal(review.provider, 'built-in')
  assert.ok(review.unknowns.includes('deployment_cause'))
  assert.equal(review.api.route, '/api/orders')
  assert.equal(review.api.partial, false)
  assert.deepEqual(review.api.comparison, {
    end: new Date(end).toISOString(),
    previous: { requests: 8, errors: 0, p95_ms: 40 },
    current: { requests: 8, errors: 3, p95_ms: 1650 },
    errors_met: true,
    latency_met: true,
  })
  assert.equal(review.api.requests.length, 16)
  assert.equal(review.api.deployments.length, 1)
  const cited = new Set(review.facts.find((fact) => fact.kind === 'records').event_ids)
  assert.equal(cited.size, 33)
  for (const row of review.api.requests) {
    assert.ok(cited.delete(row.proxy_id))
    assert.ok(cited.delete(row.app_id))
  }
  assert.ok(cited.delete(review.api.deployments[0].event_id))
  assert.equal(cited.size, 0)
  assert.doesNotMatch(JSON.stringify(review), /PRIVATE-CHANGE-DESCRIPTION|request_id/)
}

async function checkTimeline(site, expected) {
  await browse(
    site,
    'viewer',
    async ({ page, button }) => {
      const dialog = page.getByRole('dialog')
      const summary = dialog.getByText('API timing, 5xx and deployments', { exact: true })
      const target = '/api/v1' + shop + '/cases/' + expected.case_id + '/analysis'
      const writes = []
      page.on('request', (request) => {
        if (request.method() !== 'GET') writes.push(request.method())
      })
      const [response] = await Promise.all([
        page.waitForResponse((result) => new URL(result.url()).pathname === target),
        summary.press('Enter'),
      ])
      assert.equal(response.status(), 200)
      assert.deepEqual(await response.json(), expected)
      const api = dialog.getByRole('region', { name: 'API evidence' })
      for (const value of [
        'Threshold reached · 5xx + p95 latency',
        '5xx · 0 / 8',
        '5xx · 3 / 8',
        'p95 · 40 ms',
        'p95 · 1650 ms',
      ])
        await api.getByText(value, { exact: true }).waitFor()
      assert.equal(await api.locator('.svc-chart button').count(), 6)
      await button('5xx · 3', api).press('Enter')
      assert.equal(await api.locator('li').count(), 3)
      assert.equal(await api.getByRole('link').count(), 6)
      const inspect = async (label, id, latency) => {
        const link = api.getByRole('link', { name: label + ' · ' + id, exact: true })
        assert.equal(
          await link.getAttribute('href'),
          '#services?workspace=svc-ops&service=shop&event=' + encodeURIComponent(id),
        )
        await link.press('Enter')
        const detail = page.locator('.svc-context .svc-values')
        await detail.getByText(id, { exact: true }).waitFor()
        if (latency) await detail.getByText(latency, { exact: true }).waitFor()
        else assert.equal(await detail.getByText('HTTP latency', { exact: true }).count(), 0)
        await button('Back to incident').press('Enter')
        await link.waitFor()
        assert.ok(await link.evaluate((element) => element === document.activeElement))
      }
      const slow = expected.api.requests[8]
      await inspect('Gateway record', slow.proxy_id, '1650 ms')
      await inspect('Application record', slow.app_id, '1645 ms')
      await button('Deployments · 1', api).press('Enter')
      await inspect('Open deployment', expected.api.deployments[0].event_id)
      await button('All observations · 17', api).press('Enter')
      assert.doesNotMatch(await dialog.innerText(), /PRIVATE-CHANGE-DESCRIPTION/)
      assert.deepEqual(writes, [])
    },
    { id: 'shop', workspace: 'svc-ops', caseID: expected.case_id, width: 1280, height: 720 },
  )
}

test(
  'a Team API case keeps its measured minutes and linked deployment after recovery and restart',
  { timeout: 90000 },
  async (t) => {
    const { launch } = await deployment(t)
    const site = await launch()
    await register(site)
    const read = site.as('viewer')
    const end = Math.floor(Date.now() / 1000) * 1000 - 100000 + 123
    recordPeriod(site, end - 60000, 0)
    assert.equal((await paired(site, 8)).cases.length, 0)
    recordPeriod(site, end, 1)
    const incident = await paired(site, 16)
    assert.equal(incident.cases.length, 1)
    const id = incident.cases[0].id
    const path = shop + '/cases/' + id + '/analysis'
    const original = await read(path)
    assert.equal(original.status, 'open')
    assert.equal(original.case_id, id)
    assert.equal((await read(shift)).services[1].cases.first_case_id, id)
    verifyComparison(original, end)
    await checkTimeline(site, original)
    recordPeriod(site, end + 90000, 2)
    const healthy = await paired(site, 24)
    assert.equal(healthy.cases.length, 1)
    const restored = await read(path)
    assert.equal(restored.status, 'recovered')
    assert.equal(restored.next, 'review_history')
    assert.notEqual(original.snapshot, restored.snapshot)
    assert.deepEqual(original.api, restored.api)
    await until(() => site.list('shop').length === 2, 'incident and recovery receipts')
    assert.equal((await read(orders)).cases.length, 0)
    await site.stop()
    const again = await launch()
    const review = await again.as('viewer')(path)
    assert.deepEqual(review, restored)
    await checkTimeline(again, review)
    assert.equal((await paired(again, 24)).cases.length, 1)
    assert.equal(again.list('shop').length, 2)
    assert.equal(again.list('orders').length, 0)
    await again.stop()
  },
)
