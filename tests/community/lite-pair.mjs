// The installed Lite server owns the workspace, clock, SQLite and backup.
// Only the input rows and UI actions are shared with the fixture tests.
import assert from 'node:assert/strict'
import { register, upload, privateState, lines } from '../browser/services-receipt.mjs'
import { singleConnection, withBrowser } from '../protection/browser.mjs'
import { browserStep, usingBrowserResource } from '../protection/browser-step.mjs'

const pick = (scope, name) => scope.getByRole('button', { name, exact: true })
const examples = [
  { workspace: 'guide', width: 390, recent: false },
  { workspace: 'orders', width: 1366, recent: true },
]

async function openPeriod(page, recent) {
  const rows = page.locator('.svc-records li[data-event-id]')
  if (recent) {
    await pick(page, 'Service overview').press('Enter')
    await page.getByText(/Paired requests counted once · 1/).waitFor()
    assert.equal(await page.locator('.svc-metrics dd').first().textContent(), '1')
    await pick(page, 'Open logs').press('Enter')
  } else {
    await page.keyboard.press('Enter')
    await rows.first().waitFor()
    assert.equal(await rows.count(), 1)
    assert.equal(await rows.locator('time').getAttribute('datetime'), '2026-03-10T11:01:08.999000000Z')
    const inspect = rows.first().getByRole('button')
    await inspect.press('Enter')
    await pick(page, 'Follow request').press('Enter')
    await page.getByText(/Matching IDs alone/).waitFor()
    await rows.first().waitFor()
    assert.equal(await rows.count(), 1, 'the exact interval still has only the app event')
    await inspect.press('Enter')
    await pick(page, 'Same ID · ±5 min').press('Enter')
  }
  await rows.nth(1).waitFor()
  assert.equal(await rows.count(), 2)
  for (const id of ['app-file', 'nginx-file'])
    assert.equal(await rows.filter({ hasText: id }).count(), 1)
  if (!recent)
    assert.deepEqual(await rows.locator('time').allTextContents(), ['11:01:09', '11:01:08.999'])
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await privateState(page)
  return rows.evaluateAll((items) => items.map((el) => el.dataset.eventId))
}

async function installPair(browser, origin, { workspace, width, recent }) {
  const context = await browserStep('new-context', () =>
    browser.newContext({
      serviceWorkers: 'block',
      viewport: { width, height: 844 },
      reducedMotion: 'reduce',
      locale: 'en-US',
    }),
  )
  return usingBrowserResource(
    async () => {
      const page = await browserStep('new-page', () => context.newPage())
      page.setDefaultTimeout(12000)
      const errors = []
      let imports = 0
      await browserStep('route', () =>
        context.route('**/*', (route) => {
          const url = new URL(route.request().url())
          if (url.origin !== origin) {
            errors.push('unexpected origin')
            return route.abort()
          }
          if (url.pathname.endsWith('/import')) imports++
          return route.continue()
        }),
      )
      page.on('pageerror', () => errors.push('page error'))
      page.on('response', (response) => {
        if (response.status() >= 400) errors.push(response.status())
      })
      await page.goto(origin + '/#services', { waitUntil: 'domcontentloaded' })
      const area = page.locator('.svc')
      await pick(area, 'Add Infrastructure').press('Enter')
      await area.getByLabel('Workspace ID', { exact: true }).fill(workspace)
      await pick(area, 'Create workspace svc-' + workspace).press('Enter')
      await area.getByLabel('Workspace ID', { exact: true }).waitFor({ state: 'hidden' })
      const ts = new Date(Date.now() - 1000).toISOString().replace(/\.\d{3}Z$/, 'Z')
      for (const format of ['nginx', 'app']) {
        const source = await singleConnection(page, 'shop', () => register(page, format, false, pick))
        const data = recent ? JSON.stringify({ ...JSON.parse(lines[format]), ts }) : lines[format]
        await upload(page, source, data, pick)
        await privateState(page)
      }
      const ids = await openPeriod(page, recent)
      assert.equal(imports, 2)
      assert.deepEqual(errors, [])
      return ids
    },
    'close-context',
    () => context.close(),
  )
}

export async function importPairs(origin, api) {
  assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)
  const snapshots = []
  await withBrowser(async (browser) => {
    for (const example of examples) {
      const ids = await installPair(browser, origin, example)
      const events = await retained(api, example)
      assert.equal(new Set(ids).size, 2)
      assert.deepEqual(
        ids,
        events.map((e) => e.id),
      )
      snapshots.push(events)
    }
  })
  assert.equal(new Set(snapshots.flat().map((e) => e.id)).size, 4)
  return snapshots
}

async function retained(api, { workspace, recent }) {
  const read = (path) => api('/api/v1/services/shop' + path, undefined, 'GET', 'svc-' + workspace)
  const { events } = await read('/events')
  assert.equal(events.length, 2)
  assert.deepEqual(events.map((e) => e.attrs.source_id).sort(), ['app-file', 'nginx-file'])
  assert.ok(events.every((e) => e.attrs.request_id === JSON.parse(lines.app).request_id))
  const { traffic } = await read('')
  assert.equal(traffic.requests, Number(recent))
  assert.equal(traffic.paired, Number(recent))
  return events
}

export async function verifyPairs(api, expected) {
  for (const [i, example] of examples.entries())
    assert.deepEqual(await retained(api, example), expected[i])
}
