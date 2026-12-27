// Keep Chromium's normal HTTP cache enabled. The exercise uses the stock
// demo evidence, a fresh browser context and an isolated Team installation.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { until } from '../../ops/protection/processes.mjs'
import { api } from '../protection/client.mjs'
import { withBrowser } from '../protection/browser.mjs'

const workspace = 'demo-third-export'

async function snapshot(t) {
  const root = mkdtempSync('/tmp/blue-access-')
  const child = spawn(process.execPath, ['ops/team/demo.mjs'], {
    env: { PATH: process.env.PATH, HOME: root, LC_ALL: 'C', BLUE_TEAM_ROOT: root, TEAM_PORT: '0' },
    stdio: ['ignore', 'pipe', 'ignore'],
  })
  const closed = once(child, 'close')
  t.after(async () => {
    if (child.exitCode === null && !child.signalCode) child.kill('SIGTERM')
    await closed
    for (const name of ['app.sock', 'pgdata/postmaster.pid', 'socket/.s.PGSQL.15437']) {
      assert.ok(!existsSync(join(root, name)), 'temporary Team set is still active')
    }
    rmSync(root, { recursive: true, force: true })
  })
  let banner = ''
  child.stdout.on('data', (chunk) => {
    banner = (banner + chunk).slice(-4096)
  })
  const origin = await until(
    async () => {
      assert.equal(child.exitCode, null, 'temporary Team launcher stopped')
      return banner.match(/Blue SOC Team · (http:\/\/127\.0\.0\.1:\d+)/)?.[1]
    },
    'private Team startup',
    30000,
  )
  const tokens = new Map()
  for (const actor of ['viewer', 'admin', 'analyst']) {
    const value = readFileSync(join(root, 'credentials', actor + '.token'), 'utf8').trim()
    assert.ok(/^[0-9a-f]{64}$/.test(value), 'temporary account unavailable')
    tokens.set(actor, value)
  }
  return { origin, team: { tokens } }
}

test(
  'Withdrawing a viewer clears the open graph and original record, then regrant loads fresh evidence',
  { timeout: 90000 },
  async (t) => {
    const site = await snapshot(t)
    const admin = api(site, 'admin', workspace)
    const viewer = api(site, 'viewer', workspace)
    const analyst = api(site, 'analyst', workspace)
    const change = async (role) => {
      const { revision } = (await admin('/team/grants')).find((user) => user.actor === 'viewer')
      const updated = await admin('/team/grants', {
        actor: 'viewer',
        role,
        revision,
        reason: 'Synthetic shift boundary',
      })
      assert.notEqual(updated.revision, revision)
    }

    await withBrowser(async (browser) => {
      const context = await browser.newContext({
        serviceWorkers: 'block',
        viewport: { width: 1440, height: 920 },
      })
      const page = await context.newPage()
      page.setDefaultTimeout(15000)
      const issues = []
      const observations = []
      page.on('pageerror', () => issues.push('browser error'))
      page.on('response', (response) => {
        const url = new URL(response.url())
        if (url.origin !== site.origin) issues.push('unexpected origin')
        if (!url.pathname.startsWith('/api/')) return
        if (response.headers()['cache-control'] !== 'no-store') issues.push('cacheable response')
        observations.push({ at: performance.now(), status: response.status(), path: url.pathname })
      })
      const button = (name) => page.getByRole('button', { name, exact: true })
      const token = page.getByLabel('Access token', { exact: true })
      const unlock = async () => {
        try {
          await token.fill(site.team.tokens.get('viewer'))
        } catch {
          throw Error('unavailable synthetic unlock form')
        }
        const [response] = await Promise.all([
          page.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1/state'),
          button('Unlock').click(),
        ])
        assert.equal(response.status(), 200)
        return response.json()
      }
      await page.goto(site.origin)
      await token.waitFor()
      const before = await unlock()
      const incident = before.cases[0]
      await button('Process tree').click()
      const node = page.getByTestId('graph-e08')
      await node.click()
      await button('Raw').click()
      const raw = page.getByTestId('raw-evidence')
      await raw.waitFor()
      assert.equal(JSON.parse(await raw.innerText()).id, 'e08')
      assert.ok(await node.isVisible())
      const marker = 'reports.example.invalid'
      assert.ok((await raw.innerText()).includes(marker))
      await change('revoked')
      const boundary = performance.now()
      await token.waitFor()
      const cleared = performance.now()
      const blocked = observations.find((o) => o.path === '/api/v1/session' && o.status === 403)
      const last = observations.findLast((o) => o.status === 200)
      assert.ok(blocked && last && last.at <= boundary)
      t.diagnostic(
        'Viewer relative to withdrawal acknowledgement (ms), last success ' +
          Math.round(last.at - boundary) +
          ', denied session ' +
          Math.round(blocked.at - boundary) +
          ', unlock shown ' +
          Math.round(cleared - boundary),
      )
      const locked = async () => {
        await token.waitFor()
        assert.ok((await token.inputValue()) === '')
        assert.equal(await page.locator('.rp-graph,[data-testid=raw-evidence],.inv-shell').count(), 0)
        assert.ok(!(await page.locator('body').innerText()).includes(marker))
        const clean = await page.evaluate(
          async ({ marker, id }) => {
            const storage = JSON.stringify([localStorage, sessionStorage])
            return (
              !storage.includes(marker) && !storage.includes(id) && (await caches.keys()).length === 0
            )
          },
          { marker, id: incident.id },
        )
        assert.ok(clean, 'retained browser evidence')
      }
      await locked()
      await viewer('/cases/' + incident.id + '/replay', undefined, 403)
      await page.reload()
      await locked()
      const note = 'After shift change'
      await analyst('/cases/' + incident.id, { version: incident.version, note }, 200, 'PATCH')
      await change('viewer')
      const fresh = await unlock()
      const current = fresh.cases.find((item) => item.id === incident.id)
      assert.equal(current.version, incident.version + 1)
      assert.ok(current.notes.includes(note))
      await button('Process tree').click()
      await node.waitFor()
      assert.deepEqual(issues, [])
      await context.close()
    })
  },
)
