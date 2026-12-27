// Two independent frozen tests protect one site-wide filter. No live readers,
// notification targets or private service configurations are needed.
import assert from 'node:assert/strict'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { child, until } from '../../ops/protection/processes.mjs'
import { withBrowser } from '../protection/browser.mjs'
import { browserStep, withBrowserContext } from '../protection/browser-step.mjs'

const workspace = 'svc-routes'
const service = 'shop'
const path = '/services/' + service
const orders = '/api/orders'
const basket = '/api/basket'
const binary = resolve(process.argv[2] || 'bin/bluesoc')
const button = (root, name) => root.getByRole('button', { name, exact: true })

async function seed(api) {
  const sources = ['nginx', 'app'].map((format) => ({
    id: format,
    format,
    resource: 'local-' + format,
    mode: 'import',
    trusted_request_id: true,
  }))
  await api(path + '/connect', {
    create: true,
    service: { id: service, name: 'Shop', environment: 'production', routes: [orders, basket] },
    sources,
  })
  const end = Date.now() - 38000
  for (const [route, offset, at] of [
    [orders, 100, end],
    [basket, 200, end - 180000],
  ]) {
    for (const { format } of sources) {
      const rows = Array.from({ length: 8 }, (_, i) =>
        JSON.stringify({
          ts: new Date(at - (7 - i) * 4000).toISOString(),
          id: format + '-item-' + (offset + i),
          request_id: (offset + i).toString(16).padStart(32, '0'),
          route,
          method: 'GET',
          status: i < 3 ? 503 : route === basket && i === 3 ? 404 : 200,
          ...(format === 'nginx' ? { request_time: 0.02, decision: 'PASSED' } : { latency_ms: 15 }),
        }),
      )
      await api(path + '/sources/' + format + '/import', { data: rows.join('\n') + '\n' })
    }
  }
  const detail = await api(path)
  assert.equal(detail.traffic.paired, 16)
  const issues = new Map(detail.cases.filter((c) => c.rule === 'api_errors').map((c) => [c.route, c.id]))
  assert.ok(issues.has(orders) && issues.has(basket))
  return issues
}

async function submitted(page, target, action) {
  const [response] = await Promise.all([
    page.waitForResponse(
      (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/v1' + target,
    ),
    action.press('Enter'),
  ])
  assert.equal(response.status(), 200, target)
  return response.json()
}

async function journey(page, origin, api) {
  const issues = await seed(api)
  const dialog = page.getByRole('dialog')
  const regression = dialog.locator('.svc-regression')
  const editor = page.locator('.rules-editor textarea')
  const panel = page.locator('.rules-output .impact-panel')
  const scope = panel.getByLabel('Evidence scope')
  const result = panel.locator('.impact-result')
  const open = async (route, save) => {
    await page.goto('about:blank')
    const id = issues.get(route)
    await page.goto(origin + '/#services?' + new URLSearchParams({ workspace, service, case: id }))
    let saved
    if (save) {
      await regression.locator('summary').press('Enter')
      const target = path + '/cases/' + id + '/regression'
      const response = await submitted(page, target, button(regression, 'Save regression test'))
      saved = response.test
      assert.equal(saved.positive.length, 3)
      assert.equal(saved.negative.length, 13)
      await button(regression, 'Check impact').press('Enter')
    } else {
      await button(dialog, 'Compare rules and save a test').press('Enter')
    }
    await panel.waitFor()
    return saved
  }
  const compare = async (rule, expected) => {
    await editor.fill(rule)
    await result.waitFor({ state: 'hidden' })
    const check = await submitted(page, '/rule-impact', panel.locator('.impact-check'))
    assert.equal(check.status, expected)
    await result.waitFor()
    assert.equal(await result.getAttribute('data-status'), expected)
    assert.equal(await result.locator('.impact-saved-result').count(), check.tests.length)
    return check
  }
  const activate = async (check) => {
    assert.ok(check.required_here && check.rule_id)
    const warning = result.locator('.impact-scope')
    await warning.getByText(check.rule_id, { exact: true }).waitFor()
    await warning.getByText(/single route list/).waitFor()
    await button(result, 'Monitor new events').press('Enter')
    const confirmed = await submitted(
      page,
      '/rule-impact/' + check.id + '/activate',
      result.locator('.impact-confirm'),
    )
    assert.equal(confirmed.stage, 'active')
    await result.locator('.impact-confirmed').waitFor()
  }
  const first = await open(orders, true)
  const both = first.rule.replace("'/api/orders'", "['/api/orders', '/api/basket']")
  const noReader = await compare(
    first.rule.replace('reader: nginx/1', 'reader: absent/1'),
    'insufficient_data',
  )
  assert.ok(noReader.report.limitations.includes('candidate_reader_missing'))
  await result
    .getByText(/No HTTP records from the reader selected by the draft/)
    .first()
    .waitFor()
  assert.equal(await result.locator('.impact-decision,.impact-confirm').count(), 0)
  const absent = await compare(
    first.rule.replace('reader: nginx/1', 'reader: nginx/1\n        source_id: west'),
    'insufficient_data',
  )
  assert.ok(absent.report.limitations.includes('candidate_source_id_missing'))
  await result
    .getByText(/No HTTP records match the source selected by the draft/)
    .first()
    .waitFor()
  assert.equal(absent.confirmation, '')
  assert.equal(await result.locator('.impact-decision,.impact-confirm').count(), 0)
  const initial = await compare(first.rule, 'pass')
  assert.equal(initial.report.base_matches, 8)
  await activate(initial)

  // Positive labels belonging only to orders cannot authorize a change from basket.
  await open(basket, false)
  assert.equal(await scope.inputValue(), 'case')
  const unmarked = await compare(both, 'pass')
  assert.equal(unmarked.required_here, false)
  assert.equal(unmarked.tests[0].route, orders)
  await result.getByText(/Inspection only/).waitFor()
  assert.equal(await result.locator('.impact-decision,.impact-confirm').count(), 0)
  const second = await open(basket, true)
  await open(orders, false)
  assert.equal(await scope.inputValue(), 'test')
  const failures = [
    [
      first.rule.replace('reader: nginx/1', 'reader: nginx/1\n        method: GET'),
      'missed',
      'route',
      '503',
    ],
    [both.replace('5xx', "['5xx', '4xx']"), 'unexpected', 'http_status_class', '404'],
  ]
  for (const [draft, kind, field, status] of failures) {
    const check = await compare(draft, 'regression')
    assert.equal(check.input.test_id, first.id)
    assert.equal(check.active_rule, first.rule)
    assert.equal(check.report.snapshot, first.snapshot)
    assert.deepEqual(check.report.retained, first.positive)
    assert.equal(check.report.missed.length + check.report.unexpected.length, 0)
    assert.equal(await result.locator('.impact-critical,.impact-decision').count(), 0)
    await result.locator('.impact-blocked').waitFor()
    const verdict = check.tests.find((t) => t.id === second.id)
    assert.equal(verdict.snapshot, second.snapshot)
    assert.equal(verdict.route, basket)
    assert.equal(verdict[kind].length, status === '503' ? 3 : 1)
    const selected = result.locator('.impact-saved-result').filter({ hasText: 'Selected test' })
    assert.equal(await selected.getAttribute('data-test-id'), first.id)
    await selected.getByText(orders, { exact: true }).waitFor()
    const failed = result.locator('.impact-saved-result[data-verdict="regression"]')
    await failed.getByText(basket, { exact: true }).waitFor()
    await failed.locator('.impact-test-meta summary').press('Enter')
    await failed.getByText(second.snapshot, { exact: true }).waitFor()
    await failed.locator('.impact-test-meta summary').press('Enter')
    const section = failed.locator('.impact-' + kind)
    assert.equal(await section.locator('.impact-event').count(), verdict[kind].length)
    await section.locator('.impact-reasons').first().filter({ hasText: field }).waitFor()
    await section.getByTitle(verdict[kind][0], { exact: true }).press('Enter')
    const evidence = result.locator('.impact-evidence')
    await evidence.locator('dd').getByText(status, { exact: true }).waitFor()
    await evidence.locator('summary').press('Enter')
    const baseline = evidence
      .locator('details p')
      .filter({ hasText: 'Saved rule' })
      .filter({ hasText: 'route' })
    assert.ok((await baseline.innerText()).includes(basket))
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 })
      assert.ok(
        await result.evaluate(
          (el) =>
            document.documentElement.scrollWidth <= innerWidth && el.scrollWidth <= el.clientWidth + 1,
        ),
      )
    }
    await button(evidence, 'Close evidence').press('Enter')
  }
  await scope.selectOption('history')
  const fixed = await compare(both, 'pass')
  assert.deepEqual(fixed.report.added, second.positive)
  assert.equal(fixed.tests.length, 2)
  assert.ok(fixed.tests.every((t) => t.pass))
  const own = result.locator('.impact-saved-result').filter({ hasText: 'From this case' })
  assert.equal(await own.getAttribute('data-test-id'), first.id)
  await result.locator('summary').filter({ hasText: 'Evidence, versions and limits' }).press('Enter')
  const selection = result.locator('.impact-selection')
  await selection.getByText(/Evidence scope · Service history/).waitFor()
  await selection.getByText(/Required · 3 · Excluded · 13/).waitFor()
  await selection.getByText(orders, { exact: true }).waitFor()
  assert.equal(await selection.getByText(basket, { exact: true }).count(), 0)
  await result.locator('summary').filter({ hasText: 'Evidence, versions and limits' }).press('Enter')
  await result
    .locator('.impact-scope')
    .getByText('route: ["/api/basket", "/api/orders"]', { exact: true })
    .waitFor()
  await activate(fixed)
  const active = await api('/rule-impact/monitors')
  assert.equal(active.length, 1)
  assert.equal(active[0].rule_id, initial.rule_id)
  assert.equal(active[0].revision, fixed.id)
}

const dir = await mkdtemp(join(tmpdir(), 'lite-routes-'))
let lite
try {
  const config = join(dir, 'config.json')
  await writeFile(config, JSON.stringify({ workspaces: [workspace] }), { mode: 0o600 })
  lite = child('private Lite', binary, [
    'serve',
    '-port',
    '0',
    '-db',
    join(dir, 'site.db'),
    '-service-inputs',
    config,
  ])
  const origin = await until(
    () => lite.running() && lite.state.output.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0],
    'private Lite',
  )
  const api = async (target, body) => {
    const response = await fetch(origin + '/api/v1' + target, {
      method: body ? 'POST' : 'GET',
      headers: { Origin: origin, 'X-Workspace': workspace, 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      redirect: 'error',
      signal: AbortSignal.timeout(5000),
    })
    assert.equal(response.status, 200, target)
    return response.json()
  }
  await withBrowser(async (browser) => {
    await withBrowserContext(
      browser,
      {
        serviceWorkers: 'block',
        acceptDownloads: false,
        viewport: { width: 1440, height: 900 },
      },
      async (ctx) => {
        const errors = []
        await browserStep('route', () =>
          ctx.route('**/*', (r) => {
            if (new URL(r.request().url()).origin === origin) return r.continue()
            errors.push('non-local request')
            return r.abort()
          }),
        )
        const page = await browserStep('new-page', () => ctx.newPage())
        page.setDefaultTimeout(10000)
        page.on('pageerror', (e) => errors.push(e.name))
        page.on('response', (res) => {
          if (res.status() >= 400) errors.push(res.status())
        })
        await journey(page, origin, api)
        assert.deepEqual(errors, [])
        lite.running()
      },
    )
  })
  console.log(
    'PASS case-specific labels, frozen route checks, independent explanations and service-wide replacement',
  )
} finally {
  await lite?.stop()
  await rm(dir, { recursive: true, force: true })
}
