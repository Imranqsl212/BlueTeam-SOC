// Standalone synthetic UI exercise. All routes are fulfilled in memory.
// Run from the project root with node web/src/overview/browser.mjs.
import assert from 'node:assert/strict'
import { existsSync } from 'node:fs'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'

const executablePath =
  process.env.BROWSER_PATH ||
  [
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find(existsSync)
const device = 'a'.repeat(32)
const alias = 'lab-' + 'a'.repeat(55)
const workspace = 'fleet-overview'
const cases = [30, 10, 20, undefined].map((weight, i) => ({
  workspace,
  source: 'authenticated-endpoint',
  id: 'case-' + i,
  host: alias,
  disposition: 'open',
  start: new Date(Date.UTC(2026, 3, 1, 12, 5 * i)).toISOString(),
  event_ids: [device + ':0', device + ':' + (i + 1)],
  alerts: [
    {
      id: 'alert-' + i,
      event_id: device + ':' + (i + 1),
      rule_id: 'lab-rule-' + i,
      weight,
      reason: 'Synthetic activity',
    },
  ],
}))
const state = { workspace, fleet_workspace: workspace, cases, minutes: 5 }
const fleet = {
  workspace,
  at: cases[0].start,
  devices: [{ id: device, alias, status: 'online', readings: [], alerts: 4 }],
}
const health = {
  workspace,
  source: 'synthetic',
  event_count: 5,
  alert_count: 4,
  transport_latency_ms: 0,
}
const origin = 'http://127.0.0.1'
const { outputFiles } = await build({
  stdin: {
    resolveDir: import.meta.dirname,
    loader: 'tsx',
    contents: `
    import '../theme.css'
    import {createRoot} from 'react-dom/client'
    import {Overview} from './index'
    import {useWorkspace} from '../api'
    useWorkspace(window.fixture.workspace)
    createRoot(document.querySelector('main')).render(<Overview
      state={window.fixture} ru={location.hash === '#ru'} open={(c,id)=>window.selected=[c.id,id]}
      go={name=>window.pageName=name} onRefresh={()=>{}} />)
  `,
  },
  outdir: 'memory',
  jsx: 'automatic',
  write: false,
  bundle: true,
})
const browser = await chromium.launch({ executablePath, headless: true })
try {
  const errors = []
  const context = await browser.newContext({ serviceWorkers: 'block' })
  let denied = false
  await context.route('**/*', async (route) => {
    const req = route.request()
    const url = new URL(req.url())
    if (url.origin === origin && req.method() === 'GET') {
      if (url.pathname === '/')
        return route.fulfill({
          contentType: 'text/html',
          body: '<!doctype html><meta charset="utf-8"><main></main>',
        })
      if (req.headers()['x-workspace'] === workspace) {
        const json = {
          '/api/v1/fleet': fleet,
          '/api/v1/ingestion/health': health,
          '/api/v1/state': state,
        }[url.pathname]
        if (json) return route.fulfill(denied ? { status: 403, body: '' } : { json })
      }
    }
    errors.push('Unexpected request')
    return route.abort()
  })
  const page = await context.newPage()
  page.setDefaultTimeout(20000)
  page.on('pageerror', (e) => errors.push(e.message))
  const button = (name) => page.getByRole('button', { name, exact: true })
  async function mount(ru) {
    await page.goto(origin + '/?language=' + (ru ? 'ru#ru' : 'en'))
    await page.evaluate((value) => {
      window.fixture = value
    }, state)
    await page.addStyleTag({ content: outputFiles.find((f) => f.path.endsWith('.css')).text })
    await page.addScriptTag({ content: outputFiles.find((f) => f.path.endsWith('.js')).text })
    await page
      .locator('[data-status=online]')
      .waitFor()
      .catch((error) => {
        assert.deepEqual(errors, [])
        throw error
      })
    for (const width of [320, 390, 768, 1024, 1440, 1920]) {
      await page.setViewportSize({ width, height: 920 })
      const overflow = await page.evaluate(
        () => document.querySelector('main').scrollWidth > window.innerWidth,
      )
      assert(!overflow, 'Overflow at ' + width)
    }
  }
  await mount(false)
  await page.locator('.ov-legend button[data-band=high]').click()
  assert.equal(await page.locator('.ov-alert').count(), 1)
  await button('Reset filters').click()
  await page.locator('.ov-bars button').first().click()
  assert.equal(await page.locator('.ov-alert').count(), 1)
  await button('Reset filters').click()
  await page
    .getByRole('button', { name: /Relationships and evidence/ })
    .first()
    .click()
  await page.locator('.ov-related').first().click()
  assert.deepEqual(await page.evaluate(() => window.selected), ['case-1', device + ':0'])
  await page.locator('.ov-asset').first().click()
  await button('Customize').click()
  await button('Move up · Priority by weight').click()
  await page.getByRole('checkbox', { name: /Alerts and relationships/ }).uncheck()
  await mount(true)
  assert.equal(await page.locator('.ov-panel').first().getAttribute('data-panel'), 'priority')
  assert.equal(await page.locator('.ov-alert').count(), 0)
  assert.equal(
    await page.evaluate(() => localStorage.getItem('bluesoc.overview.v1').includes('lab-')),
    false,
  )
  await page.getByRole('button', { name: /Открытые оповещения/ }).click()
  await page.locator('.ov-alert').first().waitFor()
  denied = true
  await button('Обновить').click()
  await page.getByRole('alert').waitFor()
  assert.equal(await page.locator('.ov-panel').count(), 0)
  assert.deepEqual(errors, [])
  console.log(
    'Overview synthetic browser checks passed at 320, 390, 768, 1024, 1440 and 1920 px in both languages.',
  )
} finally {
  await browser.close()
}
