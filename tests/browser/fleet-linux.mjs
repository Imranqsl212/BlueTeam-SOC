// Black-box proof. No host collector, real grant on stdin, end-to-end TLS
// across a networkless Linux namespace. All test identities are disposable.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { agent, isolatedDevices, pinnedProducts, pinnedInstaller, until } from '../fleetlab/linux.mjs'
import os from 'node:os'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright-core'
import { sha256 } from '../fleetdirect/inputs.mjs'
process.umask(0o077)
const installer =
  process.argv[2] === '--linux-setup' ? pinnedInstaller(process.argv.slice(2)) : undefined
if (installer) assert.equal(installer.arch, 'arm64')
const supplied = installer ? undefined : pinnedProducts(process.argv.slice(2))
const lab = await mkdtemp(path.join(os.tmpdir(), 'blue-fleet-'))
const output = '.work/shots/fleet'
await mkdir(output, { recursive: true })
const backend = supplied ? path.join(lab, 'bluesoc') : path.resolve('bin/bluesoc')
if (supplied) await writeFile(backend, supplied.darwin, { mode: 0o700, flag: 'wx' })
const flags = [
  'start',
  '-home',
  path.join(lab, 'private'),
  '-fleet-listen',
  '127.0.0.1:0',
  '-fleet-rule',
  path.resolve('tests/fleetlab/benign.yml'),
]
const useAI = process.env.BLUE_FLEET_AI === '1'
if (useAI)
  flags.push(
    '-ollama',
    'http://127.0.0.1:18434',
    '-model',
    'qwen2.5-coder:1.5b',
    '-model-workspace',
    'fleet-main',
  )
const report = {
  started: new Date().toISOString(),
  mode: installer ? 'verified offline setup' : supplied ? 'package' : 'development',
  ...(installer
    ? {
        setup_sha256: sha256(installer.setup),
        agent_sha256: installer.transport,
        endpoint_sha256: installer.companion,
      }
    : {}),
  local_inference: useAI,
  server_sha256: sha256(await readFile(backend)),
  ...(supplied
    ? {
        agent_sha256: sha256(supplied['bluesoc-agent']),
        endpoint_sha256: sha256(supplied['bluesoc-endpoint']),
      }
    : {}),
}
const begin = performance.now()
const mark = (k, t) => {
  report[k] = Math.round(performance.now() - t)
  console.log(k, report[k], 'ms')
}
let server, browser, port, base
const { linux, clients, close } = isolatedDevices(installer || supplied)
async function api(route, body) {
  const res = await fetch(base + '/api/v1/' + route, {
    method: body ? 'POST' : 'GET',
    headers: { 'X-Workspace': 'fleet-main', 'Content-Type': 'application/json', Origin: base },
    body: body ? JSON.stringify(body) : undefined,
    redirect: 'error',
  })
  if (!res.ok) throw Error('API ' + route + ' ' + res.status + ' ' + (await res.text()).slice(0, 160))
  return res.json()
}
const device = async (alias) => (await api('fleet')).devices.find((d) => d.alias === alias)
const primary = () => device('edge-lab-01')
const button = (page, name) => page.getByRole('button', { name, exact: true })
let page
try {
  let text = ''
  server = spawn(backend, flags, { cwd: lab, env: { HOME: lab, PATH: '/nonexistent' } })
  server.stdout.on('data', (b) => (text += b))
  server.stderr.on('data', (b) => (text += b))
  await until(() => {
    if (server.exitCode !== null) throw Error('Boot failed ' + text.slice(-300))
    base = text.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
    port = Number(text.match(/https:\/\/127\.0\.0\.1:(\d+)/)?.[1])
    return port && base
  }, 'Blue SOC ready')
  mark('boot', begin)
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
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 960 }, acceptDownloads: true })
  await ctx.route('**/*', (route) =>
    route
      .request()
      .url()
      .startsWith(base + '/')
      ? route.continue()
      : route.abort(),
  )
  report.browser = browser.version()
  page = await ctx.newPage()
  page.setDefaultTimeout(12000)
  const errors = []
  page.on('pageerror', (e) => errors.push(e.message))
  const shot = async (name) => page.screenshot({ path: output + '/' + name + '.png', fullPage: true })
  await page.goto(base + '/#start')
  await button(page, 'Connect a server').click()
  await button(page, 'Add server').click()
  await page.getByLabel('Device alias').fill('edge-lab-01')
  await page.getByLabel('Collection profile').selectOption('standard')
  const group = page.getByLabel('Group', { exact: true })
  const tags = page.getByLabel('Tags, comma separated')
  const issue = button(page, 'Create single-use grant')
  await page.getByRole('checkbox').check()
  await group.fill('ф'.repeat(33))
  await page.getByText(/64 UTF-8 bytes/).waitFor()
  assert.ok(await issue.isDisabled())
  await group.fill('Linux lab')
  await tags.fill(Array.from({ length: 17 }, (_, i) => 'node-' + i).join(','))
  await page.getByText(/16 distinct tags/).waitFor()
  assert.ok(await issue.isDisabled())
  await tags.fill('isolated, telemetry')
  await page.getByText(/16 distinct tags/).waitFor({ state: 'hidden' })
  assert.ok(await issue.isEnabled())
  await shot('enroll')
  const [a, b] = await Promise.all([linux(port), linux(port)])
  mark('two_linux_builds_and_ui', begin)
  await button(page, 'Create single-use grant').click()
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    button(page, 'Download grant').click(),
  ])
  const grant = await readFile(await download.path())
  await download.delete()
  await button(page, 'Done').click()
  const start = performance.now()
  await a.enroll(grant)
  assert.equal((await primary()).id, JSON.parse(grant.toString()).expected_device_id)
  report.invitation_matches_device = true
  await a.exec([agent, 'enroll', '-state', '/tmp/replay', '-grant', '-'], grant, false)
  mark('enroll_verify_reject_reuse', start)
  await b.enroll(
    JSON.stringify(
      await api('fleet/grants', {
        alias: 'edge-lab-02',
        os: 'linux',
        arch: 'arm64',
        profile: 'minimal',
        group: 'Linux lab',
        tags: ['isolated'],
      }),
    ),
  )
  // A duplicate alias must preserve the form without creating or exposing a
  // new grant. Both the error code and the recovery advice come from the app.
  await button(page, 'Add server').click()
  const duplicate = page.locator('.fc-add')
  await duplicate.getByLabel('Device alias').fill('edge-lab-01')
  await duplicate.getByRole('checkbox').check()
  const [failure] = await Promise.all([
    page.waitForResponse((response) => response.url() === base + '/api/v1/fleet/grants'),
    button(page, 'Create single-use grant').click(),
  ])
  assert.equal(failure.status(), 400)
  const detail = await failure.json()
  assert.equal(detail.code, 'alias_conflict')
  assert.deepEqual(Object.keys(detail).sort(), ['code', 'error'])
  await duplicate.getByRole('alert').filter({ hasText: 'choose a different alias' }).waitFor()
  assert.equal(await duplicate.getByLabel('Device alias').inputValue(), 'edge-lab-01')
  assert.equal(await button(page, 'Download grant').count(), 0)
  await duplicate.getByRole('button', { name: 'Close', exact: true }).click()
  report.duplicate_alias = 'denied, form retained, no grant returned'
  a.run()
  b.run(true)
  await until(async () => {
    const all = (await api('fleet')).devices
    return (
      all.length === 2 &&
      all.every((d) => d.status === 'online' && d.readings.length >= 3 && d.verified_at)
    )
  }, 'two authenticated health streams')
  assert((await primary()).readings.at(-1).cpu_total_ticks > 0)
  await page.getByText('edge-lab-02', { exact: false }).first().waitFor()
  await page.locator('.fc-chart strong').first().getByText(/%/).waitFor()
  await button(page, 'Live monitor').click()
  await page.getByText('endpoint_health', { exact: true }).first().waitFor()
  const trigger = performance.now()
  await a.trigger()
  await page.getByText('process_start', { exact: true }).first().waitFor()
  await page.getByText('sleep', { exact: true }).first().waitFor()
  mark('trigger_to_browser', trigger)
  mark('first_process_from_boot', begin)
  const incident = await until(
    async () =>
      (await api('state')).cases.find((c) => c.alerts.some((a) => a.rule_id === 'lab-controlled-sleep')),
    'controlled incident',
  )
  const alert = incident.alerts.find((x) => x.rule_id === 'lab-controlled-sleep')
  const { event } = await api('events/detail?id=' + encodeURIComponent(alert.event_id))
  assert.equal(event.kind, 'process_start')
  assert.equal(event.attrs.name, 'sleep')
  assert.equal(event.host, 'edge-lab-01')
  assert.equal(incident.alerts.length, 1)
  await delay(450)
  await shot('live')
  await button(page, 'Cases').click()
  await page.getByText('edge-lab-01', { exact: false }).first().waitFor()
  await shot('case')
  console.log('Authenticated process, browser, alert and case verified')
  if (useAI) await exerciseAI(page, incident, shot)
  await page.keyboard.press('Control+k')
  await page.getByLabel('Find command').fill('overview')
  await page.getByLabel('Find command').press('Enter')
  const inventory = page.locator('.ov').getByLabel('Device', { exact: true })
  await inventory.waitFor()
  await inventory.selectOption((await device('edge-lab-02')).id)
  await page.locator('.ov').getByText('Open alerts · 0', { exact: true }).waitFor()
  await inventory.selectOption((await primary()).id)
  assert(
    await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1),
    'desktop overflow',
  )
  await shot('overview')
  await button(page, 'Customize').click()
  await button(page, 'Restore default').click()
  await page.getByRole('navigation').getByRole('button', { name: 'Fleet', exact: true }).click()
  await page.locator('.fc-chart strong').first().getByText(/%/).waitFor()
  const targets = page.locator('summary').filter({ hasText: 'Agent version targets' })
  await targets.click()
  // The target is advisory. Exercise both directions and equality without
  // changing either running executable or assuming the previous release.
  const installed = (await primary()).version
  assert.match(installed, /^\d+\.\d+\.\d+$/)
  const [major, minor, patch] = installed.split('.').map(Number)
  const targetsChecked = [
    ['0.0.0', 'newer'],
    [installed, 'current'],
    [[major, minor, patch + 1].join('.'), 'upgrade'],
  ]
  for (const [version, state] of targetsChecked) {
    await page.getByLabel('Version target').fill(version)
    await button(page, 'Set target').click()
    await page
      .locator('[data-version="' + state + '"]')
      .nth(1)
      .waitFor()
    const fleet = await api('fleet')
    assert.deepEqual(fleet.targets, [{ os: 'linux', arch: 'arm64', version }])
    assert(fleet.devices.every((d) => d.version === installed && d.version_state === state))
  }
  report.target_checks = targetsChecked
  await shot('version-target')
  await button(page, 'Remove target').click()
  await page.locator('[data-version]').first().waitFor({ state: 'hidden' })
  assert.deepEqual((await api('fleet')).targets, [])
  await targets.click()
  await shot('fleet')
  await page.getByLabel('Fleet language / Язык Fleet').selectOption('ru')
  await button(page, 'Сменить тему').click()
  await page.setViewportSize({ width: 390, height: 844 })
  await page.locator('main').getByRole('heading', { name: 'Серверы', exact: true }).waitFor()
  assert(
    await page.evaluate(
      () =>
        document.documentElement.scrollWidth <= innerWidth + 1 &&
        document.querySelector('main').scrollWidth <= innerWidth + 1,
    ),
    'mobile overflow',
  )
  await shot('fleet-mobile')
  await page.setViewportSize({ width: 1440, height: 960 })
  await page.getByLabel('Fleet language / Язык Fleet').selectOption('en')
  await button(page, 'Toggle theme').click()
  const offline = performance.now()
  await a.pause()
  await delay(1200)
  const frozen = (await primary()).events
  await delay(1800)
  assert.equal((await primary()).events, frozen)
  const status = JSON.parse(await a.exec(a.command('queue')))
  assert(
    status.approximate &&
      status.pending_records > 0 &&
      status.oldest_pending_at &&
      status.spool_cap_bytes === 8 << 20,
  )
  report.queued_during_outage = status.pending_records
  await a.stop()
  const spool = await a.exec(['cat', '/tmp/device/collector/spool.jsonl'])
  const queued = spool.split('\n').map((s) => JSON.parse(s))
  assert(queued.length > 0)
  const last = queued.at(-1).sequence
  a.resume()
  await a.exec(a.command('flush'))
  const drained = JSON.parse(await a.exec(a.command('queue')))
  assert.equal(drained.pending_records, 0)
  assert.equal(drained.acknowledged_through, last)
  const flushed = (await primary()).events
  assert(flushed > frozen)
  assert.equal(Number(await a.exec(['cat', '/tmp/device/collector/ack'])), last)
  mark('outage_to_buffer_recovery', offline)
  // Simulate a lost acknowledgement on the stopped, isolated device.
  await a.exec(['sh', '-c', 'printf "0\n" > /tmp/device/collector/ack'])
  const replay = await a.exec(a.command('flush'))
  assert.match(replay, /0 new, [1-9][0-9]* duplicates/)
  assert.equal((await primary()).events, flushed)
  report.replayed_records = queued.length
  await a.exec(a.command('rotate'))
  a.run()
  await until(async () => (await primary()).events > flushed, 'delivery after restart')
  await a.stop()
  assert.equal(
    (await api('state')).cases
      .flatMap((c) => c.alerts)
      .filter((x) => x.rule_id === 'lab-controlled-sleep').length,
    1,
  )
  const before = (await primary()).events
  const card = page.locator('[data-device="edge-lab-01"]')
  await card.locator('summary').click()
  await button(card, 'Revoke device').click()
  await button(card, 'Confirm revocation').click()
  await card.locator('.fc-status.revoked').waitFor()
  await a.exec(a.command('verify'), undefined, false)
  assert.equal((await primary()).events, before)
  assert((await primary()).revoked)
  assert.equal((await device('edge-lab-02')).status, 'online')
  await shot('revoked')
  await b.stop()
  assert.deepEqual(errors, [])
  report.primary_events = before
  report.buffered = flushed - frozen
  mark('total', begin)
  await writeFile(output + '/timings.json', JSON.stringify(report, null, 2))
  console.log(
    'PASS · 2 Linux containers, real Rust collector, TLS, live browser, recovery, rotation, revocation',
    report,
  )
} catch (err) {
  for (const c of clients) console.error(c.logs().slice(-600))
  if (page)
    console.error(
      'Visible state',
      (
        await page
          .locator('body')
          .innerText()
          .catch(() => '')
      ).slice(-500),
    )
  throw err
} finally {
  await browser?.close()
  await close()
  if (server && server.exitCode === null) {
    server.kill('SIGTERM')
    await once(server, 'close')
  }
  await rm(lab, { recursive: true, force: true })
}

async function exerciseAI(page, incident, shot) {
  await button(page, 'AI').click()
  await button(page, 'Providers').click()
  await button(page, 'Test connection').click()
  await page.getByText(/Last successful discovery/).waitFor()
  const directory = await api('providers')
  assert(directory.profiles[0].catalog.models.some((m) => m.id === 'qwen2.5-coder:1.5b'))
  await page.getByRole('checkbox', { name: 'qwen2.5-coder:1.5b', exact: true }).check()
  await button(page, 'Test streaming').click()
  await page.locator('[data-trial="verified"]').waitFor({ timeout: 45000 })
  report.stream_chunks = Number(await page.locator('[data-stream]').getAttribute('data-stream'))
  assert(report.stream_chunks > 0)
  await shot('models')
  await button(page, 'Investigation').click()
  await page.getByLabel('Analysis method').selectOption({ label: 'local · qwen2.5-coder:1.5b' })
  const models = page.locator('.ai-review summary')
  await models.click()
  for (const role of ['Alert triage', 'Independent verifier'])
    await page.getByLabel(role).selectOption({ label: 'local · qwen2.5-coder:1.5b' })
  assert(await button(page, 'Investigate').isDisabled())
  await page.getByLabel('Additional request limit').selectOption('2')
  await button(page, 'Save model defaults').click()
  await page.getByText('Defaults saved').waitFor()
  assert.equal((await api('providers')).defaults.review_budget, 2)
  await shot('role-models')
  await models.click()
  await page.getByLabel('Case question').fill('What happened?')
  const start = performance.now()
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith('/analyst/run'), { timeout: 45000 }),
    button(page, 'Investigate').click(),
  ])
  if (!response.ok()) throw Error('Investigation rejected ' + (await response.text()).slice(0, 150))
  const { report: r, reviews, review_gaps } = await response.json()
  assert.equal(review_gaps, undefined)
  assert.deepEqual(
    reviews.map((v) => v.role),
    ['triage', 'verification'],
  )
  for (const v of reviews) {
    assert(v.verified && v.usage.output_tokens > 0 && v.event_ids.includes(incident.alerts[0].event_id))
    assert(v.event_ids.every((id) => incident.event_ids.includes(id)))
    await page.locator('[data-review="' + v.role + '"]').waitFor()
  }
  report.reviews = reviews.map((v) => ({
    role: v.role,
    ms: v.usage.elapsed_ms,
    input: v.usage.input_tokens,
    output: v.usage.output_tokens,
  }))
  assert.equal(r.model, 'qwen2.5-coder:1.5b')
  assert.equal(r.model_assessment, 'neither')
  assert(r.usage.usage_known && r.usage.output_tokens > 0)
  assert(
    r.verified &&
      r.findings.every((f) => f.verified && f.event_ids.every((id) => incident.event_ids.includes(id))),
  )
  assert.equal(new Set(r.steps.map((s) => s.role)).size, 10)
  await page.getByText('Citations verified').waitFor()
  mark('local_ai_and_citation_check', start)
  report.tokens = { input: r.usage.input_tokens, output: r.usage.output_tokens }
  await button(page, 'Agent activity').click()
  await shot('agents')
  await button(page, 'Reports').click()
  const answer = page.locator('article.ai-answer').filter({ hasText: 'Executive summary' })
  await answer.getByRole('heading', { name: 'Evidence gaps' }).waitFor()
  assert((await answer.innerText()).includes(r.executive_report))
  assert.equal(await answer.locator('pre').textContent(), r.technical_report)
  const viewport = page.viewportSize()
  try {
    // Capture the actual report, including its limitations, without clipping the scroll pane.
    const height = await answer.evaluate((node) => node.scrollHeight)
    assert(height > 0 && height < 3200)
    await page.setViewportSize({ width: viewport.width, height: height + 800 })
    await answer.screenshot({ path: output + '/report.png' })
  } finally {
    await page.setViewportSize(viewport)
  }
  const [file] = await Promise.all([
    page.waitForEvent('download'),
    button(page, 'Download report').click(),
  ])
  const contents = await readFile(await file.path(), 'utf8')
  await file.delete()
  assert(contents.includes(incident.alerts[0].event_id) && contents.includes(r.executive_report))
  assert(reviews.every((v) => contents.includes(v.conclusion)))
  await button(page, 'Evidence').click()
  await page.locator('.ai-cite').first().click()
  await button(page, 'AI').click()
  await page.getByText('Citations verified').waitFor()
  assert.deepEqual((await api('analyst?case=' + incident.id)).history[0].reviews, reviews)
  await button(page, 'Clear defaults').waitFor()
  assert.equal(await page.getByLabel('Analysis method').inputValue(), 'local · qwen2.5-coder:1.5b')
  assert.equal(await page.getByLabel('Additional request limit').inputValue(), '2')
  await button(page, 'Clear defaults').click()
  await page.getByText('Defaults cleared').waitFor()
  assert.equal((await api('providers')).defaults, undefined)
  assert.equal(await page.getByLabel('Analysis method').inputValue(), '')
  await page.getByLabel('Case question').fill('What should I check next?')
  await button(page, 'Investigate').click()
  await until(
    async () => (await api('analyst?case=' + incident.id)).history.length === 2,
    'saved case memory',
  )
  console.log('PASS · local catalog, inference, report, citations, role activity and persistent history')
}
