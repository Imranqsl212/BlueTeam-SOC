// Exercise a single copied binary in a clean home. No checkout in the runtime
// working directory, listening on loopback with completely synthetic data.
import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { chmod, copyFile, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { createHash } from 'node:crypto'
import os from 'node:os'
import path from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { chromium } from 'playwright-core'
process.umask(0o077)
const output = path.resolve('.work/shots/start')
await mkdir(output, { recursive: true })
const temp = await mkdtemp(path.join(os.tmpdir(), 'soc-home-'))
const exe = path.join(temp, 'bluesoc')
const opts = {
  cwd: temp,
  env: { HOME: temp, PATH: '/nonexistent', XDG_CONFIG_HOME: path.join(temp, 'config') },
}
const started = performance.now()
let server, browser
const metrics = {
  started: new Date().toISOString(),
  profile: 'Lite isolated local home',
  arch: process.arch,
  system: process.platform,
}
async function stop() {
  if (server && server.exitCode === null) {
    const done = once(server, 'close')
    server.kill('SIGTERM')
    const [code] = await done
    assert.equal(code, 0, server.diagnostic())
  }
  server = undefined
}
async function boot(args) {
  server = spawn(exe, args, { ...opts, stdio: ['ignore', 'pipe', 'pipe'] })
  let log = ''
  server.diagnostic = () => log.slice(-250)
  server.stdout.on('data', (b) => (log += String(b)))
  server.stderr.on('data', (b) => (log += String(b)))
  for (let i = 0; i < 160; i++) {
    const url = log.match(/http:\/\/127\.0\.0\.1:\d+\/#start/)?.[0]
    if (url) return url
    if (server.exitCode !== null) break
    await sleep(50)
  }
  throw Error('Lite did not start: ' + log.slice(-300))
}
const button = (page, name) => page.getByRole('button', { name, exact: true })
try {
  await copyFile(process.argv[2] || 'bin/bluesoc', exe)
  await chmod(exe, 0o700)
  metrics.sha256 = createHash('sha256')
    .update(await readFile(exe))
    .digest('hex')
  const origin = await boot([
    'start',
    '-home',
    './private',
    '-fleet-listen',
    '127.0.0.1:0',
    '-fleet-workspace',
    'fleet-first',
  ])
  const executablePath =
    process.env.BROWSER_PATH ||
    [
      '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
      '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      '/usr/bin/chromium',
      chromium.executablePath(),
    ].find(existsSync)
  assert(executablePath)
  browser = await chromium.launch({
    executablePath,
    headless: true,
    args: ['--disable-background-networking'],
  })
  metrics.browser = browser.version()
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 } })
  page.setDefaultTimeout(8000)
  const errors = []
  page.on('pageerror', (e) => errors.push(String(e)))
  await page.route('**/*', (r) =>
    r.request().url().startsWith('http://127.0.0.1:') ? r.continue() : r.abort(),
  )
  const shot = (name) => page.screenshot({ path: path.join(output, name + '.png'), fullPage: true })
  await page.goto(origin)
  await page.getByText('Try the sample', { exact: true }).click()
  await page.locator('.inv-content').waitFor()
  const get = async (workspace, route = 'state') => {
    const r = await fetch(new URL('/api/v1/' + route, origin), { headers: { 'X-Workspace': workspace } })
    assert.equal(r.status, 200)
    return r.json()
  }
  const demo = await get('demo-third-export')
  assert.equal(demo.count, 8)
  assert.equal(demo.cases.flatMap((c) => c.alerts).length, 3)
  assert.equal((await get('demo-third-export', 'providers')).profiles.length, 0)
  metrics.sample_case_ms = Math.round(performance.now() - started)
  assert(metrics.sample_case_ms < 60000)
  await page.goto(origin)
  await page.reload()
  await page.getByText('Create my workspace', { exact: true }).waitFor()
  await shot('first-run')
  for (const locale of ['en', 'ru']) {
    if (locale === 'ru') await button(page, 'Русский').click()
    for (const width of [390, 768, 1024, 1440, 1920]) {
      await page.setViewportSize({ width, height: 900 })
      assert(
        await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1),
        locale + ' ' + width,
      )
      if (width === 390) {
        await page.mouse.move(1, 1)
        await page.evaluate(() => document.fonts.ready)
        const restore = button(page, locale === 'en' ? 'Restore a backup' : 'Восстановить копию')
        assert(await restore.isVisible())
        await shot('first-run-' + locale + '-mobile')
      }
    }
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.evaluate(() => (document.body.style.zoom = '200%'))
    assert(
      await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1),
      'zoom ' + locale,
    )
    await page.evaluate(() => (document.body.style.zoom = ''))
  }
  await button(page, 'English').click()
  await page.getByText('Create my workspace', { exact: true }).click()
  await page.getByPlaceholder('north').fill('research')
  await button(page, 'Create workspace').click()
  await page.getByRole('heading', { name: 'Local data', exact: true }).waitFor()
  const local = await get('local-research')
  assert.equal(local.count, 0)
  assert.equal(local.cases.length, 0)
  assert.equal((await get('demo-third-export')).count, 8)
  await button(page, 'Settings · AI Connections').click()
  const editor = page.getByTestId('provider-setup')
  await editor.locator('summary').click()
  assert.equal(await editor.locator('[name="privacy"]').inputValue(), 'off')
  await editor.locator('[name="privacy"]').selectOption('local')
  await editor.locator('[name="kind"]').selectOption('ollama')
  await editor.locator('[name="base_url"]').fill('http://127.0.0.1:18434')
  await editor.locator('[name="catalog"]').selectOption('fixed')
  await editor.locator('[name="models"]').fill('qwen2.5-coder:1.5b')
  await shot('connections')
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    button(editor, 'Download JSON').click(),
  ])
  const config = await readFile(await download.path(), 'utf8')
  await download.delete()
  const profile = JSON.parse(config).profiles[0]
  assert(profile.local_only && profile.workspace === 'local-research' && !config.includes('api_key'))
  await writeFile(path.join(temp, 'settings.json'), config, { mode: 0o600 })
  await button(page, 'Data').click()
  await button(page, 'Import').click()
  assert(await page.getByLabel('Append to this workspace').isChecked())
  await page.goto(origin)
  await page.reload()
  await button(page, 'Connect a server').click()
  await button(page, 'Add server').click()
  await page.getByRole('region', { name: 'Add server' }).waitFor()
  assert.equal(await page.getByLabel('Workspace', { exact: true }).inputValue(), 'fleet-first')
  await page.close()
  await stop()
  const configured = await boot(['start', '-home', './private', '-ai-config', 'settings.json'])
  const services = async (id) =>
    (await fetch(new URL('/api/v1/providers', configured), { headers: { 'X-Workspace': id } })).json()
  const userSettings = await services('local-research')
  assert.deepEqual(userSettings.profiles[0].models, ['qwen2.5-coder:1.5b'])
  assert.equal(userSettings.tokens.output_debited, 0)
  assert.equal((await services('demo-third-export')).profiles.length, 0)
  await stop()
  const cli = (...args) =>
    execFileSync(exe, args, { ...opts, stdio: ['ignore', 'pipe', 'pipe'], timeout: 12000 })
  cli('backup', '-db', 'private/evidence.db', '-file', 'snapshot.db')
  assert.throws(
    () => cli('start', '-home', 'private', '-restore', 'snapshot.db'),
    (e) => e.status === 2,
  )
  const restored = await boot(['start', '-home', './restored', '-restore', 'snapshot.db'])
  const fresh = await browser.newPage()
  fresh.setDefaultTimeout(8000)
  await fresh.goto(restored)
  await fresh.getByLabel('Open a workspace').selectOption('local-research')
  await fresh.getByRole('heading', { name: 'Local data', exact: true }).waitFor()
  // Keep an otherwise idle preconnected socket open across shutdown.
  const { createConnection } = await import('node:net')
  const preconnect = createConnection({ host: '127.0.0.1', port: Number(new URL(restored).port) })
  await once(preconnect, 'connect')
  await stop()
  preconnect.destroy()
  const plain = await boot([])
  assert(plain.endsWith('/#start'))
  await stop()
  assert.deepEqual(errors, [])
  metrics.total_ms = Math.round(performance.now() - started)
  await writeFile(path.join(output, 'verified.json'), JSON.stringify(metrics, null, 2))
  console.log('PASS first run, sample, new workspace, connect, restore, default start', metrics)
} finally {
  await browser?.close()
  await stop()
  await rm(temp, { recursive: true, force: true })
}
