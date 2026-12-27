// One clean, access-controlled Lite site per visit. All setup is through
// the UI. Only the synthetic HTTP exports and the loopback receiver change
// while the owner's summary is open.
import assert from 'node:assert/strict'
import { randomBytes, createHash } from 'node:crypto'
import { once } from 'node:events'
import { appendFile, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { child, shutdownServer, until } from '../../ops/protection/processes.mjs'
import { withBrowser } from '../protection/browser.mjs'
import { browserStep, withBrowserContext } from '../protection/browser-step.mjs'

const binary = resolve(process.argv[2] || 'bin/bluesoc')
const workspace = 'svc-site'
const service = 'site'
const route = '/api/orders'

async function visit(browser, ru, width) {
  const dir = await mkdtemp(join(tmpdir(), 'blue-soc-daily-delivery-'))
  const owner = randomBytes(32).toString('hex')
  const site = { attempts: [], offline: false, reads: [], writes: 0, errors: 0 }
  const inbox = createServer(async (req, res) => {
    try {
      let data = ''
      for await (const chunk of req) data += chunk
      const body = JSON.parse(data)
      assert.ok(req.method === 'POST' && req.url === '/notify')
      assert.ok(body.workspace === workspace && body.service === service && body.receiver === 'duty')
      if (body.kind !== 'test')
        assert.ok(body.kind === 'incident' && body.rule === 'api_errors' && body.route === route)
      assert.ok(/^[a-f0-9]{64}$/.test(body.delivery_id))
      assert.ok(body.delivery_id === req.headers['idempotency-key'])
      const { offline } = site
      site.attempts.push({ kind: body.kind, id: body.delivery_id, offline, time: performance.now() })
      // Keep the port reserved. During the outage no receipt can reach Lite.
      if (offline) return res.destroy()
      res.writeHead(202).end()
    } catch {
      site.errors++
      res.writeHead(400).end()
    }
  })
  let lite
  try {
    inbox.listen(0, '127.0.0.1')
    await once(inbox, 'listening')
    const inputs = [
      ['edge', 'nginx', 'edge-vps'],
      ['backend', 'app', 'app-vps'],
    ].map(([source, format, resource]) => ({
      source,
      format,
      resource,
      workspace,
      service,
      environment: 'production',
      path: join(dir, format + '.jsonl'),
    }))
    const privateFile = { mode: 0o600, flag: 'wx' }
    for (const input of inputs) await writeFile(input.path, '', privateFile)
    await writeFile(
      join(dir, 'access.json'),
      JSON.stringify([
        {
          id: 'owner',
          role: 'admin',
          workspaces: [workspace],
          token_sha256: createHash('sha256').update(owner).digest('hex'),
        },
      ]),
      privateFile,
    )
    await writeFile(
      join(dir, 'site.json'),
      JSON.stringify({
        workspaces: [workspace],
        inputs,
        receivers: [{ workspace, service, id: 'duty', channel: 'webhook', port: inbox.address().port }],
      }),
      privateFile,
    )
    lite = child('private Lite', binary, [
      'serve',
      '-profile',
      'lite',
      '-port',
      '0',
      '-db',
      join(dir, 'site.db'),
      '-access',
      join(dir, 'access.json'),
      '-service-inputs',
      join(dir, 'site.json'),
    ])
    const origin = await until(
      () => lite.running() && lite.state.output.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0],
      'private Lite origin',
    )
    await withBrowserContext(
      browser,
      {
        serviceWorkers: 'block',
        acceptDownloads: false,
        reducedMotion: 'reduce',
        viewport: { width, height: width === 390 ? 844 : 900 },
      },
      async (ctx) => {
        await browserStep('route', () =>
          ctx.route('**/*', (route) => {
            if (new URL(route.request().url()).origin !== origin) {
              site.errors++
              return route.abort()
            }
            return route.continue()
          }),
        )
        const page = await browserStep('new-page', () => ctx.newPage())
        page.on('pageerror', () => site.errors++)
        page.on('request', (req) => {
          if (req.method() !== 'GET') site.writes++
          else if (new URL(req.url()).pathname === '/api/v1/services/site/notifications')
            site.reads.push(performance.now())
        })
        await page.goto(origin + '/#services?workspace=' + workspace)
        const t = (en, local) => (ru ? local : en)
        const button = (name) => page.getByRole('button', { name, exact: true })
        if (ru) await button('Русский').click()
        assert.equal(
          await page.getByLabel(t('Workspace ID', 'Рабочее пространство')).inputValue(),
          workspace,
        )
        try {
          await page.locator('form.unlock input[name=token]').fill(owner)
        } catch {
          throw Error('Local access form unavailable')
        }
        await button(t('Unlock', 'Войти')).click()
        await page.locator('.svc').waitFor()
        assert.equal(await page.locator('#current-role').innerText(), 'admin')
        const metrics = await exercise(page, site, inputs, t, width)
        assert.equal(site.errors, 0)
        lite.running()
        console.log('PASS daily delivery', ru ? 'ru' : 'en', width, metrics)
      },
    )
  } finally {
    await lite?.stop()
    await shutdownServer(inbox)
    await rm(dir, { recursive: true, force: true })
  }
}

async function emit(inputs, end, phase) {
  for (const { format, path } of inputs) {
    const rows = Array.from({ length: 8 }, (_, i) =>
      JSON.stringify({
        id: format + '-order-' + phase + '-' + i,
        request_id: (100 + phase * 8 + i).toString(16).padStart(32, '0'),
        ts: new Date(end - (1 - phase) * 60000 - (7 - i) * 4000).toISOString(),
        method: 'GET',
        route,
        status: phase && i < 3 ? 503 : 200,
        ...(format === 'nginx' ? { request_time: 0.02, decision: 'PASSED' } : { latency_ms: 15 }),
      }),
    )
    await appendFile(path, rows.join('\n') + '\n')
  }
}

async function fits(page) {
  const overflow = await page.evaluate(() =>
    [
      ...document.querySelectorAll('html,main,.svc,.svc-panel,.svc-daily-channel,[data-delivery-id]'),
    ].some((el) => el.clientWidth && el.scrollWidth > el.clientWidth + 1),
  )
  assert.equal(overflow, false, 'Delivery should fit the current screen')
}

async function exercise(page, site, inputs, t, width) {
  const svc = page.locator('.svc')
  const button = (name) => svc.getByRole('button', { name, exact: true })
  const field = (name) => svc.getByLabel(name, { exact: true })
  const overview = () =>
    width === 390
      ? svc.locator('.svc-tools select').selectOption('overview')
      : button(t('Overview', 'Обзор сервиса')).click()
  const channel = (state) => svc.locator('.svc-daily-channel[data-delivery-state="' + state + '"]')
  // This is an ordinary HTTP receiver. Blue Inbox is only a conditional
  // instruction. Opening the instructions must never act on the delivery.
  async function checkLookup(article, id) {
    const before = site.writes
    const lookup = article.locator('.svc-inbox-lookup')
    const summary = lookup.locator('summary')
    await summary.waitFor()
    assert.equal(
      await summary.innerText(),
      t(
        'If you installed Blue Inbox with one-site.sh',
        'Если вы установили Blue Inbox через one-site.sh',
      ),
    )
    assert.equal(await lookup.getAttribute('open'), null)
    await summary.press('Enter')
    await lookup.getByText(/another webhook|другого webhook/).waitFor()
    await lookup.getByText(/human acknowledgement|подтверждение человеком/).waitFor()
    assert.equal(await lookup.locator('button,a,input').count(), 0)
    const commands = lookup.locator('pre')
    assert.deepEqual(await commands.allTextContents(), [
      'sh one-site.sh receipt ' + id,
      'sh one-site.sh inbox',
    ])
    assert.ok(
      await commands.evaluateAll((nodes) =>
        nodes.every(
          (el) =>
            el.clientWidth > 0 &&
            el.scrollWidth <= el.clientWidth + 1 &&
            el.scrollHeight <= el.clientHeight + 1 &&
            el.getBoundingClientRect().right <= innerWidth + 1,
        ),
      ),
      'Both commands and the entire ID should fit without clipping',
    )
    await fits(page)
    await summary.press('Enter')
    assert.equal(await lookup.getAttribute('open'), null)
    assert.equal(site.writes, before)
  }
  await button(t('Add Infrastructure', 'Добавить инфраструктуру')).click()
  await svc.getByRole('radio', { name: /Nginx/ }).press('Space')
  await button(t('Review connection', 'Проверить подключение')).click()
  await field(t('Service name', 'Название сервиса')).fill(t('Store', 'Витрина'))
  await svc.locator('textarea').fill(route)
  await svc.getByLabel(/backend · app-vps/).check()
  await svc.getByLabel(/The gateway replaces|Шлюз заменяет/).check()
  await svc.getByLabel(/I have permission|У меня есть разрешение/).check()
  await button(t('Connect sources', 'Подключить источники')).click()
  await svc.locator('.svc-daily-verify > summary').click()
  await button(t('Review and test channel', 'К проверке канала')).click()
  await button(t('Send test notification', 'Отправить тестовое уведомление')).click()
  await svc.locator('article[data-delivery-id] strong[data-tone=ok]').waitFor()
  assert.deepEqual(
    site.attempts.map((r) => r.kind),
    ['test'],
  )
  await checkLookup(
    svc.locator('article').filter({
      has: page.getByRole('button', {
        name: t('Send test notification', 'Отправить тестовое уведомление'),
        exact: true,
      }),
    }),
    site.attempts[0].id,
  )
  await overview()
  await channel('off')
    .getByText(t('Incident notifications off', 'Уведомления об инцидентах выключены'))
    .waitFor()
  await channel('off').locator('button').press('Enter')
  await svc
    .getByRole('combobox', { name: t('Minimum severity', 'Минимальная важность') })
    .selectOption('medium')
  await field(t('Send incident updates', 'Отправлять изменения по инцидентам')).check()
  await button(t('Preview route', 'Проверить условия')).click()
  await button(t('Save route', 'Сохранить маршрут')).click()
  await svc.getByText(t('Delivery settings saved.', 'Настройки доставки сохранены.')).waitFor()
  // A stale filter must not hide the ID selected from the overview.
  const filter = svc.getByRole('combobox', { name: t('Delivery state', 'Статус доставки') })
  await filter.selectOption('failed')
  await svc.getByText(/No deliveries on this page|Нет доставок по выбранному фильтру/).waitFor()
  site.reads = []
  const writes = site.writes
  await overview()
  await channel('unconfirmed').waitFor()
  await button(t('Brief summary', 'Краткая сводка')).press('Enter')
  await svc.locator('.svc-daily-receipts').getByText('duty', { exact: true }).waitFor()
  const end = Date.now() - 38000
  await emit(inputs, end, 0)
  for (const source of ['edge', 'backend'])
    await svc.locator('[data-source-check="' + source + '"] button').waitFor()
  await channel('unconfirmed').scrollIntoViewIfNeeded()
  site.offline = true
  await emit(inputs, end, 1)
  const delayed = channel('unavailable')
  await delayed.getByText(t('Receiver unavailable', 'Получатель недоступен')).waitFor()
  const detected = performance.now()
  await until(() => site.attempts.length >= 3, 'repeated delivery while offline')
  const first = site.attempts[1]
  assert.equal(first.kind, 'incident')
  assert.notEqual(first.id, site.attempts[0].id)
  assert.equal(await delayed.locator('button').getAttribute('data-receipt-id'), first.id)
  assert.match(
    await delayed.innerText(),
    /duty.*(?:Pending|В очереди)\s1.*(?:Longest wait|Макс\. ожидание)/s,
  )
  await fits(page)
  site.offline = false
  const accepted = channel('accepted')
  const human = t('No human acknowledgement', 'Нет подтверждения от человека')
  await accepted.getByText(t('Message accepted by channel', 'Сообщение принято каналом')).waitFor()
  await accepted.getByText(new RegExp(human)).waitFor()
  const restored = performance.now()
  const attempt = site.attempts.at(-1)
  assert.ok(!attempt.offline && attempt.id === first.id)
  assert.ok(site.attempts.slice(1, -1).every((r) => r.offline && r.id === first.id))
  assert.ok(
    site.reads.length >= 3 && site.reads.slice(1).every((time, i) => time - site.reads[i] > 6000),
    'The summary and source checks must share one poll',
  )
  const link = accepted.locator('button')
  assert.equal(await link.getAttribute('data-receipt-id'), first.id)
  assert.equal(await accepted.getByText(/Pending|В очереди/).count(), 0)
  await fits(page)
  await link.press('Enter')
  const target = svc.locator('article[data-delivery-id]:focus')
  await target.locator('details[open] code').waitFor()
  assert.equal(await filter.inputValue(), 'all')
  assert.equal(await target.getAttribute('data-delivery-id'), first.id)
  assert.equal(await target.locator('details code').innerText(), first.id)
  await target.getByText(t('Accepted by channel', 'Принято каналом'), { exact: true }).waitFor()
  await target.getByText(human, { exact: true }).waitFor()
  assert.equal(await target.locator('details code').count(), 1)
  assert.ok(
    await target.getByRole('button', { name: t('Acknowledge', 'Отметить прочитанным') }).isEnabled(),
  )
  const receipt = svc.locator('article[data-delivery-id="' + first.id + '"]')
  await checkLookup(receipt, first.id)
  await receipt.getByText(human, { exact: true }).waitFor()
  await fits(page)
  assert.equal(site.writes, writes, 'Observing and opening a receipt must not change anything')
  return {
    attempts: site.attempts.length - 1,
    outageVisibleMs: Math.round(detected - first.time),
    acceptanceVisibleMs: Math.round(restored - attempt.time),
  }
}

await withBrowser(async (browser) => {
  for (const ru of [true, false]) for (const width of [390, 1440]) await visit(browser, ru, width)
})
