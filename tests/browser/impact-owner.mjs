// Exercise the access-gated Lite panel that the one-site launcher serves.
// All exports and role secrets are disposable. No systemd or host agent is used.
import assert from 'node:assert/strict'
import { createHash, randomBytes } from 'node:crypto'
import { appendFile, mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { child, until } from '../../ops/protection/processes.mjs'
import { withBrowser } from '../protection/browser.mjs'
import { browserStep, withBrowserContext } from '../protection/browser-step.mjs'

const binary = resolve(process.argv[2] || 'bin/bluesoc')
const workspace = 'svc-site'
const path = '/services/site'
const route = '/api/orders'
const impact = '/rule-impact'
const filters = impact + '/monitors'
const button = (root, name) => root.getByRole('button', { name, exact: true })

async function profile(dir) {
  const file = (name) => join(dir, name)
  const write = (name, value) =>
    writeFile(file(name), JSON.stringify(value), { mode: 0o600, flag: 'wx' })
  await mkdir(file('inputs'), { mode: 0o700 })
  await mkdir(file('evidence'), { mode: 0o700 })
  const inputs = [
    ['edge', 'nginx', 'edge-vps'],
    ['backend', 'app', 'app-vps'],
    ['node', 'linux', 'linux-vps'],
  ].map(([source, format, resource]) => ({
    workspace,
    service: 'site',
    environment: 'production',
    source,
    resource,
    format,
    path: file('inputs/' + format + '.jsonl'),
  }))
  for (const input of inputs) await writeFile(input.path, '', { mode: 0o600, flag: 'wx' })
  await write('service-inputs.json', { workspaces: [workspace], inputs })
  // Keep the owner's explicit workspace. A second, read-only account is added
  // for this test only. Neither secret is passed through arguments or a URL.
  const secrets = new Map()
  const accounts = [
    ['owner', 'admin'],
    ['reader', 'viewer'],
  ].map(([id, role]) => {
    const secret = randomBytes(32).toString('hex')
    secrets.set(id, secret)
    return {
      id,
      role,
      workspaces: [workspace],
      token_sha256: createHash('sha256').update(secret).digest('hex'),
    }
  })
  await write('access.json', accounts)
  const args = [
    'serve',
    '-profile',
    'lite',
    '-port',
    '0',
    '-db',
    file('evidence/site.db'),
    '-access',
    file('access.json'),
    '-service-inputs',
    file('service-inputs.json'),
  ]
  const withSite = async (run) => {
    const server = child('isolated one-site Lite', binary, args)
    try {
      const origin = await until(
        () => server.running() && server.state.output.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0],
        'Lite with site access',
      )
      const read = async (url) => {
        const res = await fetch(origin + '/api/v1' + url, {
          headers: { 'X-Workspace': workspace, Authorization: 'Bearer ' + secrets.get('owner') },
          redirect: 'error',
          signal: AbortSignal.timeout(5000),
        })
        assert.equal(res.status, 200, url)
        return res.json()
      }
      await run({ origin, secrets, inputs, read })
      server.running()
    } finally {
      await server.stop()
    }
  }
  return withSite
}

async function visit(browser, site, actor, run) {
  const owner = actor === 'owner'
  return withBrowserContext(
    browser,
    {
      viewport: { width: 1440, height: 900 },
      serviceWorkers: 'block',
      acceptDownloads: false,
    },
    async (ctx) => {
      const errors = []
      const writes = []
      await browserStep('route', () =>
        ctx.route('**/*', (r) => {
          if (new URL(r.request().url()).origin === site.origin) return r.continue()
          errors.push('non-local request')
          return r.abort()
        }),
      )
      const page = await browserStep('new-page', () => ctx.newPage())
      page.setDefaultTimeout(10000)
      page.on('request', (r) => {
        if (r.method() !== 'GET') writes.push(new URL(r.url()).pathname)
      })
      page.on('pageerror', (e) => errors.push(e.name))
      page.on('response', (res) => {
        if (res.status() < 400) return
        const url = new URL(res.url()).pathname
        if (res.status() === 401 && url === '/api/v1/state') return
        errors.push([url, res.status()])
      })
      await page.goto(site.origin)
      await button(page, 'Русский').press('Enter')
      await page.getByLabel('Рабочее пространство', { exact: true }).fill(workspace)
      try {
        await page.getByLabel('Токен доступа').fill(site.secrets.get(actor))
      } catch {
        throw Error('Unable to fill the local access form')
      }
      await button(page, 'Войти').press('Enter')
      await page.locator('.svc').waitFor()
      assert.equal(await page.locator('#current-role').innerText(), owner ? 'admin' : 'viewer')
      assert.equal(await page.locator('#current-role').getAttribute('title'), actor)
      await run(page)
      assert.deepEqual(errors, [])
      if (!owner) assert.deepEqual(writes, [])
    },
  )
}

// Only the two explicitly selected HTTP readers receive records.
async function emit(site, end, offset, count, errors, through) {
  for (const { path: file, format } of site.inputs) {
    if (format === 'linux') continue
    const rows = Array.from({ length: count }, (_, index) =>
      JSON.stringify({
        id: format + '-item-' + (offset + index),
        request_id: (offset + index).toString(16).padStart(32, '0'),
        route,
        method: 'GET',
        status: index < errors ? 503 : 200,
        ts: new Date(end - (count - 1 - index) * 4000).toISOString(),
        ...(format === 'app' ? { latency_ms: 15 } : { request_time: 0.02, decision: 'PASSED' }),
      }),
    )
    await appendFile(file, rows.join('\n') + '\n')
  }
  await until(async () => (await site.read(path)).traffic.paired === through, 'new paired site records')
}

async function post(page, target, control) {
  const [res] = await Promise.all([
    page.waitForResponse(
      (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/v1' + target,
    ),
    control.press('Enter'),
  ])
  assert.equal(res.status(), 200, target)
  return res.json()
}

async function configure(page, site) {
  const svc = page.locator('.svc')
  await button(svc, 'Добавить инфраструктуру').press('Enter')
  await svc.getByRole('radio', { name: /Nginx/ }).press('Space')
  await button(svc, 'Проверить подключение').press('Enter')
  await svc.getByLabel('Название сервиса', { exact: true }).fill('Витрина')
  await svc.locator('textarea').fill(route)
  await svc.getByLabel(/backend · app-vps/).press('Space')
  await svc.getByLabel(/Шлюз заменяет/).press('Space')
  await svc.getByLabel(/У меня есть разрешение/).press('Space')
  await button(svc, 'Подключить источники').press('Enter')
  await svc.locator('.svc-daily-verify').waitFor()
  const info = await site.read(path)
  assert.deepEqual(info.service.sources.map((s) => s.id).sort(), ['backend', 'edge'])
  const end = Date.now() - 38000
  await emit(site, end - 60000, 100, 8, 0, 8)
  await emit(site, end, 200, 8, 3, 16)
  const [issue] = (await site.read(path)).cases
  assert.equal(issue.rule, 'api_errors')
  await button(svc, 'Обзор сервиса').press('Enter')
  await button(svc, 'Открыть инцидент').press('Enter')
  const regression = page.getByRole('dialog').locator('.svc-regression')
  await regression.locator('summary').press('Enter')
  const { test: saved } = await post(
    page,
    path + '/cases/' + issue.id + '/regression',
    button(regression, 'Сохранить регрессионный тест'),
  )
  assert.equal(saved.positive.length, 3)
  assert.match(saved.rule, /http_status_class: 5xx/)
  await button(regression, 'Проверить изменения').press('Enter')
  const panel = page.locator('.rules-output .impact-panel')
  const check = await post(page, impact, panel.locator('.impact-check'))
  assert.equal(check.role, 'admin')
  assert.equal(check.author, 'owner')
  assert.equal(check.action, 'monitor')
  assert.equal(check.status, 'pass')
  assert.equal(check.input.test_id, saved.id)
  assert.equal(check.report.snapshot, saved.snapshot)
  await button(panel, 'Отслеживать новые события').press('Enter')
  assert.deepEqual(await site.read(filters), [])
  // Include a complete pair while confirmation is pending.
  await emit(site, end - 300000, 300, 1, 1, 17)
  const activated = await post(
    page,
    impact + '/' + check.id + '/activate',
    panel.locator('.impact-confirm'),
  )
  assert.equal(activated.stage, 'active')
  assert.equal(activated.reviewer, 'owner')
  assert.equal(activated.through, check.high_water + 2)
  await panel.locator('.impact-confirmed').getByText('Применено', { exact: true }).waitFor()
  const [filter] = await site.read(filters)
  assert.equal(filter.revision, check.id)
  assert.equal(filter.matches, 0)
  await emit(site, end - 360000, 400, 2, 1, 19)
  const [updated] = await site.read(filters)
  assert.equal(updated.matches, 1)
  assert.equal(updated.recent.length, 1)
  await button(page, 'Сервисы').press('Enter')
  await page.locator('.svc .impact-monitors summary').filter({ hasText: 'Совпадения 1' }).waitFor()
  return { end, saved, filter: updated }
}

async function serviceCard(page, filter) {
  const card = page.locator('.svc .impact-monitors')
  const summary = card.locator('summary').filter({ hasText: 'Совпадения 1' })
  await summary.waitFor()
  assert.equal(await summary.locator('strong').textContent(), 'site')
  await summary.press('Enter')
  assert.equal(await card.locator('pre').textContent(), filter.rule)
  await card.getByText('После позиции #' + filter.through, { exact: false }).waitFor()
  await card.getByTitle(filter.recent[0], { exact: true }).press('Enter')
  const evidence = card.locator('.impact-evidence')
  await evidence.locator('dd').getByText('503', { exact: true }).waitFor()
  await evidence.getByText(filter.recent[0], { exact: true }).waitFor()
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 })
    assert.ok(
      await card.evaluate((el) => {
        const host = el.closest('.svc-daily-review')
        const style = getComputedStyle(host)
        const available =
          host.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
        return (
          document.documentElement.scrollWidth <= innerWidth &&
          el.scrollWidth <= el.clientWidth + 1 &&
          el.offsetWidth >= available - 1
        )
      }),
      'Active monitor must fit the service card',
    )
    // A narrow grid cell can wrap every word while passing overflow checks.
    assert.ok(
      await evidence
        .locator('dd')
        .getByText('production', { exact: true })
        .evaluate((el) => {
          const lines = document.createRange()
          lines.selectNodeContents(el)
          return lines.getClientRects().length === 1
        }),
      'The environment should remain readable on one line',
    )
  }
  await page.keyboard.press('Escape')
  await evidence.waitFor({ state: 'hidden' })
  assert.ok(
    await card
      .getByTitle(filter.recent[0], { exact: true })
      .evaluate((el) => el === document.activeElement),
    'Escape restores the monitor match after resizing',
  )
  await button(page, 'Краткая сводка').press('Enter')
  await summary.waitFor()
  await button(page, 'Технические детали').press('Enter')
  await summary.waitFor()
  await page.setViewportSize({ width: 1440, height: 900 })
}

async function restart(browser, site, before) {
  const { saved, filter, end } = before
  assert.deepEqual(await site.read(filters), [filter])
  await visit(browser, site, 'owner', async (page) => {
    const svc = page.locator('.svc')
    await svc.locator('.svc-daily-mode').waitFor()
    await serviceCard(page, filter)
    await button(page, 'Тесты').press('Enter')
    const live = page.locator('.impact-monitors')
    await live.locator('summary').filter({ hasText: 'Совпадения 1' }).press('Enter')
    await live.getByTitle(filter.recent[0], { exact: true }).press('Enter')
    await live.locator('.impact-evidence dd').getByText('503', { exact: true }).waitFor()
    await emit(site, end - 420000, 500, 2, 1, 21)
    await button(page, 'Обновить проверки').press('Enter')
    await live.locator('summary').filter({ hasText: 'Совпадения 2' }).waitFor()
    const [current] = await site.read(filters)
    assert.equal(current.revision, filter.revision)
    assert.equal(current.matches, 2)
    assert.deepEqual(current.recent.slice(1), filter.recent)
  })
  await visit(browser, site, 'reader', async (page) => {
    await button(page.locator('.svc'), 'Открыть инцидент').press('Enter')
    assert.equal(await page.locator('.svc .impact-monitors').count(), 0)
    const dialog = page.getByRole('dialog')
    await dialog.locator('.svc-daily-finding').waitFor()
    assert.equal(await dialog.locator('.svc-regression').count(), 0)
    assert.equal(await button(dialog, 'Сравнить правила и сохранить тест').count(), 0)
    await page.keyboard.press('Escape')
    await button(page, 'Тесты').press('Enter')
    const test = page.locator('.saved-test')
    await test.getByText('Сохранённое правило', { exact: true }).press('Enter')
    assert.equal(await test.locator('pre').textContent(), saved.rule)
    assert.equal(
      await page
        .locator(
          '.impact-panel,.impact-decision,.impact-history,.saved-test textarea,.saved-test button',
        )
        .count(),
      0,
    )
  })
}

const dir = await mkdtemp(join(tmpdir(), 'site-owner-'))
try {
  const withSite = await profile(dir)
  await withBrowser(async (browser) => {
    let before
    await withSite((site) =>
      visit(browser, site, 'owner', async (page) => {
        before = await configure(page, site)
      }),
    )
    await withSite((site) => restart(browser, site, before))
  })
  console.log('PASS scoped Lite owner, explicit future-only monitor, restart and read-only viewer')
} finally {
  await rm(dir, { recursive: true, force: true })
}
