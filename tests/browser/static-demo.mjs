// Run with node tests/browser/static-demo.mjs [chromium|firefox|webkit] [--published]. No application build or service is required.
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { chromium, firefox, webkit } from 'playwright-core'
const engine = { chromium, firefox, webkit }[process.argv[2] || 'chromium']
assert([chromium, firefox, webkit].includes(engine), 'Expected chromium, firefox or webkit')
const published = process.argv[3] === '--published'
assert(process.argv.length <= 3 || (published && process.argv.length === 4), 'Unexpected arguments')

const html = new URL('../../docs/demo/index.html', import.meta.url)
const documentBytes = await readFile(html)
const input = await readFile(
  new URL('../../testdata/third-export/events.jsonl', import.meta.url),
  'utf8',
)
const records = input
  .trim()
  .split('\n')
  .map((line) => JSON.parse(line))
const executablePath =
  process.env.BROWSER_PATH ||
  [
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find(existsSync)
if (engine === chromium) assert(executablePath, 'Set BROWSER_PATH to a Chromium browser.')
const browser = await engine.launch({
  executablePath: engine === chromium ? executablePath : undefined,
  headless: true,
})
console.log('Browser', engine.name(), browser.version())

async function exercise(url, width, height, mobile, zoom = false) {
  // WebKit rejects even file: navigation in its simulated offline mode.
  // The allowlist below remains active during both local navigations.
  const fileInWebKit = engine === webkit && url.protocol === 'file:'
  const context = await browser.newContext({
    viewport: { width, height },
    isMobile: mobile && engine !== firefox,
    hasTouch: mobile,
    offline: url.protocol === 'file:' && !fileInWebKit,
    serviceWorkers: 'block',
  })
  const errors = []
  await context.route('**/*', async (route) => {
    const request = route.request()
    if (
      request.url() !== url.href ||
      !request.isNavigationRequest() ||
      request.method() !== 'GET' ||
      request.postData() !== null
    ) {
      errors.push('Unexpected request from the demo')
      return route.abort()
    }
    if (!published) return route.continue()
    // Do not run a redirected or changed copy. Intercept both the initial
    // navigation and the reload before the document reaches the browser.
    const response = await route.fetch({ maxRedirects: 0, timeout: 15000 })
    if (
      response.status() !== 200 ||
      response.url() !== url.href ||
      !(await response.body()).equals(documentBytes)
    ) {
      errors.push('Published document differs from the reviewed HTML')
      return route.abort()
    }
    return route.fulfill({ response })
  })
  const page = await context.newPage()
  page.setDefaultTimeout(4000)
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
  })
  const at = (id) => page.locator('#' + id)
  const button = (name) => page.getByRole('button', { name, exact: true })
  const click = (name) => (mobile ? button(name).tap() : button(name).click())
  const fit = async () => {
    const layout = await page.evaluate(() => {
      const outside = [...document.querySelectorAll('header button, nav button')].filter((element) => {
        const box = element.getBoundingClientRect()
        return box.left < 0 || box.right > document.documentElement.clientWidth
      })
      return {
        overflow: Math.max(0, document.documentElement.scrollWidth - innerWidth),
        outside: outside.map((element) => element.id),
      }
    })
    assert.equal(
      layout.overflow,
      0,
      'horizontal overflow at ' + width + ' by ' + layout.overflow + ' px',
    )
    assert.deepEqual(layout.outside, [], 'header or navigation clipped at ' + width)
  }
  try {
    await page.goto(url.href, { timeout: published ? 20000 : 4000 })
    assert.equal(await page.locator('form,script[src],iframe,[formaction]').count(), 0)
    assert.equal(await page.locator('input').count(), 1)
    assert.equal(await page.locator('input').getAttribute('id'), 'draft')
    if (fileInWebKit) await context.setOffline(true)
    if (zoom) {
      await page.evaluate(() => {
        document.documentElement.style.zoom = '200%'
      })
      assert.equal(Number(await page.evaluate(() => getComputedStyle(document.documentElement).zoom)), 2)
    }
    await fit()
    assert.equal((await at('fixture').textContent()).trim(), input.trim())
    assert.equal(await at('event-id').textContent(), 'e06')
    assert.equal(await at('test').isDisabled(), true)
    assert.match(await at('lineage').innerText(), /SheetViewer\.exe[\s\S]*e05[\s\S]*LedgerExport\.exe/)
    await click('All 8')
    assert.deepEqual(
      await page.locator('.event:visible code').allTextContents(),
      records.map((e) => e.id).sort(),
    )
    await click('Raw')
    for (const row of records) {
      await at(row.id).click()
      assert.deepEqual(JSON.parse(await at('raw').textContent()), row)
    }
    await fit()
    await click('Fields')
    assert.match(await at('reason').textContent(), /DNS query/)
    await click('Alerts 3')
    assert.deepEqual(await page.locator('.event:visible code').allTextContents(), ['e03', 'e04', 'e06'])
    await at('e03').press('Enter')
    await at('e03').press('ArrowDown')
    assert.equal(await at('event-id').textContent(), 'e04')
    await click('Compare rules')
    assert.equal(await at('difference').textContent(), '3 matches → 1 match')
    assert.equal(await at('before').textContent(), 'e03, e04, e06')
    assert.equal(await at('after').textContent(), 'e06')
    assert.match(await at('trace').textContent(), /e04 · Removed.*Scheduler.exe fails/s)
    await at('e06').click()
    assert.match(await at('trace').textContent(), /e06 · Kept.*SheetViewer.exe also passes/s)
    await fit()
    await click('Save regression')
    await click('Run test')
    assert.equal(await at('verdict').textContent(), 'Passed · e06')
    await click('Try broken edit')
    await click('Test draft')
    assert.equal(await at('verdict').textContent(), 'Missed · e06')
    const draft = page.getByLabel('ParentImage ends with')
    await draft.fill('Scheduler.exe')
    await draft.press('Enter')
    assert.equal(await at('verdict').textContent(), 'Missed · e06 / Unexpected · e03, e04')
    assert.deepEqual(await page.locator('.expectation strong').allTextContents(), [
      'Unexpected',
      'Unexpected',
      'Missed',
    ])
    await fit()
    await draft.fill(' ')
    assert.equal(await at('run').isDisabled(), true)
    await draft.fill('sheetviewer.EXE')
    await click('Test draft')
    assert.equal(await at('verdict').textContent(), 'Passed · e06')
    await click('Restore saved rule')
    await click('Run test')
    assert.equal(await at('verdict').textContent(), 'Passed · e06')
    await draft.fill('Example.exe')
    await click('Test draft')
    await click('Reset')
    assert.equal(await at('test').isDisabled(), true)
    assert.equal(await at('event-id').textContent(), 'e06')
    assert.equal(await at('draft').inputValue(), 'SheetViewer.exe')
    assert.equal(await at('verdict').textContent(), '')
    assert.equal(await page.locator('.expectation').count(), 0)
    // Language is an in-memory display choice. Keep the case, filter,
    // selected row, raw evidence, draft and last verdict when switching.
    assert.equal(await button('Русский').count(), 1, 'Missing Russian language control')
    await button('Русский').press('Enter')
    const root = page.locator('html')
    assert.equal(await root.getAttribute('lang'), 'ru')
    assert.equal(await page.getByRole('navigation', { name: 'Этапы разбора' }).count(), 1)
    assert.equal(await button('English').getAttribute('lang'), 'en')
    await fit()
    await click('Все 8')
    assert.equal(await at('e01').locator('.name').textContent(), 'Успешный вход')
    await click('JSON')
    await at('e08').press('Enter')
    await click('English')
    assert.equal(await root.getAttribute('lang'), 'en')
    assert.deepEqual(
      JSON.parse(await at('raw').innerText()),
      records.find((row) => row.id === 'e08'),
    )
    assert.equal(await at('event-id').textContent(), 'e08')
    assert.equal(await page.locator('.event:visible').count(), 8)
    await click('Русский')
    await click('Поля')
    assert.match(await at('reason').textContent(), /DNS/)
    await click('Алерты 3')
    await at('e03').press('ArrowDown')
    await click('Сравнить правила')
    assert.equal(await at('difference').textContent(), '3 совпадения → 1 совпадение')
    assert.match(await at('trace').textContent(), /e04 · Исключено.*Scheduler.exe/s)
    await at('e06').click()
    assert.match(await at('trace').textContent(), /e06 · Сохранено.*SheetViewer.exe/s)
    await fit()
    await click('Сохранить тест')
    await click('Запустить тест')
    assert.equal(await at('verdict').textContent(), 'Пройден · e06')
    await click('Внести ошибку')
    await click('Проверить черновик')
    assert.equal(await at('verdict').textContent(), 'Пропуск · e06')
    await click('English')
    assert.equal(await at('verdict').textContent(), 'Missed · e06')
    assert.equal(await draft.inputValue(), 'DifferentParent.exe')
    await click('Русский')
    await at('draft').fill('Scheduler.exe')
    await at('draft').press('Enter')
    assert.equal(await at('verdict').textContent(), 'Пропуск · e06 / Лишние · e03, e04')
    await fit()
    await at('draft').fill('dir/SheetViewer.exe')
    assert(await at('run').isDisabled())
    await button('English').press('Enter')
    assert.equal(await draft.inputValue(), 'dir/SheetViewer.exe')
    assert.equal(await at('verdict').textContent(), 'Check the parent name')
    await click('Русский')
    await click('Вернуть правило')
    await click('Запустить тест')
    assert.equal(await at('verdict').textContent(), 'Пройден · e06')
    await click('Сбросить')
    assert.equal(await at('test').isDisabled(), true)
    assert.equal(await at('verdict').textContent(), '')
    await click('Сравнить правила')
    await click('Сохранить тест')
    if (fileInWebKit) await context.setOffline(false)
    await page.reload({ timeout: published ? 20000 : 4000 })
    assert.equal(await root.getAttribute('lang'), 'en')
    assert.equal(await at('test').isDisabled(), true)
    assert.equal(await at('verdict').textContent(), '')
    assert.deepEqual(await context.storageState(), { cookies: [], origins: [] })
    assert.deepEqual(errors, [])
    console.log(
      'PASS static demo · ' +
        url.protocol +
        ' · ' +
        width +
        '×' +
        height +
        (zoom ? ' · 200% CSS' : '') +
        ' · EN/RU, eight events, comparison, regression, restore, reset and reload',
    )
  } catch (error) {
    if (errors.length) throw new Error(errors.join(', '), { cause: error })
    throw error
  } finally {
    await context.close()
  }
}

const server = createServer((req, res) => {
  if (req.url !== '/BlueTeam-SOC/' || req.method !== 'GET') return res.writeHead(404).end()
  res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(documentBytes)
})
try {
  if (!published) {
    server.listen(0, '127.0.0.1')
    await once(server, 'listening')
  }
  const hosted = published
    ? new URL('https://imranqsl212.github.io/BlueTeam-SOC/')
    : new URL('http://127.0.0.1:' + server.address().port + '/BlueTeam-SOC/')
  await exercise(published ? hosted : html, 1366, 768, false)
  await exercise(hosted, 390, 844, true)
  await exercise(hosted, 320, 568, true)
  await exercise(hosted, 1440, 940, false, true)
} finally {
  if (server.listening) server.close()
  await browser.close()
}
