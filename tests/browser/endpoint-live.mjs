// Synthetic schema-1 JSONL only. Exercise the real sync follower, SQLite,
// loopback server and Operations SSE client without running a host collector.
// Run from the project root after building bin/bluesoc.
import assert from 'node:assert/strict'
import { execFile, spawn } from 'node:child_process'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { appendFile, mkdtemp, rm, writeFile } from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { promisify } from 'node:util'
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
assert(existsSync(binary), 'Build bin/bluesoc before running the endpoint journey.')
assert(executablePath, 'Set BROWSER_PATH to an installed Chromium browser.')

// Leave room for Chromium's Unix socket names in a private directory on macOS.
const temporary = await mkdtemp(
  path.join(process.platform === 'darwin' ? '/tmp' : os.tmpdir(), 'soc-ep-'),
)
if (process.platform === 'darwin') process.env.TMPDIR = temporary
const spool = path.join(temporary, 'synthetic.jsonl')
const database = path.join(temporary, 'evidence.db')
const sync = [
  'sync',
  '-db',
  database,
  '-file',
  spool,
  '-format',
  'endpoint',
  '-source',
  'synthetic-live',
  '-batch',
  '500',
  '-apply',
]
const device = '0123456789abcdef0123456789abcdef'
const alias = 'synthetic-worker'
const meta = { os: 'linux', arch: 'aarch64', collector_version: 'fixture-v1' }
function sample(sequence, kind, fields) {
  return {
    schema: 1,
    sequence,
    kind,
    device_id: device,
    host_alias: alias,
    observed_unix_ms: Date.UTC(2026, 3, 1, 12, 0, sequence),
    ...fields,
  }
}
const root = {
  name: 'fixture-root',
  pid: 410,
  ppid: 0,
  process_start_marker: 200,
  process_start_clock: 'boot_ticks',
  proc: device + ':410:200',
  parent: '',
}
const child = {
  name: 'fixture-task',
  pid: 422,
  ppid: 410,
  process_start_marker: 240,
  process_start_clock: 'boot_ticks',
  proc: device + ':422:240',
  parent: root.proc,
}
const baseline = sample(2, 'endpoint_health', {
  ...meta,
  logical_cpus: 2,
  collector_uptime_ms: 1000,
  collector_cpu_user_ms: 10,
  collector_cpu_system_ms: 1,
  collector_max_rss_bytes: 524288,
  collector_resource_visibility: 'available',
  collection_profile: 'custom',
  process_scope: 'tree',
  process_count: 1,
  process_error: null,
  process_visibility: 'polling',
  metrics_visibility: 'disabled',
  network_visibility: 'disabled',
  security_event_visibility: 'disabled',
  software_visibility: 'disabled',
})
const encode = (row) => JSON.stringify(row) + '\n'
const processStart = sample(4, 'process_start', child)
const processExit = sample(5, 'process_exit', child)
const eventID = (row) => device + ':' + row.sequence
const streamCursors = []
const browserErrors = []
let follower, server, browser, page, workspace, origin
let stage = 'initial sync'
let expired = false
const watchdog = setTimeout(() => {
  expired = true
  process.exitCode = 1
  console.error('endpoint-live timed out during ' + stage)
  for (const child of [follower, server]) {
    if (child?.exitCode === null && child.signalCode === null) child.kill('SIGTERM')
  }
  browser?.close().catch(() => {})
}, 65000).unref()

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

function start(args) {
  const child = spawn(binary, args, { stdio: ['ignore', 'pipe', 'pipe'] })
  let errors = ''
  child.stderr.on('data', (chunk) => {
    errors = (errors + chunk).slice(-2048)
  })
  child.on('error', (e) => {
    errors = e.message
  })
  child.problem = () => errors
  return child
}
async function eventually(label, check, timeout = 30000) {
  const deadline = Date.now() + timeout
  while (Date.now() < deadline) {
    for (const child of [server, follower]) {
      if (child && (!child.pid || child.exitCode !== null || child.signalCode !== null)) {
        throw new Error(label + ' failed. Child exited. ' + child.problem())
      }
    }
    const result = await check()
    if (result) return result
    await delay(75)
  }
  throw new Error(label + ' timed out. ' + (follower?.problem() || ''))
}
function startFollower() {
  follower = start([...sync, '-follow', '-interval', '200ms'])
  let pending = ''
  const reports = []
  follower.stdout.setEncoding('utf8')
  follower.stdout.on('data', (chunk) => {
    const lines = (pending + chunk).split('\n')
    pending = lines.pop()
    for (const line of lines) {
      if (line.trim()) reports.push(JSON.parse(line))
    }
  })
  return (before, through) => {
    const changed = through > before
    return eventually('follow through ' + through, () =>
      reports.find(
        ({ state, report }) =>
          state === 'connected' &&
          report.workspace === workspace &&
          report.before === before &&
          report.through === through &&
          report.pending === 0 &&
          report.committed === changed,
      ),
    )
  }
}
async function api(route) {
  const response = await fetch(origin + '/api/v1/' + route, {
    headers: { 'X-Workspace': workspace },
    redirect: 'error',
    signal: AbortSignal.timeout(5000),
  })
  assert.equal(response.status, 200)
  return response.json()
}
async function health(count) {
  const report = await api('ingestion/health')
  assert.equal(report.workspace, workspace)
  assert.equal(report.source_lines, count)
  assert.equal(report.event_count, count)
  return report
}
async function openOperations(cursor) {
  const count = streamCursors.length
  await page.getByRole('navigation').getByRole('button', { name: 'Operations', exact: true }).click()
  await page.getByRole('heading', { name: 'Operations', exact: true }).waitFor()
  await page.locator('.ops-stream').getByText('Live', { exact: true }).waitFor()
  assert.equal(streamCursors[count], cursor, 'SSE must use the durable resume position')
}
async function displayed(row) {
  const button = page.getByRole('button', { name: 'Open event ' + eventID(row), exact: true })
  await button.waitFor()
  const text = await button.locator('xpath=ancestor::tr').innerText()
  assert(text.includes(row.kind) && text.includes(alias))
  return button
}
async function checkCursor(report) {
  await page
    .locator('.ops-stream dl > div')
    .filter({ hasText: 'Resume cursor' })
    .filter({ hasText: report.cursor })
    .waitFor()
}

try {
  await writeFile(spool, encode(sample(1, 'endpoint_registration', meta)), { flag: 'wx', mode: 0o600 })
  const { stdout } = await promisify(execFile)(binary, sync, { timeout: 30000 })
  const initial = JSON.parse(stdout)
  workspace = initial.workspace
  assert.match(workspace, /^stream-[0-9a-f]{16}$/)
  assert.equal(initial.committed, true)
  assert.equal(initial.before, 0)
  assert.equal(initial.through, 1)
  assert.equal(initial.summary.accepted, 1)
  stage = 'follower checkpoint'
  let checkpoint = startFollower()
  await checkpoint(1, 1)
  await appendFile(spool, encode(baseline) + encode(sample(3, 'process_observed', root)))
  await checkpoint(1, 3)

  stage = 'Lite startup'
  server = start(['serve', '-db', database, '-port', '0'])
  let log = ''
  server.stdout.on('data', (chunk) => {
    log = (log + chunk).slice(-2048)
  })
  origin = await eventually(
    'loopback server',
    () => (log + server.problem()).match(/http:\/\/127\.0\.0\.1:[1-9]\d{0,4}/)?.[0],
  )
  const ready = await fetch(origin + '/health', { redirect: 'error', signal: AbortSignal.timeout(5000) })
  assert.equal(ready.status, 200)
  assert.deepEqual(await ready.json(), { profile: 'lite', status: 'ready' })
  const before = await health(3)
  stage = 'Chromium startup'
  browser = await chromium.launch({
    executablePath,
    headless: true,
    timeout: 18000,
    args: ['--disable-background-networking'],
  })
  stage = 'initial SSE connection'
  const context = await browser.newContext({
    viewport: { width: 1440, height: 940 },
    acceptDownloads: false,
    serviceWorkers: 'block',
  })
  await context.addInitScript((w) => localStorage.setItem('workspace', w), workspace)
  await context.route('**/*', (route) => {
    const url = new URL(route.request().url())
    if (url.origin !== origin) {
      browserErrors.push('request outside isolated loopback origin')
      return route.abort()
    }
    if (url.pathname === '/api/v1/live') streamCursors.push(url.searchParams.get('after'))
    return route.continue()
  })
  page = await context.newPage()
  page.setDefaultTimeout(30000)
  page.on('pageerror', (error) => browserErrors.push(error.message))
  page.on('console', (message) => {
    if (message.type() === 'error') browserErrors.push(message.text())
  })
  await page.goto(origin, { waitUntil: 'domcontentloaded' })
  assert.equal(await page.getByLabel('Workspace', { exact: true }).inputValue(), workspace)
  await openOperations(before.cursor)
  stage = 'live process event'
  const timeOrigin = await page.evaluate(() => performance.timeOrigin)
  await appendFile(spool, encode(processStart))
  await checkpoint(3, 4)
  const startButton = await displayed(processStart)
  const frozen = await health(4)
  await checkCursor(frozen)
  stage = 'raw event verification'
  await startButton.click()
  await page.getByRole('heading', { name: 'Event search', exact: true }).waitFor()
  const filter = page.getByLabel('Process ID', { exact: true })
  await filter.fill(child.proc)
  await page
    .locator('.lib-center header form')
    .getByRole('button', { name: 'Search', exact: true })
    .click()
  await page
    .locator('.lib-row')
    .filter({ hasText: eventID(processStart) })
    .click()
  const evidence = page.getByRole('complementary', { name: 'Event evidence' })
  await evidence
    .locator('code')
    .filter({ hasText: eventID(processStart) })
    .first()
    .waitFor()
  const raw = await eventually('synthetic record in Search', async () => {
    const text = await evidence.locator('pre').innerText()
    return text === 'Loading…' ? false : JSON.parse(text)
  })
  for (const [key, value] of Object.entries(processStart)) assert.equal(raw[key], value, key)

  // Append while both the follower and Operations are disconnected. The
  // follower must resume at line 4 and the next SSE request at its old cursor.
  stage = 'follower restart and SSE replay'
  await terminate(follower)
  follower = undefined
  await appendFile(spool, encode(processExit))
  assert.equal((await health(4)).cursor, frozen.cursor)
  checkpoint = startFollower()
  const resumed = await checkpoint(4, 5)
  assert.equal(resumed.report.summary.accepted, 1)
  assert.equal(resumed.report.summary.duplicates, 0)
  const caughtUp = await health(5)
  assert.notEqual(caughtUp.cursor, frozen.cursor)
  await openOperations(frozen.cursor)
  await displayed(processExit)
  await checkCursor(caughtUp)
  stage = 'post-replay delivery'
  const later = sample(6, 'process_observed', root)
  await appendFile(spool, encode(later))
  await checkpoint(5, 6)
  await displayed(later)
  const after = await health(6)
  await checkCursor(after)
  for (const row of [processStart, processExit, later]) {
    const result = await api('events?id=' + encodeURIComponent(eventID(row)))
    assert.deepEqual(
      result.events.map((e) => [e.id, e.kind, e.proc]),
      [[eventID(row), row.kind, row.proc]],
    )
  }
  assert.equal(await page.evaluate(() => performance.timeOrigin), timeOrigin, 'unexpected page reload')
  assert.deepEqual(browserErrors, [])
  assert(!expired, 'endpoint-live deadline exceeded')
  console.log(
    JSON.stringify({
      status: 'PASS',
      input: 'synthetic endpoint JSONL',
      host_collector: false,
      events: after.event_count,
      source_lines: after.source_lines,
      follower_resumed_after: resumed.report.before,
      sse_connections: streamCursors.length,
      missed_event_replayed: true,
    }),
  )
} catch (error) {
  console.error('endpoint-live failed during ' + stage)
  throw error
} finally {
  stage = 'shutdown'
  await browser?.close().catch(() => undefined)
  await terminate(follower)
  await terminate(server)
  await rm(temporary, { recursive: true, force: true, maxRetries: 2 })
  clearTimeout(watchdog)
}
