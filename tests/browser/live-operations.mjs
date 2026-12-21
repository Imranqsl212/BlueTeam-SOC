// Black-box Lite verification for a separate file producer, persisted SSE
// cursor, SPA disconnect and catch-up. Run from the repository root after
// building bin/bluesoc. All telemetry and storage are synthetic and temporary.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { appendFile, mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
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
assert(existsSync(binary), 'Build bin/bluesoc before running the live operations journey.')
assert(executablePath, 'Set BROWSER_PATH to an installed Chromium browser.')

// Leave room for Chromium's Unix socket names in a private directory on macOS.
const temporary = await mkdtemp(
  path.join(process.platform === 'darwin' ? '/tmp' : os.tmpdir(), 'soc-op-'),
)
if (process.platform === 'darwin') process.env.TMPDIR = temporary
const database = path.join(temporary, 'evidence.db')
const exportPath = path.join(temporary, 'authorized-synthetic-sysmon.jsonl')
const source = 'browser-live-' + process.pid
const evidenceDir = path.resolve('.work/evidence')
const errors = []
const staleConflictConsole = []
const expectedStaleConflict =
  'Failed to load resource: the server responded with a status of 409 (Conflict)'
let server
let browser
let context
let page
let stage = 'initial sync'
let expired = false
const watchdog = setTimeout(() => {
  expired = true
  process.exitCode = 1
  console.error('live-operations timed out during ' + stage)
  if (server?.exitCode === null && server.signalCode === null) server.kill('SIGTERM')
  browser?.close().catch(() => {})
}, 65000).unref()

function sysmon(recordID, processID, time, image) {
  const suffix = String(recordID).padStart(12, '0')
  return JSON.stringify({
    Event: {
      System: {
        Provider: { Name: 'Microsoft-Windows-Sysmon' },
        EventID: 1,
        EventRecordID: recordID,
        Computer: 'QA-LIVE-HOST',
        TimeCreated: { SystemTime: time },
      },
      EventData: {
        User: 'synthetic-operator',
        Image: image,
        ProcessGuid: '{abcdefab-1234-4abc-8def-' + suffix + '}',
        ProcessId: processID,
      },
    },
  })
}

function eventID(recordID) {
  const host = createHash('sha256').update('QA-LIVE-HOST').digest('hex')
  return 'sysmon-' + host + '-' + recordID
}

async function terminate(child) {
  if (!child?.pid || child.exitCode !== null || child.signalCode !== null) return
  const exited = once(child, 'exit')
  child.kill('SIGTERM')
  const force = setTimeout(() => child.kill('SIGKILL'), 5000)
  try {
    await exited
  } finally {
    clearTimeout(force)
  }
}

async function command(args, timeout = 15000) {
  const child = spawn(binary, args, { stdio: ['ignore', 'pipe', 'pipe'] })
  let stdout = ''
  let stderr = ''
  let timedOut = false
  const append = (current, chunk) => {
    const next = current + chunk
    if (next.length > 128 * 1024) child.kill('SIGTERM')
    return next.slice(-128 * 1024)
  }
  child.stdout.on('data', (chunk) => (stdout = append(stdout, chunk)))
  child.stderr.on('data', (chunk) => (stderr = append(stderr, chunk)))
  let force
  const timer = setTimeout(() => {
    timedOut = true
    child.kill('SIGTERM')
    force = setTimeout(() => child.kill('SIGKILL'), 3000)
  }, timeout)
  const [code, signal] = await once(child, 'exit')
  clearTimeout(timer)
  clearTimeout(force)
  assert.equal(timedOut, false, 'producer timed out: ' + stderr)
  assert.equal(signal, null, 'producer terminated by ' + signal + ': ' + stderr)
  assert.equal(code, 0, 'producer exit ' + code + ': ' + stderr)
  return { stdout, stderr }
}

async function sync() {
  const { stdout } = await command([
    'sync',
    '-db',
    database,
    '-file',
    exportPath,
    '-format',
    'sysmon',
    '-source',
    source,
    '-batch',
    '100',
    '-apply',
  ])
  const lines = stdout.trim().split('\n')
  const report = JSON.parse(lines.at(-1))
  assert.equal(report.committed, true)
  assert.equal(report.summary.accepted, 1)
  return report
}

async function startServer() {
  const child = spawn(binary, ['serve', '-db', database, '-port', '0'], {
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  server = child
  return new Promise((resolve, reject) => {
    let output = ''
    let settled = false
    const timeout = setTimeout(() => finish(new Error('server readiness timed out: ' + output)), 15000)
    function finish(error, origin) {
      if (settled) return
      settled = true
      clearTimeout(timeout)
      if (error) reject(error)
      else resolve(origin)
    }
    function read(chunk) {
      output = (output + chunk).slice(-128 * 1024)
      const found = output.match(/http:\/\/127\.0\.0\.1:[1-9]\d{0,4}/)
      if (found) finish(undefined, found[0])
    }
    child.stdout.on('data', read)
    child.stderr.on('data', read)
    child.once('error', (error) => finish(error))
    child.once('exit', (code, signal) =>
      finish(new Error('server exited before readiness: ' + code + '/' + signal + ' ' + output)),
    )
  })
}

async function health(origin, workspace) {
  const response = await fetch(origin + '/api/v1/ingestion/health', {
    headers: { 'X-Workspace': workspace },
    redirect: 'error',
    signal: AbortSignal.timeout(5000),
  })
  assert.equal(response.status, 200)
  return response.json()
}

async function waitForCursor(cursor) {
  const row = page.locator('.ops-stream dl > div').filter({ hasText: 'Resume cursor' })
  await assert.doesNotReject(async () => {
    await row.filter({ hasText: cursor }).waitFor()
  })
}

async function summaryValue(label) {
  const metric = page.locator('.ops-summary > div').filter({ hasText: label }).locator('dd')
  await metric.waitFor()
  return metric.innerText()
}

async function sourceValue(label) {
  const metric = page.locator('.ops-sources dl > div').filter({ hasText: label }).locator('dd')
  await metric.waitFor()
  return metric.innerText()
}

async function openOperations() {
  await page.getByRole('button', { name: 'Operations', exact: true }).click()
  await page.getByRole('heading', { name: 'Operations', exact: true }).waitFor()
  await page.locator('.ops-stream').getByText('Live', { exact: true }).waitFor()
  await page.locator('.ops-sources').getByText('Checkpointed', { exact: true }).waitFor()
}

try {
  const baseTime = new Date(Date.now() - 3_000)
  const first = sysmon(7001, 17001, baseTime.toISOString(), 'C:\\Synthetic\\Initial.exe')
  await writeFile(exportPath, first + '\n', { mode: 0o600 })
  const initial = await sync()
  assert.match(initial.workspace, /^stream-[0-9a-f]{16}$/)
  assert.equal(initial.before, 0)
  assert.equal(initial.through, 1)

  stage = 'Lite startup'
  const origin = await startServer()
  const ready = await fetch(origin + '/health', { signal: AbortSignal.timeout(5000) })
  assert.equal(ready.status, 200)
  assert.deepEqual(await ready.json(), { profile: 'lite', status: 'ready' })

  stage = 'Chromium startup'
  browser = await chromium.launch({
    executablePath,
    headless: true,
    timeout: 18000,
    args: ['--disable-background-networking'],
  })
  stage = 'initial SSE connection'
  context = await browser.newContext({
    viewport: { width: 1440, height: 940 },
    acceptDownloads: false,
    serviceWorkers: 'block',
  })
  await context.addInitScript(
    (workspace) => localStorage.setItem('workspace', workspace),
    initial.workspace,
  )
  await context.route('**/*', (route) => {
    const url = new URL(route.request().url())
    if (url.origin === origin) return route.continue()
    errors.push('request outside isolated loopback origin: ' + url.origin)
    return route.abort()
  })
  page = await context.newPage()
  page.setDefaultTimeout(10000)
  page.on('pageerror', (error) => errors.push('page error: ' + error.message))
  page.on('console', (message) => {
    if (message.type() !== 'error') return
    if (message.text() === expectedStaleConflict) staleConflictConsole.push(message.text())
    else errors.push('console error: ' + message.text())
  })
  await page.goto(origin, { waitUntil: 'domcontentloaded' })
  const workspace = page.getByLabel('Workspace', { exact: true })
  await workspace.waitFor()
  assert.equal(await workspace.inputValue(), initial.workspace)
  await openOperations()

  const initialHealth = await health(origin, initial.workspace)
  assert.equal(initialHealth.state, 'checkpointed')
  assert.equal(initialHealth.event_count, 1)
  assert.equal(initialHealth.commit_count, 1)
  await waitForCursor(initialHealth.cursor)
  const timeOrigin = await page.evaluate(() => performance.timeOrigin)

  stage = 'live delivery'
  const secondID = eventID(7002)
  const second = sysmon(
    7002,
    17002,
    new Date(baseTime.getTime() + 1_000).toISOString(),
    'C:\\Synthetic\\LiveReceipt.exe',
  )
  await appendFile(exportPath, second + '\n')
  const liveCommit = await sync()
  assert.equal(liveCommit.before, 1)
  assert.equal(liveCommit.through, 2)
  await page.getByRole('button', { name: 'Open event ' + secondID, exact: true }).waitFor()
  await page.locator('.ops-events').getByText('QA-LIVE-HOST', { exact: true }).waitFor()
  const liveHealth = await health(origin, initial.workspace)
  assert.equal(liveHealth.event_count, 2)
  assert.equal(liveHealth.commit_count, 2)
  assert.notEqual(liveHealth.cursor, initialHealth.cursor)
  await waitForCursor(liveHealth.cursor)
  assert.equal(await summaryValue('Stored events'), '2')
  assert.equal(await page.evaluate(() => performance.timeOrigin), timeOrigin, 'event required a reload')

  await page.getByRole('button', { name: 'Data', exact: true }).click()
  await page.getByRole('heading', { name: 'Local data', exact: true }).waitFor()
  stage = 'offline append and SSE replay'
  const thirdID = eventID(7003)
  const third = sysmon(
    7003,
    17003,
    new Date(baseTime.getTime() + 2_000).toISOString(),
    'C:\\Synthetic\\CatchUp.exe',
  )
  await appendFile(exportPath, third + '\n')
  const catchUpCommit = await sync()
  assert.equal(catchUpCommit.before, 2)
  assert.equal(catchUpCommit.through, 3)

  await openOperations()
  await page.getByRole('button', { name: 'Open event ' + thirdID, exact: true }).waitFor()
  const caughtUpHealth = await health(origin, initial.workspace)
  assert.equal(caughtUpHealth.event_count, 3)
  assert.equal(caughtUpHealth.commit_count, 3)
  await waitForCursor(caughtUpHealth.cursor)
  assert.equal(
    await summaryValue('Stored events'),
    '3',
    'catch-up frame was counted again after the health snapshot',
  )
  assert.equal(
    await page.evaluate(() => performance.timeOrigin),
    timeOrigin,
    'SPA reconnect reloaded the page',
  )

  // A valid cursor from another evidence snapshot must never be treated as a
  // position in this workspace. The browser keeps it stopped until an analyst
  // explicitly accepts the current health snapshot as the new resume point.
  stage = 'stale cursor rejection'
  const foreignHealth = await health(origin, 'demo-third-export')
  assert.notEqual(foreignHealth.cursor, '0')
  assert.notEqual(foreignHealth.cursor, caughtUpHealth.cursor)
  await page.getByRole('button', { name: 'Data', exact: true }).click()
  await page.getByRole('heading', { name: 'Local data', exact: true }).waitFor()
  await page.evaluate(({ key, cursor }) => sessionStorage.setItem(key, cursor), {
    key: 'bluesoc.live.cursor.' + initial.workspace,
    cursor: foreignHealth.cursor,
  })
  const staleResponse = page.waitForResponse(
    (response) => new URL(response.url()).pathname === '/api/v1/live' && response.status() === 409,
  )
  await page.getByRole('button', { name: 'Operations', exact: true }).click()
  await page.getByRole('heading', { name: 'Operations', exact: true }).waitFor()
  assert.equal((await staleResponse).status(), 409)
  await page
    .getByText(
      'This cursor belongs to a different evidence snapshot. Review stored events before resynchronizing future delivery.',
      { exact: true },
    )
    .waitFor()
  const resynchronize = page.getByRole('button', {
    name: 'Resynchronize future delivery',
    exact: true,
  })
  await resynchronize.waitFor()
  await waitForCursor(foreignHealth.cursor)
  assert.equal(
    await page.evaluate(
      (key) => sessionStorage.getItem(key),
      'bluesoc.live.cursor.' + initial.workspace,
    ),
    foreignHealth.cursor,
    'stale cursor was reset without explicit analyst action',
  )

  stage = 'explicit resynchronization'
  await resynchronize.click()
  await page.locator('.ops-stream').getByText('Live', { exact: true }).waitFor()
  await waitForCursor(caughtUpHealth.cursor)
  assert.equal(
    await page.evaluate(
      (key) => sessionStorage.getItem(key),
      'bluesoc.live.cursor.' + initial.workspace,
    ),
    caughtUpHealth.cursor,
    'explicit resynchronization did not adopt the reviewed workspace snapshot',
  )

  stage = 'post-resynchronization delivery'
  const fourthID = eventID(7004)
  const fourth = sysmon(
    7004,
    17004,
    new Date(baseTime.getTime() + 3_000).toISOString(),
    'C:\\Synthetic\\PostResync.exe',
  )
  await appendFile(exportPath, fourth + '\n')
  const postResyncCommit = await sync()
  assert.equal(postResyncCommit.before, 3)
  assert.equal(postResyncCommit.through, 4)
  await page.getByRole('button', { name: 'Open event ' + fourthID, exact: true }).waitFor()
  const postResyncHealth = await health(origin, initial.workspace)
  assert.equal(postResyncHealth.event_count, 4)
  assert.equal(postResyncHealth.commit_count, 4)
  assert.notEqual(postResyncHealth.cursor, caughtUpHealth.cursor)
  await waitForCursor(postResyncHealth.cursor)
  assert.equal(await summaryValue('Stored events'), '4')
  await assert.doesNotReject(async () => {
    await page
      .locator('.ops-sources dl > div')
      .filter({ hasText: 'Committed batches' })
      .filter({ hasText: '4' })
      .waitFor()
  })
  assert.equal(await sourceValue('Source lines'), '4')
  assert.equal(
    await page.evaluate(() => performance.timeOrigin),
    timeOrigin,
    'explicit resynchronization or future delivery reloaded the page',
  )

  stage = 'screenshot'
  await mkdir(evidenceDir, { recursive: true })
  await page.screenshot({
    path: path.join(evidenceDir, 'live-operations.png'),
    animations: 'disabled',
    fullPage: true,
  })
  assert.deepEqual(staleConflictConsole, [expectedStaleConflict])
  assert.deepEqual(errors, [])
  assert(!expired, 'live-operations deadline exceeded')
  console.log(
    JSON.stringify({
      status: 'PASS',
      workspace: initial.workspace,
      initial_cursor: initialHealth.cursor,
      live_cursor: liveHealth.cursor,
      catch_up_cursor: caughtUpHealth.cursor,
      rejected_stale_cursor: foreignHealth.cursor,
      post_resync_cursor: postResyncHealth.cursor,
      event_ids: [secondID, thirdID, fourthID],
      screenshot: path.relative('.', path.join(evidenceDir, 'live-operations.png')),
    }),
  )
} catch (error) {
  console.error('live-operations failed during ' + stage)
  if (page) {
    await mkdir(evidenceDir, { recursive: true })
    await page
      .screenshot({
        path: path.join(evidenceDir, 'live-operations-failure.png'),
        animations: 'disabled',
        fullPage: true,
      })
      .catch(() => undefined)
  }
  throw error
} finally {
  stage = 'shutdown'
  await context?.close().catch(() => undefined)
  await browser?.close().catch(() => undefined)
  await terminate(server)
  await rm(temporary, { recursive: true, force: true, maxRetries: 2 })
  clearTimeout(watchdog)
}
