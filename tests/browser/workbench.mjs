// Smoke test for the public walkthrough. All records, files, profiles and
// screen captures come from this process's private built-in sample.
import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { mkdtemp, mkdir, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'
import { chromium } from 'playwright-core'

process.umask(0o077)
const binary = path.resolve('bin/bluesoc')
const record = process.argv[2] === '--record'
assert(process.argv.length === (record ? 3 : 2))
const executablePath = [
  process.env.BROWSER_PATH,
  '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/chromium',
  chromium.executablePath(),
].find((p) => p && existsSync(p))
assert(executablePath && existsSync(binary))
const tmp = await mkdtemp(path.join(tmpdir(), 'blue-case-'))
const dir = path.resolve('.work/shots')
const out = record
  ? await (async () => {
      await mkdir(dir, { recursive: true })
      return mkdtemp(path.join(dir, 'sample-'))
    })()
  : undefined
const view = { width: 1560, height: 872 }
const failures = []
const frames = []
let server,
  browser,
  page,
  stopFrames = false
const started = performance.now()
const elapsed = () => Math.round(performance.now() - started)
async function start() {
  const child = spawn(binary, ['serve', '-port', '0', '-db', path.join(tmp, 'case.db')], {
    cwd: tmp,
    env: { HOME: tmp, PATH: process.env.PATH },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  server = child
  let log = ''
  for (const stream of [child.stdout, child.stderr]) stream.on('data', (d) => (log += d))
  for (let i = 0; i < 200; i++) {
    if (child.exitCode !== null) throw Error('Sample server failed to start')
    const origin = log.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
    if (origin) return origin
    await wait(50)
  }
  throw Error('Timed out starting offline sample')
}
async function stop() {
  if (!server || server.exitCode !== null || server.signalCode !== null) return
  const done = once(server, 'close')
  const timer = setTimeout(() => server.kill('SIGKILL'), 5000)
  try {
    server.kill('SIGTERM')
    await done
  } finally {
    clearTimeout(timer)
  }
}
async function open(origin) {
  const ctx = await browser.newContext({
    viewport: view,
    timezoneId: 'Asia/Bishkek',
    serviceWorkers: 'block',
  })
  await ctx.route('**/*', (r) => {
    if (new URL(r.request().url()).origin === origin) return r.continue()
    failures.push('Unexpected non-local request')
    return r.abort()
  })
  page = await ctx.newPage()
  page.setDefaultTimeout(7500)
  page.on('pageerror', (e) => failures.push(e.message))
  await page.goto(origin)
  await page.getByTestId('event-e08').waitFor()
}
const button = (name) => page.getByRole('button', { name, exact: true })
const click = async (name) => button(name).click()
const see = (name) => page.getByText(name, { exact: true }).first().waitFor()
const pause = (ms) => (record ? wait(ms) : Promise.resolve())
const shot = async (name) => {
  if (out) await page.screenshot({ path: path.join(out, name + '.png'), animations: 'disabled' })
}
async function film() {
  // Only the page surface is read. Clock each sample, including unchanged
  // frames. No system desktop, mouse overlay, caption or substituted result.
  const t0 = performance.now()
  while (!stopFrames) {
    const f = await page.screenshot({ type: 'jpeg', quality: 94 })
    frames.push({ f, at: performance.now() - t0 })
    await wait(Math.max(0, t0 + frames.length * 125 - performance.now()))
  }
}
function encode() {
  const seconds = frames.at(-1).at / 1000
  assert(seconds >= 20 && seconds <= 40)
  let i = 0
  const raw = []
  for (let t = 0; t < seconds * 1000; t += 125) {
    while (frames[i + 1]?.at <= t) i++
    raw.push(frames[i].f)
  }
  execFileSync(
    'ffmpeg',
    [
      '-v',
      'error',
      '-f',
      'image2pipe',
      '-framerate',
      '8',
      '-i',
      'pipe:0',
      '-an',
      '-c:v',
      'libx264',
      '-threads',
      '2',
      '-crf',
      '22',
      '-pix_fmt',
      'yuv420p',
      '-movflags',
      '+faststart',
      '-n',
      path.join(out, 'case.mp4'),
    ],
    { input: Buffer.concat(raw), timeout: 70000 },
  )
  console.log(
    'Recorded',
    frames.length,
    'samples,',
    raw.length / 8,
    'seconds in',
    path.relative(process.cwd(), out),
  )
}
async function demonstrate() {
  await pause(1750)
  await page.getByTestId('event-e06').click()
  await pause(1400)
  await click('Raw')
  const raw = page.getByTestId('raw-evidence')
  await raw.waitFor()
  assert.equal(JSON.parse(await raw.textContent()).id, 'e06')
  await shot('original')
  await pause(2450)
  await click('Fields')
  await pause(1000)
  await click('Compare rules')
  await see('Match changes')
  const groups = page.locator('.rules-group')
  const matches = () =>
    groups.evaluateAll((groups) =>
      groups.map((g) => [...g.querySelectorAll('button')].map((b) => b.textContent)),
    )
  assert.deepEqual(await matches(), [['e03', 'e04'], ['e06'], []])
  await click('e03')
  const trace = page.locator('.rules-trace').last().locator('.rules-predicate > span')
  assert.deepEqual(await trace.allTextContents(), ['pass', 'fail'])
  await pause(2650)
  await click('e06')
  assert.deepEqual(await trace.allTextContents(), ['pass', 'pass'])
  await page.mouse.move(1, 1)
  await shot('comparison')
  await pause(3700)
  await click('Save regression')
  const dialog = page.getByRole('dialog', { name: 'Review expectations' })
  await dialog.waitFor()
  assert.equal(await dialog.getByRole('checkbox', { checked: true }).count(), 3)
  await pause(2300)
  await click('Confirm & save')
  await button('Download bundle').waitFor()
  await pause(1650)
  await page.keyboard.press('Escape')
  await click('Tests')
  await click('Run test')
  await see('Passed · e06')
  await pause(1850)
  await page.getByText('Try a revision', { exact: true }).click()
  const draft = page.getByLabel('Draft rule')
  const saved = await draft.inputValue()
  assert(saved.includes('SheetViewer.exe'))
  await pause(850)
  await draft.fill(saved.replace('SheetViewer.exe', 'DifferentParent.exe'))
  await pause(850)
  await click('Test draft')
  await see('Missed · e06')
  await shot('missed')
  await pause(2600)
  await click('Restore saved rule')
  assert.equal(await draft.inputValue(), saved)
  await click('Run test')
  await see('Passed · e06')
  await shot('pass')
  await pause(2550)
}
async function fit(selector, ru = false) {
  const widths = [390, 768, 1024, 1440, 1920]
  for (const width of widths) {
    await page.setViewportSize({ width, height: 920 })
    const issues = await page.evaluate(async (selector) => {
      await document.fonts.ready
      await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      const root = document.querySelector(selector)
      if (!root) return ['missing panel']
      const problems = []
      for (const el of [document.documentElement, document.querySelector('main'), root]) {
        if (el.scrollWidth > el.clientWidth + 1)
          problems.push(el.tagName + ' ' + el.className + ' ' + el.scrollWidth + '/' + el.clientWidth)
      }
      for (const el of root.querySelectorAll('button,input,select,summary,textarea')) {
        if (!el.getClientRects().length) continue
        const { left, right } = el.getBoundingClientRect()
        if (left < -1 || right > innerWidth + 1)
          problems.push(el.tagName + ' ' + (el.getAttribute('aria-label') || el.innerText))
      }
      return problems
    }, selector)
    assert.deepEqual(issues, [], selector + ' ' + width + 'px ' + (ru ? 'ru' : 'en') + ' ' + issues)
  }
  // Measure the reflow viewport equivalent to 200% at 1440 x 940.
  await page.setViewportSize({ width: 720, height: 470 })
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1))
  await page.setViewportSize(view)
}
async function revisions() {
  const draft = page.getByLabel('Draft rule')
  const original = await draft.inputValue()
  await draft.fill(
    original
      .split('\n')
      .filter((line) => !line.includes('ParentImage'))
      .join('\n'),
  )
  await click('Test draft')
  await see('Unexpected · e03, e04')
  await draft.fill('not: [')
  await click('Test draft')
  await page.locator('.saved-test [role=alert]').waitFor()
  assert.equal(await page.locator('.test-result').count(), 0)
  await click('Restore saved rule')
  await click('Test draft')
  await see('Passed · e06')
  await fit('.saved-test')
  await click('Переключить на русский')
  await click('Запустить тест')
  await see('Пройден · e06')
  await fit('.saved-test', true)
  await click('Switch to English')
}

const savedSearch = 'Отбор событий · рабочая смена'
async function search() {
  await click('Search')
  const panel = page.getByRole('region', { name: 'Search events' })
  const rows = async (ids) => {
    await see(ids.length + ' shown · UTC · Page 1')
    await page.waitForFunction(
      (ids) =>
        JSON.stringify([...document.querySelectorAll('.lib-row code')].map((e) => e.textContent)) ===
        JSON.stringify(ids),
      ids,
    )
  }
  const submit = () => panel.getByRole('button', { name: 'Search', exact: true }).click()
  await see('8 shown · UTC · Page 1')
  await panel.getByLabel('Rule ID').fill('b68a5056-8d28-4fef-91cf-8ae515478f9c')
  await panel.getByLabel('Source', { exact: true }).fill('demo-win-01')
  await submit()
  await rows(['e03', 'e04', 'e06'])
  await page.getByLabel('Event time order').selectOption('desc')
  await rows(['e06', 'e04', 'e03'])
  await page.getByLabel('Search name').fill(savedSearch)
  await click('Save')
  await button(savedSearch).waitFor()
  await fit('.lib-center')
  await click('Переключить на русский')
  await see('Показано — 3 · UTC · Страница 1')
  await fit('.lib-center', true)
  await click('Switch to English')
  await panel.getByLabel('Source', { exact: true }).fill('different')
  assert(await button('Save').isDisabled())
  await submit()
  await rows([])
  await click(savedSearch)
  await rows(['e06', 'e04', 'e03'])
  // The backend still computes the response. Hold it at the browser
  // boundary to verify that a late success cannot overwrite cancellation.
  const pattern = /\/api\/v1\/events\?/
  let release
  const blocked = new Promise((resolve) => (release = resolve))
  const intercepted = Promise.withResolvers()
  await page.route(
    pattern,
    async (r) => {
      const response = await r.fetch({ maxRedirects: 0 })
      intercepted.resolve(response.status())
      await blocked
      await r.fulfill({ response }).catch(() => {})
    },
    { times: 1 },
  )
  await submit()
  try {
    await button('Cancel search').waitFor()
    assert.equal(await Promise.race([intercepted.promise, wait(4000, 0)]), 200)
    await click('Cancel search')
    await see('Search cancelled')
  } finally {
    release()
  }
  await page.route(pattern, (r) => r.abort('failed'), { times: 1 })
  await click('Retry search')
  await panel.getByRole('alert').waitFor()
  await click('Retry search')
  await rows(['e06', 'e04', 'e03'])
  assert.equal(await panel.getByLabel('Source', { exact: true }).inputValue(), 'demo-win-01')
  assert.equal(await page.getByLabel('Event time order').inputValue(), 'desc')
}
try {
  const origin = await start()
  const ready = elapsed()
  browser = await chromium.launch({
    executablePath,
    headless: true,
    args: ['--disable-background-networking'],
  })
  await open(origin)
  console.log('Fresh offline sample', {
    browser: browser.version(),
    url_ms: ready,
    usable_ms: elapsed(),
  })
  const recording = record ? film() : undefined
  try {
    await demonstrate()
  } finally {
    stopFrames = true
    await recording
  }
  await revisions()
  await search()
  await page.context().close()
  await stop()
  await open(await start())
  await click('Tests')
  await click('Run test')
  await see('Passed · e06')
  await click('Search')
  await click(savedSearch)
  await see('3 shown · UTC · Page 1')
  assert.deepEqual(await page.locator('.lib-row code').allTextContents(), ['e06', 'e04', 'e03'])
  assert.deepEqual(failures, [])
  console.log(
    'PASS: 8 events, removed e03/e04, kept e06, required/excluded, draft errors, restart, saved search, cancellation and retry. EN and RU at five widths and a 720px reflow viewport.',
  )
} finally {
  await browser?.close()
  await stop()
  await rm(tmp, { force: true, recursive: true })
}
if (record) encode()
