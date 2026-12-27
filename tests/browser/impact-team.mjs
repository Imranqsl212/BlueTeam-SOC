// Real analyst and approver sessions on a disposable Team Services deployment.
// There are no external inputs, attached devices or traffic policy changes.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { until } from '../../ops/protection/processes.mjs'
import { browse, withBrowser } from '../protection/browser.mjs'
import { deployment } from '../teamdemo/services-runner.mjs'
import { add, shop, notifications } from '../teamdemo/services-scenario.mjs'

const workspace = 'svc-ops'
const route = '/api/orders'
const base = '/rule-impact'
const monitors = base + '/monitors'
const button = (root, name) => root.getByRole('button', { name, exact: true })

// Send two views of each request to the launcher's private JSONL readers.
async function batch(site, end, prefix, count, errors, total) {
  for (const source of ['edge', 'api']) {
    add(
      site.dir,
      'shop-' + source,
      Array.from({ length: count }, (_, i) => ({
        ts: new Date(end - (count - 1 - i) * 4000).toISOString(),
        id: source + '-orders-' + (prefix + i),
        request_id: (prefix + i).toString(16).padStart(32, '0'),
        route,
        method: 'GET',
        status: i < errors ? 503 : 200,
        ...(source === 'edge' ? { request_time: 0.015, decision: 'PASSED' } : { latency_ms: 10 }),
      })),
    )
  }
  const read = site.as('analyst')
  await until(async () => (await read(shop)).traffic.paired === total, 'paired synthetic shop requests')
}

async function seed(site) {
  const admin = site.as('admin')
  const sources = (await admin('/services')).connectors.filter((row) => row.service === 'shop')
  assert.equal(sources.length, 2)
  await admin('/services', {
    id: 'shop',
    name: 'shop',
    owner: 'retail',
    environment: 'production',
    domain: 'shop.test',
    routes: [route],
  })
  for (const { source, format, resource } of sources) {
    await admin(shop + '/sources', {
      id: source,
      format,
      resource,
      mode: 'live',
      trusted_request_id: true,
    })
  }
  const options = { enabled: true, receiver: 'duty', min_severity: 'medium' }
  const plan = await admin(shop + notifications + '/preview', options)
  await admin(shop + notifications + '/configure', { ...options, revision: plan.revision })
  const end = Date.now() - 38000
  await batch(site, end - 60000, 100, 8, 0, 8)
  await batch(site, end, 200, 8, 3, 16)
  const view = await admin(shop)
  assert.equal(view.cases.length, 1)
  const issue = view.cases[0]
  assert.equal(issue.rule, 'api_errors')
  assert.equal(issue.confidence, 'observed')
  assert.equal(view.traffic.paired, 16)
  assert.equal(view.traffic.ambiguous, 0)
  const delivery = await until(async () => {
    const report = await admin(shop + notifications)
    return report.accepted === 1 && report.deliveries[0]
  }, 'isolated inbox receipt')
  assert.equal(delivery.case_id, issue.id)
  const path = shop + '/cases/' + issue.id
  const original = (await admin(path)).case
  async function unchanged() {
    assert.deepEqual((await admin(path)).case, original)
    assert.deepEqual(
      site.list('shop').map((row) => row.delivery_id),
      [delivery.id],
    )
    assert.deepEqual(site.list('orders'), [])
  }
  await unchanged()
  return { id: issue.id, end, unchanged }
}

async function post(page, path, control) {
  const [res] = await Promise.all([
    page.waitForResponse(
      (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/v1' + path,
    ),
    control.press('Enter'),
  ])
  assert.equal(res.status(), 200, path)
  return res.json()
}

async function authorSession(page, id) {
  const dialog = page.getByRole('dialog')
  await dialog.locator('.svc-regression summary').press('Enter')
  const response = await post(
    page,
    shop + '/cases/' + id + '/regression',
    button(dialog, 'Save regression test'),
  )
  const saved = response.test
  assert.equal(saved.positive.length, 3)
  assert.equal(saved.negative.length, 29)
  await button(dialog, 'Check impact').press('Enter')
  const panel = page.locator('.rules-output .impact-panel')
  const editor = page.getByLabel('Candidate rule B')
  assert.equal(await editor.inputValue(), saved.rule)
  assert.equal(await panel.getByLabel('Evidence scope').inputValue(), 'test')
  const run = () => post(page, base, panel.locator('.impact-check'))
  await editor.fill(saved.rule.replace('http_status_class: 5xx', 'http_status_class: 4xx'))
  const broken = await run()
  assert.equal(broken.status, 'regression')
  assert.deepEqual(broken.report.missed, saved.positive)
  await panel.locator('.impact-blocked').waitFor()
  assert.equal(await panel.locator('.impact-decision,.impact-confirm').count(), 0)
  await editor.fill(saved.rule)
  return async function propose() {
    const check = await run()
    assert.equal(check.status, 'pass')
    assert.equal(check.action, 'submit')
    assert.equal(check.author, 'analyst')
    assert.equal(check.service, 'shop')
    assert.equal(check.report.snapshot, saved.snapshot)
    assert.deepEqual(check.report.retained, saved.positive)
    assert.equal(check.report.base_matches, 16)
    assert.equal(check.report.candidate_matches, 3)
    await button(panel, 'Send for review').press('Enter')
    const pending = await post(page, base + '/' + check.id + '/submit', panel.locator('.impact-confirm'))
    assert.equal(pending.stage, 'pending')
    assert.equal(pending.id, check.id)
    const submitted = panel.locator('.impact-confirmed')
    await submitted.waitFor()
    await submitted.getByText(/Review by .* UTC/).waitFor()
    const shown = await submitted.locator('.impact-check-id code').innerText()
    assert.equal(shown, check.id)
    assert.match(shown, /^[a-z0-9]{24}$/)
    assert.equal(await panel.locator('.impact-decision,.impact-confirm').count(), 0)
    return { ...check, shown }
  }
}

async function decide(page, check, operation) {
  const history = page.locator('.impact-history')
  await button(history, 'Refresh checks').press('Enter')
  // Pass along only the identifier the analyst can actually see. The filter
  // must not perform a direct, unscoped lookup or persist in the browser.
  const find = history.getByRole('searchbox', { name: 'Find by check ID' })
  await find.fill('other')
  await history.getByText(/No matching check/).waitFor()
  assert.equal(await history.locator('.impact-row,.impact-decision').count(), 0)
  await button(history, 'Show all checks').press('Enter')
  assert.equal(await find.inputValue(), '')
  await find.fill(check.shown.toUpperCase())
  const row = history.locator('.impact-row')
  await row.filter({ hasText: 'Awaiting review' }).press('Enter')
  assert.equal(await row.count(), 1)
  assert.ok((await row.innerText()).includes(check.shown.slice(0, 9)))
  const review = history.locator('.impact-review')
  await review.getByText(/analyst.*shop/).waitFor()
  assert.equal(await review.locator('.impact-check-id code').innerText(), check.shown)
  const source = review.locator('.impact-selection')
  await source.getByText(/Evidence scope · Saved test/).waitFor()
  for (const value of [check.case_id, check.input.test_id, route])
    await source.getByText(value, { exact: true }).waitFor()
  await source.getByText(/Required · 3 · Excluded · 29/).waitFor()
  assert.ok(
    !(await page.evaluate(
      (key) =>
        location.href.includes(key) ||
        [localStorage, sessionStorage].some((s) =>
          JSON.stringify(Object.entries(s)).toLowerCase().includes(key),
        ),
      check.shown,
    )),
  )
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 900 })
    assert.ok(
      await history.evaluate(
        (el) =>
          document.documentElement.scrollWidth <= innerWidth && el.scrollWidth <= el.clientWidth + 1,
      ),
    )
  }
  assert.equal(await review.locator(':scope > pre').textContent(), check.input.rule)
  await review.locator('summary').press('Enter')
  assert.equal(await review.locator('details pre').textContent(), check.active_rule)
  assert.equal(await history.locator('textarea').count(), 0)
  const decision = button(history, operation === 'reject' ? 'Decline' : 'Review and approve')
  await decision.press('Enter')
  const confirmed = await post(
    page,
    base + '/' + check.id + '/' + operation,
    history.locator('.impact-confirm'),
  )
  assert.equal(confirmed.author, 'analyst')
  assert.equal(confirmed.reviewer, 'approver')
  assert.equal(confirmed.id, check.id)
  assert.equal(confirmed.stage, operation === 'reject' ? 'rejected' : 'active')
  await row.filter({ hasText: operation === 'reject' ? 'Declined' : 'Applied' }).waitFor()
  return confirmed
}

async function approvedChanges(site, analyst, reviewer, incident) {
  const read = site.as('analyst')
  const propose = await authorSession(analyst, incident.id)
  const first = await propose()
  assert.deepEqual(await read(monitors), [])
  await button(reviewer, 'Tests').press('Enter')
  await decide(reviewer, first, 'reject')
  assert.deepEqual(await read(monitors), [])
  await incident.unchanged()
  const second = await propose()
  assert.notEqual(second.id, first.id)
  assert.deepEqual(second.report, first.report)
  assert.deepEqual(await read(monitors), [])
  // A later commit with an older event time must be judged by its journal position.
  await batch(site, incident.end - 300000, 300, 2, 1, 18)
  const active = await decide(reviewer, second, 'activate')
  assert.equal(active.through, second.high_water + 4)
  const current = await read(monitors)
  assert.equal(current.length, 1)
  const filter = current[0]
  assert.equal(filter.author, 'analyst')
  assert.equal(filter.reviewer, 'approver')
  assert.equal(filter.revision, second.id)
  assert.equal(filter.digest, second.report.candidate_digest)
  assert.equal(filter.through, active.through)
  assert.equal(filter.matches, 0)
  await batch(site, incident.end - 360000, 400, 2, 1, 20)
  const [updated] = await read(monitors)
  assert.equal(updated.matches, 1)
  assert.equal(updated.recent.length, 1)
  const eventID = updated.recent[0]
  assert.ok(!second.report.retained.includes(eventID))
  await button(analyst, 'Tests').press('Enter')
  const live = analyst.locator('.impact-monitors')
  await live.locator('summary').filter({ hasText: 'Matches 1' }).press('Enter')
  await live.getByTitle(eventID, { exact: true }).press('Enter')
  const record = live.locator('.impact-evidence')
  await record.getByText(eventID, { exact: true }).waitFor()
  await record.locator('dd').getByText('503', { exact: true }).waitFor()
  await incident.unchanged()
}

test(
  'an analyst submits a shop monitor and a second reviewer controls future matches',
  { timeout: 120000 },
  async (t) => {
    const { launch } = await deployment(t)
    const site = await launch()
    const incident = await seed(site)
    await withBrowser((browser) =>
      browse(
        site,
        'analyst',
        ({ page: analyst }) =>
          browse(
            site,
            'approver',
            ({ page: reviewer }) => approvedChanges(site, analyst, reviewer, incident),
            { browser, workspace, id: 'shop' },
          ),
        { browser, workspace, id: 'shop', caseID: incident.id },
      ),
    )
    await site.stop()
  },
)
