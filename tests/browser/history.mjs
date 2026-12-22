// Use an already-built Lite binary. Only the synthetic API fixture and a
// private browser context can write to this disposable loopback workspace.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { mkdtemp, rm } from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { chromium } from 'playwright-core'

const binary = path.resolve('bin/bluesoc')
const executablePath =
  process.env.BROWSER_PATH ||
  [
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find(existsSync)
assert(
  existsSync(binary) && executablePath,
  'Build bin/bluesoc and provide an installed Chromium browser.',
)
process.umask(0o077)
const root = await mkdtemp(path.join(os.tmpdir(), 'bluesoc-history-'))
const server = spawn(binary, ['serve', '-port', '0', '-db', path.join(root, 'fixture.db')], {
  cwd: root,
  env: { HOME: root, PATH: '/nonexistent', TMPDIR: root },
  stdio: ['ignore', 'pipe', 'ignore'],
})
let browser
const problems = []
const button = (scope, name) => scope.getByRole('button', { name, exact: true })
const text = (scope, label) => scope.getByText(label, { exact: true })

function ready() {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('Lite did not publish a local URL.')), 10000)
    let message = ''
    server.once('error', (err) => {
      clearTimeout(timer)
      reject(err)
    })
    server.once('exit', () => {
      clearTimeout(timer)
      reject(new Error('Lite exited before readiness.'))
    })
    server.stdout.on('data', (data) => {
      message = (message + data).slice(-2048)
      const match = message.match(/Blue SOC Lite · (http:\/\/127\.0\.0\.1:[1-9]\d{0,4})\r?\n/)
      if (match) {
        clearTimeout(timer)
        resolve(match[1])
      }
    })
  })
}

async function stop() {
  if (!server.pid || server.exitCode !== null || server.signalCode !== null) return
  const exited = once(server, 'exit')
  server.kill('SIGTERM')
  const force = setTimeout(() => server.kill('SIGKILL'), 5000)
  try {
    assert.equal((await exited)[0], 0, 'Lite failed to stop cleanly')
  } finally {
    clearTimeout(force)
  }
}

const note = 'Approved synthetic scheduled export.'
const excluded = 'Separate synthetic account.'
const row = (id, time, parent, user = 'history-analyst', image = 'LedgerExport.exe') =>
  JSON.stringify({
    id,
    ts: '2026-06-02T08:' + time + 'Z',
    user,
    kind: 'process_start',
    proc: id,
    Image: 'C:\\Training\\' + image,
    ParentImage: 'C:\\Training\\' + parent,
  })
const data = [
  row('prior-hit', '00:02', 'Scheduler.exe'),
  row('other-user', '00:09', 'Unrelated.exe', 'separate-analyst'),
  row('now-removed', '05:02', 'Launcher.exe'),
  row('now-kept', '05:10', 'SheetViewer.exe'),
  row('context-only', '05:12', 'NoMatch.exe', 'history-analyst', 'Background.exe'),
].join('\n')

async function fixture(origin) {
  async function call(space, route, body, method = body ? 'POST' : 'GET') {
    const res = await fetch(origin + '/api/v1/' + route, {
      method,
      headers: { 'X-Workspace': space, Origin: origin, 'Content-Type': 'application/json' },
      body: body && JSON.stringify(body),
      redirect: 'error',
      signal: AbortSignal.timeout(5000),
    })
    assert.equal(res.status, 200, route)
    return res.json()
  }
  const demo = 'demo-third-export'
  const imported = await call(demo, 'imports', {
    source: 'history-fixture',
    host: 'sample-node',
    product: 'windows',
    data,
  })
  const w = imported.workspace
  assert.match(w, /^local-[0-9a-f]{12}$/)
  assert.equal(imported.summary.accepted, 5)
  const state = () => call(w, 'state')
  const initial = await state()
  assert.equal(initial.cases.length, 3)
  const find = (id) => initial.cases.find((c) => c.alerts.some((a) => a.event_id === id))
  const prior = find('prior-hit'),
    current = find('now-kept')
  for (const [c, label] of [
    [prior, note],
    [find('other-user'), excluded],
  ]) {
    await call(w, 'cases/' + c.id, { version: c.version, disposition: 'benign', note: label }, 'PATCH')
  }
  assert.deepEqual((await call(w, 'providers')).profiles, [])
  return { w, prior, current, state, before: await state() }
}

try {
  const origin = await ready()
  const { w, prior, current, state, before } = await fixture(origin)
  browser = await chromium.launch({
    executablePath,
    headless: true,
    args: ['--disable-background-networking', '--disable-sync', '--no-first-run'],
  })
  const context = await browser.newContext({
    serviceWorkers: 'block',
    viewport: { width: 1440, height: 960 },
  })
  await context.route('**/*', (route) => {
    const r = route.request()
    const url = new URL(r.url())
    const preview = r.method() === 'POST' && url.pathname === '/api/v1/preview'
    if (
      url.origin !== origin ||
      (!preview && r.method() !== 'GET') ||
      url.pathname.startsWith('/api/v1/providers/')
    ) {
      problems.push('Unexpected network request')
      return route.abort()
    }
    return route.continue()
  })
  const page = await context.newPage()
  page.setDefaultTimeout(6500)
  page.on('pageerror', () => problems.push('Browser error'))
  page.on('response', (r) => {
    if (!r.ok() && r.url().startsWith(origin + '/api/')) problems.push('HTTP ' + r.status())
  })
  const response = (route) =>
    page.waitForResponse(
      (res) => res.url() === origin + '/api/v1/' + route && res.request().headers()['x-workspace'] === w,
    )
  await page.goto(origin)
  await Promise.all([
    response('state'),
    page.getByRole('combobox', { name: 'Workspace', exact: true }).selectOption(w),
  ])
  await button(page.getByRole('navigation'), 'AI').click()
  await page.getByRole('combobox', { name: 'Incident', exact: true }).selectOption(current.id)
  const panel = page.locator('.ai-case-history')
  await text(panel, 'Compare previous cases · 1').click()
  assert.equal(
    await panel.getByRole('combobox', { name: 'Earlier window', exact: true }).inputValue(),
    prior.id,
  )
  const table = panel.getByRole('table', { name: 'Case comparison' })
  const cells = (label) =>
    table.getByRole('row').filter({ hasText: label }).getByRole('cell').allTextContents()
  assert.deepEqual(await cells('Cited events'), ['1', '2'])
  assert.deepEqual(await cells('Other events'), ['0', '1'])
  assert.deepEqual(await cells('Decision'), ['Benign', 'Open'])
  await text(panel, 'Prior case notes · 1').click()
  await text(panel, note).waitFor()
  assert.match(await panel.innerText(), /Analysts marked 1 of 1/)
  assert.ok(!(await panel.textContent()).includes(excluded))

  const [earlier, latest] = await Promise.all([
    response('cases/' + prior.id + '/replay'),
    response('cases/' + current.id + '/replay'),
    button(panel, 'Compare evidence fields').click(),
  ])
  assert.deepEqual(
    (await earlier.json()).events.map((e) => e.id),
    ['prior-hit'],
  )
  assert.deepEqual(
    (await latest.json()).events.map((e) => e.id),
    ['now-removed', 'now-kept', 'context-only'],
  )
  const fields = panel.locator('.ai-history-diff').filter({ hasText: 'Only cited events contribute' })
  await text(fields, 'In both · 2').click()
  const image = fields.getByRole('listitem').filter({ hasText: 'attrs.Image' })
  await text(image, 'Earlier · 1').click()
  await text(image, 'Current · 2').click()
  await text(image, 'prior-hit').waitFor()
  await text(image, 'now-removed · now-kept').waitFor()
  assert.match(await image.innerText(), /LedgerExport\.exe/)
  await text(fields, 'Earlier only · 1').click()
  await text(fields, 'Current only · 2').click()
  const compared = await fields.innerText()
  for (const name of ['Scheduler.exe', 'Launcher.exe', 'SheetViewer.exe'])
    assert.ok(compared.includes(name))
  assert.doesNotMatch(
    await fields.textContent(),
    /other-user|context-only|Background\.exe|Unrelated\.exe/,
  )

  const [preview] = await Promise.all([
    response('preview'),
    button(panel, 'Compare A and B on this case').click(),
  ])
  assert.equal(preview.request().postDataJSON().case_id, current.id)
  const diff = await preview.json()
  assert.equal(diff.base.snapshot, diff.candidate.snapshot)
  assert.notEqual(diff.base.digest, diff.candidate.digest)
  assert.deepEqual(diff.base.matches, ['now-removed', 'now-kept'])
  assert.deepEqual(diff.candidate.matches, ['now-kept'])
  assert.deepEqual(diff.removed, ['now-removed'])
  assert.deepEqual(diff.retained, ['now-kept'])
  assert.deepEqual(diff.added, [])
  const revision = panel.locator('.ai-history-diff').filter({ hasText: 'Same evidence snapshot' })
  await text(revision, 'Removed · 1').click()
  await text(revision, 'Retained · 1').click()
  for (const label of ['now-removed', 'now-kept', 'Added · 0', 'Changed predicate fields · ParentImage'])
    await text(revision, label).waitFor()

  await button(page, 'Command palette').click()
  await button(page.getByRole('dialog'), 'Переключить на русский').click()
  await text(panel, 'Сравнить с прошлыми делами · 1').waitFor()
  await text(panel, 'Изменились условия по полям · ParentImage').waitFor()
  for (const width of [390, 768, 1024, 1440, 1920]) {
    await page.setViewportSize({ width, height: 900 })
    assert(
      await panel.evaluate(
        (el) =>
          el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= innerWidth + 1,
      ),
      'history overflow at ' + width,
    )
  }
  await button(panel, 'Открыть прошлое дело').click()
  assert.equal(
    await page.getByRole('combobox', { name: 'Инцидент', exact: true }).inputValue(),
    prior.id,
  )
  await text(panel, 'Сравнить с прошлыми делами · 0').click()
  assert.doesNotMatch(await panel.textContent(), /now-kept|now-removed|Launcher\.exe/)
  await button(page, 'Открыть доказательства').click()
  await page.getByTestId('event-prior-hit').waitFor()

  // Model only the transition to historical state. The decision, notes,
  // event bytes and hash come from the disposable Lite database above.
  const archived = before.cases.find((c) => c.id === prior.id)
  assert.deepEqual(archived.event_ids, ['prior-hit'])
  assert.deepEqual(archived.notes, [note])
  assert.equal(archived.disposition, 'benign')
  await page.route(
    origin + '/api/v1/state',
    (route) => {
      const req = route.request()
      if (req.method() !== 'GET' || req.headers()['x-workspace'] !== w) return route.fallback()
      return route.fulfill({
        json: {
          ...before,
          cases: before.cases.filter((c) => c.id !== archived.id),
          superseded_cases: [{ ...archived, superseded: true, version: archived.version + 1 }],
        },
      })
    },
    { times: 1 },
  )
  await page.goto(origin)
  await button(page, 'Switch to English').click()
  const queue = page.getByRole('complementary', { name: 'Incident queue' })
  await queue.waitFor()
  assert.equal(await queue.locator('.inv-case').count(), 2)
  assert.doesNotMatch(await queue.innerText(), /prior-hit/)
  await button(page.getByRole('navigation'), 'Data').click()
  const archive = page.locator('.superseded-cases')
  await text(archive, 'Superseded cases · 1').click()
  await text(archive, note).waitFor()
  assert.match(await archive.innerText(), /Prior disposition · Benign/)
  assert.ok(!(await archive.textContent()).includes(excluded))
  assert.equal(await archive.getByRole('textbox').count(), 0)
  const [detail] = await Promise.all([
    response('events/detail?id=prior-hit'),
    text(archive, 'Original evidence · 1').click(),
  ])
  const { event, raw } = await detail.json()
  assert.equal(event.workspace, w)
  assert.equal(event.id, 'prior-hit')
  assert.equal(raw, data.split('\n')[0])
  await archive.locator('pre').waitFor()
  assert.equal(await archive.locator('pre').textContent(), raw)
  assert.ok((await archive.innerText()).includes(event.hash))
  await button(page, 'Переключить на русский').click()
  await text(archive, 'Отозванные инциденты · 1').waitFor()
  await text(archive, note).waitFor()
  assert.equal(await archive.locator('pre').textContent(), raw)
  const after = await state()
  assert.deepEqual(after.cases, before.cases)
  assert.equal(after.active_digest, before.active_digest)
  assert.equal(after.count, 5)
  assert.deepEqual(problems, [])
  console.log(
    'PASS Lite history · 2 scoped cases, 1 excluded account, 5 events · A/B removed 1, retained 1, added 0 · EN/RU',
  )
  console.log('PASS superseded case UI · fixture state, retained note and verified Lite event · EN/RU')
} finally {
  try {
    await browser?.close()
  } finally {
    try {
      await stop()
    } finally {
      await rm(root, { recursive: true, force: true })
    }
  }
}
