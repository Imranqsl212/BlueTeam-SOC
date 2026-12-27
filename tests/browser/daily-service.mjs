// Private Lite site. The two append-only files and the notification receiver
// exist for one visit. Never substitute a developer or operator workspace.
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { appendFile, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { child, shutdownServer, until } from '../../ops/protection/processes.mjs'
import { instant } from '../../web/src/services/snapshot-time.ts'
import { withBrowser } from '../protection/browser.mjs'
import { inspectHistory, readOnlyHistory } from './daily-history.mjs'
import { investigateOriginal } from './services-original.mjs'
import { browserStep, withBrowserContext } from '../protection/browser-step.mjs'

const binary = resolve(process.argv[2] || 'bin/bluesoc')
const workspace = 'svc-site'
const shop = '/services/site'
const route = '/api/basket'
const scope = { workspace, service: 'site', environment: 'production' }

async function laboratory(run) {
  const root = await mkdtemp(join(tmpdir(), 'blue-soc-daily-'))
  const received = []
  const inbox = createServer(async (request, response) => {
    let body = ''
    for await (const part of request) body += part
    const value = JSON.parse(body)
    if (
      request.method !== 'POST' ||
      request.url !== '/notify' ||
      value.workspace !== workspace ||
      value.service !== 'site' ||
      value.receiver !== 'duty' ||
      !value.delivery_id
    ) {
      response.writeHead(400).end()
      return
    }
    received.push(value.delivery_id)
    response.writeHead(202).end()
  })
  let lite
  try {
    inbox.listen(0, '127.0.0.1')
    await once(inbox, 'listening')
    const inputs = [
      ['edge', 'nginx', 'edge-vps'],
      ['backend', 'app', 'app-vps'],
    ].map(([source, format, resource]) => ({
      ...scope,
      source,
      format,
      resource,
      path: join(root, format + '.jsonl'),
    }))
    for (const file of inputs) await writeFile(file.path, '', { mode: 0o600 })
    const config = join(root, 'site.json')
    const receivers = [
      { workspace, service: 'site', id: 'duty', channel: 'webhook', port: inbox.address().port },
    ]
    await writeFile(config, JSON.stringify({ workspaces: [workspace], inputs, receivers }), {
      mode: 0o600,
    })
    lite = child('temporary Lite', binary, [
      'serve',
      '-port',
      '0',
      '-db',
      join(root, 'site.db'),
      '-service-inputs',
      config,
    ])
    const origin = await until(
      () => lite.running() && lite.state.output.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0],
      'private Lite origin',
    )
    async function api(path, body) {
      const response = await fetch(origin + '/api/v1' + path, {
        method: body ? 'POST' : 'GET',
        body: body ? JSON.stringify(body) : undefined,
        headers: { Origin: origin, 'Content-Type': 'application/json', 'X-Workspace': workspace },
        redirect: 'error',
        signal: AbortSignal.timeout(5000),
      })
      assert.equal(response.status, 200, path)
      return response.json()
    }
    await run({ origin, inputs, received, api })
  } finally {
    await lite?.stop()
    await shutdownServer(inbox)
    await rm(root, { recursive: true, force: true })
  }
}

async function traffic({ inputs, api }) {
  const end = Date.now() - 38000
  for (const phase of [0, 1]) {
    for (const { path, format } of inputs) {
      const records = Array.from({ length: 8 }, (_, i) => {
        const failed = phase === 1 && i < 3
        const duration = failed ? 1400 : 37
        return JSON.stringify({
          id: format + '-basket-' + phase + '-' + i,
          route,
          method: 'GET',
          request_id: (phase * 8 + 29 + i).toString(16).padStart(32, '0'),
          ts: new Date(end - (1 - phase) * 60000 - (7 - i) * 4000).toISOString(),
          status: failed ? 503 : 200,
          ...(format === 'nginx'
            ? { request_time: duration / 1000, decision: 'PASSED' }
            : { latency_ms: duration - 6 }),
        })
      })
      await appendFile(path, records.join('\n') + '\n')
    }
    await until(async () => (await api(shop)).traffic.paired === 8 * (phase + 1), 'paired HTTP requests')
  }
  const detail = await api(shop)
  assert.equal(detail.traffic.requests, 16)
  assert.equal(detail.traffic.errors, 3)
  assert.equal(detail.traffic.ambiguous, 0)
  assert.equal(detail.cases.length, 1)
  assert.equal(detail.cases[0].rule, 'api_errors')
  assert.ok(detail.service.sources.every((s) => s.last_ok_at && !s.heartbeat_at && s.accepted === 16))
  return detail.cases[0].id
}

async function fits(page) {
  const overflow = await page.evaluate(async () => {
    await document.fonts.ready
    return Array.from(
      document.querySelectorAll(
        'html,main,.svc,.svc-panel,.svc-dialog,.svc-daily-review,.svc-daily-guide,.svc-daily-finding,.svc-daily-checks,.svc-context,.svc-trace,.impact-panel,.impact-result,.impact-evidence',
      ),
    )
      .filter((el) => el.clientWidth > 0 && el.scrollWidth > el.clientWidth + 1)
      .map((el) => el.className || el.tagName)
  })
  assert.deepEqual(overflow, [], 'Horizontal overflow')
}

function controls(page, ru) {
  const t = (en, russian) => (ru ? russian : en)
  const svc = page.locator('.svc')
  const button = (name, base = svc) => base.getByRole('button', { name, exact: true })
  const field = (name) => svc.getByLabel(name, { exact: true })
  const press = async (locator) => {
    await locator.focus()
    await page.keyboard.press('Enter')
  }

  return { t, svc, button, field, press }
}

async function register(page, { api, received }, ru) {
  const { t, svc, button, field, press } = controls(page, ru)
  const replace = async (locator, value) => {
    await locator.focus()
    await page.keyboard.press('ControlOrMeta+a')
    await page.keyboard.insertText(value)
  }
  await press(button(t('Add Infrastructure', 'Добавить инфраструктуру')))
  const guide = svc.locator('.svc-daily-guide')
  await press(guide.locator('summary'))
  await guide.getByText(/sh one-site\.sh enable/).waitFor()
  await fits(page)
  await press(guide.locator('summary'))
  await svc.getByRole('radio', { name: /Nginx/ }).press('Space')
  await press(button(t('Review connection', 'Проверить подключение')))
  await replace(field(t('Service name', 'Название сервиса')), t('Store', 'Магазин'))
  await replace(svc.locator('textarea'), route)
  await svc.getByLabel(/backend · app-vps/).press('Space')
  await svc.getByLabel(/The gateway replaces|Шлюз заменяет/).press('Space')
  const connect = button(t('Connect sources', 'Подключить источники'))
  assert.ok(await connect.isDisabled())
  await svc.getByLabel(/I have permission|У меня есть разрешение/).press('Space')
  await fits(page)
  await press(connect)
  await svc.locator('.svc-daily-verify').waitFor()
  assert.deepEqual(received, [])
  await press(svc.locator('.svc-daily-verify > summary'))
  const checks = svc.locator('.svc-daily-checks')
  await checks.locator('li').nth(1).waitFor()
  assert.equal(await checks.locator('li button').count(), 0)
  await press(button(t('Review and test channel', 'К проверке канала')))
  await press(button(t('Send test notification', 'Отправить тестовое уведомление')))
  const delivery = await until(async () => {
    const history = await api(shop + '/notifications')
    return history.deliveries.find((row) => row.kind === 'test' && row.status === 'accepted')
  }, 'test notification')
  assert.deepEqual(received, [delivery.id])

  const enable = field(t('Send incident updates', 'Отправлять изменения по инцидентам'))
  const level = svc.getByRole('combobox', { name: t('Minimum severity', 'Минимальная важность') })
  await level.selectOption('medium')
  assert.equal(await level.inputValue(), 'medium')
  if (!(await enable.isChecked())) await enable.press('Space')
  await press(button(t('Preview route', 'Проверить условия')))
  const save = button(t('Save route', 'Сохранить маршрут'))
  await until(() => save.isEnabled(), 'reviewed route')
  await press(save)
  await svc.getByText(t('Delivery settings saved.', 'Настройки доставки сохранены.')).waitFor()
  return delivery.id
}

async function checkGatewayRule(page, ru, saved, selectedID) {
  const { t, press } = controls(page, ru)
  const panel = page.locator('.rules-output .impact-panel')
  const editor = page.locator('.rules-editor textarea')
  assert.equal(await editor.inputValue(), saved.rule)
  assert.equal(await panel.getByLabel(t('Evidence scope', 'Набор событий')).inputValue(), 'test')
  for (const status of ['pass', 'regression']) {
    if (status === 'regression') {
      await editor.fill(saved.rule.replace('http_status_class: 5xx', 'http_status_class: 4xx'))
      await panel.locator('.impact-result').waitFor({ state: 'hidden' })
    }
    const [res] = await Promise.all([
      page.waitForResponse(
        (r) => new URL(r.url()).pathname === '/api/v1/rule-impact' && r.request().method() === 'POST',
      ),
      press(panel.locator('.impact-check')),
    ])
    assert.equal(res.status(), 200)
    const check = await res.json()
    assert.equal(check.input.test_id, saved.id)
    assert.equal(check.required_here, true)
    assert.equal(check.service, scope.service)
    assert.equal(check.environment, scope.environment)
    assert.equal(check.report.snapshot, saved.snapshot)
    assert.equal(check.report.total, 32)
    assert.equal(check.report.base_matches, 16)
    assert.equal(check.report.status, status)
    const result = panel.locator('.impact-result[data-status="' + status + '"]')
    await result.waitFor()
    const row = result.locator('.impact-saved-result')
    assert.equal(await row.getAttribute('data-verdict'), status)
    await row.getByText(route, { exact: true }).waitFor()
    assert.equal(await row.locator('.impact-event').count(), 0)
    if (status === 'pass') {
      assert.equal(check.report.candidate_matches, 3)
      assert.deepEqual(check.report.retained, saved.positive)
      assert.equal(check.action, 'monitor')
      await result.locator('.impact-scope').getByText(check.rule_id, { exact: true }).waitFor()
      await result.locator('.impact-decision').waitFor()
    } else {
      assert.equal(check.report.candidate_matches, 0)
      assert.deepEqual(check.report.missed, saved.positive)
      await result.locator('.impact-blocked').waitFor()
      assert.equal(await result.locator('.impact-decision').count(), 0)
      await press(result.locator('.impact-critical .impact-event').and(page.getByTitle(selectedID)))
      const evidence = panel.locator('.impact-evidence')
      const statusCode = evidence.locator('dd').getByText('503', { exact: true })
      await statusCode.waitFor()
      assert.ok(
        await statusCode.evaluate((el) => {
          const box = el.getBoundingClientRect()
          return el.contains(
            document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2),
          )
        }),
        'The failed status code must be visible when the selected evidence finishes loading',
      )
      await evidence.getByText(selectedID, { exact: true }).waitFor()
      const link = evidence.getByRole('link', {
        name: t('Open service log in a new tab', 'Открыть журнал сервиса в новой вкладке'),
      })
      const fragment =
        '#services?workspace=' + workspace + '&service=site&event=' + encodeURIComponent(selectedID)
      assert.equal(await link.getAttribute('href'), fragment)
      assert.equal(await link.getAttribute('rel'), 'noopener noreferrer')
      const draft = await editor.inputValue()
      const [journal] = await Promise.all([
        page.context().waitForEvent('page', { timeout: 15000 }),
        press(link),
      ])
      try {
        await journal
          .locator('.svc-context .svc-values')
          .getByText(selectedID, { exact: true })
          .waitFor()
        assert.equal(journal.url(), new URL(fragment, page.url()).href)
        assert.ok(await journal.evaluate(() => window.opener === null && !document.referrer))
        await fits(journal)
      } finally {
        await browserStep('close-page', () => journal.close())
      }
      assert.equal(await editor.inputValue(), draft)
      assert.ok(await link.evaluate((el) => el === document.activeElement))
      await page.keyboard.press('Escape')
      await evidence.waitFor({ state: 'hidden' })
      const missed = result.locator('.impact-critical .impact-event')
      assert.equal(await missed.count(), 3)
      assert.ok(
        await missed.and(page.getByTitle(selectedID)).evaluate((el) => el === document.activeElement),
      )
      await press(missed.first())
      await press(evidence.locator('summary'))
      await page.keyboard.press('Escape')
      await evidence.waitFor({ state: 'hidden' })
      assert.ok(
        await missed.first().evaluate((el) => {
          const box = el.getBoundingClientRect()
          return el === document.activeElement && box.top >= 5 && box.bottom <= innerHeight - 5
        }),
        'The focus outline must fit after closing the event conditions',
      )
      await page.keyboard.press('Tab')
      assert.ok(await missed.nth(1).evaluate((el) => el === document.activeElement))
    }
    await fits(page)
  }
}

async function checkSitePeriod(page, ru) {
  const { t, svc } = controls(page, ru)
  const select = (name) => svc.getByRole('combobox', { name, exact: true })
  assert.equal(await select(t('Environment', 'Среда')).inputValue(), 'production')
  assert.equal(await select(t('Service', 'Сервис')).inputValue(), 'site')
  assert.equal(await select(t('Period', 'Период')).inputValue(), '5')
}

async function selectSitePeriod(page, ru) {
  const { t, svc, button } = controls(page, ru)
  const select = (name) => svc.getByRole('combobox', { name, exact: true })
  const env = select(t('Environment', 'Среда'))
  const period = select(t('Period', 'Период'))
  await env.press('p')
  await page.keyboard.press('Tab')
  assert.equal(await env.inputValue(), 'production')
  await period.press('5')
  await page.keyboard.press('Tab')
  await button(t('Brief summary', 'Краткая сводка')).waitFor()
  const inScope = () => checkSitePeriod(page, ru)
  await inScope()
  return inScope
}

async function selectRequestPair(page, ru, saved, ranges) {
  const { t, svc, button, press } = controls(page, ru)
  await press(button(t('Inspect 5xx peak', 'Проверить пик 5xx')))
  const records = svc.locator('.svc-records li')
  const gateway = records.filter({ hasText: '503' }).filter({ hasText: 'edge' }).first()
  const gatewayID = await gateway.getAttribute('data-event-id')
  assert.ok(saved.positive.includes(gatewayID))
  const chart = ranges.at(-1)
  await press(gateway.getByRole('button'))
  const context = svc.locator('.svc-context')
  await press(button(t('Follow request', 'Проследить запрос'), context))
  await page.waitForFunction(() => document.querySelectorAll('.svc-records li').length === 2)
  const pairIDs = () => records.evaluateAll((rows) => rows.map((row) => row.dataset.eventId))
  const pair = await pairIDs()
  const backend = records.filter({ hasText: 'backend' })
  const appID = await backend.getAttribute('data-event-id')
  assert.deepEqual([...pair].sort(), [gatewayID, appID].sort())
  const filter = svc.locator('.svc-actions code').filter({ hasText: /^request_id=/ })
  const request = await filter.innerText()
  const bounds = ranges.at(-1)
  await press(backend.getByRole('button'))
  const event = context.locator('.svc-values').getByText(appID, { exact: true })
  await event.waitFor()
  const resume = async (locale) => {
    const { t } = controls(page, locale)
    await event.waitFor()
    await backend.locator('button[aria-current=true]').waitFor()
    assert.deepEqual(await pairIDs(), pair)
    assert.equal(await filter.innerText(), request)
    assert.deepEqual(ranges.at(-1), bounds)
    await page.keyboard.press('Escape')
    await press(button(t('Back to chart', 'К графику')))
    await svc.locator('[data-chart-return]:focus').waitFor()
    assert.equal(
      await button(t('Technical details', 'Технические детали')).getAttribute('aria-pressed'),
      'true',
    )
    assert.deepEqual(
      await svc.locator('.svc-daily-window time').evaluateAll((nodes) => nodes.map((el) => el.dateTime)),
      chart,
    )
  }
  return { gatewayID, resume }
}

async function checkUncertainty(dialog, ru) {
  const text = ru
    ? 'Сам по себе рост 5xx не доказывает атаку.'
    : 'A rise in 5xx alone cannot establish an attack.'
  await dialog.locator('.svc-daily-finding dd').filter({ hasText: text }).waitFor()
}

async function checkSavedReturn(page, site, ru, saved, ranges, viaLog, selectedID) {
  const { t, svc, button, press } = controls(page, ru)
  await selectSitePeriod(page, ru)
  const brief = button(t('Brief summary', 'Краткая сводка'))
  const pair = viaLog ? await selectRequestPair(page, ru, saved, ranges) : undefined
  if (!viaLog) await press(brief)
  const entry = button(
    t('Open incident', 'Открыть инцидент'),
    viaLog ? svc.locator('.svc-context') : svc,
  )
  assert.equal(await entry.getAttribute('data-case-entry'), saved.case_id)
  await press(entry)
  const test = page.getByRole('dialog').locator('.svc-regression')
  await press(test.locator('summary'))
  const path = '/api/v1' + shop + '/cases/' + encodeURIComponent(saved.case_id) + '/regression'
  const [response] = await Promise.all([
    page.waitForResponse((r) => new URL(r.url()).pathname === path && r.request().method() === 'POST'),
    press(button(t('Save regression test', 'Сохранить регрессионный тест'), test)),
  ])
  assert.equal(response.status(), 200)
  const result = await response.json()
  assert.equal(result.passed, true)
  assert.deepEqual(result.test, saved)
  await readOnlyHistory(page, site, async () => {
    await press(button(t('Open Tests', 'Открыть тесты'), test))
    const tests = page.locator('.saved-test')
    const name = saved.case_id.slice(0, 12) + ' · ' + saved.id.slice(0, 8)
    await tests.getByRole('heading', { name, exact: true }).waitFor()
    await tests.getByText(saved.positive.join(', '), { exact: true }).waitFor()
    assert.equal(await tests.count(), 1)
    await inspectHistory(page, site, ru, saved, pair?.gatewayID ?? selectedID)
    await resumeService(page, !ru, saved.case_id, pair)
  })
}

async function resumeService(page, ru, caseID, pair) {
  const { t, svc, button, press } = controls(page, ru)
  const nav = page.locator('#main-navigation')
  const toggle = page.locator('.site-menu')
  if (await toggle.isVisible()) {
    await press(toggle)
    await nav.locator('button:focus').waitFor()
  }
  await press(button(t('Services', 'Сервисы'), nav))
  const entry = button(t('Open incident', 'Открыть инцидент'), pair ? svc.locator('.svc-context') : svc)
  await entry.and(page.locator('[data-case-entry]:focus')).waitFor()
  if (!pair) await svc.locator('.svc-daily-channel[data-delivery-state=accepted]').waitFor()
  await checkSitePeriod(page, ru)
  await fits(page)
  assert.equal(await entry.getAttribute('data-case-entry'), caseID)
  assert.ok(
    await entry.evaluate((el) => {
      const box = el.getBoundingClientRect()
      return el === document.activeElement && box.top >= 0 && box.bottom <= innerHeight
    }),
    'Returning from Tests must restore keyboard focus to the visible incident entry',
  )
  await page.keyboard.press('Enter')
  await checkUncertainty(page.getByRole('dialog'), ru)
  await page.keyboard.press('Escape')
  await entry.and(page.locator(':focus')).waitFor()
  if (pair) {
    await pair.resume(ru)
    await checkSitePeriod(page, ru)
  } else {
    const brief = button(t('Brief summary', 'Краткая сводка'))
    assert.equal(await brief.getAttribute('aria-pressed'), 'true')
    assert.equal(await svc.locator('.svc-chart').count(), 0)
  }
}

async function exercise(browser, site, ru, closed) {
  const { origin, api, received } = site
  const errors = []
  const ranges = []
  browser.setDefaultTimeout(7500)
  browser.on('page', (page) => page.on('pageerror', (error) => errors.push(error.name)))
  browser.on('response', (r) => {
    const url = new URL(r.url())
    if (r.status() >= 400) errors.push([r.status(), url.pathname])
    if (url.pathname === '/api/v1' + shop + '/events' && !url.searchParams.has('context')) {
      ranges.push(['from', 'to'].map((k) => url.searchParams.get(k)))
    }
  })
  await browserStep('route', () =>
    browser.route('**/*', (route) => {
      if (new URL(route.request().url()).origin === origin) return route.continue()
      errors.push('non-local request')
      return route.abort()
    }),
  )
  await browserStep('init-script', () =>
    browser.addInitScript(
      ({ origin, workspace, ru }) => {
        if (location.origin !== origin) return
        localStorage.setItem('workspace', workspace)
        localStorage.setItem('blue.language', ru ? 'ru' : 'en')
      },
      { origin, workspace, ru },
    ),
  )

  const url = origin + '/#services?workspace=' + workspace
  const setup = await browserStep('new-page', () => browser.newPage())
  await setup.goto(url)
  const testID = await register(setup, site, ru)
  await browserStep('close-page', () => setup.close())
  if (closed) {
    assert.equal(browser.pages().length, 0)
  } else {
    const monitor = await browserStep('new-page', () => browser.newPage())
    await monitor.goto(origin + '/#operations?workspace=' + workspace, { waitUntil: 'domcontentloaded' })
    await monitor
      .locator('.ops-stream')
      .getByText(ru ? 'Поток подключён' : 'Live', { exact: true })
      .waitFor()
  }
  const id = await traffic(site)
  const incident = await until(async () => {
    const history = await api(shop + '/notifications')
    return history.deliveries.find(
      (row) => row.kind === 'incident' && row.status === 'accepted' && row.case_id === id,
    )
  }, 'accepted incident with the service page closed')
  assert.deepEqual(received, [testID, incident.id])
  await api('/services', { id: 'spare', name: 'Spare', environment: 'staging', routes: [route] })
  const page = await browserStep('new-page', () => browser.newPage())
  const { t, svc, button, press } = controls(page, ru)
  await page.goto(url + '&service=site')
  const checks = svc.locator('.svc-daily-checks')
  const inScope = await selectSitePeriod(page, ru)
  await press(button(t('Brief summary', 'Краткая сводка')))
  await checks.locator('.svc-daily-receipts').getByText('duty', { exact: true }).nth(1).waitFor()
  await press(checks.getByText(t('Test delivery ID', 'ID доставки теста'), { exact: true }))
  await checks.getByText(testID, { exact: true }).waitFor()
  await press(
    checks.getByText(t('Incident or recovery delivery ID', 'ID доставки инцидента или восстановления'), {
      exact: true,
    }),
  )
  await checks.getByText(incident.id, { exact: true }).waitFor()
  for (const name of ['edge', 'backend']) {
    const row = checks.locator('[data-source-check="' + name + '"]')
    await row.getByRole('button', { name: /Verify site request|Сверить запрос сайта/ }).waitFor()
    assert.notEqual(await row.locator('time').first().innerText(), '—')
  }
  assert.equal(await svc.locator('.svc-chart').count(), 0)
  await fits(page)
  await button(t('Brief summary', 'Краткая сводка')).focus()
  await page.keyboard.press('Tab')
  assert.ok(
    await button(t('Technical details', 'Технические детали')).evaluate(
      (el) => document.activeElement === el,
    ),
  )
  await page.keyboard.press('Enter')
  await svc.locator('.svc-chart').waitFor()
  const metrics = await svc.locator('.svc-metrics dd').allInnerTexts()
  assert.equal(metrics[0], '16')
  assert.equal(metrics[3], '3')
  await fits(page)
  const chart = svc.getByRole('toolbar')
  await chart.locator('button').first().press('Home')
  await page.keyboard.press('ArrowRight')
  assert.ok(
    await chart
      .locator('button')
      .nth(1)
      .evaluate((el) => el === document.activeElement),
  )
  await press(button(t('Inspect 5xx peak', 'Проверить пик 5xx')))
  const records = svc.locator('.svc-records li')
  await records.filter({ hasText: '503' }).first().waitFor()
  await inScope()
  const selected = ranges.at(-1)
  assert.ok(selected.every(Boolean))
  await press(button(t('Back to chart', 'К графику')))
  const saved = svc.locator('[data-chart-return]')
  await saved.waitFor()
  await svc.locator('.svc-daily-channel[data-delivery-state=accepted]').waitFor()
  assert.ok(
    await saved.evaluate((el) => {
      const box = el.getBoundingClientRect()
      return el === document.activeElement && box.top >= 0 && box.bottom <= innerHeight
    }),
    'The selected chart interval must stay visible after the delivery summary loads',
  )
  await inScope()
  assert.deepEqual(
    await svc.locator('.svc-daily-window time').evaluateAll((nodes) => nodes.map((el) => el.dateTime)),
    selected,
  )
  await page.keyboard.press('Enter')
  const error = records.filter({ hasText: '503' }).filter({ hasText: 'edge' }).first()
  await error.waitFor()
  assert.deepEqual(ranges.at(-1), selected)
  await press(error.getByRole('button'))
  const context = svc.locator('.svc-context')
  await context.getByText('nginx/1', { exact: true }).waitFor()
  const trace = async (base) => {
    await press(base.locator('.svc-trace summary'))
    const stages = base.locator('.svc-trace ol').first()
    await stages
      .locator('li[data-done=true]')
      .nth(closed ? 2 : 4)
      .waitFor()
    assert.deepEqual(
      await stages.locator('li').evaluateAll((rows) => rows.map((r) => r.dataset.done === 'true')),
      [true, true, true, !closed, !closed],
    )
    await base
      .locator('.svc-trace')
      .getByText('#' + incident.id, { exact: true })
      .nth(1)
      .waitFor()
    await fits(page)
  }
  await trace(context)
  const selectedID = await error.getAttribute('data-event-id')
  const traceURL = shop + '/trace?id=' + encodeURIComponent(selectedID)
  const original = await api(traceURL)
  assert.equal(Boolean(original.live.read_at), !closed)
  assert.equal(original.cases[0].id, id)
  assert.ok(instant(incident.accepted_at))
  assert.equal(instant(original.cases[0].notices[0].accepted_at), instant(incident.accepted_at))
  if (closed) {
    // Interrupt one polling read only. Keep the previous receipt visible,
    // then observe a fresh server check after the automatic retry.
    const tracePanel = context.locator('.svc-trace')
    const clock = tracePanel.locator('time').first()
    const last = await clock.getAttribute('datetime')
    await page.route(origin + '/api/v1' + shop + '/trace?*', (r) => r.abort('internetdisconnected'), {
      times: 1,
    })
    const warning = tracePanel.getByRole('alert')
    await warning.filter({ hasText: /Connection lost|Связь прервана/ }).waitFor()
    assert.equal(await clock.getAttribute('datetime'), last)
    await fits(page)
    await warning.waitFor({ state: 'detached' })
    assert.notEqual(await clock.getAttribute('datetime'), last)
    await page.route(origin + '/api/v1/live?*', (r) => r.abort('internetdisconnected'), { times: 1 })
    await press(button(t('Replay this frame in the browser', 'Повторить кадр в браузере'), context))
    await tracePanel.getByText(/Replay unconfirmed|Повтор не подтверждён/).waitFor()
  }
  await press(button(t('Replay this frame in the browser', 'Повторить кадр в браузере'), context))
  await context
    .locator('.svc-trace ol')
    .last()
    .getByText(t('Replay read', 'Повтор прочитан'), { exact: true })
    .waitFor()
  const replay = await api(traceURL)
  assert.ok(replay.replay.sent_at && replay.replay.read_at)
  assert.deepEqual(replay.live, original.live)
  assert.equal(replay.position, original.position)
  assert.deepEqual(received, [testID, incident.id])
  await press(button(t('Follow request', 'Проследить запрос'), context))
  await page.waitForFunction(() => document.querySelectorAll('.svc-records li').length === 2)
  await press(records.filter({ hasText: 'backend' }).getByRole('button'))
  await context.getByText('app/1', { exact: true }).waitFor()
  await press(button(t('Open incident', 'Открыть инцидент'), context))
  const dialog = page.getByRole('dialog')
  await dialog.locator('.svc-daily-finding').waitFor()
  assert.deepEqual(
    await dialog.locator('.svc-daily-finding dt').allInnerTexts(),
    ru
      ? ['Что известно', 'Что неизвестно', 'Что изменилось', 'Что проверить дальше']
      : ['What is known', 'What is unknown', 'What changed', 'What to check next'],
  )
  await trace(dialog)
  await checkUncertainty(dialog, ru)
  const test = dialog.locator('.svc-regression')
  await press(test.locator('summary'))
  await press(button(t('Save regression test', 'Сохранить регрессионный тест'), test))
  await test.getByText(/Saved test|Тест сохранён/).waitFor()
  await press(button(t('Try a nonmatching draft', 'Проверить неверный черновик'), test))
  await press(test.getByText(t('Missed · 3', 'Пропущены · 3'), { exact: true }))
  const evidence = test.getByRole('link', { name: selectedID, exact: true })
  assert.equal(
    await evidence.getAttribute('href'),
    '#services?workspace=' + workspace + '&service=site&event=' + encodeURIComponent(selectedID),
  )
  const fresh = browser.waitForEvent('page')
  await press(evidence)
  const opened = await fresh
  await opened.locator('.svc-context .svc-values').getByText(selectedID, { exact: true }).waitFor()
  await browserStep('close-page', () => opened.close())
  await fits(page)
  await press(button(t('Run saved rule', 'Запустить сохранённое правило'), test))
  await test.getByText(t('Matched · 3', 'Совпадения · 3'), { exact: true }).waitFor()
  await fits(page)
  const preview = page.waitForResponse(
    (response) => new URL(response.url()).pathname === '/api/v1/preview',
  )
  await press(button(t('Check impact', 'Проверить изменения'), test))
  await page.locator('.rules-editor').waitFor()
  assert.equal((await preview).status(), 200)
  const state = await api('/state')
  assert.equal(state.tests.length, 1)
  assert.equal(state.tests[0].case_id, id)
  assert.equal(state.tests[0].positive.length, 3)
  assert.ok(state.tests[0].positive.includes(selectedID))
  assert.equal(state.tests[0].negative.length, 29)
  await checkGatewayRule(page, ru, state.tests[0], selectedID)
  // The Operations visit checks position 33 before history adds another live record.
  if (!closed) await investigateOriginal(page, site, ru, state.cases[0], selectedID)
  // Retry the same save in a fresh tab. Alternate the originating view across languages and widths.
  const returning = await browserStep('new-page', () => browser.newPage())
  try {
    await returning.goto(url + '&service=site')
    await checkSavedReturn(returning, site, ru, state.tests[0], ranges, ru !== closed, selectedID)
    const after = await api('/state')
    assert.deepEqual(after.tests, state.tests)
    assert.deepEqual(after.cases, state.cases)
  } finally {
    await browserStep('close-page', () => returning.close())
  }
  assert.deepEqual(await api('/rule-impact/monitors'), [])
  assert.equal(state.cases.length, 1)
  assert.deepEqual(received, [testID, incident.id])
  assert.deepEqual(errors, [])
}

await withBrowser(async (browser) => {
  for (const ru of [false, true])
    for (const width of [390, 1440]) {
      await laboratory(async (site) => {
        await withBrowserContext(
          browser,
          {
            viewport: { width, height: width === 390 ? 844 : 900 },
            serviceWorkers: 'block',
            reducedMotion: 'reduce',
          },
          async (context) => {
            await exercise(context, site, ru, width === 390)
            console.log('PASS daily service', ru ? 'ru' : 'en', width)
          },
        )
      })
    }
})
