// Test only disposable Lite instances and a synthetic Ollama protocol peer.
// No installed model, external service, existing database or token is used.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { chromium } from 'playwright-core'

process.umask(0o077)
const binary = path.resolve(process.argv[2] || 'bin/bluesoc')
const executablePath =
  process.env.BROWSER_PATH ||
  [
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find(existsSync)
assert(existsSync(binary) && executablePath, 'Requires a Blue SOC binary and a local Chromium browser.')
const sha = (value) => createHash('sha256').update(value).digest('hex')
const workspace = 'demo-third-export'
const method = 'simulator · coastal:blue'
const model = 'coastal:blue'
const wrong = 'coastal:sand'
const longName = 'local-lab/' + 'ocean'.repeat(45) + ':day'
const directory = [
  model,
  wrong,
  longName,
  ...Array.from({ length: 98 }, (_, index) => 'fixture-' + index),
]
const roles = ['admin', 'analyst', 'viewer']
const tokens = Object.fromEntries(roles.map((role) => [role, randomBytes(32).toString('hex')]))
const errors = []
const calls = []
const tests = []
const widths = [
  390, 601, 720, 721, 768, 820, 821, 900, 979, 980, 1024, 1071, 1121, 1221, 1400, 1440, 1601, 1920,
]
const layoutProblems = []
let summary
let mode = 'empty'
let cancelled = false
async function until(check) {
  const deadline = Date.now() + 6000
  while (Date.now() < deadline) {
    if (await check()) return
    await sleep(25)
  }
  throw Error('Provider cancellation was not observed')
}
const peer = createServer(async (req, res) => {
  try {
    assert.equal(req.headers.authorization, undefined)
    if (req.method === 'GET' && req.url === '/api/tags') {
      calls.push(mode)
      if (mode === 'failure') {
        res.writeHead(503, { 'Content-Type': 'application/json' })
        res.end('{"error":"PRIVATE_FIXTURE_DETAIL"}')
        return
      }
      res.setHeader('Content-Type', 'application/json')
      const names = mode === 'empty' ? [] : directory
      res.end(JSON.stringify({ models: names.map((name) => ({ name })) }))
      return
    }
    assert.equal(req.method, 'POST')
    assert.equal(req.url, '/api/generate')
    let raw = ''
    for await (const data of req) {
      raw += data
      assert(raw.length <= 4096)
    }
    const payload = JSON.parse(raw)
    assert([model, wrong].includes(payload.model))
    assert.match(payload.prompt, /synthetic case/)
    assert.doesNotMatch(raw, /LAB-01|LedgerExport|report[s]?[.]example[.]invalid|e06|PRIVATE_QUESTION/)
    assert.equal(payload.options.num_predict, 48)
    if (mode === 'stall') {
      assert.equal(payload.stream, false)
      assert.equal(payload.model, model)
      calls.push('stall')
      res.once('close', () => {
        cancelled = !res.writableEnded
      })
      return
    }
    calls.push(payload.stream ? 'stream' : payload.model)
    const answer = JSON.stringify({ transfer_established: payload.model === wrong })
    const final = {
      model: payload.model,
      done: true,
      done_reason: 'stop',
      prompt_eval_count: 15,
      eval_count: 5,
    }
    if (payload.stream) {
      res.setHeader('Content-Type', 'application/x-ndjson')
      res.write(
        JSON.stringify({ model: payload.model, response: answer.slice(0, 6), done: false }) + '\n',
      )
      res.end(JSON.stringify({ ...final, response: answer.slice(6) }) + '\n')
    } else {
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify({ ...final, response: answer }))
    }
  } catch {
    errors.push('Unexpected simulator request')
    res.destroy()
  }
})
const root = await mkdtemp(path.join(tmpdir(), 'blue-ai-locales-'))
const opts = { mode: 0o600, flag: 'wx' }
let app, browser, origin
async function boot(file, guarded = false) {
  const args = ['serve', '-db', 'demo.db', '-port', '0']
  if (file) args.push('-ai-config', file)
  if (guarded) args.push('-access', 'policy.json')
  app = spawn(binary, args, {
    cwd: root,
    env: { HOME: root, PATH: '/nonexistent' },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  let output = ''
  app.on('error', () => errors.push('Lite launch failed'))
  for (const source of [app.stdout, app.stderr])
    source.on('data', (chunk) => {
      output = (output + chunk).slice(-2048)
    })
  const deadline = Date.now() + 12000
  while (Date.now() < deadline) {
    assert.equal(app.exitCode, null, 'Lite exited before reporting its origin')
    const url = output.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
    if (url) {
      origin = url
      return
    }
    await sleep(25)
  }
  throw Error('Lite startup timeout')
}
async function stop() {
  if (!app?.pid || app.exitCode !== null || app.signalCode !== null) return
  const done = once(app, 'exit')
  app.kill('SIGTERM')
  const timeout = setTimeout(() => app.kill('SIGKILL'), 6000)
  try {
    await done
  } finally {
    clearTimeout(timeout)
  }
}
async function get(route, role, status = 200) {
  const response = await fetch(origin + '/api/v1/' + route, {
    signal: AbortSignal.timeout(6000),
    redirect: 'error',
    headers: { 'X-Workspace': workspace, ...(role ? { Authorization: 'Bearer ' + tokens[role] } : {}) },
  })
  assert.equal(response.status, status, route)
  return response.json()
}
const button = (p, name) => p.getByRole('button', { name, exact: true })
const text = (p, word) => p.getByText(word, { exact: true }).waitFor()
const field = (p, name) => p.getByRole('combobox', { name, exact: true })
const enabled = (p) => p.locator('.ai-busy').waitFor({ state: 'hidden' })
async function session(role) {
  const source = origin
  const context = await browser.newContext({
    serviceWorkers: 'block',
    viewport: { width: 1440, height: 940 },
    timezoneId: 'Asia/Bishkek',
  })
  await context.route('**/*', (route) => {
    const req = route.request()
    const url = new URL(req.url())
    if (
      url.origin === source &&
      !Object.values(tokens).some((v) => req.url().includes(v) || req.postData()?.includes(v))
    )
      return route.continue()
    errors.push('Unexpected browser destination or token disclosure')
    return route.abort()
  })
  await context.routeWebSocket('**/*', (socket) => {
    errors.push('Unexpected WebSocket')
    return socket.close()
  })
  const page = await context.newPage()
  page.setDefaultTimeout(8500)
  page.on('pageerror', () => errors.push('Page error'))
  await page.goto(origin)
  if (role) {
    await page.getByLabel('Access token').fill(tokens[role])
    await button(page, 'Unlock').click()
    await page.locator('#current-role').filter({ hasText: role }).waitFor()
  }
  await page.getByTestId('event-e08').waitFor()
  return page
}
async function connections(p) {
  await p.keyboard.press('Control+k')
  const search = p.getByRole('textbox', { name: 'Find command' })
  await search.fill('Connections')
  await p.keyboard.press('Enter')
  await p.getByRole('heading', { name: 'AI Connections', exact: true }).waitFor()
}
async function save(p, name, file) {
  const [download] = await Promise.all([p.waitForEvent('download'), button(p, name).click()])
  const body = await readFile(await download.path(), 'utf8')
  await download.delete()
  assert.doesNotMatch(body, /api_key|token_sha256|https:\/\//)
  await writeFile(path.join(root, file), body, opts)
  return JSON.parse(body).profiles
}

async function adapterGuide(p, kinds) {
  const guide = p.locator('.ai-adapters')
  await guide.locator('summary').click()
  const local = ['ollama', 'lmstudio', 'llamacpp', 'vllm']
  for (const ru of [false, true]) {
    if (ru) await button(p, 'Переключить на русский').click()
    const choose = field(guide, ru ? 'Справка по адаптеру' : 'Adapter reference')
    assert.deepEqual(
      await choose.locator('option').evaluateAll((options) => options.map((o) => o.value)),
      kinds,
    )
    for (const kind of kinds) {
      await choose.selectOption(kind)
      const [base, catalog, generation, access] = await guide.locator('dd').allTextContents()
      assert(base && catalog && generation && access)
      assert.match(generation, /^\//)
      assert.equal(access.includes(ru ? 'Только локально' : 'Loopback only'), local.includes(kind))
      if (kind === 'vertex') assert.equal(catalog, ru ? 'Только ручной ввод ID' : 'Manual IDs only')
      if (kind === 'ollama') assert((await guide.innerText()).includes('CLI'))
      if (kind === 'litellm') assert(!local.includes(kind) && base.includes('127.0.0.1'))
      if (kind === 'gemini') assert.match(generation, /generateContent/)
      if (kind === 'xai') assert.equal(generation, '/responses')
      if (kind === 'anthropic') assert.equal(generation, '/messages')
      if (ru) assert.match(await guide.locator('p').innerText(), /[а-яё]/i)
    }
  }
  await button(p, 'Switch to English').click()
  tests.push('18 adapter references in both languages without provider calls')
}

async function layout(p, screen) {
  const panel = p.locator('.ai-main')
  for (const width of widths) {
    await p.setViewportSize({ width, height: 940 })
    const problem = await panel.evaluate((root) => {
      const header = document.querySelector('.top')
      const bounds = header.getBoundingClientRect()
      for (const action of header.querySelectorAll('nav button')) {
        const rect = action.getBoundingClientRect()
        if (
          rect.top < bounds.top - 1 ||
          rect.bottom > bounds.bottom + 1 ||
          action.scrollWidth > action.clientWidth + 1
        )
          return 'navigation button'
      }
      const shape = root.getBoundingClientRect()
      if (root.scrollWidth > root.clientWidth + 1 || shape.right > innerWidth + 1 || shape.left < -1)
        return [
          root.clientWidth,
          root.scrollWidth,
          Math.round(shape.right),
          innerWidth,
          document.querySelector('.top')?.scrollWidth,
          Array.from(root.querySelectorAll('*'))
            .filter((n) => n.getBoundingClientRect().right > shape.right + 1)
            .map((n) => n.nodeName + '.' + n.className)
            .slice(0, 4),
        ].join('/')
      for (const node of root.querySelectorAll(
        'button,select,textarea,input,summary,legend,fieldset,code',
      )) {
        const box = node.getBoundingClientRect()
        if (!box.width) continue
        if (box.right > shape.right + 1 || box.left < shape.left - 1) return node.nodeName
        if (node.tagName === 'BUTTON' && node.scrollWidth > node.clientWidth + 1) return 'clipped button'
      }
      return ''
    })
    if (problem) {
      const info = screen + ' width ' + width + ' overflow ' + problem
      layoutProblems.push(info)
      console.error(info)
    }
  }
  await p.setViewportSize({ width: 1440, height: 940 })
  await panel.evaluate((root) => {
    root.style.zoom = '2'
  })
  const fits = await panel.evaluate(
    (root) =>
      root.scrollWidth <= root.clientWidth + 1 && root.getBoundingClientRect().right <= innerWidth + 1,
  )
  if (!fits) {
    layoutProblems.push(screen + ' CSS zoom 200%')
    console.error(screen + ' CSS zoom 200%')
  }
  await panel.evaluate((root) => root.style.removeProperty('zoom'))
}
async function investigate(p, role, ru) {
  const submit = button(p, ru ? 'Начать анализ' : 'Investigate')
  const question = p.getByRole('textbox', { name: ru ? 'Вопрос по делу' : 'Case question' })
  assert.equal(await field(p, ru ? 'Метод анализа' : 'Analysis method').inputValue(), '')
  await question.fill(ru ? 'Что произошло?' : 'What happened?')
  const [reply] = await Promise.all([
    p.waitForResponse((r) => r.url().endsWith('/analyst/run')),
    submit.click(),
  ])
  assert.equal(reply.status(), 200)
  const sent = reply.request().postDataJSON()
  assert.deepEqual(sent.routes, [])
  assert.deepEqual(sent.reviewers, {})
  const { report } = await reply.json()
  assert.equal(report.provider, 'deterministic-local')
  assert.equal(report.verified, true)
  const state = await get('state', role)
  const events = state.cases[0].event_ids
  assert(
    report.findings.length > 0 &&
      report.findings.every(
        (f) => f.verified && f.event_ids.length > 0 && f.event_ids.every((id) => events.includes(id)),
      ),
  )
  await text(p, ru ? 'Ссылки проверены' : 'Citations verified')
  const citations = await p.locator('.ai-answer .ai-cite').allTextContents()
  assert.deepEqual(
    citations,
    report.findings.flatMap((f) => f.event_ids),
  )
  await enabled(p)
  return citations.length
}
try {
  peer.listen(0, '127.0.0.1')
  await once(peer, 'listening')
  const simulated = 'http://127.0.0.1:' + peer.address().port
  browser = await chromium.launch({
    executablePath,
    headless: true,
    args: ['--disable-background-networking', '--disable-component-update', '--no-first-run'],
  })
  await writeFile(
    path.join(root, 'policy.json'),
    JSON.stringify(
      roles.map((role) => ({
        id: 'training-' + role,
        role,
        workspaces: [workspace],
        token_sha256: sha(tokens[role]),
      })),
    ),
    opts,
  )

  await boot()
  const initial = await session()
  // One isolated GET transport failure exercises retry without changing server state.
  await initial.route('**/api/v1/providers', (r) => r.abort('failed'), { times: 1 })
  await initial.keyboard.press('Control+k')
  await button(initial, 'Settings · AI Connections').click()
  await button(initial, 'Retry loading').click()
  await text(initial, 'No AI connections configured')
  const empty = await get('providers')
  assert.equal(empty.disabled, undefined)
  assert.deepEqual(empty.profiles, [])
  assert.equal(empty.kinds.length, 18)
  await adapterGuide(initial, empty.kinds)
  const editor = initial.getByTestId('provider-setup')
  await editor.locator('summary').click()
  assert.equal(await field(editor, 'Privacy').inputValue(), 'off')
  const disabled = await save(initial, 'Download JSON', 'disabled.json')
  assert.deepEqual(disabled, [{ workspace, disabled: true }])
  await layout(initial, 'EN draft')
  await field(editor, 'Privacy').selectOption('external')
  await field(editor, 'Adapter').selectOption('litellm')
  await editor.locator('[name="base_url"]').fill(simulated + '/v1')
  await editor.locator('[name="models"]').fill(model)
  await editor.locator('[name="budget"]').fill('0.000002')
  await editor.locator('[name="region"]').fill('test')
  await editor.locator('[name="max_cost"]').fill('0.000001')
  const [manual] = await save(initial, 'Download JSON', 'manual.json')
  assert(manual.providers.length === 1 && manual.providers[0].external)
  assert.equal(manual.providers[0].base_url, simulated + '/v1')
  assert.equal(manual.providers[0].max_cost_microusd, 1)
  assert.equal(manual.budget_microusd, 2)
  await initial.context().close()
  await stop()
  tests.push('empty settings, GET retry, exported disabled profile')

  await boot('disabled.json')
  const off = await session()
  await connections(off)
  await text(off, 'AI is disabled for this workspace')
  const disabledState = await get('providers')
  assert(disabledState.disabled && !disabledState.personal)
  assert.deepEqual(disabledState.profiles, [])
  assert.equal(disabledState.tokens, undefined)
  assert.equal(await button(off, 'Test connection').count(), 0)
  await button(off, 'Переключить на русский').click()
  await text(off, 'ИИ отключён в этом рабочем пространстве')
  await button(off, 'К расследованию без модели').click()
  const ruCitations = await investigate(off, undefined, true)
  await layout(off, 'RU deterministic investigation')
  await button(off, 'Автоматизация').click()
  await text(off, 'Активен · Помощник')
  await field(off, 'Режим рабочего пространства').selectOption('supervised')
  await button(off, 'Сохранить и проверить дела').click()
  await text(off, 'Активен · Автоматизация под контролем')
  await off.locator('.modes summary').filter({ hasText: 'Предложенный план' }).click()
  await text(off, 'Проверить сетевые данные')
  await layout(off, 'RU automation')
  await button(off, 'Switch to English').click()
  await text(off, 'Active · Supervised autopilot')
  await field(off, 'Mode for this workspace').selectOption('copilot')
  await button(off, 'Save mode').click()
  await text(off, 'Active · Copilot')
  await button(off, 'Providers').click()
  await button(off, 'Переключить на русский').click()
  const edit = off.getByTestId('provider-setup')
  await edit.locator('summary').click()
  await field(edit, 'Приватность').selectOption('local')
  await field(edit, 'Адаптер').selectOption('ollama')
  await edit.locator('[name="id"]').fill('simulator')
  await edit.locator('[name="base_url"]').fill('https://example.invalid')
  assert(await button(edit, 'Скачать JSON').isDisabled())
  await edit.locator('[name="base_url"]').fill(simulated)
  await edit.locator('[name="output_tokens"]').fill('108')
  await field(edit, 'Каталог моделей').selectOption('dynamic')
  await button(edit, 'Добавить профиль').click()
  const second = edit.locator('fieldset').nth(1)
  await second.locator('[name="actor"]').fill('training-analyst')
  assert.equal(await field(second, 'Приватность').inputValue(), 'off')
  await layout(off, 'RU two-profile draft')
  const profiles = await save(off, 'Скачать JSON', 'local.json')
  assert.deepEqual(profiles, [
    {
      workspace,
      local_only: true,
      output_tokens: 108,
      budget_microusd: 0,
      providers: [{ id: 'simulator', kind: 'ollama', base_url: simulated, models: [], external: false }],
    },
    { workspace, actor: 'training-analyst', disabled: true },
  ])
  assert.deepEqual(await get('providers'), disabledState)
  assert.deepEqual(calls, [])
  await off.context().close()
  await stop()
  tests.push(
    'workspace disabled after restart, RU local report, reversible automation, two-profile export',
  )

  await boot('local.json', true)
  const admin = await session('admin')
  const analyst = await session('analyst')
  const viewer = await session('viewer')
  assert(await button(viewer, 'AI').isDisabled())
  await get('providers', 'viewer', 403)
  await viewer.context().close()
  await Promise.all([connections(admin), connections(analyst)])
  await text(analyst, 'AI is disabled for your account')
  const personal = await get('providers', 'analyst')
  assert(personal.disabled && personal.personal && !personal.profiles.length)
  assert.equal(await analyst.getByTestId('provider-setup').count(), 0)
  await button(analyst, 'Переключить на русский').click()
  await text(analyst, 'ИИ отключён для вашей учётной записи')
  assert.equal(await button(analyst, 'Проверить соединение').count(), 0)
  await button(analyst, 'К расследованию без модели').click()
  await button(analyst, 'Switch to English').click()
  const enCitations = await investigate(analyst, 'analyst', false)
  assert.deepEqual(calls, [])
  tests.push('viewer denied, personal profile disabled, EN local report')

  // This dedicated UI fixture represents a previously returned provider
  // catalog. No model discovery, provider endpoint or credentials are used.
  const prices = await session('admin')
  const priceConfig = await get('providers', 'admin')
  priceConfig.profiles[0] = {
    id: 'catalog-example',
    kind: 'openrouter',
    external: true,
    models: ['example/synthetic'],
    max_cost_microusd: 3000,
    catalog: {
      source: 'openrouter',
      order: 'weekly_tokens_text',
      total: 1,
      truncated: false,
      retrieved_at: '2026-01-01T00:00:00Z',
      models: [
        {
          id: 'example/synthetic',
          text_output: 'supported',
          json_output: 'unknown',
          input_usd_per_token: '0.000000125',
          output_usd_per_token: '0.0000075',
        },
      ],
    },
  }
  // The UI receives only a capability. Two roots for the same adapter
  // behave differently without revealing either configured address.
  const discoveryProfiles = [
    { id: 'manual-vertex', kind: 'vertex', catalog_supported: false },
    { id: 'manual-bedrock', kind: 'bedrock', catalog_supported: false },
    { id: 'mantle-bedrock', kind: 'bedrock', catalog_supported: true },
  ]
  for (const profile of discoveryProfiles) {
    priceConfig.profiles.push({
      ...profile,
      external: true,
      models: ['synthetic-model'],
      max_cost_microusd: 3000,
    })
  }
  await prices.route(origin + '/api/v1/providers', (r) => r.fulfill({ json: priceConfig }), { times: 1 })
  await connections(prices)
  await prices.locator('[data-age="stale"]').waitFor()
  for (const profile of discoveryProfiles) {
    const card = prices.locator('.ai-connection').filter({ hasText: profile.id })
    assert.equal(await button(card, 'Test connection').isEnabled(), profile.catalog_supported)
    if (!profile.catalog_supported) {
      await card.getByText(/no model catalog.*synthetic test/).waitFor()
      const fixed = card.getByRole('checkbox', { name: 'synthetic-model', exact: true })
      await fixed.check()
      assert(await fixed.isChecked())
      await fixed.uncheck()
    }
  }
  await prices.locator('.ai-connection summary').click()
  await text(prices, 'Estimated request · 0.002 USD')
  await prices.locator('.ai-estimator').getByLabel('Input tokens').fill('8000')
  await prices.locator('.ai-estimator').getByLabel('Output tokens').fill('1')
  await text(prices, 'Estimated request · 0.0010075 USD')
  await button(prices, 'Переключить на русский').click()
  await text(prices, 'Оценка запроса · 0,0010075 USD')
  assert.equal(await prices.getByText(/каталогу.*синтетического теста/).count(), 2)
  await prices.locator('.ai-estimator').getByLabel('Входные токены').fill('-1')
  await prices.locator('.ai-estimator [role="alert"]').waitFor()
  assert.equal(await prices.getByText(/Оценка запроса/).count(), 0)
  await layout(prices, 'RU catalog price fixture')
  await prices.context().close()
  assert.deepEqual(calls, [])
  tests.push(
    'UI fixture only: stale OpenRouter catalog, decimal USD input/output rates and missing-price handling, no dispatch',
    'UI fixture only: Vertex and Bedrock manual IDs selectable with catalog tests disabled, Mantle catalog test enabled',
  )
  await text(admin, 'Discovery has not run')
  await button(admin, 'Test connection').click()
  await text(admin, 'The catalog has no available models.')
  await enabled(admin)
  mode = 'full'
  await button(admin, 'Test connection').click()
  await admin.getByText(/100 \/ 101/).waitFor()
  await enabled(admin)
  const catalog = (await get('providers', 'admin')).profiles[0].catalog
  assert(catalog.truncated && catalog.total === 101)
  assert.deepEqual(
    catalog.models.map((entry) => entry.id),
    directory.slice(0, 100),
  )
  assert.equal(await admin.locator('.ai-compare-list input').count(), 100)
  await admin.locator('.ai-connection summary').click()
  await layout(admin, 'EN long catalog')
  assert.equal(await admin.locator('[data-price="incomplete"]').count(), 100)
  assert.match(
    await admin.locator('[data-price]').first().innerText(),
    /input price unavailable · output price unavailable/,
  )
  assert.equal(await admin.locator('[data-age="recent"]').count(), 1)
  assert.equal(await admin.locator('.ai-estimator').count(), 0)
  const search = admin.getByRole('searchbox')
  await search.fill('missing-lab')
  await text(admin, 'No matching models')
  await search.fill('coastal:')
  await button(admin, 'Переключить на русский').click()
  assert.equal(await search.inputValue(), 'coastal:')
  assert.equal(await admin.locator('.ai-compare-list input').count(), 2)
  const ruCard = admin.locator('.ai-connection')
  assert.match(await ruCard.innerText(), /Текст · Нет сведений · JSON · Нет сведений/)
  assert.doesNotMatch(
    await ruCard.innerText(),
    /unknown|provider_order|Local only|Discovery|models found/i,
  )
  assert.match(await ruCard.locator('[data-price]').first().innerText(), /цена неизвестна/)
  mode = 'failure'
  await button(admin, 'Проверить соединение').click()
  await ruCard.getByText(/Показан предыдущий каталог/).waitFor()
  await enabled(admin)
  assert.deepEqual((await get('providers', 'admin')).profiles[0].catalog, catalog)
  assert.doesNotMatch(await ruCard.innerText(), /PRIVATE_FIXTURE_DETAIL/)
  await button(admin, 'Switch to English').click()
  await ruCard.getByText(/Showing the previous catalog/).waitFor()
  mode = 'full'
  await button(admin, 'Test connection').click()
  await text(ruCard, 'Catalog retrieved')
  await enabled(admin)
  assert.deepEqual(calls, ['empty', 'full', 'failure', 'full'])
  tests.push('empty, 101 found, 100 retained, filter, failed refresh, cached metadata, retry')
  await field(admin, 'Analysis method').selectOption({ label: method })
  await admin.locator('.ai-review summary').click()
  await field(admin, 'Alert triage').selectOption({ label: method })
  await button(admin, 'Save model defaults').click()
  await text(admin, 'Defaults saved')
  await enabled(admin)
  const defaults = (await get('providers', 'admin')).defaults
  assert.deepEqual(defaults.routes, [{ id: 'simulator', model }])
  assert.deepEqual(defaults.reviewers.triage, { id: 'simulator', model })
  await button(admin, 'Переключить на русский').click()
  await text(admin, 'Настройки сохранены')
  assert.equal(await field(admin, 'Первичный разбор').inputValue(), method)
  mode = 'empty'
  await button(admin, 'Проверить соединение').click()
  await text(admin, 'В каталоге нет доступных моделей.')
  await enabled(admin)
  assert.equal((await get('providers', 'admin')).defaults_unavailable, true)
  assert.equal(await field(admin, 'Метод анализа').inputValue(), method)
  assert(await button(admin, 'Запомнить выбор моделей').isDisabled())
  await button(admin, 'Расследование').click()
  assert(await button(admin, 'Начать анализ').isDisabled())
  await button(admin, 'Провайдеры').click()
  mode = 'full'
  await button(admin, 'Проверить соединение').click()
  await text(ruCard, 'Каталог получен')
  await enabled(admin)
  assert.deepEqual((await get('providers', 'admin')).defaults, defaults)
  await admin.locator('.ai-review summary').click()
  assert.equal(await field(admin, 'Первичный разбор').inputValue(), method)
  await button(admin, 'Без моделей для этого анализа').click()
  assert.equal(await field(admin, 'Первичный разбор').inputValue(), '')
  await button(admin, 'Расследование').click()
  const noModelCitations = await investigate(admin, 'admin', true)
  assert.deepEqual((await get('providers', 'admin')).defaults, defaults)
  assert.deepEqual(calls, ['empty', 'full', 'failure', 'full', 'empty', 'full'])
  const catalogCalls = calls.length
  await button(admin, 'Провайдеры').click()
  await button(admin, 'Вернуть сохранённый выбор').click()
  assert.equal(await field(admin, 'Метод анализа').inputValue(), method)
  await admin.locator('.ai-review summary').click()
  assert.equal(await field(admin, 'Первичный разбор').inputValue(), method)
  assert.equal(calls.length, catalogCalls)
  await button(admin, 'Сбросить настройки').click()
  await text(admin, 'Настройки удалены')
  await enabled(admin)
  assert.equal((await get('providers', 'admin')).defaults, undefined)
  tests.push(
    'saved route and reviewer, models disappear and recover, model-free run, restore and clear defaults',
  )

  const choice = (name) => admin.getByRole('checkbox', { name, exact: true })
  await choice(model).check()
  await choice(wrong).check()
  mode = 'stall'
  await button(admin, 'Проверить выбранные модели').click()
  await until(() => calls.at(-1) === 'stall')
  assert.equal((await get('providers', 'admin')).tokens.output_reserved, 48)
  await button(admin, 'Отменить сравнение').click()
  await text(admin, 'Запрос отменён. Проверьте расход за сеанс.')
  await enabled(admin)
  await until(() => cancelled)
  await until(async () => (await get('providers', 'admin')).tokens.output_reserved === 0)
  assert.equal((await get('providers', 'admin')).tokens.output_debited, 48)
  assert.deepEqual(calls.slice(catalogCalls), ['stall'])
  assert.equal(await admin.locator('[data-trial]').count(), 0)
  mode = 'full'
  await button(admin, 'Проверить выбранные модели').click()
  await text(admin, 'Контрольный ответ верен')
  await text(admin, 'Ответ не прошёл проверку')
  await enabled(admin)
  assert.deepEqual(calls.slice(catalogCalls), ['stall', model, wrong])
  await layout(admin, 'RU synthetic controls')
  await choice(wrong).uncheck()
  await button(admin, 'Проверить поток').click()
  await admin.locator('[data-stream="2"]').waitFor()
  await text(admin, 'Контрольный ответ верен')
  await enabled(admin)
  await admin.getByText('63 / 108 выходных токенов').waitFor()
  await text(admin, 'Остаток выходных токенов · 45')
  await button(admin, 'Switch to English').click()
  await text(admin, 'Control passed')
  await button(admin, 'Evaluate selection').click()
  await text(admin, 'Blocked by policy or budget')
  await enabled(admin)
  assert.deepEqual(calls.slice(catalogCalls), ['stall', model, wrong, 'stream'])
  const ledger = (await get('providers', 'admin')).tokens
  assert.deepEqual(ledger, {
    output_limit: 108,
    output_debited: 63,
    output_reserved: 0,
    input_tokens: 45,
    output_tokens: 15,
    unmeasured: 1,
  })
  assert.deepEqual(await get('providers', 'analyst'), personal)
  assert.equal(await field(analyst, 'Analysis method').locator('option').count(), 1)
  assert.doesNotMatch(
    await admin.locator('.ai-main').innerText(),
    /PRIVATE_FIXTURE_DETAIL|transfer_established/,
  )
  await button(admin, 'Переключить на русский').click()
  await text(admin, 'Запрос заблокирован политикой или лимитом')
  tests.push(
    'cancelled comparison, verified and incorrect controls, streaming, blocked request with no extra model call',
  )
  // Exercise the external-policy UI against a loopback-only URL. The
  // administrator declines each prompt, and no request may reach the peer.
  const before = calls.length
  await admin.context().close()
  await analyst.context().close()
  await stop()
  await boot('manual.json', true)
  const operator = await session('admin')
  const restricted = await session('analyst')
  await Promise.all([connections(operator), connections(restricted)])
  await operator.getByText('External · up to 1 µUSD per request').waitFor()
  assert(await button(restricted, 'Test connection').isDisabled())
  assert(await restricted.getByRole('checkbox', { name: model, exact: true }).isDisabled())
  await button(restricted, 'Investigation').click()
  assert.equal(await field(restricted, 'Analysis method').locator('option').count(), 1)
  await operator.getByRole('checkbox', { name: model, exact: true }).check()
  async function decline(name, expected) {
    const prompted = operator.waitForEvent('dialog')
    const clicking = button(operator, name).click()
    const dialog = await prompted
    assert.equal(dialog.type(), 'confirm')
    assert.match(dialog.message(), expected)
    await dialog.dismiss()
    await clicking
    await enabled(operator)
  }
  await decline('Test connection', /Case data is excluded/)
  await decline('Test streaming', /Charges may apply/)
  await button(operator, 'Переключить на русский').click()
  await decline('Проверить выбранные модели', /Данные дела не отправляются/)
  const profile = await get('providers', 'admin')
  assert.equal(profile.budget.cap, 2)
  assert.equal(profile.budget.committed, 0)
  assert.equal(profile.tokens.output_debited, 0)
  assert.equal(calls.length, before)
  tests.push(
    'external-policy loopback profile, three declined confirmations and restricted analyst, no dispatch',
  )
  assert.deepEqual(errors, [])
  assert.deepEqual(layoutProblems, [])
  summary = {
    adapter_references: empty.kinds.length,
    result: 'PASS',
    time: new Date().toISOString(),
    binary_sha256: sha(await readFile(binary)),
    chromium: browser.version(),
    data: 'disposable Lite SQLite, synthetic demo, loopback Ollama simulator only',
    tests,
    widths,
    css_zoom_percent: 200,
    roles,
    locale: ['en', 'ru'],
    catalog_calls: catalogCalls,
    cancelled_comparisons: Number(cancelled),
    completed_simulator_answers: calls.length - catalogCalls - Number(cancelled),
    offline_reports: 3,
    citation_links: [ruCitations, enCitations, noModelCitations],
    ledger,
  }
} finally {
  const cleanup = await Promise.allSettled([browser?.close(), stop()])
  peer.close()
  peer.closeAllConnections()
  await rm(root, { recursive: true, force: true })
  assert(
    cleanup.every((r) => r.status === 'fulfilled'),
    'Failed to shut down the disposable browser or server',
  )
}
console.log(JSON.stringify({ ...summary, cleanup: 'complete' }))
