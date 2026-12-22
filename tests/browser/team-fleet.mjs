// Dedicated Team live exercise. No supplied credentials, database URLs or host collector.
import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { once } from 'node:events'
import { createHash, randomBytes } from 'node:crypto'
import { existsSync } from 'node:fs'
import { cp, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright-core'
import { snapshot, sha256 } from '../fleetdirect/inputs.mjs'
import { checkLedger } from '../fleetlab/ledger.mjs'
import { isolatedDevices, pinnedInstaller, pinnedProducts, until } from '../fleetlab/linux.mjs'

process.umask(0o077)
const digest = (data) => createHash('sha256').update(data).digest('hex')
const button = (p, name) => p.getByRole('button', { name, exact: true })
const executablePath = [
  process.env.BROWSER_PATH,
  '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/chromium',
  chromium.executablePath(),
].find((p) => p && existsSync(p))

// Render only the real Fleet component with a synthetic directory. Fulfill
// every request in memory before any DB, receiver, or Docker setup runs.
if (process.argv[2] === '--grant-ui') {
  assert.equal(process.argv.length, 3)
  assert(executablePath)
  const { build } = await import('esbuild')
  const { outputFiles } = await build({
    stdin: {
      resolveDir: process.cwd(),
      loader: 'tsx',
      contents: `
        import { createRoot } from 'react-dom/client'
        import { ConnectedFleet } from './web/src/fleet/connected'
        import { useWorkspace } from './web/src/api'
        const workspace = 'fleet-lab'
        useWorkspace(workspace)
        createRoot(document.getElementById('app')).render(
          <ConnectedFleet state={{ workspace, fleet_workspace: workspace }} admin ru={false} />
        )
      `,
    },
    bundle: true,
    jsx: 'automatic',
    write: false,
    outdir: 'in-memory',
  })
  const site = 'http://127.0.0.1:8080'
  const browser = await chromium.launch({
    executablePath,
    headless: true,
    args: ['--disable-background-networking'],
  })
  try {
    const page = await browser.newPage({ serviceWorkers: 'block' })
    page.setDefaultTimeout(8000)
    let unexpected = 0
    page.on('pageerror', () => unexpected++)
    await page.route('**/*', (route) => {
      const url = route.request().url()
      if (url === site + '/')
        return route.fulfill({ contentType: 'text/html', body: '<main id="app"></main>' })
      if (url === site + '/api/v1/fleet?limit=50') return route.fulfill({ json: { devices: [] } })
      unexpected++
      return route.abort()
    })
    await page.goto(site)
    await page.addStyleTag({ content: outputFiles.find((f) => f.path.endsWith('.css')).text })
    await page.addScriptTag({ content: outputFiles.find((f) => f.path.endsWith('.js')).text })
    const report = {}
    await grantExpiryFixture(page, site, report, true)
    assert.equal(unexpected, 0)
    console.log(JSON.stringify(report))
  } finally {
    await browser.close()
  }
  process.exit(0)
}

const x64 = process.argv[2] === '--linux-amd64'
const withArchive = process.argv[2] === '--linux-setup' && process.argv[8] === '--archive'
const installer =
  process.argv[2] === '--linux-setup'
    ? pinnedInstaller(process.argv.slice(2, withArchive ? 8 : undefined))
    : undefined
const supplied = x64 || installer ? undefined : pinnedProducts(process.argv.slice(2))
const arch = installer?.arch ?? (x64 ? 'amd64' : 'arm64')
let verifiedArchive
if (withArchive) {
  assert.equal(process.argv.length, 11)
  const name = 'blue-soc-agent-linux-' + arch + '.tar.gz'
  assert.equal(path.basename(process.argv[9]), name)
  const buffer = snapshot(process.argv[9], 64 << 20)
  assert.equal(sha256(buffer), process.argv[10])
  verifiedArchive = { name, buffer }
}
const pair = {}
if (x64) {
  assert.equal(process.argv.length, 7)
  for (const [name, i] of [
    ['bluesoc-agent', 3],
    ['bluesoc-endpoint', 5],
  ]) {
    const bytes = snapshot(process.argv[i])
    assert.equal(sha256(bytes), process.argv[i + 1])
    assert.equal(bytes.readUInt32BE(0), 0x7f454c46)
    assert.equal(bytes[4], 2)
    assert.equal(bytes[5], 1)
    assert.equal(bytes.readUInt16LE(18), 62)
    pair[name] = bytes
  }
}
const tmp = await mkdtemp('/tmp/blue-live-')
const output = '.work/shots/team-live' + (installer ? '-setup-' + arch : x64 ? '-amd64' : '')
const ws = 'fleet-orchid',
  other = 'demo-third-export'
const env = { PATH: process.env.PATH, HOME: tmp, LC_ALL: 'C' }
const run = (tool, ...args) =>
  execFileSync(tool, args, { env, cwd: tmp, timeout: 20000, encoding: 'utf8' }).trim()
const tokens = {}
const accounts = Object.entries({
  manager: 'admin',
  iris: 'analyst',
  lily: 'analyst',
  reader: 'viewer',
  outside: 'viewer',
}).map(([id, role]) => {
  tokens[id] = randomBytes(32).toString('hex')
  return { id, role, workspaces: [id === 'outside' ? other : ws], token_sha256: digest(tokens[id]) }
})
const devices = isolatedDevices(installer ?? (x64 ? pair : supplied))
const binary = supplied ? tmp + '/bluesoc' : path.resolve('bin/bluesoc')
const servers = new Set()
const errors = []
const began = performance.now()
const elapsed = () => Math.round(performance.now() - began)
const result = {
  enrollment_sessions_before_test: 1,
  accounts: accounts.length,
  browser_sessions: 2,
  devices: 2,
  external_inference: false,
}
const pgArgs = ['-h', tmp, '-p', '15367', '-U', 'live_lab']
let db = 'postgres',
  place = 'primary',
  started = false,
  browser,
  origin,
  second,
  port = 0,
  primary,
  replica
const query = (sql) => run('psql', '-XAt', '-v', 'ON_ERROR_STOP=1', ...pgArgs, '-d', db, '-c', sql)
const rows = () => Number(query('SELECT count(*) FROM bluesoc_live.events'))
const size = () => Number(run('du', '-sk', tmp).split(/\s/)[0])
const budget = () => {
  assert(elapsed() < 180000, '180 second exercise limit')
  const used = size()
  assert(used < 256 * 1024, '256 MiB private lab limit')
  result.peak_sampled_lab_kib = Math.max(used, result.peak_sampled_lab_kib || 0)
}
async function boot(writer, ui = 0) {
  const args = [
    'serve',
    '-profile',
    'team',
    '-team-fleet',
    '-fleet-workspace',
    ws,
    '-access',
    tmp + '/accounts',
    '-pg-socket',
    tmp,
    '-pg-user',
    'live_lab',
    '-pg-port',
    '15367',
    '-pg-database',
    db,
    '-db',
    tmp + '/' + place + '/projection.db',
    '-port',
    String(ui),
  ]
  if (writer)
    args.push(
      '-fleet-listen',
      '127.0.0.1:' + port,
      '-fleet-dir',
      tmp + '/' + place + '/registry',
      '-fleet-rule',
      path.resolve('tests/fleetlab/benign.yml'),
    )
  console.log('Starting UI', writer ? 'primary' : 'reader', elapsed())
  const child = spawn(binary, args, {
    cwd: tmp,
    env: { HOME: tmp, PATH: '/nonexistent' },
  })
  servers.add(child)
  let log = ''
  for (const s of [child.stdout, child.stderr]) s.on('data', (b) => (log += b))
  const base = await until(() => {
    if (child.exitCode !== null) throw Error('Team boot failed: ' + log.slice(-360))
    if (writer) port = Number(log.match(/https:\/\/127\.0\.0\.1:(\d+)/)?.[1])
    return log.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
  }, 'Team startup')
  console.log('Checking UI', writer ? 'primary' : 'reader', elapsed())
  assert.equal(
    (await (await fetch(base + '/health', { signal: AbortSignal.timeout(3500) })).json()).profile,
    'team',
  )
  return { base, child }
}
async function stop({ child }) {
  if (child.exitCode === null && child.signalCode === null) {
    const done = once(child, 'close')
    const grace = setTimeout(() => child.kill('SIGKILL'), 7000)
    try {
      child.kill('SIGTERM')
      await done
    } finally {
      clearTimeout(grace)
    }
  }
  servers.delete(child)
}
async function request(
  actor,
  route,
  body,
  status = 200,
  base = origin,
  workspace = ws,
  method = body ? 'POST' : 'GET',
) {
  const r = await fetch(base + '/api/v1/' + route, {
    method,
    headers: {
      Origin: base,
      'X-Workspace': workspace,
      Authorization: 'Bearer ' + tokens[actor],
      'Content-Type': 'application/json',
    },
    body: body ? JSON.stringify(body) : undefined,
    signal: AbortSignal.timeout(9000),
    redirect: 'error',
  })
  assert.equal(r.status, status, actor + ' ' + route + ' expected ' + status + ' got ' + r.status)
  return status === 200 ? r.json() : undefined
}
const api = (route, body) => request('manager', route, body)
const getDevice = async (alias) => (await api('fleet')).devices.find((d) => d.alias === alias)
const shot = async (p, name) => p.screenshot({ path: output + '/' + name + '.png', fullPage: true })
async function login(p, who, base, fragment = '') {
  await p.goto(base + '/' + fragment)
  await p.locator('input[name=scope]').fill(ws)
  await p.locator('input[name=token]').fill(tokens[who])
  await p.locator('form.unlock button').click()
  await p.locator('#current-role').waitFor()
}
async function screen(who, base) {
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 1000 } })
  await ctx.route('**/*', (r) =>
    r
      .request()
      .url()
      .startsWith(base + '/')
      ? r.continue()
      : r.abort(),
  )
  const page = await ctx.newPage()
  page.setDefaultTimeout(10000)
  page.on('pageerror', (e) => errors.push(e.message))
  await page.addInitScript(() => {
    // Sample once per unique row at the next frame after layout. Both
    // PostgreSQL and the two browser contexts use the same host clock.
    const seen = new Set()
    window.latency = {}
    new MutationObserver(() => {
      for (const row of document.querySelectorAll('tr[data-event-id][data-ingested]')) {
        const { eventId, ingested } = row.dataset
        if (seen.has(eventId)) continue
        seen.add(eventId)
        requestAnimationFrame(() =>
          requestAnimationFrame(() => {
            if (row.isConnected && row.getClientRects().length)
              window.latency[eventId] = performance.timeOrigin + performance.now() - Date.parse(ingested)
          }),
        )
      }
    }).observe(document, { childList: true, subtree: true })
  })
  await login(page, who, base)
  if (base === origin && who !== 'manager') await button(page, 'Live monitor').click()
  return page
}
function distribution(values) {
  assert(values.length && values.every((v) => Number.isFinite(v) && v >= 0))
  values.sort((a, b) => a - b)
  const pct = (q) => Math.round(values[Math.ceil(q * values.length) - 1])
  return { samples: values.length, p50: pct(0.5), p95: pct(0.95), p99: pct(0.99) }
}
// Intercept issuance and status only for this synthetic Add Server exercise.
// A paused tab can receive a click before the expiry timer has run.
async function grantExpiryFixture(page, origin, result, positiveControl = false) {
  const alias = 'fixture-expiry'
  const fixtures = [
    { token: 'c1'.repeat(32), expected_device_id: 'ab'.repeat(16) },
    { token: 'd2'.repeat(32), expected_device_id: 'cd'.repeat(16) },
  ]
  if (positiveControl) fixtures.push({ token: 'e3'.repeat(32), expected_device_id: 'ef'.repeat(16) })
  const privateValues = fixtures.flatMap(({ token }) => [token, digest(token)])
  const panel = page.locator('.fc-add')
  const download = button(panel, 'Download grant')
  let releaseSample
  const firstSample = new Promise((resolve) => (releaseSample = resolve))
  let releaseRecheck
  const recheck = new Promise((resolve) => (releaseRecheck = resolve))
  let expires,
    offline = false,
    clickArmed = false,
    pending = true,
    downloadChecks = 0,
    validChecks = 0,
    invalidRequests = 0,
    issued = 0,
    downloads = 0
  const countDownload = () => downloads++
  const intercept = async (route) => {
    const req = route.request()
    const url = new URL(req.url())
    if (url.origin !== origin) return route.abort()
    const poll =
      req.method() === 'GET' &&
      url.pathname === '/api/v1/fleet' &&
      url.searchParams.get('active_alias') === alias
    const header = req.headers()['x-fleet-grant-sha256']
    if (
      privateValues.some((value) => req.url().includes(value) || req.postData()?.includes(value)) ||
      (poll ? !issued || header !== digest(fixtures[issued - 1].token) : header !== undefined)
    ) {
      invalidRequests++
      return route.abort()
    }
    if (req.method() !== 'GET') {
      if (
        req.method() !== 'POST' ||
        url.pathname !== '/api/v1/fleet/grants' ||
        issued >= fixtures.length ||
        req.postDataJSON().alias !== alias
      )
        return route.abort()
      issued++
      expires = Date.now() + 30000
      return route.fulfill({
        json: {
          ...req.postDataJSON(),
          origin: 'https://127.0.0.1:1',
          ca_pem: 'synthetic',
          ...fixtures[issued - 1],
          expires_at: new Date(expires).toISOString(),
        },
      })
    }
    if (poll) {
      await firstSample
      if (issued === 3) validChecks++
      if (!pending) {
        downloadChecks++
        await recheck
      }
      if (offline) {
        if (!clickArmed) {
          clickArmed = true
          // The status poll schedules its retry synchronously after changing
          // phase. Click the still-mounted button at that exact boundary.
          await download.evaluate((control) => {
            const schedule = window.setTimeout
            window.setTimeout = function (callback, delay, ...args) {
              if (delay === 1500) {
                window.setTimeout = schedule
                const panel = control.closest('.fc-add')
                if (panel?.querySelector('[data-phase="waiting"]')) {
                  panel.dataset.retryClick = 'attempted'
                  control.click()
                }
              }
              return schedule(callback, delay, ...args)
            }
          })
        }
        return route.abort('internetdisconnected')
      }
      // The server has only 12 seconds left despite the client's slower clock.
      const at = new Date(expires - 12000).toISOString()
      return route.fulfill({ json: { devices: [], at, grant_pending: pending } })
    }
    return route.fallback()
  }
  const checkPrivate = async () => {
    assert.equal(
      await page.evaluate(
        (markers) =>
          [document.body.innerText, JSON.stringify(localStorage), JSON.stringify(sessionStorage)].some(
            (s) => markers.some((value) => s.includes(value)),
          ),
        privateValues,
      ),
      false,
    )
  }
  const hidden = async (phase) => {
    await panel.locator('[data-phase="' + phase + '"]').waitFor()
    assert.equal(await download.count(), 0)
    assert.equal(await panel.locator('a[download], pre').count(), 0)
    await checkPrivate()
    assert.equal(downloads, 0)
  }
  const issue = async () => {
    await button(page, 'Add server').click()
    await panel.getByLabel('Device alias').fill(alias)
    await panel.getByRole('checkbox').check()
    await button(panel, 'Create single-use grant').click()
  }
  await page.route('**/*', intercept)
  page.on('download', countDownload)
  try {
    await issue()
    await hidden('checking')
    releaseSample()
    await download.waitFor()
    await checkPrivate()
    offline = true
    await hidden('retry')
    assert.equal(await panel.getAttribute('data-retry-click'), 'attempted')
    offline = false
    await download.waitFor()
    // Only advance elapsed time. The wall clock alone still allows the click.
    const behind = await download.evaluate((control, deadline) => {
      const tick = performance.now()
      Object.defineProperty(performance, 'now', { configurable: true, value: () => tick + 13000 })
      try {
        control.click()
        return Date.now() < deadline
      } finally {
        delete performance.now
      }
    }, expires)
    assert(behind)
    await hidden('expired')
    await button(panel, 'Done').click()
    // A second operator replaces the invitation between the last poll and
    // the click. Hold the response to prove the click cannot use old state.
    await issue()
    await download.waitFor()
    await checkPrivate()
    pending = false
    await download.click()
    await hidden('checking')
    releaseRecheck()
    await hidden('lost')
    assert.equal(downloadChecks, 1)
    assert((await panel.innerText()).includes(fixtures[1].expected_device_id))
    await button(panel, 'Done').click()
    assert.equal(invalidRequests, 0)
    assert.equal(issued, 2)
    assert.equal(downloads, 0)
    result.grant_expiry_fixture = {
      mocked: true,
      issues: issued,
      downloads,
      stale_click: true,
      clock_skew: true,
      replacement_before_enrollment: true,
      download_rechecks: downloadChecks,
    }
    if (positiveControl) {
      pending = true
      await issue()
      await download.waitFor()
      const before = validChecks
      const [file] = await Promise.all([page.waitForEvent('download'), download.click()])
      try {
        assert(validChecks > before && before >= 1, 'missing click-time confirmation')
        assert.equal(file.suggestedFilename(), 'enroll-' + alias + '.json')
        const saved = JSON.parse(await readFile(await file.path(), 'utf8'))
        assert(
          saved.token === fixtures[2].token &&
            saved.expected_device_id === fixtures[2].expected_device_id,
        )
      } finally {
        await file.delete()
      }
      await checkPrivate()
      assert.equal(invalidRequests, 0)
      assert.equal(downloads, 1)
      result.confirmed_download = { mocked: true, downloads, refreshed: true }
    }
  } finally {
    releaseSample()
    releaseRecheck()
    page.off('download', countDownload)
    await page.unroute('**/*', intercept)
  }
}
// Keep a direct grant API check independent of both installed devices.
// The Windows instructions exercise replaces this unused grant for the
// same alias. Neither Windows invitation is delivered to a guest.
async function checkGrantAPI() {
  const spec = { alias: 'windows-check', os: 'windows', arch: 'amd64', profile: 'minimal' }
  await request('reader', 'fleet/grants', spec, 403)
  const grant = await api('fleet/grants', spec)
  for (const [key, value] of Object.entries(spec)) assert.equal(grant[key], value)
  assert(/^[a-f0-9]{32}$/.test(grant.expected_device_id))
  return grant.expected_device_id
}

async function downloadGrant(page, alias, profile) {
  const add = page.locator('.fc-add')
  await button(add, 'Create single-use grant').click()
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    button(add, 'Download grant').click(),
  ])
  try {
    assert.equal(download.suggestedFilename(), 'enroll-' + alias + '.json')
    const bytes = await readFile(await download.path())
    const grant = JSON.parse(bytes)
    assert(grant.alias === alias && grant.profile === profile)
    assert(grant.os === 'linux' && grant.arch === arch)
    assert.equal(grant.origin, 'https://127.0.0.1:' + port)
    assert(/^[a-f0-9]{32}$/.test(grant.expected_device_id))
    await add.locator('[data-phase="waiting"]').waitFor()
    assert((await add.locator('.fc-enrollment').innerText()).includes(grant.expected_device_id))
    return { bytes, id: grant.expected_device_id }
  } finally {
    await download.delete()
  }
}

// Keep the original ordering: add the second device after the case edit
// race. Close this temporary admin context before timing the two analysts.
async function enrollMinimal(device) {
  const page = await screen('manager', origin)
  try {
    await button(page, 'Add server').click()
    const add = page.locator('.fc-add')
    await add.getByLabel('Operating system').selectOption('linux')
    await add.getByLabel('Architecture').selectOption(arch)
    await add.getByLabel('Device alias').fill('lab-lily')
    await add.getByLabel('Collection profile').selectOption('minimal')
    await add.getByLabel('Group', { exact: true }).fill('isolated')
    await add.getByLabel('Tags, comma separated', { exact: true }).fill('lab')
    assert.equal(await add.getByLabel('Process scope').count(), 0)
    assert((await add.innerText()).includes('No process inventory'))
    if (verifiedArchive) {
      // Reuse only the pinned archive staged for the first host.
      await add.getByText('Check archive · ' + verifiedArchive.name, { exact: true }).click()
      await add.getByLabel('Trusted SHA-256').fill(sha256(verifiedArchive.buffer))
      await add.getByLabel('Agent archive').setInputFiles(path.join(tmp, verifiedArchive.name))
      await add.locator('[data-archive="match"]').waitFor()
    }
    assert(await button(add, 'Create single-use grant').isDisabled())
    await add.getByRole('checkbox').check()
    const grant = await downloadGrant(page, 'lab-lily', 'minimal')
    if (!installer) await add.getByLabel('Install method').selectOption('pair')
    const commands = await add.locator('pre').innerText()
    assert(commands.includes('bluesoc-agent check -grant enroll-lab-lily.json'))
    assert(commands.includes('bluesoc-agent run -state ./device -dry-run'))
    assert(!commands.includes('-process-scope'))
    await device.enroll(grant.bytes)
    await add.locator('[data-phase="verified"]').waitFor()
    device.run(true)
    await add.locator('[data-phase="received"]').waitFor()
    assert((await add.locator('.fc-enrollment').innerText()).includes(grant.id))
    assert.equal(await button(add, 'Download grant').count(), 0)
    assert.equal(await add.locator('pre').count(), 0)
    const registered = await getDevice('lab-lily')
    assert.equal(registered.id, grant.id)
    assert.equal(registered.profile, 'minimal')
    assert.equal(registered.group, 'isolated')
    assert.deepEqual(registered.tags, ['lab'])
    assert(registered.readings.length > 0 && registered.last_process_start === '')
    console.log('Second device verified in Add server', elapsed())
  } finally {
    await page.context().close()
  }
}
const timeout = setTimeout(() => {
  for (const child of servers) child.kill('SIGTERM')
  void browser?.close()
}, 180000)
try {
  if (supplied) {
    await writeFile(binary, supplied.darwin, { mode: 0o700, flag: 'wx' })
    result.agent_sha256 = digest(supplied['bluesoc-agent'])
    result.collector_sha256 = digest(supplied['bluesoc-endpoint'])
  }
  result.linux_arch = arch
  if (x64) {
    result.agent_sha256 = digest(pair['bluesoc-agent'])
    result.collector_sha256 = digest(pair['bluesoc-endpoint'])
  }
  if (installer) {
    result.setup_sha256 = digest(installer.setup)
    result.agent_sha256 = installer.transport
    result.collector_sha256 = installer.companion
  }
  result.mode = installer ? 'verified offline setup' : supplied ? 'clean archives' : 'development'
  await mkdir(output, { recursive: true })
  await mkdir(tmp + '/primary')
  await writeFile(tmp + '/accounts', JSON.stringify(accounts), { flag: 'wx', mode: 0o600 })
  run(
    'initdb',
    '-D',
    'pg',
    '-U',
    'live_lab',
    '--auth-local=trust',
    '--auth-host=reject',
    '--encoding=UTF8',
    '--locale=C',
    '--no-instructions',
  )
  run(
    'pg_ctl',
    '-D',
    'pg',
    '-l',
    tmp + '/pg.log',
    '-o',
    "-h '' -k " + tmp + ' -p 15367 -B 2048 -N 24',
    '-w',
    'start',
  )
  started = true
  console.log('Private cluster ready', elapsed())
  primary = await boot(true)
  origin = primary.base
  replica = await boot(false)
  second = replica.base
  assert.notEqual(origin, second)
  budget()
  assert(executablePath)
  browser = await chromium.launch({
    executablePath,
    headless: true,
    timeout: 15000,
    args: ['--disable-background-networking'],
  })
  result.browser = browser.version()
  // One enrollment session closes before the two analyst screens open.
  console.log('Two UI servers and clean browser ready', elapsed())
  const manager = await screen('manager', origin)
  await grantExpiryFixture(manager, origin, result)
  const unusedID = await checkGrantAPI()
  await button(manager, 'Add server').click()
  console.log('Opening Add server', elapsed())
  const add = manager.locator('.fc-add')
  await add.getByLabel('Collection profile').selectOption('advanced')
  await add.getByLabel('Operating system').selectOption('windows')
  assert.equal(await add.getByLabel('Collection profile').inputValue(), 'minimal')
  await add.getByLabel('Collection profile').selectOption('advanced')
  assert((await add.innerText()).includes('each up to 2 MiB'))
  assert.equal(await add.getByLabel('Process scope').count(), 0)
  await add.getByLabel('Device alias').fill('windows-check')
  await add.getByLabel('Architecture').selectOption('amd64')
  const queueLimit = add.getByLabel('Offline queue (MiB)')
  assert.equal(await queueLimit.inputValue(), '8')
  await add.getByRole('checkbox').check()
  for (const invalid of ['0', '01', '65', '-1', 'a']) {
    await queueLimit.fill(invalid)
    assert.equal(await add.getByRole('checkbox').isChecked(), false)
    assert.equal(await queueLimit.getAttribute('aria-invalid'), 'true')
    assert(await button(manager, 'Create single-use grant').isDisabled())
  }
  console.log('Queue validated', elapsed())
  await queueLimit.fill('32')
  await add.getByRole('checkbox').check()
  await button(manager, 'Create single-use grant').click()
  const powershell = await add.locator('pre').innerText()
  const replacement = await add.locator('.fc-enrollment').innerText()
  assert(replacement.includes('Expected ID') && !replacement.includes(unusedID))
  assert(
    powershell.includes('bluesoc-setup.exe install') &&
      powershell.includes('bluesoc-agent.exe check -grant -'),
  )
  assert(powershell.includes('-process-scope single:$APP_PID -dry-run'))
  assert(powershell.includes(' -grant - -queue-mib 32'))
  await add.getByText('Pause, check the queue or uninstall', { exact: false }).click()
  const controls = await add.innerText()
  for (const command of ['pause', 'queue', 'resume', 'flush'])
    assert(controls.includes('bluesoc-agent.exe ' + command + ' -state .\\device'))
  assert(!powershell.includes('chmod') && !powershell.includes('token'))
  console.log('Windows instructions checked', elapsed())
  await button(manager, 'Done').click()
  await button(manager, 'Add server').click()
  await add.getByLabel('Operating system').selectOption('linux')
  await add.getByLabel('Architecture').selectOption(arch)
  await manager.getByLabel('Device alias').fill('lab-iris')
  await manager.getByLabel('Collection profile').selectOption('standard')
  await manager.getByRole('checkbox').check()
  if (verifiedArchive) {
    // A private file also covers archives beyond Playwright's in-memory file limit.
    const selected = path.join(tmp, verifiedArchive.name)
    await writeFile(selected, verifiedArchive.buffer, { mode: 0o600, flag: 'wx' })
    const checksum = sha256(verifiedArchive.buffer)
    const wrong = (checksum[0] === '0' ? '1' : '0') + checksum.slice(1)
    const disclosure = add.getByText('Build the endpoint package from source', { exact: true })
    await disclosure.click()
    assert((await add.innerText()).includes('node ops/agent/platform.mjs linux-' + arch + ' installer'))
    await disclosure.click()
    const archiveSummary = add.getByText('Check archive · ' + verifiedArchive.name, { exact: true })
    await archiveSummary.click()
    await add.getByLabel('Trusted SHA-256').fill(wrong)
    await add.getByLabel('Agent archive').setInputFiles(selected)
    await add.locator('[data-archive="mismatch"]').waitFor()
    assert(await button(manager, 'Create single-use grant').isDisabled())
    await add.getByLabel('Trusted SHA-256').fill(checksum + '  ' + verifiedArchive.name)
    await add.locator('[data-archive="match"]').waitFor()
    assert(await button(manager, 'Create single-use grant').isEnabled())
    await shot(manager, 'archive-match')
    await add.getByLabel('Architecture').selectOption(arch === 'amd64' ? 'arm64' : 'amd64')
    assert.equal(await add.getByLabel('Trusted SHA-256').inputValue(), '')
    assert.equal(await add.getByLabel('Agent archive').inputValue(), '')
    assert(await button(manager, 'Create single-use grant').isDisabled())
    await add.getByLabel('Architecture').selectOption(arch)
    await add.getByLabel('Trusted SHA-256').fill(checksum)
    await add.getByLabel('Agent archive').setInputFiles(selected)
    await add.locator('[data-archive="match"]').waitFor()
    await add.getByRole('checkbox').check()
    await archiveSummary.click()
    result.archive_sha256 = checksum
  }
  await shot(manager, 'enrollment')
  const firstGrant = await downloadGrant(manager, 'lab-iris', 'standard')
  const setup = await add.locator('pre').innerText()
  assert(setup.includes('./bluesoc-setup install -dir ./tools'))
  assert(
    setup.includes('./tools/bluesoc-agent run -state ./device -process-scope pid:$APP_PID -dry-run'),
  )
  await add.getByLabel('Install method').selectOption('pair')
  const instructions = await manager.locator('.fc-add pre').innerText()
  assert(instructions.includes('./bluesoc-agent check -grant enroll-lab-iris.json'))
  assert(instructions.includes('./bluesoc-agent run -state ./device -process-scope pid:$APP_PID'))
  if (installer) await add.getByLabel('Install method').selectOption('setup')
  const a = await devices.linux(port)
  await a.enroll(firstGrant.bytes)
  assert.equal((await getDevice('lab-iris')).id, firstGrant.id)
  await add.locator('[data-phase="verified"]').waitFor()
  a.run()
  await add.locator('[data-phase="received"]').waitFor()
  assert((await add.locator('.fc-enrollment').innerText()).includes((await getDevice('lab-iris')).id))
  assert.equal(await button(manager, 'Download grant').count(), 0)
  assert.equal(await add.locator('pre').count(), 0)
  await shot(manager, 'first-connected')
  await add.getByText('Pause, check the queue or uninstall', { exact: false }).click()
  const maintenance = await add.innerText()
  assert(maintenance.includes((installer ? './tools/' : './') + 'bluesoc-agent flush -state ./device'))
  assert.equal(maintenance.includes('./bluesoc-setup remove -dir ./tools'), Boolean(installer))
  assert(!maintenance.includes(' -grant ') && !maintenance.includes(' -dry-run'))
  await manager.context().close()
  const [one, two] = await Promise.all([screen('iris', origin), screen('lily', second)])
  await request('reader', 'tests', {}, 403)
  await request('iris', 'fleet/grants', {}, 403)
  await request('outside', 'state', undefined, 403)
  const first = await until(async () => {
    const d = await getDevice('lab-iris')
    return d?.readings.length >= 3 && d
  }, 'first device')
  // Baseline inventory and several real health samples precede the child.
  assert.equal(first.last_process_start, '')
  console.log('First device reporting', elapsed())
  const trigger = performance.now()
  await a.trigger()
  const incident = await until(
    async () =>
      (await api('state')).cases.find((c) => c.alerts.some((a) => a.rule_id === 'lab-controlled-sleep')),
    'controlled sleep case',
  )
  const alert = incident.alerts.find((a) => a.rule_id === 'lab-controlled-sleep')
  const id = alert.event_id,
    route = 'events/detail?id=' + encodeURIComponent(id)
  assert(id.startsWith(first.id + ':'))
  const detail = await api(route)
  assert.equal(digest(detail.raw), detail.event.hash)
  assert.equal(detail.event.kind, 'process_start')
  assert.equal(detail.event.attrs.name, 'sleep')
  assert.equal(detail.event.source, 'authenticated-endpoint')
  const source = JSON.parse(detail.event.attrs.original)
  assert.equal(source.kind, 'process_start')
  assert.equal(source.device_id, first.id)
  assert.equal(source.host_alias, 'lab-iris')
  assert.equal(source.observed_unix_ms, Date.parse(detail.event.ts))
  assert.equal(detail.event.attrs.original_sha256, digest(detail.event.attrs.original))
  assert.equal(
    query("SELECT encode(digest,'hex') FROM bluesoc_live.events WHERE event_id='" + id + "'"),
    detail.event.hash,
  )
  await request('outside', route, undefined, 404, origin, other)
  for (const p of [one, two]) await p.locator('[data-event-id="' + id + '"]').waitFor()
  result.trigger_to_both_ms = Math.round(performance.now() - trigger)
  assert.equal(Date.parse((await getDevice('lab-iris')).last_process_start), source.observed_unix_ms)
  await shot(one, 'live')
  await one.getByRole('link', { name: 'Original ' + id }).click()
  const fragment = new URL(one.url()).hash
  assert(fragment.startsWith('#operations?'))
  await two.goto(second + '/' + fragment)
  for (const p of [one, two]) {
    const raw = await p.getByTestId('raw-evidence').textContent()
    assert.equal(raw, detail.event.attrs.original)
    const panel = p.locator('.ops-event-detail')
    assert.equal(await panel.locator('dd').first().textContent(), id)
    assert.equal(await panel.locator('[role="status"] code').textContent(), digest(raw))
    assert.equal(await panel.locator('code').last().textContent(), detail.event.hash)
    await p.locator('.ops-event-detail').getByRole('button', { name: 'Open incident' }).waitFor()
  }
  result.shared_event_id = id
  result.shared_original_sha256 = digest(detail.event.attrs.original)
  result.shared_event_hash = detail.event.hash
  result.shared_case_id = incident.id
  await Promise.all([shot(one, 'original-first'), shot(two, 'original')])
  await Promise.all(
    [one, two].map((p) =>
      p.locator('.ops-event-detail').getByRole('button', { name: 'Open incident' }).click(),
    ),
  )
  await one.keyboard.press('Control+k')
  await one.getByLabel('Find command').fill('Detection Studio')
  await one.getByLabel('Find command').press('Enter')
  const editor = one.getByLabel('Candidate rule B')
  const active = await editor.inputValue()
  assert(active.includes('name: sleep'))
  async function compare(text) {
    await editor.fill(text)
    const preview = one.waitForResponse(
      (r) => r.url().endsWith('/api/v1/preview') && r.request().postDataJSON().rule === text,
    )
    await button(one, 'Run preview').click()
    const response = await preview
    assert.equal(response.status(), 200)
    return response.json()
  }
  const negative = await compare(active.replace('name: sleep', 'name: blue-idle'))
  assert(negative.removed.includes(id))
  assert(await button(one, 'Save regression').isDisabled())
  const candidate = active.replace('name: sleep', 'name|endswith: sleep')
  const positive = await compare(candidate)
  assert(positive.retained.includes(id))
  assert.notEqual(positive.base.digest, positive.candidate.digest)
  assert(positive.candidate.traces[id].match)
  await shot(one, 'comparison')
  await button(one, 'Save regression').click()
  const pending = one.waitForResponse(
    (r) => r.url().endsWith('/api/v1/tests') && r.request().method() === 'POST',
  )
  await button(one, 'Confirm & save').click()
  const saved = await (await pending).json()
  assert(saved.positive.includes(id))
  assert.equal(saved.rule, candidate)
  result.rule_comparison = 'negative removed, suffix retained, candidate saved and rerun'
  const testPath = 'tests/' + saved.id + '/run'
  assert((await request('lily', testPath, {}, 200, second)).pass)
  await shot(two, 'incident')
  console.log('Both analysts verified one record and regression', elapsed())
  budget()
  // Wait for the harmless process to exit before racing two edits.
  await until(
    async () => (await api('ingestion/health?recent=50')).recent.some((e) => e.kind === 'process_exit'),
    'exit',
  )
  const current = () => api('state').then((s) => s.cases.find((c) => c.id === incident.id))
  const version = (await current()).version
  const casePath = 'cases/' + incident.id
  const actors = [one, two]
  await Promise.all(
    actors.map(async (p, i) => {
      await login(p, i ? 'lily' : 'iris', i ? second : origin)
      await button(p, 'Cases').click()
      await button(p, 'Notes').click()
      await p.getByLabel('Case note', { exact: true }).fill('Controlled exercise ' + i)
    }),
  )
  const race = await Promise.all(
    actors.map(async (p) => {
      const pending = p.waitForResponse(
        (r) => r.request().method() === 'PATCH' && r.url().endsWith('/' + casePath),
      )
      await button(p, 'Save changes').click()
      const response = await pending
      assert.equal(response.request().postDataJSON().version, version)
      return response
    }),
  )
  result.edit_statuses = race.map((r) => r.status()).sort()
  assert.deepEqual(result.edit_statuses, [200, 409])
  const conflict = actors[race.findIndex((r) => r.status() === 409)]
  await conflict.getByRole('region', { name: 'Analyst notes' }).getByRole('alert').first().waitFor()
  await shot(conflict, 'conflict')
  await button(conflict, 'Refresh case').click()
  await conflict
    .getByRole('button', { name: /^Evidence v/ })
    .first()
    .click()
  await conflict.getByRole('link', { name: 'process_start · ' + id, exact: true }).waitFor()
  await shot(conflict, 'decision-evidence')
  const winner = await race.find((r) => r.ok()).json()
  assert.equal(winner.notes.length, 1)
  assert.deepEqual(
    (await request('lily', 'state', undefined, 200, second)).cases.find((c) => c.id === incident.id)
      .notes,
    winner.notes,
  )
  const historical = await api(casePath + '/replay?version=' + winner.version)
  assert(historical.events.some((e) => e.id === id))
  const b = await devices.linux(port)
  await enrollMinimal(b)
  const next = await until(async () => {
    const d = await getDevice('lab-lily')
    return d?.events > 1 && d
  }, 'second device')
  assert.notEqual(first.id, next.id)
  budget()
  await Promise.all([one, two].map((p) => button(p, 'Operations').click()))
  const start = rows(),
    from = performance.now()
  await delay(supplied || installer ? 30000 : 8000)
  const end = rows()
  const sampleMs = performance.now() - from
  const ids = query(
    'SELECT event_id FROM bluesoc_live.events WHERE position>' +
      start +
      ' AND position<=' +
      end +
      ' ORDER BY position',
  ).split('\n')
  assert.equal(ids.length, end - start)
  for (const d of [first, next]) assert(ids.some((i) => i.startsWith(d.id + ':')))
  await delay(1200)
  const values = []
  for (const p of [one, two]) {
    const timings = await p.evaluate(() => window.latency)
    const missing = ids.filter((i) => !Object.hasOwn(timings, i))
    assert.equal(missing.length, 0, 'missing events in browser')
    values.push(...ids.map((i) => timings[i]))
  }
  result.network_window = {
    events: ids.length,
    duration_ms: Math.round(sampleMs),
    eps: Number(((ids.length * 1000) / sampleMs).toFixed(3)),
    missing: 0,
    ingest_to_render_ms: distribution(values),
  }
  console.log('Two live browsers', result.network_window)
  await shot(two, 'two-devices')
  await two.keyboard.press('Control+k')
  await two.getByLabel('Find command').fill('Переключить на русский')
  await two.getByLabel('Find command').press('Enter')
  await two.getByRole('link', { name: 'Оригинал ' + ids.at(-1), exact: true }).click()
  await two.getByTestId('raw-evidence').waitFor()
  await shot(two, 'original-ru')
  await button(two, 'Закрыть сведения').click()
  result.device_resources = await Promise.all(
    [a, b].map(async (d) => {
      const raw = await d.exec([
        'sh',
        '-c',
        'cat /sys/fs/cgroup/memory.peak; grep ^usage_usec /sys/fs/cgroup/cpu.stat; du -sk /tmp/device',
      ])
      const [memory, cpu, disk] = raw.split('\n')
      return {
        peak_bytes: Number(memory),
        cpu_usec: Number(cpu.split(' ')[1]),
        device_kib: Number(disk.split(/\s/)[0]),
      }
    }),
  )
  a.pause()
  await delay(2200)
  await a.pauseAgent()
  const queued = await a.queue()
  assert(queued.paused && !queued.approximate && queued.pending_records > 0)
  const spool = (await a.exec(['cat', '/tmp/device/collector/spool.jsonl'])).split('\n')
  const pendingRows = spool.filter((raw) => JSON.parse(raw).sequence > queued.acknowledged_through)
  assert.equal(pendingRows.length, queued.pending_records)
  result.queue = queued.pending_records
  const before = await getDevice('lab-iris')
  await stop(primary)
  primary = await boot(true, new URL(origin).port)
  assert.equal(primary.base, origin)
  a.resume()
  // Reconnect the relay while the agent remains locally paused. Neither
  // sending pending rows nor appending a verification row is permitted.
  await a.exec(a.command('flush'), undefined, false)
  await a.exec(a.command('verify'), undefined, false)
  assert.deepEqual(await a.queue(), queued)
  assert.equal((await getDevice('lab-iris')).events, before.events)
  assert.match(await a.exec(a.command('resume')), /No program started/)
  assert.deepEqual(await a.queue(), { ...queued, paused: false })
  result.local_pause_verified = true
  await a.exec(a.command('flush'))
  const after = await getDevice('lab-iris')
  assert(after.events > before.events)
  const drained = await a.queue()
  result.drained = drained.pending_records
  assert.equal(result.drained, 0)
  assert.equal(drained.acknowledged_through, JSON.parse(pendingRows.at(-1)).sequence)
  for (const raw of pendingRows) {
    const eventId = first.id + ':' + JSON.parse(raw).sequence
    const delivered = await api('events/detail?id=' + encodeURIComponent(eventId))
    assert.equal(delivered.event.id, eventId)
    assert.equal(delivered.event.attrs.original_sha256, digest(raw))
  }
  await a.exec(['sh', '-c', 'printf "0\\n" > /tmp/device/collector/ack'])
  const replay = await a.exec(a.command('flush'))
  result.duplicates = Number(replay.match(/0 new, ([1-9][0-9]*) duplicates/)?.[1])
  assert.equal(result.duplicates, spool.length)
  assert.deepEqual(await a.queue(), drained)
  assert.equal((await getDevice('lab-iris')).events, after.events)
  assert.equal(
    (await api('state')).cases.filter((c) => c.alerts.some((x) => x.event_id === id)).length,
    1,
  )
  assert.deepEqual(await api(casePath + '/replay?version=' + winner.version), historical)
  await a.exec(a.command('rotate'))
  await a.exec(a.command('run', '-dry-run', '-process-scope', 'pid:1'))
  a.run()
  await until(async () => (await getDevice('lab-iris')).events > after.events, 'rotated collector')
  await a.stop()
  await until(async () => await one.locator('.ops-stream').count(), 'resumed UI')
  const member = (await api('team/grants')).find((m) => m.actor === 'iris')
  await api('team/grants', {
    actor: 'iris',
    role: 'revoked',
    revision: member.revision,
    reason: 'End synthetic exercise',
  })
  await one
    .getByRole('alert')
    .filter({ hasText: /access was revoked/ })
    .waitFor()
  assert.equal(await one.locator('[data-event-id]').count(), 0)
  await request(
    'iris',
    'live?after=' + encodeURIComponent((await api('ingestion/health')).cursor),
    undefined,
    403,
  )
  await request('iris', route, undefined, 403)
  await shot(one, 'access-revoked')
  const receipt = async (device, identity, process) => {
    await device.exec(device.command('flush'))
    const queue = await device.queue()
    assert(!queue.approximate && !queue.paused && queue.pending_records === 0)
    return { id: identity.id, alias: identity.alias, process, ack: queue.acknowledged_through }
  }
  const firstReceipt = await receipt(a, first, true)
  const beforeRevoke = (await getDevice('lab-iris')).events
  await api('fleet/revoke', { id: first.id })
  const denied = async (device, accepted, previous) => {
    await device.exec(device.command('verify'), undefined, false)
    const status = await device.queue()
    assert.equal(status.acknowledged_through, accepted.ack)
    assert(status.pending_records > 0)
    const current = await getDevice(accepted.alias)
    assert(current.revoked)
    assert.equal(current.events, previous)
  }
  await denied(a, firstReceipt, beforeRevoke)
  const old = (await getDevice('lab-lily')).events
  await until(async () => (await getDevice('lab-lily')).events > old, 'unaffected second device')
  const latest = (await api('ingestion/health?recent=50')).recent.find((e) =>
    e.id.startsWith(next.id + ':'),
  )
  await two.locator('[data-event-id="' + latest.id + '"]').waitFor()
  assert.deepEqual(await request('lily', route, undefined, 200, second), detail)
  await b.stop()
  const receipts = [firstReceipt, await receipt(b, next, false)]
  // Sample the Fleet cards only after the timed two-analyst interval and
  // after both queues stop changing. A revoked device keeps its evidence.
  await Promise.all([one.context().close(), two.context().close()])
  const directory = await screen('manager', origin)
  for (const [alias, kind] of [
    ['lab-iris', 'process-start'],
    ['lab-lily', 'heartbeat'],
  ]) {
    const latest = await getDevice(alias)
    const card = directory.locator('[data-device="' + alias + '"]')
    const summary = card.locator('[data-fleet-observation="' + kind + '"]')
    await summary.waitFor()
    const stamp = (field) => summary.locator('[data-fleet-' + field + '] time').getAttribute('datetime')
    assert.equal(await stamp('heartbeat'), latest.readings.at(-1).ts)
    assert.equal(await stamp('last-record'), latest.last_event)
    if (kind === 'process-start') {
      await card.locator('.fc-status.revoked').waitFor()
      assert.equal(await stamp('started'), latest.last_process_start)
      assert.equal(Date.parse(latest.last_process_start), source.observed_unix_ms)
    } else {
      assert.equal(latest.last_process_start, '')
      assert.equal(await summary.locator('[data-fleet-started] time').count(), 0)
    }
  }
  result.process_vs_heartbeat = true
  await shot(directory, 'process-and-heartbeat')
  await browser.close()
  browser = undefined
  budget()
  const scan = () =>
    digest(
      query("SELECT position,event_id,encode(digest,'hex') FROM bluesoc_live.events ORDER BY position"),
    )
  const prefix = scan()
  const rejected = await request('lily', 'ingestion/health?recent=101', undefined, 400)
  assert.equal(rejected, undefined)
  const count = rows()
  assert.equal(count, (await api('state')).count)
  await stop(replica)
  await stop(primary)
  const reconcile = () => checkLedger(query, tmp + '/' + place + '/projection.db', ws, receipts)
  result.verified_before_restore = reconcile()
  assert.equal(result.verified_before_restore, count)
  console.log('Restart, replay, access and device revocation verified', elapsed())
  // Consistent, stopped copy. No production databases are accepted by this exercise.
  run('pg_dump', ...pgArgs, '-Fc', '-f', tmp + '/team.dump', db)
  run('createdb', ...pgArgs, 'restored')
  run('pg_restore', ...pgArgs, '-d', 'restored', '--exit-on-error', tmp + '/team.dump')
  await cp(tmp + '/primary', tmp + '/copy', { recursive: true })
  db = 'restored'
  place = 'copy'
  primary = await boot(true)
  origin = primary.base
  assert.equal(rows(), count)
  assert.equal(scan(), prefix)
  assert.equal((await api('state')).count, count)
  assert.deepEqual(await api(route), detail)
  assert.deepEqual((await current()).notes, winner.notes)
  assert((await request('lily', testPath, {})).pass)
  assert.equal((await getDevice('lab-iris')).revoked, true)
  assert.equal((await getDevice('lab-lily')).revoked, false)
  await request('iris', 'state', undefined, 403)
  result.verified_after_restore = reconcile()
  assert.equal(result.verified_after_restore, count)
  await denied(a, firstReceipt, beforeRevoke)
  await b.exec(b.command('verify'))
  assert.equal(rows(), count + 1)
  const lastReceipt = await receipt(b, next, false)
  const secondCount = (await getDevice('lab-lily')).events
  await api('fleet/revoke', { id: next.id })
  await denied(b, lastReceipt, secondCount)
  assert.equal(rows(), count + 1)
  result.revoked_devices = 2
  if (installer) {
    await a.remove()
    await b.remove()
    result.removed_installations = 2
  }
  assert.deepEqual(await api(route), detail)
  assert.deepEqual((await current()).notes, winner.notes)
  budget()
  assert.deepEqual(errors, [])
  Object.assign(result, {
    duration_ms: elapsed(),
    events_at_restore: count,
    errors: errors.length,
    server_sha256: digest(await readFile(binary)),
    status: 'PASS',
  })
  await writeFile(output + '/timings.json', JSON.stringify(result, null, 2))
  console.log('PASS', result)
} catch (error) {
  console.error('Team exercise failed', elapsed(), error.name)
  if (started && primary) {
    try {
      console.error(
        'Journal state',
        query('SELECT head,published FROM bluesoc_live.workspaces'),
        query(
          "SELECT convert_from(raw,'UTF8')::jsonb->>'kind' FROM bluesoc_live.events ORDER BY position DESC LIMIT 10",
        ),
      )
      console.error(
        'PG errors',
        (await readFile(tmp + '/pg.log', 'utf8'))
          .split('\n')
          .filter((l) => l.includes('ERROR:'))
          .slice(-3),
      )
      for (const d of devices.clients) console.error('Device', d.logs().slice(-240))
    } catch {}
  }
  throw error
} finally {
  clearTimeout(timeout)
  await browser?.close()
  await devices.close()
  for (const child of servers) await stop({ child })
  if (started) run('pg_ctl', '-D', 'pg', '-m', 'fast', '-w', 'stop')
  await rm(tmp, { recursive: true, force: true })
}
