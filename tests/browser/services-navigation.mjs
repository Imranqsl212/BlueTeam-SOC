// Exercise the complete application shell and a first service connection
// screen in memory, including Team's role and workspace controls.
import assert from 'node:assert/strict'
import { existsSync } from 'node:fs'
import { mkdir } from 'node:fs/promises'
import { join } from 'node:path'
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
const output = process.env.BLUE_SERVICE_SHOTS
if (output) await mkdir(output, { recursive: true, mode: 0o700 })
const origin = 'http://127.0.0.1'
const { outputFiles } = await build({
  entryPoints: ['web/src/main.tsx'],
  outdir: 'memory',
  bundle: true,
  write: false,
  jsx: 'automatic',
})
const asset = (ext) => outputFiles.find((f) => f.path.endsWith(ext)).text
const browser = await chromium.launch({
  executablePath,
  headless: true,
  args: ['--disable-background-networking', '--disable-component-update', '--disable-sync'],
})
const widths = [
  320, 360, 390, 430, 480, 540, 600, 640, 641, 720, 768, 820, 821, 960, 979, 980, 1024, 1130, 1131, 1200,
  1280, 1366, 1440, 1600, 1920,
]
const errors = []
const button = (base, name) => base.getByRole('button', { name, exact: true })

// Open a synthetic incident so we can detect even a hidden remnant of the
// previous session's note after the shell forces a fresh sign-in.
function roleFixture(state) {
  const id = 'case-' + 'f'.repeat(24)
  const note = 'Verify the training case before handing over.'
  const to = '2026-01-14T12:00:00Z'
  const service = {
    id: 'shop',
    name: 'Store',
    environment: 'production',
    domain: 'shop.test',
    routes: ['/'],
    sources: [],
    owner: '',
    gateway: 'unavailable',
    status: 'waiting',
    open_cases: 1,
  }
  const issue = {
    id,
    service: service.id,
    rule: 'auth_denials',
    severity: 'high',
    confidence: 'paired',
    count: 4,
    status: 'open',
    started_at: to,
    updated_at: to,
    reason: 'Training incident',
    route: '/',
    next: 'Review the sign-in outcomes.',
    case: {
      id,
      workspace: state.workspace,
      host: service.id,
      version: 1,
      owner: '',
      disposition: 'open',
      source: state.source,
      notes: [note],
      event_ids: [],
      alerts: [],
    },
  }
  state.cases = [issue.case]
  const capabilities = { lab: true, manage: true, notify: true, propose: false, approve: false }
  const detail = {
    service,
    capabilities,
    cases: [issue],
    events: [],
    buckets: [],
    from: '2026-01-14T11:45:00Z',
    to,
    traffic: { requests: 0, limited: 0, errors: 0, by_route: {}, by_method: {}, by_status: {} },
  }
  const payloads = new Map([
    ['/api/v1/services', { enabled: true, services: [service], connectors: [], capabilities }],
    ['/api/v1/services/shop', detail],
    ['/api/v1/services/shop/cases', { cases: [issue], total: 1 }],
    ['/api/v1/services/shop/cases/' + id, issue],
  ])
  const roles = []
  function next() {
    const role = [undefined, state.role, 'viewer'][roles.length]
    roles.push(role)
    return { actor: state.actor, workspace: state.workspace, ...(role ? { role } : {}) }
  }
  return { payloads, roles, next, note, hash: '&service=shop&case=' + id }
}

async function sessionChanged(page, fixture) {
  const note = page.getByRole('dialog').getByText(fixture.note, { exact: true })
  await note.waitFor()
  // Test legacy replies without a role, then the same and a different role.
  // Workspace and actor do not change, and none of the replies is a 403.
  for (let i = 0; i < 3; i++) {
    const pending = page.waitForResponse(origin + '/api/v1/session')
    await page.clock.fastForward(5100)
    const response = await pending
    assert.equal(response.status(), 200)
    await response.finished()
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(resolve)))
    if (i < 2) assert.ok(await note.isVisible())
  }
  await page.locator('form.unlock').waitFor()
  assert.equal(await page.locator('.svc, #current-role, dialog').count(), 0)
  assert.ok(!(await page.locator('body').textContent()).includes(fixture.note))
  assert.ok(
    !(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).includes(fixture.note),
  )
  await page.clock.fastForward(12000)
  assert.deepEqual(fixture.roles, [undefined, 'admin', 'viewer'])
  console.log('PASS shell session change removes case data and requires a fresh login')
}

async function check(role, ru, sessionOnly = false) {
  const context = await browser.newContext({
    serviceWorkers: 'block',
    viewport: { width: 390, height: 844 },
    reducedMotion: 'reduce',
  })
  try {
    if (sessionOnly) await context.clock.install({ time: new Date('2032-01-01T00:00:00Z') })
    const page = await context.newPage()
    page.setDefaultTimeout(4000)
    const workspace = 'svc-lab'
    const state = {
      role,
      actor: 'workgroup',
      workspace,
      profile: role === 'local' ? 'lite' : 'team',
      workspaces: [workspace],
      source: 'service-journal',
      cases: [],
      events: [],
      tests: [],
      summary: {},
      can_create: role === 'local',
    }
    const scenario = sessionOnly ? roleFixture(state) : undefined
    const mode = ru ? 'ru' : 'en'
    await context.route('**/*', (route) => {
      const u = new URL(route.request().url())
      if (u.origin === origin && route.request().method() === 'GET') {
        if (u.pathname === '/')
          return route.fulfill({
            contentType: 'text/html',
            body: `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/app.css"></head><body><div id="root"></div><script>localStorage.setItem('blue.language','${mode}')</script><script src="/app.js"></script></body></html>`,
          })
        if (u.pathname === '/app.css')
          return route.fulfill({ contentType: 'text/css', body: asset('.css') })
        if (u.pathname === '/app.js')
          return route.fulfill({ contentType: 'text/javascript', body: asset('.js') })
        if (u.pathname === '/favicon.ico') return route.fulfill({ status: 204 })
        if (u.pathname === '/api/v1/state') return route.fulfill({ json: state })
        if (scenario?.payloads.has(u.pathname))
          return route.fulfill({ json: scenario.payloads.get(u.pathname) })
        if (u.pathname === '/api/v1/session')
          return route.fulfill({ json: scenario ? scenario.next() : { actor: state.actor, workspace } })
        if (u.pathname === '/api/v1/services')
          return route.fulfill({
            json: {
              enabled: true,
              services: [],
              connectors: [],
              capabilities: { lab: true, manage: role === 'local' },
            },
          })
      }
      errors.push('Unexpected request ' + u.pathname)
      return route.abort()
    })
    page.on('pageerror', (e) => errors.push(e.message))
    await page.goto(origin + '/#services?workspace=svc-lab' + (scenario?.hash || ''))
    if (scenario) {
      await sessionChanged(page, scenario)
      return
    }
    await page.locator('.svc h1').waitFor()
    const name = ru ? 'Основное меню' : 'Main menu'
    const toggle = button(page, name)
    const nav = page.locator('#main-navigation')
    const active = button(nav, ru ? 'Сервисы' : 'Services')
    const record = async (label) => {
      if (!output) return
      await page.evaluate(async () => {
        await document.fonts.ready
        await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      })
      await page.screenshot({
        path: join(output, 'shell-' + role + '-' + mode + '-' + label + '.png'),
        animations: 'disabled',
      })
    }
    const sizes = []
    for (const width of widths) {
      await page.setViewportSize({ width, height: width === 720 ? 480 : 844 })
      const check = await page.evaluate(() => {
        const header = document.querySelector('header.top')
        const box = header.getBoundingClientRect()
        const problems = []
        for (const node of header.querySelectorAll('button,select,.word,nav')) {
          const r = node.getBoundingClientRect()
          if (!r.width || !r.height) continue
          if (
            r.left < -1 ||
            r.right > innerWidth + 1 ||
            r.bottom > box.bottom + 1 ||
            r.top < box.top - 1 ||
            (node.tagName !== 'SELECT' && node.scrollWidth > node.clientWidth + 1)
          )
            problems.push([
              node.tagName,
              node.className,
              Math.round(r.left),
              Math.round(r.right),
              Math.round(r.bottom),
            ])
        }
        if (
          document.documentElement.scrollWidth > innerWidth + 1 ||
          header.scrollWidth > header.clientWidth + 1
        )
          problems.push('page')
        return { height: Math.round(box.height), problems }
      })
      if (check.problems.length || check.height > 110) errors.push({ role, mode, width, ...check })
      if ([320, 390, 640, 1024, 1440].includes(width)) sizes.push([width, check.height])
      if ([390, 1024, 1440].includes(width)) await record(width)
      assert.equal(await toggle.isVisible(), width < 980)
      assert.equal(await nav.isVisible(), width >= 980)
    }
    await page.setViewportSize({ width: 320, height: 430 })
    await toggle.press('Enter')
    await nav.locator('button:focus').waitFor()
    assert.equal(await nav.evaluate((el) => el.scrollWidth > el.clientWidth + 1), false)
    await button(nav, ru ? 'Данные' : 'Data').focus()
    await page.keyboard.press('Tab')
    await nav.waitFor({ state: 'hidden' })
    assert.ok(await page.locator('.top select').evaluate((el) => el === document.activeElement))
    await page.setViewportSize({ width: 390, height: 844 })
    await toggle.press('Enter')
    await nav.locator('button:focus').waitFor()
    assert.ok(await active.evaluate((el) => el === document.activeElement))
    assert.equal(await nav.getByRole('button').count(), 11)
    assert.ok(await button(nav, ru ? 'Академия' : 'Academy').isDisabled())
    if (role === 'viewer') assert.ok(await button(nav, ru ? 'ИИ' : 'AI').isDisabled())
    await record('open')
    await page.keyboard.press('Escape')
    await nav.waitFor({ state: 'hidden' })
    assert.ok(await toggle.evaluate((el) => el === document.activeElement))
    await page.keyboard.press('Space')
    await nav.locator('button:focus').waitFor()
    await page.keyboard.press('Control+k')
    await page.getByRole('dialog').waitFor()
    await nav.waitFor({ state: 'hidden' })
    await page.keyboard.press('Escape')
    await toggle.click()
    await nav.waitFor()
    await page.locator('.top .word').click()
    await nav.waitFor({ state: 'hidden' })
    await button(page, ru ? 'Сменить тему' : 'Toggle theme').click()
    await page.locator('html[data-theme="light"]').waitFor()
    await toggle.click()
    await record('light')
    await active.click()
    await nav.waitFor({ state: 'hidden' })
    assert.ok(await page.locator('main').evaluate((el) => el === document.activeElement))
    await toggle.click()
    await nav.waitFor()
    await page.setViewportSize({ width: 1366, height: 920 })
    await page.locator('.site-menu[aria-expanded=false]').waitFor({ state: 'attached' })
    await page.setViewportSize({ width: 390, height: 844 })
    assert.equal(await nav.isVisible(), false)
    console.log(role, mode, 'navigation header sizes', JSON.stringify(sizes))
  } finally {
    await context.close()
  }
}
try {
  await check('admin', true, true)
  const sessionOnly = process.argv.includes('--session-only')
  if (!sessionOnly)
    for (const role of ['local', 'approver', 'viewer'])
      for (const ru of [false, true]) await check(role, ru)
  assert.deepEqual(errors, [])
  if (!sessionOnly) console.log('PASS shell navigation in both languages')
} finally {
  await browser.close()
}
