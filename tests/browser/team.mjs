// For an explicitly disposable, synthetic Team demo only. Successful runs
// append two decisions. No browser profile or traces are saved. Screenshots
// require explicit opt-in and only cover authenticated synthetic case views.
import { randomBytes } from 'node:crypto'
import { existsSync } from 'node:fs'
import { lstat, mkdir, readFile, realpath } from 'node:fs/promises'
import path from 'node:path'
import { parseArgs } from 'node:util'
import { chromium } from 'playwright-core'

let stage = 'validate loopback origin and disposable credentials'
const workspace = 'demo-third-export'
const roles = ['analyst', 'admin', 'viewer', 'approver']
const markers = randomBytes(5).toString('hex')
const button = (p, name) => p.getByRole('button', { name, exact: true })
const notes = (p) => p.getByRole('region', { name: 'Analyst notes' })
const input = (p) => notes(p).getByRole('textbox', { name: 'Case note', exact: true })
const casePath = (id) => '/api/v1/cases/' + encodeURIComponent(id)

function check(ok) {
  if (!ok) throw new Error('check failed')
}

async function options() {
  const { values } = parseArgs({
    options: {
      origin: { type: 'string' },
      credentials: { type: 'string' },
      model: { type: 'boolean', default: false },
      screenshots: { type: 'boolean', default: false },
    },
  })
  const { origin, credentials, model } = values
  check(/^http:\/\/127\.0\.0\.1:[1-9]\d{0,4}$/.test(origin) && new URL(origin).origin === origin)
  const root = await realpath('.work')
  const dir = await realpath(credentials)
  check(root.startsWith((await realpath('.')) + path.sep) && dir.startsWith(root + path.sep))
  const tokens = new Map()
  for (const role of roles) {
    const file = path.join(dir, role + '.token')
    const info = await lstat(file)
    check(info.isFile() && info.size <= 66 && (info.mode & 0o077) === 0)
    const value = (await readFile(file, 'utf8')).trim()
    check(/^[0-9a-f]{64}$/i.test(value))
    tokens.set(role, value)
  }
  check(new Set(tokens.values()).size === roles.length)
  return { origin, tokens, model, screenshots: values.screenshots }
}

function response(page, method, pathname, timeout = 10000) {
  return page.waitForResponse(
    (r) => r.request().method() === method && new URL(r.url()).pathname === pathname,
    { timeout },
  )
}

async function run() {
  const { origin, tokens, model, screenshots } = await options()
  stage = 'check Team readiness'
  const health = await fetch(origin + '/health', {
    redirect: 'error',
    signal: AbortSignal.timeout(5000),
  })
  const ready = await health.json()
  check(health.status === 200 && ready.profile === 'team' && ready.status === 'ready')
  const executablePath =
    process.env.BROWSER_PATH ||
    [
      '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
      '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      '/usr/bin/chromium',
      '/usr/bin/google-chrome',
      chromium.executablePath(),
    ].find(existsSync)
  stage = 'launch installed Chromium'
  check(executablePath)
  const browser = await chromium.launch({ executablePath, headless: true })
  const violations = []
  let modelCalls = 0
  const containsToken = (text) => [...tokens.values()].some((token) => text.includes(token))

  async function capture(page, name) {
    if (!screenshots) return
    const dir = path.resolve('.work/linux')
    await mkdir(dir, { recursive: true })
    check((await realpath(dir)) === dir)
    check((await page.getByLabel('Access token').count()) === 0)
    check(!containsToken(await page.content()))
    check(
      !containsToken(
        await page
          .locator('input, textarea')
          .evaluateAll((fields) => fields.map((f) => f.value).join('\n')),
      ),
    )
    await page.screenshot({ path: path.join(dir, 'team-' + name + '.png'), animations: 'disabled' })
  }

  async function session(role) {
    const context = await browser.newContext({
      viewport: { width: 1440, height: 940 },
      acceptDownloads: false,
      serviceWorkers: 'block',
    })
    await context.route('**/*', (route) => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.origin !== origin || containsToken(req.url()) || containsToken(req.postData() || '')) {
        violations.push('request scope')
        return route.abort()
      }
      if (url.pathname === '/api/v1/questions/model') modelCalls++
      return route.continue()
    })
    await context.routeWebSocket('**/*', (socket) => {
      violations.push('unexpected socket')
      return socket.close()
    })
    const page = await context.newPage()
    page.on('pageerror', () => violations.push('page error'))
    page.setDefaultTimeout(10000)
    await page.goto(origin)
    return { role, page }
  }

  async function login({ page, role }, refresh = false) {
    if (refresh) await page.reload()
    await button(page, 'Unlock').waitFor()
    check((await page.getByLabel('Workspace ID').inputValue()) === workspace)
    await page.getByLabel('Access token').fill(tokens.get(role))
    const [res] = await Promise.all([
      response(page, 'GET', '/api/v1/state'),
      button(page, 'Unlock').click(),
    ])
    check(res.status() === 200)
    const state = await res.json()
    check(
      state.workspace === workspace &&
        state.profile === 'team' &&
        state.role === role &&
        state.actor === role,
    )
    check(state.count === 8 && state.cases.length === 1 && state.cases[0].event_ids.includes('e08'))
    await page.getByTestId('event-e08').waitFor()
    check((await page.locator('#current-role').innerText()).includes(role))
    check((await button(page, 'Import').count()) === 0)
    check(
      !containsToken(
        await page.evaluate(() => JSON.stringify([localStorage, sessionStorage, document.cookie])),
      ),
    )
    return state.cases[0]
  }

  async function commit({ page }, current) {
    const [res] = await Promise.all([
      response(page, 'PATCH', casePath(current.id)),
      button(page, 'Save changes').click(),
    ])
    check(res.request().postDataJSON().version === current.version)
    return res.status()
  }

  async function shared({ page }, current, accepted, discarded) {
    const [res] = await Promise.all([
      response(page, 'GET', casePath(current.id) + '/history'),
      button(page, 'Notes').click(),
    ])
    check(res.status() === 200)
    const history = await res.json()
    const journal = notes(page).getByRole('region', { name: 'Decision history' })
    await journal.getByRole('heading', { name: 'Decision history' }).waitFor()
    for (const entry of accepted) {
      check(current.notes.includes(entry.note))
      check(
        history.some(
          (h) =>
            h.note === entry.note &&
            h.actor === entry.role &&
            h.role === entry.role &&
            h.version === entry.version,
        ),
      )
      await notes(page).getByText(entry.note, { exact: true }).first().waitFor()
      await journal
        .getByText('v' + entry.version + ' · ' + entry.role + ' · ' + entry.role, { exact: true })
        .waitFor()
    }
    check(!current.notes.includes(discarded) && !history.some((h) => h.note === discarded))
    check(!(await notes(page).innerText()).includes(discarded))
  }

  try {
    stage = 'sign in two independent writers'
    const writers = await Promise.all(['analyst', 'admin'].map(session))
    const [first, second] = await Promise.all(writers.map((user) => login(user)))
    check(first.id === second.id && first.version === second.version)
    stage = 'verify Team and PostgreSQL scope'
    const analyst = writers[0].page
    await button(analyst, 'Data').click()
    const stats = analyst.getByRole('article', { name: 'Data health' })
    await stats.getByText(/^Team ·/).waitFor()
    check((await stats.innerText()).includes('PostgreSQL'))
    await button(analyst, 'Cases').click()

    stage = 'race two browser writes at one case revision'
    const drafts = writers.map((user) => 'Synthetic Team decision ' + markers + ' ' + user.role)
    await Promise.all(
      writers.map(async ({ page }, i) => {
        await button(page, 'Notes').click()
        await input(page).fill(drafts[i])
      }),
    )
    const statuses = await Promise.all(writers.map((user) => commit(user, first)))
    check(statuses.includes(200) && statuses.includes(409))
    const winner = statuses.indexOf(200),
      stale = statuses.indexOf(409)
    const accepted = [{ role: writers[winner].role, note: drafts[winner], version: first.version + 1 }]
    const discarded = drafts[stale]
    stage = 'show stale error and preserve latest committed version'
    await notes(writers[stale].page)
      .getByRole('alert')
      .filter({ hasText: /changed|reload|refresh|stale/i })
      .first()
      .waitFor()
    stage = 'refresh stale case in place and preserve the draft'
    const stalePage = writers[stale].page
    // Unsubmitted ownership and disposition changes should be reset, while
    // the note remains available for the writer to review before resubmitting.
    const owner = notes(stalePage).getByRole('textbox', { name: 'Owner', exact: true })
    const disposition = notes(stalePage).getByRole('combobox', { name: 'Disposition', exact: true })
    await owner.fill('Unsaved owner ' + markers)
    await disposition.selectOption(first.disposition === 'open' ? 'investigating' : 'open')
    const [refresh] = await Promise.all([
      response(stalePage, 'GET', '/api/v1/state'),
      button(notes(stalePage), 'Refresh case').click(),
    ])
    check(refresh.status() === 200)
    const newer = (await refresh.json()).cases.find((item) => item.id === first.id)
    check(newer.version === first.version + 1 && !newer.notes.includes(discarded))
    await notes(stalePage)
      .getByRole('heading', { name: 'Analyst notes · v' + newer.version, exact: true })
      .waitFor()
    await notes(stalePage).getByText(accepted[0].note, { exact: true }).waitFor()
    check((await input(stalePage).inputValue()) === discarded)
    check((await owner.inputValue()) === newer.owner && newer.owner === first.owner)
    check(
      (await disposition.inputValue()) === newer.disposition && newer.disposition === first.disposition,
    )
    check((await button(stalePage, 'Unlock').count()) === 0)
    console.log(
      'PASS refresh after HTTP 409 · current revision and unsaved draft kept in the same session',
    )
    stage = 'verify latest case after full refresh and sign-in'
    const latest = await login(writers[stale], true)
    check(latest.version === first.version + 1)
    await shared(writers[stale], latest, accepted, discarded)
    console.log('PASS parallel writers · HTTP 200 and 409 · stale edit absent from notes and history')

    stage = 'save a new edit after refresh'
    const next = 'Rechecked synthetic evidence ' + markers
    await input(writers[stale].page).fill(next)
    check((await commit(writers[stale], latest)) === 200)
    accepted.push({ role: writers[stale].role, note: next, version: first.version + 2 })
    stage = 'verify shared notes and decision history after refresh'
    const updated = await login(writers[winner], true)
    check(updated.version === first.version + 2)
    await shared(writers[winner], updated, accepted, discarded)
    await notes(analyst).getByText(next, { exact: true }).waitFor()
    await capture(analyst, 'notes')
    console.log('PASS shared decisions · analyst and admin attribution · two committed revisions')

    for (const role of ['viewer', 'approver']) {
      stage = 'check ' + role + ' read-only notes and review permissions'
      const user = await session(role)
      const current = await login(user)
      check(current.version === updated.version)
      await shared(user, current, accepted, discarded)
      check(
        (await button(user.page, 'Save changes').count()) === 0 &&
          (await input(user.page).count()) === 0,
      )
      check(await button(user.page, 'Compare rules').isDisabled())
      const review = button(user.page, 'Review')
      check((await review.isDisabled()) === (role === 'viewer'))
      if (role === 'approver') {
        await review.click()
        await user.page.getByText('Evidence review', { exact: true }).waitFor()
        check((await button(user.page, 'Prepare draft').count()) === 0)
      }
      await button(user.page, 'Lock').click()
      await button(user.page, 'Unlock').waitFor()
      await user.page.context().close()
    }
    console.log('PASS viewer and approver · read-only notes, review permissions and lock')

    if (model) {
      stage = 'verify local model selection in Review'
      await button(analyst, 'Review').click()
      await analyst.getByText('Ask about this case', { exact: true }).click()
      const [answer] = await Promise.all([
        response(analyst, 'POST', '/api/v1/questions/model', 25000),
        button(analyst, 'Ask local model').click(),
      ])
      check(answer.status() === 200)
      const result = await answer.json()
      check(
        result.provider === 'ollama-local' &&
          result.evidence.length > 0 &&
          result.evidence.every((id) => updated.event_ids.includes(id)),
      )
      await analyst.getByText(/^Verified selection ·/).waitFor()
      await analyst
        .getByText(/^Verified selection ·/)
        .evaluate((el) => el.scrollIntoView({ block: 'center' }))
      await capture(analyst, 'review')
      console.log('PASS explicit local model selection and scoped citations')
    }
    stage = 'check browser request boundaries'
    check(modelCalls === (model ? 1 : 0) && violations.length === 0)
    console.log(
      'PASS Team demo on Chromium ' +
        browser.version() +
        ' · no outside browser requests or page errors',
    )
  } finally {
    await browser.close()
  }
}

// Never echo credentials, raw browser diagnostics, request contents or private paths.
run().catch(() => {
  console.error('Team browser check failed during ' + stage + '.')
  process.exitCode = 1
})
