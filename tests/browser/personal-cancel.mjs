// Real Lite and Chromium, synthetic case and a deliberately unfinished
// loopback protocol simulator. No installed model or credentials are used.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { chromium } from 'playwright-core'

const binary = path.resolve('bin/bluesoc')
const executablePath =
  process.env.BROWSER_PATH ||
  [
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find(existsSync)
assert(existsSync(binary) && executablePath, 'Requires bin/bluesoc and a local Chromium browser.')
const workspace = 'demo-third-export'
const model = 'simulator:tide'
const alternate = 'simulator:reef'
const label = 'slow · ' + model
const fragment = 'UNVERIFIED_SIMULATOR_FRAGMENT'
const errors = []
const calls = []
const peer = createServer(async (req, res) => {
  try {
    assert.equal(req.method, 'POST')
    assert.equal(req.url, '/slow/api/generate', 'Unexpected catalog, retry or fallback request')
    assert.equal(req.headers.authorization, undefined)
    let raw = ''
    for await (const chunk of req) {
      raw += chunk
      assert(raw.length <= 8192)
    }
    assert.doesNotMatch(
      raw,
      /PRIVATE_QUESTION|LAB-01|LedgerExport|summary\.csv|e06|reports\.example\.invalid/,
    )
    const body = JSON.parse(raw)
    assert.equal(body.model, model)
    assert.equal(body.stream, calls.length === 1)
    assert.equal(body.options.num_predict, body.stream ? 48 : 96)
    const call = { stream: body.stream, disconnected: false }
    calls.push(call)
    // Only a cancelled upstream request should close these unfinished replies.
    res.once('close', () => {
      call.disconnected = !res.writableEnded
    })
    if (body.stream) {
      assert.match(body.prompt, /synthetic case/)
      res.writeHead(200, { 'Content-Type': 'application/x-ndjson' })
      res.write(JSON.stringify({ model, response: fragment, done: false }) + '\n')
    } else {
      assert.equal(body.format.type, 'object')
      assert.match(body.prompt, /file_create.*dns_query/s)
    }
  } catch (error) {
    errors.push(error.message)
    res.destroy()
  }
})

async function until(check, message) {
  const end = Date.now() + 8000
  while (Date.now() < end) {
    assert.deepEqual(errors, [])
    const value = await check()
    if (value) return value
    await sleep(25)
  }
  throw Error(message)
}

const home = await mkdtemp(path.join(tmpdir(), 'soc-cancel-'))
let app, browser
try {
  peer.listen(0, '127.0.0.1')
  await once(peer, 'listening')
  const base = 'http://127.0.0.1:' + peer.address().port
  const providers = ['slow', 'spare'].map((id) => ({
    id,
    kind: 'ollama',
    base_url: base + '/' + id,
    models: id === 'slow' ? [model, alternate] : [model],
  }))
  await writeFile(
    path.join(home, 'profiles.json'),
    JSON.stringify({
      profiles: [{ workspace, local_only: true, output_tokens: 144, providers }],
    }),
    { mode: 0o600 },
  )
  app = spawn(binary, ['serve', '-db', 'session.db', '-port', '0', '-ai-config', 'profiles.json'], {
    cwd: home,
    env: { HOME: home, PATH: '/nonexistent' },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  let output = ''
  app.on('error', () => errors.push('Lite failed to start'))
  for (const log of [app.stdout, app.stderr])
    log.on('data', (b) => {
      output = (output + b).slice(-2048)
    })
  const origin = await until(() => {
    assert.equal(app.exitCode, null, 'Lite exited during startup')
    return output.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
  }, 'Lite did not report a loopback URL')
  const get = async (route) => {
    const reply = await fetch(origin + '/api/v1/' + route, {
      headers: { 'X-Workspace': workspace },
      signal: AbortSignal.timeout(4000),
      redirect: 'error',
    })
    assert.equal(reply.status, 200)
    return reply.json()
  }
  const state = await get('state')
  assert.equal(state.cases.length, 1)
  const memory = async () => (await get('analyst?case=' + encodeURIComponent(state.cases[0].id))).history
  const ledger = async () => (await get('providers')).tokens
  const settled = async (debited, attempts) => {
    await until(async () => (await ledger()).output_reserved === 0, 'Session allowance did not settle')
    assert.deepEqual(await ledger(), {
      output_limit: 144,
      output_debited: debited,
      output_reserved: 0,
      input_tokens: 0,
      output_tokens: 0,
      unmeasured: attempts,
    })
  }
  browser = await chromium.launch({
    executablePath,
    headless: true,
    args: ['--disable-background-networking'],
  })
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 }, serviceWorkers: 'block' })
  page.setDefaultTimeout(8000)
  page.on('pageerror', (error) => errors.push(error.message))
  await page.route('**/*', (route) => {
    if (new URL(route.request().url()).origin === origin) return route.continue()
    errors.push('Browser left the test origin')
    return route.abort()
  })
  const button = (name) => page.getByRole('button', { name, exact: true })
  const field = (name) =>
    page.getByRole(name === 'Case question' ? 'textbox' : 'combobox', { name, exact: true })
  const text = (name) => page.getByText(name, { exact: true }).waitFor()
  const open = async () => {
    await page.goto(origin)
    await page.getByTestId('event-e08').waitFor()
    await button('AI').click()
    await button('Save model defaults').waitFor()
    await text('No investigations recorded yet.')
  }
  await open()
  assert.equal(await field('Analysis method').inputValue(), '')
  await field('Analysis method').selectOption({ label })
  await field('Local fallback').selectOption('spare')
  const roles = page.locator('.ai-review summary')
  await roles.click()
  await field('Alert triage').selectOption({ label: 'slow · ' + alternate })
  await field('Independent verifier').selectOption({ label: 'spare · ' + model })
  assert(await button('Investigate').isDisabled())
  assert(await button('Save model defaults').isDisabled())
  await field('Additional request limit').selectOption('2')
  await button('Save model defaults').click()
  await text('Defaults saved')
  await button('Clear defaults').waitFor()
  const plan = {
    routes: [
      { id: 'slow', model },
      { id: 'spare', model },
    ],
    reviewers: {
      triage: { id: 'slow', model: alternate },
      verification: { id: 'spare', model },
    },
    review_budget: 2,
  }
  assert.deepEqual((await get('providers')).defaults, plan)
  await open()
  assert.equal(await field('Analysis method').inputValue(), label)
  assert.equal(await field('Local fallback').inputValue(), 'spare')
  await roles.click()
  assert.equal(await field('Alert triage').inputValue(), 'slow · ' + alternate)
  assert.equal(await field('Independent verifier').inputValue(), 'spare · ' + model)
  assert.equal(await field('Additional request limit').inputValue(), '2')
  assert.equal(calls.length, 0, 'Saving or restoring a selection dispatched inference')
  await field('Case question').fill('Does e06 prove a transfer? PRIVATE_QUESTION')
  await button('Investigate').click()
  await until(() => calls.length === 1, 'No request reached the simulator')
  assert.equal((await ledger()).output_reserved, 96)
  assert(await field('Analysis method').isDisabled())
  assert(await button('Clear defaults').isDisabled())
  await button('Cancel investigation').click()
  await text('Investigation interrupted. Check case memory and usage.')
  await until(() => calls[0].disconnected, 'Cancel did not reach the provider')
  await settled(96, 1)
  assert.deepEqual(await memory(), [])
  assert.deepEqual((await get('providers')).defaults, plan)
  await button('Clear defaults').click()
  await text('Defaults cleared')
  await button('Clear defaults').waitFor({ state: 'hidden' })
  assert.equal((await get('providers')).defaults, undefined)
  assert.equal(await field('Analysis method').inputValue(), '')
  assert.equal(await field('Local fallback').count(), 0)
  assert.equal(await field('Additional request limit').inputValue(), '1')
  assert.equal(await field('Alert triage').inputValue(), '')
  assert.equal(await field('Independent verifier').inputValue(), '')
  await open()
  assert.equal(await field('Analysis method').inputValue(), '')
  assert.equal(await button('Clear defaults').count(), 0)

  await button('Providers').click()
  const slow = page
    .locator('article.fc-panel')
    .filter({ has: page.getByRole('heading', { name: /slow · ollama/ }) })
  await slow.getByRole('checkbox', { name: model, exact: true }).check()
  await button('Test streaming').click()
  await page.locator('[data-stream="1"]').waitFor()
  assert.equal((await ledger()).output_reserved, 48)
  assert(!(await page.locator('body').innerText()).includes(fragment))
  await button('Cancel stream').click()
  await text('Request cancelled. Check the session allowance for charges.')
  await until(() => calls[1]?.disconnected, 'Stream cancellation did not reach the provider')
  await settled(144, 2)
  assert.equal(await page.locator('[data-trial]').count(), 0)
  assert.deepEqual(await memory(), [])

  // Deterministic evidence review must remain available at zero allowance.
  await button('Investigation').click()
  await field('Case question').fill('Who launched e03?')
  await button('Investigate').click()
  await text('Citations verified')
  await page
    .locator('.ai-answer')
    .getByText(/deterministic-local/)
    .waitFor()
  await page.locator('.ai-past').waitFor()
  const history = await memory()
  assert.equal(history.length, 1)
  assert.equal(history[0].report.provider, 'deterministic-local')
  assert.equal(history[0].report.verified, true)
  assert.deepEqual(history[0].report.findings[0].event_ids, ['e03'])
  assert.doesNotMatch(JSON.stringify(history), /PRIVATE_QUESTION|UNVERIFIED_SIMULATOR_FRAGMENT/)
  await settled(144, 2)
  assert.equal(calls.length, 2, 'Unexpected fallback, reviewer or model request')
  assert.deepEqual(errors, [])
  console.log(
    'PASS Lite Chromium ' +
      browser.version() +
      ', loopback simulator only, saved and cleared route, fallback and two role choices, both cancellations reached provider, 144/144 output debited, one deterministic turn.',
  )
} finally {
  await browser?.close()
  if (app?.pid && app.exitCode === null && app.signalCode === null) {
    const done = once(app, 'exit')
    app.kill('SIGTERM')
    const timeout = setTimeout(() => app.kill('SIGKILL'), 6000)
    try {
      await done
    } finally {
      clearTimeout(timeout)
    }
  }
  peer.close()
  peer.closeAllConnections()
  await rm(home, { recursive: true, force: true })
}
