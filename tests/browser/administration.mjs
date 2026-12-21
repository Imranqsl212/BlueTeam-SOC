// Disposable synthetic Team demo only. A successful run revokes and restores
// one viewer grant. History retention is previewed only. Never log tokens,
// browser request data, private file paths or raw diagnostics.
import { randomBytes } from 'node:crypto'
import { existsSync } from 'node:fs'
import { lstat, mkdir, readFile, realpath } from 'node:fs/promises'
import path from 'node:path'
import { parseArgs } from 'node:util'
import { chromium } from 'playwright-core'

process.umask(0o077)
const workspace = 'demo-third-export'
const marker = randomBytes(6).toString('hex')
const revokeReason = 'Training access review ' + marker
const restoreReason = 'Training access restored ' + marker
const grantPath = '/api/v1/team/grants'
const auditPath = '/api/v1/team/audit'
const retentionPath = '/api/v1/team/retention'
let stage = 'validate disposable project settings'
const check = (ok, label = 'assertion') => {
  if (!ok) {
    stage += ' · ' + label
    throw new Error('check failed')
  }
}
const button = (p, name) => p.getByRole('button', { name, exact: true })
const section = (p, name) => button(p, name).or(p.getByRole('tab', { name, exact: true }))

async function config() {
  const {
    values: { origin, credentials, screenshots },
  } = parseArgs({
    options: {
      origin: { type: 'string' },
      credentials: { type: 'string' },
      screenshots: { type: 'boolean', default: false },
    },
  })
  check(/^http:\/\/127\.0\.0\.1:[1-9]\d{0,4}$/.test(origin) && new URL(origin).origin === origin)
  const root = await realpath('.work')
  const dir = await realpath(credentials)
  check(root.startsWith((await realpath('.')) + path.sep) && dir.startsWith(root + path.sep))
  const tokens = {}
  for (const role of ['admin', 'viewer']) {
    const file = path.join(dir, role + '.token')
    const info = await lstat(file)
    check(info.isFile() && info.uid === process.getuid() && info.size <= 66 && (info.mode & 0o077) === 0)
    tokens[role] = (await readFile(file, 'utf8')).trim()
    check(/^[0-9a-f]{64}$/i.test(tokens[role]))
  }
  check(tokens.admin !== tokens.viewer)
  return { origin, tokens, screenshots }
}

async function run() {
  const { origin, tokens, screenshots } = await config()
  const exposed = (text) => Object.values(tokens).some((token) => text.includes(token))
  async function api(role, route, body) {
    return fetch(origin + route, {
      method: body ? 'POST' : 'GET',
      redirect: 'error',
      signal: AbortSignal.timeout(6000),
      headers: {
        'X-Workspace': workspace,
        Authorization: 'Bearer ' + tokens[role],
        Origin: origin,
        'Content-Type': 'application/json',
      },
      body: body ? JSON.stringify(body) : undefined,
    })
  }
  stage = 'verify Team readiness'
  const health = await fetch(origin + '/health', {
    redirect: 'error',
    signal: AbortSignal.timeout(5000),
  })
  const status = await health.json()
  check(health.ok && status.profile === 'team' && status.status === 'ready')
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
  let restoreIfNeeded = false
  async function session(role) {
    const context = await browser.newContext({
      acceptDownloads: false,
      serviceWorkers: 'block',
      viewport: { width: 1440, height: 940 },
    })
    await context.route('**/*', (route) => {
      const r = route.request()
      const url = new URL(r.url())
      let safe = url.origin === origin && !exposed(r.url()) && !exposed(r.postData() || '')
      if (safe && r.method() !== 'GET') {
        safe = false
        if (role === 'admin' && r.method() === 'POST') {
          const body = r.postDataJSON()
          if (url.pathname === grantPath && body.actor === 'viewer') {
            safe =
              (body.role === 'revoked' && body.reason === revokeReason) ||
              (body.role === 'viewer' && body.reason === restoreReason)
          }
          if (url.pathname === retentionPath) {
            safe = body.keep_days === 365 && body.keep_latest === 10 && !body.confirm && !body.cutoff
          }
        }
      }
      if (!safe) {
        violations.push('request')
        return route.abort()
      }
      return route.continue()
    })
    await context.routeWebSocket('**/*', (socket) => {
      violations.push('socket')
      return socket.close()
    })
    const page = await context.newPage()
    page.on('pageerror', () => violations.push('page'))
    page.setDefaultTimeout(10000)
    await page.goto(origin)
    return page
  }
  async function submit(page, target, method, pathname, code = 200) {
    const [response] = await Promise.all([
      page.waitForResponse(
        (r) => r.request().method() === method && new URL(r.url()).pathname === pathname,
      ),
      target.click(),
    ])
    check(response.status() === code, 'HTTP ' + response.status() + ', expected ' + code)
    return code === 200 ? response.json() : null
  }
  async function login(page, role, code = 200) {
    stage = 'unlock form for ' + role + ' expecting HTTP ' + code
    await button(page, 'Unlock').waitFor()
    check((await page.getByLabel('Workspace ID').inputValue()) === workspace)
    await page.getByLabel('Access token').fill(tokens[role])
    stage = 'submit login for ' + role + ' expecting HTTP ' + code
    const state = await submit(page, button(page, 'Unlock'), 'GET', '/api/v1/state', code)
    if (code === 403) {
      stage = 'check access denied screen'
      await button(page, 'Unlock').waitFor()
      await page.getByText(/Access required/).waitFor()
      check((await page.getByTestId('event-e08').count()) === 0)
      return
    }
    check(
      state.workspace === workspace &&
        state.profile === 'team' &&
        state.actor === role &&
        state.role === role,
    )
    check(state.count === 8 && state.cases.length === 1 && state.cases[0].event_ids.includes('e08'))
    await page.getByTestId('event-e08').waitFor()
    check(
      !exposed(
        await page.evaluate(() => JSON.stringify([localStorage, sessionStorage, document.cookie])),
      ),
    )
    await button(page, 'Data').click()
    await page.getByRole('article', { name: 'Data health' }).waitFor()
  }
  async function capture(page, label) {
    if (!screenshots) return
    const dir = path.resolve('.work/v2')
    await mkdir(dir, { recursive: true, mode: 0o700 })
    check((await realpath(dir)) === dir)
    check((await page.getByLabel('Access token').count()) === 0)
    check(!exposed(await page.content()))
    check(
      !exposed(
        await page
          .locator('input,textarea')
          .evaluateAll((fields) => fields.map((f) => f.value).join('\n')),
      ),
    )
    await page.screenshot({
      path: path.join(dir, 'administration-' + label + '.png'),
      animations: 'disabled',
    })
  }
  // If a browser assertion fails mid-test, restore only the precise revision
  // created by this run. Never overwrite another administrator's decision.
  async function recoverViewer() {
    const list = await api('admin', grantPath)
    check(list.ok)
    const viewer = (await list.json()).find((m) => m.actor === 'viewer')
    if (viewer?.role === 'viewer') return
    const log = await api('admin', auditPath + '?stream=grants')
    check(log.ok && viewer?.policy === 'viewer' && viewer.role === '')
    const entry = (await log.json()).entries.find((e) => e.id === viewer.revision)
    check(
      entry?.actor === 'viewer' &&
        entry.operator === 'admin' &&
        entry.action === 'revoke' &&
        entry.reason === revokeReason,
    )
    const result = await api('admin', grantPath, {
      actor: 'viewer',
      role: 'viewer',
      reason: restoreReason,
      revision: viewer.revision,
    })
    check(result.ok && (await result.json()).role === 'viewer')
  }
  try {
    stage = 'sign in through isolated admin and viewer sessions'
    const [admin, viewer] = await Promise.all([session('admin'), session('viewer')])
    await Promise.all([login(admin, 'admin'), login(viewer, 'viewer')])
    stage = 'verify admin-only visibility and HTTP permissions'
    check((await button(viewer, 'Team administration').count()) === 0)
    for (const [route, payload] of [
      [grantPath],
      [auditPath + '?stream=grants'],
      [retentionPath, { keep_days: 365, keep_latest: 10 }],
    ]) {
      check((await api('viewer', route, payload)).status === 403)
    }
    const members = await submit(admin, button(admin, 'Team administration'), 'GET', grantPath)
    const target = members.find((m) => m.actor === 'viewer')
    check(target?.role === 'viewer' && target.policy === 'viewer')
    const table = admin.getByRole('table', { name: 'Workspace access' })
    const row = table
      .getByRole('row')
      .filter({ has: admin.getByRole('rowheader', { name: 'viewer', exact: true }) })
    await row.getByText('Active', { exact: true }).waitFor()
    await table.getByText('Protected', { exact: true }).waitFor()
    await table.evaluate((el) => el.scrollIntoView({ block: 'center' }))
    await capture(admin, 'access')
    console.log('PASS Data · admin access controls · viewer denied administration')

    stage = 'revoke the synthetic viewer grant with a required reason'
    await button(row, 'Revoke').click()
    const reason = admin.getByRole('textbox', { name: 'Reason', exact: true })
    const revoke = button(admin, 'Confirm revocation')
    check(await revoke.isDisabled())
    await reason.fill(revokeReason)
    restoreIfNeeded = true
    const revoked = await submit(admin, revoke, 'POST', grantPath)
    check(revoked.actor === 'viewer' && revoked.role === '' && revoked.revision !== target.revision)
    await row.getByText('Revoked', { exact: true }).waitFor()
    stage = 'reject a new viewer request after revocation'
    const denied = await api('viewer', '/api/v1/state')
    check(denied.status === 403, 'direct state returned HTTP ' + denied.status)
    stage = 'reload revoked viewer'
    await viewer.reload()
    await login(viewer, 'viewer', 403)

    stage = 'restore the policy role and verify viewer access'
    await button(row, 'Restore').click()
    const restore = button(admin, 'Confirm access')
    check(await restore.isDisabled())
    await reason.fill(restoreReason)
    const restored = await submit(admin, restore, 'POST', grantPath)
    check(
      restored.actor === 'viewer' &&
        restored.role === 'viewer' &&
        restored.revision !== revoked.revision,
    )
    restoreIfNeeded = false
    await row.getByText('Active', { exact: true }).waitFor()
    await viewer.reload()
    await login(viewer, 'viewer')
    check((await button(viewer, 'Team administration').count()) === 0)
    console.log('PASS viewer access · revoke · HTTP 403 · restore · HTTP 200')

    stage = 'verify attributed revoke and restore entries in the grant audit'
    const audit = await submit(admin, section(admin, 'Audit log'), 'GET', auditPath)
    for (const [id, action, text] of [
      [revoked.revision, 'revoke', revokeReason],
      [restored.revision, 'grant', restoreReason],
    ]) {
      const entry = audit.entries.find((e) => e.id === id)
      check(
        entry?.action === action &&
          entry.actor === 'viewer' &&
          entry.operator === 'admin' &&
          entry.reason === text,
      )
      const record = admin.locator('.team-entry').filter({ hasText: text })
      await record.getByText('viewer · ' + action, { exact: true }).waitFor()
      await record.getByText('Operator admin').waitFor()
    }
    await admin
      .getByText(restoreReason)
      .first()
      .evaluate((el) => el.scrollIntoView({ block: 'center' }))
    await capture(admin, 'audit')
    console.log('PASS audit · viewer changes, administrator attribution and reasons')

    stage = 'preview empty retention without confirming any deletion'
    await section(admin, 'History retention').click()
    const days = admin.getByLabel('Keep days', { exact: true })
    const latest = admin.getByLabel('Keep latest', { exact: true })
    check((await days.inputValue()) === '365' && (await latest.inputValue()) === '10')
    const plan = await submit(admin, button(admin, 'Preview cleanup'), 'POST', retentionPath)
    check(
      plan.keep_days === 365 &&
        plan.keep_latest === 10 &&
        !plan.more &&
        plan.eligible === 0 &&
        plan.removed === 0 &&
        plan.applied === false,
    )
    const empty = admin.getByText('No revisions eligible')
    await empty.first().waitFor()
    check((await admin.getByRole('button', { name: /^Delete \d+ revisions/ }).count()) === 0)
    await empty.first().evaluate((el) => el.scrollIntoView({ block: 'center' }))
    await capture(admin, 'retention')
    check(violations.length === 0)
    console.log('PASS empty retention preview · no deletions · Chromium ' + browser.version())
  } finally {
    try {
      if (restoreIfNeeded) await recoverViewer()
    } finally {
      await browser.close()
    }
  }
}

run().catch((err) => {
  console.error(
    'Administration browser check failed during ' +
      stage +
      (err?.name === 'TimeoutError' ? ' (timeout).' : '.'),
  )
  process.exitCode = 1
})
