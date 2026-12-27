// Run from the repository root after building bin/bluesoc. No existing browser
// profile, server, or analyst database is used.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { writeFile, mkdir, mkdtemp, readFile, rm } from 'node:fs/promises'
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
assert(existsSync(binary), 'Build bin/bluesoc before running the browser journey.')
assert(executablePath, 'Set BROWSER_PATH to an installed Chromium browser.')
const wide = { width: 1440, height: 940 }
const narrow = { width: 1024, height: 768 }
const shots = path.resolve('.work/shots')
await mkdir(shots, { recursive: true })
const tmp = await mkdtemp(path.join(os.tmpdir(), 'bluesoc-browser-'))
let server, browser, page
const errors = []

async function start(extra = []) {
  const instance = spawn(binary, ['serve', '-db', path.join(tmp, 'test.db'), '-port', '0', ...extra], {
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  server = instance
  return await new Promise((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error('Server did not print a loopback URL')), 15000)
    let log = ''
    function read(data) {
      log += data
      const origin = log.match(/http:\/\/127\.0\.0\.1:[0-9]+/)
      if (origin) {
        clearTimeout(timeout)
        resolve(origin[0])
      }
    }
    instance.stdout.on('data', read)
    instance.stderr.on('data', read)
    instance.once('error', (e) => {
      clearTimeout(timeout)
      reject(e)
    })
    instance.once('exit', (code) => {
      clearTimeout(timeout)
      reject(new Error('Server exited (' + code + ') ' + log))
    })
  })
}

async function stop() {
  if (!server?.pid || server.exitCode !== null || server.signalCode !== null) return
  const exit = once(server, 'exit')
  server.kill('SIGTERM')
  const timeout = setTimeout(() => server.kill('SIGKILL'), 5000)
  try {
    await exit
  } finally {
    clearTimeout(timeout)
  }
}
async function open(origin, locked = false) {
  const context = await browser.newContext({
    viewport: wide,
    acceptDownloads: true,
    serviceWorkers: 'block',
  })
  await context.route('**/*', (route) => {
    const url = new URL(route.request().url())
    if (url.origin === origin) return route.continue()
    errors.push('Unexpected request outside the local origin')
    return route.abort()
  })
  page = await context.newPage()
  page.setDefaultTimeout(7500)
  page.on('pageerror', (e) => errors.push(e.message))
  await page.goto(origin)
  if (locked) return
  await testID('event-e08').waitFor()
}
const button = (name) => page.getByRole('button', { name, exact: true })
const testID = (id) => page.getByTestId(id)
async function capture(name) {
  // Wait for the resized compositor surface, including fonts and dynamic viewport units.
  await page.evaluate(async () => {
    await document.fonts.ready
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
  })
  await page.screenshot({ path: path.join(shots, name + '.png'), animations: 'disabled' })
}
const see = async (text) => page.getByText(text, { exact: true }).first().waitFor()
const drawer = () => page.getByRole('complementary', { name: 'Evidence drawer' })
const ids = (prefix) =>
  page
    .locator('[data-testid^="' + prefix + '-"]')
    .evaluateAll((rows, prefix) => rows.map((el) => el.dataset.testid.slice(prefix.length + 1)), prefix)
const timeline = async (n, alerts) => {
  assert.deepEqual(
    await ids('event'),
    Array.from({ length: n }, (_, i) => 'e0' + (i + 1)),
  )
  assert.deepEqual(await ids('alert'), alerts)
}
async function layout(name, viewport) {
  await page.setViewportSize(viewport)
  const issues = await page.evaluate(async () => {
    await document.fonts.ready
    const problems = []
    if (document.documentElement.scrollWidth > innerWidth + 1) problems.push('horizontal page overflow')
    if (document.documentElement.scrollHeight > innerHeight + 1) problems.push('vertical page overflow')
    for (const node of document.querySelectorAll(
      'aside,main,.inv-content,.rules-editor,.rules-output,.inv-heading,.rp-controls,.lib-center,.lib-results,.academy-grid,.assist-columns,.manager,.health,.health-stats',
    )) {
      if (node.clientWidth > 0 && node.scrollWidth > node.clientWidth + 1)
        problems.push('overflow in ' + node.className)
    }
    for (const node of document.querySelectorAll('button,input,select,textarea')) {
      if (!node.getClientRects().length) continue
      const rect = node.getBoundingClientRect()
      if (rect.left < -1 || rect.right > innerWidth + 1)
        problems.push('control clipped: ' + node.outerHTML.slice(0, 100))
      if (
        !node.getAttribute('aria-label') &&
        !node.getAttribute('aria-labelledby') &&
        !node.labels?.length &&
        !node.innerText?.trim()
      )
        problems.push('unlabelled control: ' + node.outerHTML.slice(0, 100))
    }
    return problems
  })
  assert.deepEqual(issues, [], name + ' layout at ' + viewport.width + ': ' + issues.join(', '))
}

async function investigation() {
  await timeline(8, ['e03', 'e04', 'e06'])
  assert.equal(await page.locator('.inv-case').count(), 1)
  // Narrow screens may scroll vertically. Check both document width and
  // clipped controls, since a nested scroll area can mask viewport overflow.
  for (const viewport of [
    { width: 390, height: 844 },
    { width: 768, height: 1024 },
  ]) {
    await page.setViewportSize(viewport)
    const problems = await page.evaluate(async () => {
      await document.fonts.ready
      const clipped = []
      for (const el of document.querySelectorAll(
        'html,header.top,main,.inv-shell,.inv-center,.inv-side,.rp-controls',
      )) {
        if (el.scrollWidth > el.clientWidth + 1)
          clipped.push((el.className || el.tagName) + ' ' + el.scrollWidth + ' > ' + el.clientWidth)
      }
      for (const el of document.querySelectorAll('button,input,select')) {
        if (!el.getClientRects().length) continue
        const { left, right } = el.getBoundingClientRect()
        if (left < -1 || right > innerWidth + 1)
          clipped.push(el.getAttribute('aria-label') || el.innerText)
      }
      return clipped
    })
    if (problems.length)
      errors.push('Landing overflow at ' + viewport.width + ' px: ' + problems.join(', '))
    await capture('landing-' + viewport.width)
  }
  await layout('investigation', wide)
  await capture('investigation')
  await layout('investigation', narrow)
  await button('Toggle theme').click()
  await page.locator('html[data-theme=light]').waitFor()
  await layout('light investigation', narrow)
  await button('Toggle theme').click()
  await page.locator('html[data-theme=dark]').waitFor()
  await testID('event-e01').click()
  await button('Raw').click()
  const raw = testID('raw-evidence')
  await raw.waitFor()
  assert.equal(JSON.parse(await raw.textContent()).id, 'e01')
  await button('Fields').click()
  await testID('event-e01').press('ArrowDown')
  assert.equal(await testID('event-e02').getAttribute('aria-pressed'), 'true')
  assert(await testID('event-e02').evaluate((node) => node === document.activeElement))
  assert.match(await drawer().innerText(), /Scheduler\.exe/)
  const split = page.getByRole('separator', { name: 'Resize incident queue' })
  const start = Number(await split.getAttribute('aria-valuenow'))
  await split.press('ArrowRight')
  assert.equal(Number(await split.getAttribute('aria-valuenow')), start + 1)
  await split.press('ArrowLeft')
  await testID('alert-e06').click()
  await button('Process tree').click()
  for (const [id, label] of [
    ['e03', 'Parent e02'],
    ['e04', 'Parent e02'],
    ['e06', 'Parent e05'],
    ['e07', 'Linked to e06'],
    ['e08', 'Linked to e06'],
  ]) {
    assert((await testID('graph-' + id).innerText()).includes(label))
  }
  await testID('graph-e08').click()
  assert.match(await drawer().innerText(), /reports\.example\.invalid/)
  await layout('graph', narrow)
  await button('Findings').click()
  const findings = page.getByRole('region', { name: 'Evidence findings' })
  assert.match(await findings.innerText(), /neither a completed connection nor a file transfer/i)
  assert.deepEqual(await findings.getByRole('article').first().getByRole('button').allTextContents(), [
    'e05',
    'e06',
    'e07',
    'e08',
  ])
  const seek = async (time) => {
    const clock = page.getByLabel('Seek to UTC time')
    await clock.fill('09:00:' + time)
    await clock.press('Enter')
    await page
      .getByRole('slider')
      .and(page.locator('[aria-valuetext="09:00:' + time + ' UTC"]'))
      .waitFor()
  }
  await seek('35')
  assert.doesNotMatch(
    await page.locator('body').innerText(),
    /e06|e07|e08|summary\.csv|reports\.example\.invalid|file transfer/,
  )
  await button('Process tree').click()
  assert.deepEqual((await ids('graph')).sort(), ['e02', 'e03', 'e04', 'e05'])
  await button('Timeline').click()
  await timeline(5, ['e03', 'e04'])
  await seek('42')
  await timeline(6, ['e03', 'e04', 'e06'])
  await button('Return to end').click()
  await testID('event-e08').waitFor()
  await timeline(8, ['e03', 'e04', 'e06'])
  await button('Notes').click()
  await page.getByLabel('Case note', { exact: true }).fill('Reviewed the parent process.')
  await button('Save changes').click()
  await page.locator('.inv-notes p').filter({ hasText: 'Reviewed the parent process.' }).waitFor()
  await button('Timeline').click()
  await testID('event-e06').click()
}

async function checkScreens(name) {
  await layout(name, narrow)
  await layout(name, wide)
  // Capture the complete assessment and audit trail where the main pane scrolls.
  const extra = await page.getByRole('main').evaluate((el) => el.scrollHeight - el.clientHeight)
  if (extra > 0) await page.setViewportSize({ ...wide, height: wide.height + Math.min(extra, 1000) })
  await page.getByRole('main').evaluate((el) => (el.scrollTop = 0))
  await page.mouse.move(1, 1)
  await capture(name)
  if (extra > 0) await page.setViewportSize(wide)
}

async function searchLibrary() {
  await button('Search').click()
  const search = page.getByRole('region', { name: 'Search events' })
  const library = page.getByRole('complementary', { name: 'Search library' })
  const evidence = page.getByRole('complementary', { name: 'Event evidence' })
  async function rows(expected) {
    await see(expected.length + ' shown · UTC · Page 1')
    assert.deepEqual(await search.locator('.lib-row code').allTextContents(), expected)
  }
  await see('8 shown · UTC · Page 1')
  const host = library.getByRole('button', { name: /LAB-01.*8 events/ })
  await host.click()
  assert.equal(await search.getByLabel('Host').inputValue(), 'LAB-01')
  await search.getByLabel('From · inclusive').fill('2026-03-10T09:00:40Z')
  await search.getByLabel('To · inclusive').fill('2026-03-10T09:00:50Z')
  await search.getByRole('button', { name: 'Search', exact: true }).click()
  await rows(['e06', 'e07', 'e08'])
  await button('Process on host · p5').click()
  await rows(['e06', 'e07', 'e08'])
  assert.equal(await search.getByLabel('Process ID').inputValue(), 'p5')
  await library.getByLabel('Search name').fill('Process window')
  await button('Save').click()
  await button('Process window').waitFor()
  await button('Bookmark').click()
  await button('Bookmarked').waitFor()
  await button('Hunt scope').click()
  const [record] = await Promise.all([
    page.waitForEvent('download'),
    button('Download private JSON').click(),
  ])
  const hunt = JSON.parse(await readFile(await record.path(), 'utf8'))
  assert.equal(hunt.filters.proc, 'p5')
  assert.equal(hunt.page.returned, 3)
  assert.equal(hunt.privacy, 'private')
  assert.doesNotMatch(JSON.stringify(hunt), /SheetViewer|summary\.csv|cursor/)
  await button('Close dialog').click()
  await evidence.locator('pre').filter({ hasText: 'SheetViewer.exe' }).waitFor()
  assert.equal(JSON.parse(await evidence.locator('pre').innerText()).id, 'e06')
  await checkScreens('search')
  await search.locator('.lib-row').filter({ hasText: 'e08' }).click()
  await evidence.locator('pre').filter({ hasText: 'reports.example.invalid' }).waitFor()
  const intel = evidence.locator('.lib-intel')
  await intel.locator('summary').click()
  const sample = JSON.parse(await readFile('web/src/intel/illustrative.json', 'utf8'))
  for (const row of sample.entries) {
    row.retrieved_at = new Date(Date.now() - 86400000).toISOString().slice(0, 19) + 'Z'
    row.expires_at = new Date(Date.now() + 86400000).toISOString().slice(0, 19) + 'Z'
  }
  const sent = []
  const observed = (req) => sent.push(req.method())
  page.on('request', observed)
  await intel.locator('input').setInputFiles({
    name: 'training.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(sample)),
  })
  await intel.getByText('Conflicting signals').waitFor()
  assert.equal(await intel.locator('.lib-intel-row').count(), 2)
  page.off('request', observed)
  assert.deepEqual(sent, [])
  await button('Clear').click()
  await see('8 shown · UTC · Page 1')
  await library.getByRole('button', { name: 'e06', exact: true }).click()
  await rows(['e06'])
  await button('Process window').click()
  await rows(['e06', 'e07', 'e08'])
  await search.getByLabel('Search text').fill('summary.csv')
  await search.getByRole('button', { name: 'Search', exact: true }).click()
  await rows(['e07'])
}

async function simulation() {
  await button('Review').click()
  await see('Evidence review')
  const links = page.locator('.assist-links').first()
  assert.deepEqual(await links.locator('summary').allTextContents(), ['e05', 'e06', 'e07', 'e08'])
  await links.getByText('e08', { exact: true }).click()
  await see('reports.example.invalid')
  await links.getByText('e08', { exact: true }).click()
  assert.match(
    await page.locator('.assist').innerText(),
    /neither a completed connection nor a transfer/,
  )
  assert.equal(await page.getByLabel('Condition').inputValue(), 'linked')
  assert.equal(await page.getByLabel('Ticket draft').inputValue(), 'network_review')
  const qa = page.locator('.assist-questions')
  await qa.locator('summary').first().click()
  await qa.getByText('Read-only query preview').waitFor()
  for (const [key, wording] of [
    ['gap', 'neither a completed connection nor a transfer'],
    ['contrast', 'Routine use remains plausible'],
    ['next', 'authorized network or proxy logs'],
  ]) {
    await qa.getByLabel('Case question').selectOption(key)
    await button('Ask locally').click()
    await qa.getByRole('status').filter({ hasText: wording }).waitFor()
    assert.ok((await qa.locator('.assist-links summary').count()) > 0)
  }
  await qa.locator('summary').first().click()
  await button('Add check').click()
  await page.getByLabel('Required check 2').selectOption('contrast')
  await button('Prepare draft').click()
  await see('Simulation · pending')
  assert.equal(await button('Run simulation').count(), 0)
  await button('Reject').click()
  await see('Simulation · rejected')
  await button('Prepare another draft').click()
  await see('Simulation · pending')
  await button('Approve simulation').click()
  await see('Simulation · approved')
  await button('Run simulation').click()
  await see('Simulation · simulated')
  assert.deepEqual(await page.locator('.assist-audit strong').allTextContents(), [
    'trigger',
    'condition',
    'enrichment',
    'draft',
    'approval',
    'simulation',
  ])
  await see('Recorded one simulated ticket. No external service or endpoint was contacted.')
  await checkScreens('review')
}

async function academy() {
  await button('Academy').click()
  await see('The third export')
  const main = page.getByRole('main')
  assert.equal(await main.getByRole('table').count(), 0)
  assert.equal(await button('Last submission').count(), 0)
  await button('Hint').click()
  await main
    .getByRole('status')
    .filter({ hasText: /parent process names/ })
    .waitFor()
  assert.doesNotMatch(await main.innerText(), /labeled routine|Assessment ·|labeled candidates/)
  async function assess(order, conclusion, check) {
    for (const id of order) await main.getByText(id, { exact: true }).click()
    await see(order.join(' → '))
    await main.getByRole('radio', { name: conclusion }).check()
    await main.getByRole('radio', { name: check }).check()
    await button('Submit assessment').click()
    await see('Assessment · 4 / 4')
  }
  await assess(['e05', 'e06', 'e07', 'e08'], /viewer-launched/, /authorized proxy/)
  assert.deepEqual(await main.getByRole('cell').allTextContents(), ['1', '2', '0', '1', '0', '0'])
  assert.match(await main.innerText(), /3 labeled candidates is too small to establish general accuracy/)
  await checkScreens('academy')
  await button('2. The overnight job').click()
  await assess(['m4', 'm1', 'm5', 'm3'], /approved window/, /binary digest/)
  await button('3. A gap in sign-in records').click()
  await assess(['a3', 'a4', 'a1'], /session outcome/, /authorized identity-provider/)
  assert.equal(await main.getByRole('table').count(), 0)
}

async function fleetPreview() {
  await button('Fleet').click()
  const main = page.getByRole('main')
  await main.getByRole('heading', { name: 'Add a server', exact: true }).waitFor()
  await main.getByText('Loopback reaches only this server.', { exact: false }).waitFor()
  await main.getByText('8,388,608 bytes', { exact: true }).waitFor()
  assert(
    !(await main.locator('.fleet-inline-facts').allTextContents())
      .join('')
      .includes(new URL(page.url()).origin),
  )
  await main.getByText('Choose 1–64 MiB at enrollment.', { exact: false }).waitFor()
  assert.equal(await button('Prepare local artifact').count(), 0)
  assert.equal(await button('Enroll device').count(), 0)
  assert.equal(await button('Verify connection').count(), 0)
  const locale = main.getByLabel('Fleet language / Язык Fleet')
  await locale.selectOption('ru')
  await main.getByRole('heading', { name: 'Добавить сервер', exact: true }).waitFor()
  await main.getByText('Только локально; не опубликовано', { exact: true }).waitFor()
  await locale.selectOption('en')
  await main.getByRole('heading', { name: 'Add a server', exact: true }).waitFor()
}

async function dataHealth() {
  const health = page.getByRole('article', { name: 'Data health' })
  await health.getByText('Lite · Synthetic demo fixture · Offline').waitFor()
  const text = () => health.innerText().then((value) => value.replace(/\s+/g, ' '))
  assert.match(await text(), /Persisted ingestion state · observed/)
  assert.match(await text(), /Runtime stream connection and retries appear in Operations/)
  assert.match(await text(), /External device queue depth, drops and disk limits remain unavailable/)
  assert.match(await text(), /8 of 10,000/)
  assert.match(await text(), /of 16 MiB/)
  const last = await health.locator('p time').getAttribute('datetime')
  assert.equal(last, '2026-03-10T09:00:50Z')
  await health.getByText('Timing and freshness check').click()
  const [observed, imported, checked] = await health
    .locator('.health-times time')
    .evaluateAll((times) => times.map((t) => t.dateTime))
  assert.equal(observed, imported)
  const lag = Math.floor(Date.parse(imported) / 1000) - Date.parse(last) / 1000
  assert(Number.isFinite(lag))
  assert((await text()).includes('(' + lag.toLocaleString('en-US') + ' s)'))
  assert.match(await text(), /Observation defaults to import time when absent/)
  const limit = health.getByRole('spinbutton', { name: 'Maximum event age in minutes' })
  // Compare against the displayed snapshot clock so this test has no wall-clock cutoff.
  const ageMinutes = (Date.parse(checked) - Date.parse(last)) / 60000
  assert(Number.isFinite(ageMinutes))
  if (ageMinutes >= 0) {
    await limit.fill('0')
    await health
      .getByRole('status')
      .filter({ hasText: /positive whole number/ })
      .waitFor()
  }
  await limit.fill('60')
  const status =
    ageMinutes < 0
      ? /ahead of the browser clock/
      : ageMinutes > 60
        ? /Stale at snapshot/
        : /Within your limit/
  await health.getByRole('status').filter({ hasText: status }).waitFor()
  const kinds = health.getByText('Event kinds · 4')
  await kinds.click()
  const counts = await health
    .locator('.health-kinds div')
    .evaluateAll((items) =>
      Object.fromEntries(
        items.map((item) => [
          item.querySelector('dt').textContent,
          Number(item.querySelector('dd').textContent),
        ]),
      ),
    )
  assert.deepEqual(counts, { process_start: 5, login: 1, file_create: 1, dns_query: 1 })
  await kinds.click()
  const storage = health.getByText('Storage and visibility limits')
  await storage.click()
  assert.match(await text(), /database pages across all workspaces/)
  assert.match(await text(), /Exceeding either workspace limit rolls back the import/)
  assert.match(await text(), /collector_health event is a single sample/)
  await storage.click()
}

async function revisions() {
  await button('Data').click()
  await see('Detection revisions')
  await dataHealth()
  const coverage = page.locator('.coverage')
  await coverage.locator('summary').click()
  await coverage.getByRole('table').waitFor()
  assert.match(await coverage.innerText(), /5 of 8 stored/)
  assert.deepEqual(await coverage.locator('tbody td').allTextContents(), ['5', '0', '0'])
  assert.match(await coverage.innerText(), /Rule matches · 3/)
  assert.match(await coverage.innerText(), /Recognized ATT&CK IDs\s+0/)
  await coverage.locator('summary').click()
  const modes = page.getByRole('article', { name: 'Local investigation mode' })
  const picker = modes.getByLabel('Mode for this workspace')
  await modes.getByText('Active · Copilot').waitFor()
  await picker.selectOption('investigate')
  await button('Save and review current cases').click()
  await modes.getByText(/1 reviewed/).waitFor()
  await modes.getByText(/· Findings/).waitFor()
  await picker.selectOption('supervised')
  await button('Save and review current cases').click()
  await modes.getByText(/Suggested plan/).click()
  await modes.getByText('Check network evidence', { exact: true }).waitFor()
  await modes.getByRole('button', { name: 'e07' }).click()
  await drawer().getByText('summary.csv', { exact: true }).first().waitFor()
  await button('Data').click()
  await modes.getByText('Active · Supervised autopilot').waitFor()
  await picker.selectOption('copilot')
  await button('Save mode').click()
  await modes.getByText('Active · Copilot').waitFor()
  assert.equal(await modes.getByRole('region', { name: 'Latest batch' }).count(), 0)
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    button('Download private report').click(),
  ])
  const report = JSON.parse(await readFile(await download.path(), 'utf8'))
  assert.equal(report.timeline.length, 8)
  assert.equal(report.history.at(-1).decision.note, 'Reviewed the parent process.')
  assert.deepEqual(report.case.notes, ['Reviewed the parent process.'])
  assert.equal(await button('Activate in a new workspace').count(), 0)
  await button('Preview workspace').click()
  await see('Active · 3 matches. Candidate · 1 matches.')
  await page.getByText('Inspect matching IDs').click()
  assert.equal(await page.locator('.manager pre').innerText(), 'Active · e03, e04, e06\nCandidate · e06')
  await checkScreens('data')
  const workspace = page.getByRole('combobox', { name: 'Workspace', exact: true })
  const original = await workspace.inputValue()
  await button('Activate in a new workspace').click()
  await testID('event-e08').waitFor()
  assert.notEqual(await workspace.inputValue(), original)
  await timeline(8, ['e06'])
  assert(await button('Academy').isDisabled())
  await workspace.selectOption(original)
  await testID('alert-e03').waitFor()
  await timeline(8, ['e03', 'e04', 'e06'])
}

async function comparison() {
  await button('Compare rules').click()
  await see('Match changes')
  const groups = page.locator('.rules-group')
  const diff = async () =>
    Promise.all([0, 1, 2].map((n) => groups.nth(n).getByRole('button').allTextContents()))
  assert.deepEqual(await diff(), [['e03', 'e04'], ['e06'], []])
  await see('3 original alerts unchanged')
  assert.match(await page.locator('.rules-delta').innerText(), /ParentImage.*SheetViewer/)
  assert.equal(await page.locator('.rules-delta code').count(), 1)
  await layout('comparison', narrow)
  await layout('comparison', wide)
  await capture('comparison')
  const states = () =>
    page.locator('.rules-trace').last().locator('.rules-predicate > span').allTextContents()
  await button('e03').click()
  assert.deepEqual(await states(), ['pass', 'fail'])
  await button('e06').click()
  assert.deepEqual(await states(), ['pass', 'pass'])
  const editor = page.getByLabel('Candidate rule B')
  const original = await editor.inputValue()
  await editor.fill(original.replace(/Image\|endswith: (.+)/, "Image|endswith: ['unused.exe', $1]"))
  await button('Run preview').click()
  await page
    .locator('.rules-trace')
    .last()
    .getByText('Matched alternative 2', { exact: false })
    .waitFor()
  assert.deepEqual(await diff(), [['e03', 'e04'], ['e06'], []])
  await editor.fill(original.replace('Image|endswith', 'Image|unknown'))
  await button('Run preview').click()
  await page
    .getByRole('alert')
    .filter({ hasText: /unsupported|unknown/i })
    .waitFor()
  assert(await button('Save regression').isDisabled())
  await button('Reset').click()
  await see('Match changes')
  assert.deepEqual(await diff(), [['e03', 'e04'], ['e06'], []])
  await button('Save regression').click()
  const dialog = page.getByRole('dialog', { name: 'Review expectations' })
  await dialog.waitFor()
  assert.equal(await dialog.getByRole('checkbox', { checked: true }).count(), 3)
  const optional = dialog.locator('details')
  await optional.locator('summary').click()
  const extra = optional.getByRole('checkbox', { name: 'e05' })
  await extra.check()
  assert.match(await optional.innerText(), /Additional negatives · 1 \/ 5/)
  await extra.uncheck()
  assert.equal(await dialog.getByRole('checkbox', { checked: true }).count(), 3)
  await button('Confirm & save').click()
}

async function reopen() {
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    button('Download bundle').click(),
  ])
  const filename = path.join(tmp, path.basename(download.suggestedFilename()))
  await download.saveAs(filename)
  const contents = await readFile(filename, 'utf8')
  assert(contents.length > 0)
  assert.doesNotMatch(
    contents,
    /LAB-01|demo-analyst|Reviewed the parent process|reports\.example\.invalid/,
  )
  await page.keyboard.press('Escape')
  await button('Import').click()
  await page.locator('#import-file').setInputFiles(filename)
  await button('Open workspace').click()
  await page.locator('.inv-row').first().waitFor()
  const queue = page.getByRole('complementary', { name: 'Incident queue' })
  assert.doesNotMatch(await queue.innerText(), /LAB-01|demo-analyst/)
  assert.equal((await ids('alert')).length, 3)
  await layout('reopened', wide)
  await capture('reopened')
  await button('Compare rules').click()
  await see('Match changes')
  assert.deepEqual(
    await page
      .locator('.rules-group')
      .evaluateAll((groups) =>
        groups.map((group) => [...group.querySelectorAll('button')].map((b) => b.textContent)),
      ),
    [['e03', 'e04'], ['e06'], []],
  )
  await button('Tests').click()
  await button('Run test').click()
  await see('Passed · e06')
  await page.getByText('Try a revision', { exact: true }).click()
  const draft = page.getByLabel('Draft rule')
  await draft.fill(
    (await draft.inputValue())
      .replace(/^ *ParentImage\|endswith: .+$/m, '')
      .replace(/Image\|endswith: (.+)/, "Image|endswith: [$1, 'SheetViewer.exe']"),
  )
  await button('Test draft').click()
  await see('Unexpected · e03, e04')
  await see('Unlabeled matches do not affect the result · e05')
}

async function dropIndependentJSONL() {
  const record = {
    id: 'independent',
    ts: '2026-03-19T13:03:00Z',
    kind: 'process_start',
    host: 'TEST-HOST',
    proc: 'pp2',
    Image: 'C:\\Local\\LedgerExport.exe',
    ParentImage: 'C:\\Local\\Other.exe',
  }
  const dataTransfer = await page.evaluateHandle((row) => {
    const data = new DataTransfer()
    data.items.add(
      new File([JSON.stringify(row) + '\n'], 'independent.jsonl', { type: 'application/x-ndjson' }),
    )
    return data
  }, record)
  await page.getByRole('main').dispatchEvent('drop', { dataTransfer })
  await dataTransfer.dispose()
  await button('Import events').click()
  await testID('event-independent').waitFor()
  assert.deepEqual(await ids('event'), ['independent'])
  assert.deepEqual(await ids('alert'), ['independent'])
  await button('Raw').click()
  await testID('raw-evidence').waitFor()
  assert.deepEqual(JSON.parse(await testID('raw-evidence').textContent()), record)
}

const sha256 = (data) => createHash('sha256').update(data).digest('hex')

async function chooseFile(format, file) {
  await button('Import').click()
  const dialog = page.getByRole('dialog', { name: 'Import evidence' })
  await dialog.getByLabel('Input format').selectOption(format)
  await dialog.locator('#import-file').setInputFiles(file)
  return dialog
}

async function exportAliases() {
  const event = { kind: 'process_start', Image: 'C:\\Lab\\LedgerExport.exe' }
  const rows = [
    { id: 'training-excluded', ts: '2026-03-19T13:00:01Z', ParentImage: 'C:\\Lab\\Scheduler.exe' },
    { id: 'training-required', ts: '2026-03-19T13:00:02Z', ParentImage: 'C:\\Lab\\SheetViewer.exe' },
  ]
  const input = await chooseFile('jsonl', {
    name: 'aliases.jsonl',
    mimeType: 'application/x-ndjson',
    buffer: Buffer.from(rows.map((row) => JSON.stringify({ ...event, ...row })).join('\n')),
  })
  await button('Import events').click()
  await input.waitFor({ state: 'hidden' })
  await testID('event-training-required').waitFor()
  await button('Compare rules').click()
  await button('Save regression').click()
  await button('Confirm & save').click()
  const dialog = page.getByRole('dialog', { name: 'Review sanitized export' })
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    dialog.getByRole('button', { name: 'Download bundle' }).click(),
  ])
  const bundle = JSON.parse(await readFile(await download.path(), 'utf8'))
  const { positive, negative, events } = bundle.case
  assert.equal(bundle.manifest.mapping, 'event-attrs/2')
  const recipient = dialog.getByRole('combobox', { name: 'Recipient version' })
  await recipient.selectOption('event-attrs/1')
  await dialog.locator('pre').filter({ hasText: 'event-attrs/1' }).waitFor()
  const [legacy] = await Promise.all([
    page.waitForEvent('download'),
    dialog.getByRole('button', { name: 'Download bundle' }).click(),
  ])
  const compatible = JSON.parse(await readFile(await legacy.path(), 'utf8'))
  assert.match(legacy.suggestedFilename(), /-rc3\.json$/)
  assert.deepEqual(compatible, {
    ...bundle,
    manifest: { ...bundle.manifest, mapping: 'event-attrs/1' },
  })
  assert.deepEqual(JSON.parse(await dialog.locator('pre').textContent()), compatible)
  await recipient.selectOption('event-attrs/2')
  await dialog.locator('pre').filter({ hasText: 'event-attrs/2' }).waitFor()
  assert.deepEqual(positive, [events[1].id])
  assert.deepEqual(negative, [events[0].id])
  assert.deepEqual(JSON.parse(await dialog.locator('pre').textContent()), bundle)
  assert.doesNotMatch(await dialog.innerText(), /training-required|training-excluded/)
  assert.equal(
    await dialog.locator('p').filter({ hasText: 'Required matches' }).innerText(),
    `Regression saved. Required matches · ${positive[0]}. Excluded matches · ${negative[0]}.`,
  )
  await page.keyboard.press('Escape')
}

async function savedWithoutExport() {
  const event = { kind: 'process_start', Image: 'C:\\Lab\\LedgerExport.exe' }
  const rows = [
    { ...event, id: 'quiet', ts: '2026-03-19T13:15:01Z', ParentImage: 'C:\\Lab\\Scheduler.exe' },
    { ...event, id: 'required', ts: '2026-03-19T13:15:02Z', ParentImage: 'C:\\Lab\\SheetViewer.exe' },
    { kind: 'synthetic_local_only', id: 'extra', ts: '2026-03-19T13:15:03Z' },
  ]
  const input = await chooseFile('jsonl', {
    name: 'local-only.jsonl',
    mimeType: 'application/x-ndjson',
    buffer: Buffer.from(rows.map((row) => JSON.stringify(row)).join('\n')),
  })
  await button('Import events').click()
  await input.waitFor({ state: 'hidden' })
  await testID('event-required').waitFor()
  await button('Compare rules').click()
  await button('Save regression').click()
  await button('Confirm & save').click()
  const dialog = page.getByRole('dialog', { name: 'Review sanitized export' })
  await dialog.getByText('Regression saved. Export unavailable.', { exact: true }).waitFor()
  assert.match(await dialog.innerText(), /cannot preserve the event kind/)
  assert.doesNotMatch(await dialog.innerText(), /synthetic_local_only/)
  assert.equal(await dialog.getByRole('button', { name: 'Download bundle' }).count(), 0)
  await page.keyboard.press('Escape')
  await button('Tests').click()
  await button('Run test').click()
  await see('Passed · required')
  console.log('PASS saved test runs after an unsupported event prevents export')
}

async function groupingIntervals() {
  // Two alerts straddle a minute boundary but share the same five-minute window.
  const event = { kind: 'process_start', host: 'GROUPING-LAB', Image: 'C:\\Lab\\LedgerExport.exe' }
  const rows = [
    { ...event, id: 'after', ts: '2026-03-19T13:04:00Z' },
    { ...event, id: 'before', ts: '2026-03-19T13:03:59.999999999Z' },
  ]
  const dialog = await chooseFile('jsonl', {
    name: 'utc-boundary.jsonl',
    mimeType: 'application/x-ndjson',
    buffer: Buffer.from(rows.map((row) => JSON.stringify(row)).join('\n')),
  })
  await button('Import events').click()
  await dialog.waitFor({ state: 'hidden' })
  const workspace = page.getByRole('combobox', { name: 'Workspace', exact: true })
  const cases = page.locator('.inv-case')
  const group = page.locator('.inv-group')
  async function fiveMinutes() {
    await testID('event-before').waitFor()
    await testID('event-after').waitFor()
    assert.equal(await cases.count(), 1)
    assert.deepEqual(await ids('event'), ['before', 'after'])
    assert.deepEqual(await ids('alert'), ['before', 'after'])
    assert.match(await group.innerText(), /fixed 5-minute window/)
    await see('13:00–13:05 UTC')
  }
  await fiveMinutes()
  const original = await workspace.inputValue()
  await button('Data').click()
  await see('Lite · Local snapshot · Offline')
  const revisions = page.getByRole('combobox', { name: 'Recent revisions' })
  const active = revisions.locator('option').filter({ hasText: /^Active ·/ })
  await active.waitFor({ state: 'attached' })
  await revisions.selectOption(await active.getAttribute('value'))
  const interval = page.getByRole('combobox', { name: 'Grouping interval' })
  assert.equal(await interval.inputValue(), '5')
  await button('Preview workspace').click()
  await see('Current grouping · 5 min. Proposed grouping · 5 min.')
  const activate = button('Activate in a new workspace')
  assert.equal(await activate.count(), 0)
  await interval.selectOption('1')
  assert.equal(await page.getByText('Inspect matching IDs').count(), 0)
  assert.equal(await activate.count(), 0)
  await button('Preview workspace').click()
  await see('Active · 2 matches. Candidate · 2 matches.')
  await see('Current grouping · 5 min. Proposed grouping · 1 min.')
  await activate.click()
  await testID('event-after').waitFor()
  const copy = await workspace.inputValue()
  assert.notEqual(copy, original)
  assert.equal(await cases.count(), 2)
  assert.deepEqual(await ids('alert'), ['after'])
  assert.deepEqual(await ids('event'), ['after'])
  assert.match(await group.innerText(), /fixed 1-minute window/)
  await see('13:04–13:05 UTC')
  await cases.filter({ hasText: '13:03' }).click()
  await testID('event-before').waitFor()
  assert.deepEqual(await ids('alert'), ['before'])
  assert.deepEqual(await ids('event'), ['before'])
  await see('13:03–13:04 UTC')
  await button('Data').click()
  await see('Lite · Workspace copy · Offline')
  assert.equal(await interval.inputValue(), '1')
  assert((await page.locator('.health').innerText()).includes('Activated from ' + original))
  await workspace.selectOption(original)
  await fiveMinutes()
  assert.equal(await workspace.inputValue(), original)
}

async function importProfiles() {
  for (const [format, filename, host] of [
    ['sysmon', 'sysmon.jsonl', 'LAB-WIN-09'],
    ['wazuh', 'wazuh.jsonl', 'LAB-WIN-02'],
    ['auth', 'auth.log', 'trainer'],
  ]) {
    const file = path.resolve('internal/readers/testdata', filename)
    const lines = (await readFile(file, 'utf8')).trimEnd().split(/\r?\n/)
    const dialog = await chooseFile(format, file)
    await button('Import events').click()
    await dialog.waitFor({ state: 'hidden' })
    if (format !== 'auth') {
      await page.locator('.inv-row').first().waitFor()
      assert.equal((await ids('alert')).length, 1)
      assert.equal((await ids('event')).length, lines.length)
      assert.match(await drawer().innerText(), /LedgerExport\.exe/)
    } else await see('Local data')
    await button('Search').click()
    await see(lines.length + ' shown · UTC · Page 1')
    const panel = page.getByRole('complementary', { name: 'Event evidence' })
    const records = []
    for (const [index, line] of lines.entries()) {
      await page.locator('.lib-row').nth(index).click()
      const hash = sha256(line)
      const raw = panel.locator('pre').filter({ hasText: hash })
      await raw.waitFor()
      const row = JSON.parse(await raw.textContent())
      assert.equal(row.reader, format + '/1')
      assert.equal(row.host, host)
      assert.equal(row.original, line)
      assert.equal(row.original_sha256, hash)
      records.push(row)
    }
    if (format === 'sysmon') {
      assert(records[0].proc)
      assert.equal(records[1].parent, records[0].proc)
      assert.match(records[1].ParentImage, /SheetViewer\.exe$/)
    } else if (format === 'wazuh') {
      assert.equal(records[0].id, '1773133242.470')
      assert.match(await panel.innerText(), /Observed 2026-03-10T09:00:42\.3Z/)
    } else {
      assert.deepEqual(
        records.map((r) => [r.user, r.kind, r.result]),
        [
          ['guest', 'login', 'failure'],
          ['demo', 'login', 'success'],
        ],
      )
    }
  }
}

async function artifactMetadata() {
  const name = 'training-artifact.bin'
  const marker = 'synthetic-bytes-kept-in-browser'
  const bytes = Buffer.concat([Buffer.from(marker), Buffer.from([0, 255, 254, 1])])
  const digest = sha256(bytes)
  const requests = []
  const observe = (req) => requests.push(req)
  page.on('request', observe)
  const dialog = await chooseFile('artifact', {
    name,
    mimeType: 'application/octet-stream',
    buffer: bytes,
  })
  const ts = await dialog
    .locator('#import-file')
    .evaluate((el) => new Date(el.files[0].lastModified).toISOString())
  const metadata = {
    kind: 'artifact_observed',
    ts,
    filename: name,
    bytes: bytes.length,
    artifact_sha256: digest,
    time_basis: 'file last modified',
    product: 'artifact',
  }
  const preview = dialog.locator('pre').filter({ hasText: digest })
  await preview.waitFor()
  assert.deepEqual(JSON.parse(await preview.textContent()), metadata)
  await button('Import events').click()
  await dialog.waitFor({ state: 'hidden' })
  await see('Local data')
  await button('Search').click()
  await see('1 shown · UTC · Page 1')
  const evidence = page.getByRole('complementary', { name: 'Event evidence' })
  const raw = evidence.locator('pre').filter({ hasText: digest })
  await raw.waitFor()
  assert.deepEqual(JSON.parse(await raw.textContent()), metadata)
  assert(!(await page.locator('body').innerText()).includes(marker))
  page.off('request', observe)
  for (const req of requests) {
    const sent = req.url() + ' ' + (req.postData() || '')
    for (const text of [marker, bytes.toString('base64'), bytes.toString('hex')]) {
      assert(!sent.includes(text), 'Artifact contents appeared in a browser request')
    }
  }
  const posts = requests.filter((req) => req.method() === 'POST')
  assert.equal(posts.length, 1)
  assert.equal(new URL(posts[0].url()).pathname, '/api/v1/imports')
  assert.deepEqual(JSON.parse(posts[0].postDataJSON().data), metadata)
}

async function fileRuleSwitch() {
  const source = 'switched-training-file'
  const sync = () =>
    JSON.parse(
      execFileSync(
        binary,
        [
          'sync',
          '-db',
          path.join(tmp, 'test.db'),
          '-file',
          'internal/readers/testdata/sysmon.jsonl',
          '-format',
          'sysmon',
          '-source',
          source,
          '-batch',
          '1',
          '-apply',
        ],
        { encoding: 'utf8' },
      ),
    )
  const first = sync()
  assert.equal(first.through, 1)
  await open(await start())
  const picker = page.getByRole('combobox', { name: 'Workspace', exact: true })
  await picker.selectOption(first.workspace)
  await button('Preview workspace').click()
  await page.getByText(/switched-training-file has committed through line 1/).waitFor()
  await button('Activate in a new workspace').waitFor()
  const switched = page.waitForResponse(
    (r) => r.url().endsWith('/api/v1/revisions') && r.request().method() === 'POST',
  )
  await button('Switch rule for future batches').click()
  assert.equal((await (await switched).json()).workspace, first.workspace)
  await page.getByRole('textbox', { name: 'Workspace rule' }).waitFor()
  assert.equal(await picker.inputValue(), first.workspace)
  await page.context().close()
  await stop()
  const second = sync()
  assert.equal(second.workspace, first.workspace)
  assert.equal(second.before, 1)
  assert.equal(second.summary.accepted, 1)
  await open(await start())
  await page.getByRole('combobox', { name: 'Workspace', exact: true }).selectOption(first.workspace)
  const id = 'sysmon-' + sha256('LAB-WIN-09') + '-902'
  await testID('alert-' + id).waitFor()
  await button('Data').click()
  await button('Preview workspace').click()
  await page.getByText(/switched-training-file has committed through line 2/).waitFor()
  await button('Switch rule for future batches').click()
  await testID('alert-' + id).waitFor()
  await button('Compare rules').click()
  await button('A · Case rule').click()
  assert.match(await page.locator('.rules-code textarea').inputValue(), /ParentImage/)
  await page.context().close()
  await stop()
  console.log('PASS committed file rule switch, restart, rollback and historical rule')
}

async function restricted() {
  const token = randomBytes(32).toString('hex')
  const policy = path.join(tmp, 'policy.json')
  await writeFile(
    policy,
    JSON.stringify([
      {
        id: 'test-reader',
        role: 'viewer',
        workspaces: ['demo-third-export'],
        token_sha256: sha256(token),
      },
    ]),
    { mode: 0o600 },
  )
  const origin = await start(['-access', policy])
  await open(origin, true)
  await button('Unlock').waitFor()
  await page.getByLabel('Access token').fill(token)
  await button('Unlock').click()
  await testID('event-e08').waitFor()
  assert.equal(await page.locator('select[aria-label=Workspace] option').count(), 1)
  assert.equal(await button('Import').count(), 0)
  await page.locator('#current-role').waitFor()
  assert.equal(await page.locator('#current-role').innerText(), 'viewer')
  assert.equal(await button('Lock').getAttribute('aria-describedby'), 'current-role')
  for (const action of ['Compare rules', 'Review', 'Academy']) assert(await button(action).isDisabled())
  await button('Notes').click()
  await see('Reviewed the parent process.')
  assert.equal(await button('Save changes').count(), 0)
  await button('Tests').click()
  await see('Saved rule')
  assert.equal(await button('Run test').count(), 0)
  assert.equal(await button('Review export').count(), 0)
  await button('Data').click()
  await see('Lite · Synthetic demo fixture · Offline')
  assert.equal(await button('Download private report').count(), 0)
  assert.equal(await button('Preview workspace').count(), 0)
  const persisted = await page.evaluate(() =>
    JSON.stringify([localStorage, sessionStorage, document.cookie]),
  )
  assert(!persisted.includes(token), 'Temporary token must not be stored')
  await button('Lock').click()
  await button('Unlock').waitFor()
}
try {
  const started = performance.now()
  const origin = await start()
  const ready = performance.now()
  browser = await chromium.launch({ executablePath, headless: true })
  const opened = performance.now()
  await open(origin)
  await testID('event-e06').waitFor()
  const usable = performance.now()
  console.log(
    'Fresh demo · binary to URL ' +
      Math.round(ready - started) +
      ' ms · new browser context to visible timeline ' +
      Math.round(usable - opened) +
      ' ms · total including Chromium startup ' +
      Math.round(usable - started) +
      ' ms',
  )
  await investigation()
  await searchLibrary()
  await simulation()
  await academy()
  await fleetPreview()
  await revisions()
  await comparison()
  await reopen()
  await dropIndependentJSONL()
  await exportAliases()
  await savedWithoutExport()
  await groupingIntervals()
  await importProfiles()
  await artifactMetadata()
  await page.context().close()
  await stop()
  await open(await start())
  await button('Notes').click()
  await page.locator('.inv-notes p').filter({ hasText: 'Reviewed the parent process.' }).waitFor()
  await button('Review').click()
  await see('Simulation · simulated')
  await button('Academy').click()
  await button('Last submission').click()
  await see('Assessment · 4 / 4')
  await button('Search').click()
  await button('Process window').click()
  await see('3 shown · UTC · Page 1')
  await button('Bookmarked').waitFor()
  await page.context().close()
  await stop()
  await fileRuleSwitch()
  await restricted()
  assert.deepEqual(errors, [])
  console.log(
    'PASS local indicator conflicts without requests, hunt export, detection coverage, all three review modes, scoped answers and edited simulation plan',
  )
  console.log('PASS optional viewer login, workspace scoping and lock')
  console.log(
    'PASS data health, freshness and storage limits, one-minute UTC split and restoration of the five-minute original',
  )
  console.log(
    'PASS Chromium ' +
      browser.version() +
      ' · 1440/1024 px, themes, keyboard, raw, graph, replay, diff, regression, sanitized reopen, rerun, JSONL drop and restart',
  )
  console.log(
    'PASS search, bookmarks, simulation rejection and approval, three Academy exercises, handoff, activation in a copy and return to original',
  )
  console.log(
    'PASS 390/768 px landing, Sysmon, Wazuh, Linux SSH, metadata-only artifact import and independent SHA-256',
  )
  console.log('Screenshots: ' + shots)
} catch (e) {
  if (page && !page.isClosed()) await capture('failure').catch(() => {})
  throw e
} finally {
  await browser?.close().catch(() => {})
  await stop()
  await rm(tmp, { recursive: true, force: true })
}
