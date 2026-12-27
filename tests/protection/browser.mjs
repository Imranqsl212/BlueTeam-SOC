// Actual UI exercise. All network requests go to the current disposable
// server. There is no fulfillment, recording of tokens or persistent profile.
import { chromium } from 'playwright-core'
import { browserStep, usingBrowserResource } from './browser-step.mjs'
import { existsSync } from 'node:fs'
import assert from 'node:assert/strict'

const executablePath =
  process.env.BROWSER_PATH ||
  [
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find(existsSync)

// Reuse the process for consecutive roles only. Each visit has a separate
// incognito context and all contexts close before the browser exits.
export async function withBrowser(visit) {
  const browser = await chromium.launch({
    executablePath,
    headless: true,
    timeout: 15000,
    args: ['--disable-background-networking', '--disable-component-update', '--disable-sync'],
  })
  return usingBrowserResource(
    () => visit(browser),
    'close-browser',
    () => browser.close(),
  )
}

async function freshContext(browser, width, height) {
  return browserStep('new-context', () =>
    browser.newContext({
      serviceWorkers: 'block',
      viewport: { width, height },
      reducedMotion: 'reduce',
    }),
  )
}

export async function browse(
  lab,
  user,
  visit,
  {
    id = '',
    caseID = '',
    width = 1440,
    height = 900,
    browser,
    workspace = user === 'other' ? 'svc-other' : 'svc-lab',
  } = {},
) {
  assert.match(lab.origin, /^http:\/\/127\.0\.0\.1:\d+$/)
  assert.match(workspace, /^svc-[a-z][a-z0-9-]{0,31}$/)
  const link = new URLSearchParams({ workspace })
  if (id) link.set('service', id)
  if (caseID) link.set('case', caseID)
  if (!browser) {
    return withBrowser((active) =>
      browse(lab, user, visit, { id, caseID, width, height, browser: active, workspace }),
    )
  }
  const ctx = await freshContext(browser, width, height)
  return usingBrowserResource(
    async () => {
      const page = await browserStep('new-page', () => ctx.newPage())
      page.setDefaultTimeout(10000)
      const errors = []
      await browserStep('route', () =>
        ctx.route('**/*', (route) => {
          if (new URL(route.request().url()).origin !== lab.origin) {
            errors.push('unexpected origin')
            return route.abort()
          }
          return route.continue()
        }),
      )
      page.on('pageerror', (err) => errors.push(err.name))
      page.on('response', (resp) => {
        const { pathname } = new URL(resp.url())
        if (resp.status() >= 400 && !(lab.team && resp.status() === 401 && pathname === '/api/v1/state'))
          errors.push([pathname, resp.status()])
      })
      const service = page.locator('.svc')
      const button = (name, base = service) => base.getByRole('button', { name, exact: true })
      const label = (name, base = service) => base.getByLabel(name, { exact: true })
      await page.goto(lab.origin + '/#services?' + link, { waitUntil: 'domcontentloaded' })
      if (lab.team) {
        assert.equal(await label('Workspace ID', page).inputValue(), workspace)
        try {
          await label('Access token', page).fill(lab.team.tokens.get(user))
        } catch {
          throw new Error('Lab authentication form unavailable')
        }
        await button('Unlock', page).click()
      }
      await service.waitFor()
      const result = await visit({ page, service, button, label })
      assert.deepEqual(errors, [], 'Unsupported API or browser error during a real visit')
      return result
    },
    'close-context',
    () => ctx.close(),
  )
}

// Observe the actual write boundary without storing any request body,
// credential, query string or header. The UI must not retry a write or
// silently fall back to creating a site one reader at a time.
export async function singleConnection(page, id, confirm) {
  const expected = '/api/v1/services/' + id + '/connect'
  let attempts = 0
  let committed = 0
  let other = 0
  function write(request) {
    if (request.method() !== 'POST') return
    const path = new URL(request.url()).pathname
    if (path === expected) attempts++
    else if (path === '/api/v1/services' || path.startsWith('/api/v1/services/')) other++
  }
  function receipt(response) {
    if (
      response.request().method() === 'POST' &&
      new URL(response.url()).pathname === expected &&
      response.status() === 200
    )
      committed++
  }
  page.on('request', write)
  page.on('response', receipt)
  try {
    const result = await confirm()
    assert.deepEqual({ attempts, committed, other }, { attempts: 1, committed: 1, other: 0 })
    return result
  } finally {
    page.off('request', write)
    page.off('response', receipt)
  }
}

export async function register(ui, id, capture = async () => {}) {
  const { page, service, button, label } = ui
  const shop = id === 'shop'
  await button('Add Infrastructure').focus()
  await page.keyboard.press('Enter')
  // A service may still have an unconfigured local readiness check.
  // Explicitly select the website before choosing its Nginx reader.
  await service.getByRole('radio', { name: /Website · Nginx/ }).check()
  const choose = service.getByRole('combobox', { name: 'What can you access?', exact: true })
  await choose.selectOption('domain')
  await service.getByText(/domain alone gives no log access/).waitFor()
  await choose.selectOption('live')
  await service
    .getByRole('combobox', { name: 'Service and source', exact: true })
    .selectOption({ label: id + ' · production · nginx · lab' })
  await capture('connect', ui)
  await button('Review connection').click()
  await label('Service name').fill(shop ? 'Магазин' : 'Catalog')
  await service.getByLabel(/API · application · app · app/).check()
  if (shop) await service.getByLabel(/Linux server · linux · guest/).check()
  assert.equal(await button('Connect sources').isDisabled(), true)
  await service.getByLabel(/I have permission/).check()
  await capture('consent', ui)
  await singleConnection(page, id, async () => {
    await button('Connect sources').click()
    await button('Send test request').waitFor()
  })
  await capture('request', ui)
  await button('Send test request').click()
  await button('Service overview').click()
  await service.getByText(/Paired requests counted once · 1/).waitFor()
  assert.equal(await service.locator('.svc-metrics dd').first().textContent(), '1')
  await capture('overview', ui)
  await service.locator('.svc-chart button[data-empty=false]').last().click()
  const items = service.locator('.svc-records li').filter({ hasText: '/api/orders' })
  await items.nth(1).waitFor()
  assert.equal(await items.count(), 2)
  await items.first().getByRole('button').click()
  await button('Follow request').waitFor()
  await capture('trace', ui)
  await button('Follow request').click()
  const field = label('Request ID')
  await page.waitForFunction(
    () => document.querySelector('.svc-records')?.querySelectorAll('li').length === 2,
  )
  const requestID = await field.inputValue()
  assert.match(requestID, /^[0-9a-f]{32}$/)
  const texts = await items.allTextContents()
  for (const reader of ['app', 'nginx']) assert.ok(texts.some((row) => row.includes(reader)))
  await capture('paired', ui)
  await button('Infrastructure').click()
  for (const name of shop ? ['nginx', 'app', 'linux'] : ['nginx', 'app']) {
    const counts = service.getByRole('article', { name, exact: true }).locator('dd')
    await counts
      .first()
      .filter({ hasText: /^[1-9][0-9]*$/ })
      .waitFor()
    const values = await counts.allTextContents()
    assert.ok(Number(values[0]) >= 1, name + ' must have a real accepted row')
    assert.deepEqual(values.slice(1, 4), ['0', '0', '0'])
  }
  await capture('infrastructure', ui)
  return requestID
}
