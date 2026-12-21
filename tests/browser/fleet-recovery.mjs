// Build the test peer with "go build -o <peer> ./tests/fleetlab/recovery".
// Run "node tests/browser/fleet-recovery.mjs <Lite server> <peer>".
// No installed agent, collector, personal browser profile or model is involved.
// Both grants come from the UI. Only the interruption and audit fault are injected.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { constants, existsSync } from 'node:fs'
import { lstat, mkdir, mkdtemp, open, realpath, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright-core'

process.umask(0o077)
const workspace = 'fleet-recovery'
const alias = 'recovery-fixture'
const tags = [
  'zone,a',
  'зона,восток',
  'отдел "Север"',
  ...Array.from({ length: 13 }, (_, i) => 'узел-' + (i + 1)),
]
const row = ['"zone,a"', '"зона,восток"', '"отдел ""Север"""', ...tags.slice(3)].join(', ')
const firstGroup = 'Подготовка'
const withAudit = 'Склад'
const withoutAudit = 'Северный склад'
const expectedID = /^[a-f0-9]{32}$/
const started = performance.now()
const elapsed = () => Math.round(performance.now() - started)
const deadline = 70000
let stageStarted = 0
const proof = {
  started_at: new Date().toISOString(),
  node: process.version,
  status: 'FAIL',
  stage: 'prerequisites',
  stage_duration_ms: {},
  real: {},
  synthetic: {
    device: 'test peer using the Go Fleet client, no agent process or host collector',
    telemetry: ['connection_test', 'endpoint_health'],
    faults: ['aborted active-alias request in Playwright', 'disposable SQLite audit insert refused'],
    mocked_api_responses: 0,
  },
}
function mark(stage) {
  const now = elapsed()
  proof.stage_duration_ms[proof.stage] = now - stageStarted
  stageStarted = now
  proof.stage = stage
}
let lab, browser, server, peer, db, base, receiver, expired
let blocked = 0
let browserErrors = 0
let grantPosts = 0
let changes = 0
let offline = false
let aborted = 0
const button = (root, name) => root.getByRole('button', { name, exact: true })
const field = (root, name) => root.getByLabel(name, { exact: true })
const phase = (panel, stage) => panel.locator('[data-phase="' + stage + '"]').waitFor()

async function until(check, limit = 6500) {
  const stop = elapsed() + limit
  while (!expired && elapsed() < stop) {
    if (check()) return
    await delay(40)
  }
  throw Error('deadline')
}

// Run copies in the disposable directory. All diagnostics below use fixed
// step names. No URL, grant, certificate, device ID or exception is printed.
async function copyBinary(source, name) {
  const f = await open(source, constants.O_RDONLY | constants.O_NOFOLLOW)
  try {
    const st = await f.stat()
    assert(st.isFile() && st.size > 0 && st.size <= 96 * 1024 * 1024 && st.mode & 0o100)
    const bytes = await f.readFile()
    assert.equal(bytes.length, st.size)
    // Catch an accidentally supplied agent or collector before execution.
    // These program markers are not an authenticity or signature check.
    if (name === 'bluesoc') {
      assert(bytes.includes('bluesoc/internal/app') && bytes.includes('Blue SOC %s · http://%s'))
    } else {
      assert(bytes.includes('bluesoc/internal/fleet') && bytes.includes('BLUE_SOC_RECOVERY_PORT'))
    }
    const executable = path.join(lab, name)
    await writeFile(executable, bytes, { flag: 'wx', mode: 0o700 })
    return { executable, sha256: createHash('sha256').update(bytes).digest('hex') }
  } finally {
    await f.close()
  }
}

function launch(binary, args, port) {
  assert(!expired)
  const p = spawn(binary, args, {
    cwd: lab,
    env: {
      HOME: lab,
      TMPDIR: lab,
      PATH: '/nonexistent',
      XDG_CONFIG_HOME: lab,
      ...(port ? { BLUE_SOC_RECOVERY_PORT: port } : {}),
    },
    stdio: [port ? 'pipe' : 'ignore', 'pipe', 'ignore'],
    timeout: port ? 51000 : deadline,
    killSignal: 'SIGKILL',
  })
  const child = { p, output: '', error: false }
  p.on('error', () => {
    child.error = true
  })
  p.stdin?.on('error', () => {
    child.error = true
  })
  p.stdout.setEncoding('utf8')
  p.stdout.on('data', (chunk) => {
    if (child.output.length + chunk.length > 8192) child.error = true
    else child.output += chunk
  })
  child.closed = new Promise((resolve) => p.once('close', (code) => resolve(code)))
  return child
}

const alive = ({ p, error }) => !error && p.exitCode === null && p.signalCode === null
async function shutdown(child) {
  if (!child) return
  if (alive(child)) child.p.kill('SIGTERM')
  const force = setTimeout(() => child.p.kill('SIGKILL'), 5500)
  try {
    return await child.closed
  } finally {
    clearTimeout(force)
  }
}

async function get(route) {
  assert(alive(server))
  const r = await fetch(base + '/api/v1/' + route, {
    signal: AbortSignal.timeout(3500),
    redirect: 'error',
    headers: { Origin: base, 'X-Workspace': workspace },
  })
  assert.equal(r.status, 200)
  return r.json()
}

async function fleet() {
  const body = await get('fleet')
  assert(body.workspace === workspace && body.origin === receiver)
  return body.devices
}

async function checkRegistry(id, group, events) {
  const devices = await fleet()
  assert.equal(devices.length, 1)
  const [device] = devices
  assert(device.id === id && device.alias === alias && !device.revoked)
  assert.equal(device.group, group)
  assert.deepEqual(device.tags, tags)
  assert.equal(device.events, events)
  return device
}

async function start(serverBinary, browserPath) {
  server = launch(serverBinary, [
    'start',
    '-home',
    './private',
    '-fleet-workspace',
    workspace,
    '-fleet-listen',
    '127.0.0.1:0',
  ])
  await until(() => {
    assert(alive(server))
    base = server.output.match(/Blue SOC Lite · (http:\/\/127\.0\.0\.1:\d+)\/#start/)?.[1]
    receiver = server.output.match(/Fleet receiver · (https:\/\/127\.0\.0\.1:\d+) · fleet-recovery/)?.[1]
    return base && receiver
  }, 9000)
  assert((await fleet()).length === 0)
  const dbPath = path.join(lab, 'private', 'evidence.db')
  const st = await lstat(dbPath)
  assert(st.isFile() && st.nlink === 1 && (await realpath(dbPath)) === dbPath)
  db = new DatabaseSync(dbPath)
  db.exec('PRAGMA busy_timeout=2000')
  const home = path.join(lab, 'browser')
  await mkdir(home, { mode: 0o700 })
  browser = await chromium.launch({
    executablePath: browserPath,
    headless: true,
    timeout: 12000,
    env: { HOME: home, TMPDIR: lab, XDG_CONFIG_HOME: home, XDG_CACHE_HOME: home, PATH: '/usr/bin:/bin' },
    args: [
      '--disable-background-networking',
      '--disable-sync',
      '--no-first-run',
      '--no-proxy-server',
      '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',
    ],
  })
  proof.chromium = browser.version()
}

async function issue(second) {
  const context = await browser.newContext({
    viewport: { width: 1440, height: 960 },
    locale: 'en-US',
    serviceWorkers: 'block',
    acceptDownloads: false,
  })
  await context.route('**/*', (route) => {
    const r = route.request(),
      u = new URL(r.url())
    if (u.origin !== base) {
      blocked++
      return route.abort()
    }
    if (r.method() === 'POST') {
      if (u.pathname === '/api/v1/fleet/grants') grantPosts++
      if (u.pathname === '/api/v1/fleet/update') changes++
    }
    if (
      second &&
      offline &&
      r.method() === 'GET' &&
      u.pathname === '/api/v1/fleet' &&
      u.searchParams.get('active_alias') === alias
    ) {
      aborted++
      return route.abort('internetdisconnected')
    }
    return route.continue()
  })
  const page = await context.newPage()
  page.on('pageerror', () => browserErrors++)
  page.setDefaultTimeout(6500)
  await page.goto(base + '/#start', { waitUntil: 'domcontentloaded' })
  await button(page, 'Connect a server').click()
  await button(page, 'Add server').click()
  const panel = page.locator('.fc-add')
  await field(panel, 'Device alias').fill(alias)
  await field(panel, 'Group').fill(firstGroup)
  await field(panel, 'Tags, comma separated').fill(row)
  await panel.getByRole('checkbox').check()
  const [response] = await Promise.all([
    page.waitForResponse(base + '/api/v1/fleet/grants'),
    button(panel, 'Create single-use grant').click(),
  ])
  assert.equal(response.status(), 200)
  const spec = response.request().postDataJSON()
  assert.deepEqual(spec, {
    alias,
    os: 'linux',
    arch: 'arm64',
    profile: 'minimal',
    group: firstGroup,
    tags,
  })
  const grant = await response.json()
  assert(
    grant.origin === receiver &&
      expectedID.test(grant.expected_device_id) &&
      /^[0-9a-f]{64}$/.test(grant.token),
  )
  await phase(panel, 'waiting')
  await button(panel, 'Download grant').waitFor()
  assert((await panel.locator('.fc-enrollment').innerText()).includes(grant.expected_device_id))
  assert(!(await panel.innerText()).includes(grant.token))
  return { page, panel, grant }
}

async function enrollment(helper, old, current) {
  const { page, panel, grant } = current
  const id = grant.expected_device_id
  assert(old.grant.expected_device_id !== id && old.grant.ca_pem === grant.ca_pem)
  assert.equal(grantPosts, 2)
  await panel.getByLabel('Install method').selectOption('pair')
  mark('redeem_replacement')
  peer = launch(helper, [], new URL(receiver).port)
  peer.p.stdin.write(JSON.stringify({ old: old.grant, current: grant }) + '\n')
  await until(() => {
    assert(alive(peer))
    return peer.output === 'enrolled\n'
  })
  await Promise.all([phase(old.panel, 'lost'), phase(panel, 'enrolled')])
  const lost = await old.panel.innerText()
  assert(lost.includes(old.grant.expected_device_id) && !lost.includes(id))
  assert.equal(await old.panel.locator('pre').count(), 0)
  assert.equal(await button(old.panel, 'Download grant').count(), 0)
  assert.equal(await button(old.panel, 'Open live monitor').count(), 0)
  assert((await panel.locator('.fc-enrollment').innerText()).includes(id))
  await checkRegistry(id, firstGroup, 0)
  await old.page.context().close()
  proof.real.replacement = {
    grants: 2,
    previous_denied: true,
    previous_panel: 'lost',
    current_panel: 'enrolled',
    tls_registration: true,
  }

  mark('authenticated_marker')
  peer.p.stdin.write('verify\n')
  await until(() => {
    assert(alive(peer))
    return peer.output === 'enrolled\nverify\n'
  })
  await phase(panel, 'verified')
  const marker = await checkRegistry(id, firstGroup, 1)
  assert(marker.verified_at && !marker.readings.length)
  mark('status_interrupt')
  offline = true
  await phase(panel, 'reconnecting')
  await button(panel, 'Check status now').waitFor()
  assert.equal(await button(panel, 'Download grant').count(), 0)
  assert.equal(await panel.locator('pre').count(), 0)
  assert((await panel.locator('.fc-enrollment').innerText()).includes(id))
  await button(page, 'Переключить на русский').click()
  await panel.getByText(/Связь прервалась/).waitFor()
  const retry = button(panel, 'Проверить сейчас')
  await retry.waitFor()
  await until(() => aborted >= 2)
  assert.equal(grantPosts, 2)
  assert.equal(await button(panel, 'Скачать файл регистрации').count(), 0)
  mark('status_restored')
  offline = false
  await retry.click()
  await phase(panel, 'verified')
  assert.equal(await panel.getByLabel('Способ установки').inputValue(), 'pair')
  const script = await panel.locator('pre').innerText()
  assert(script.includes('./bluesoc-agent run') && !/enroll|install|-grant/.test(script))
  assert.equal(await button(panel, 'Скачать файл регистрации').count(), 0)
  assert.equal(grantPosts, 2)
  proof.real.recovery = {
    aborted_status_gets: aborted,
    automatic_retry: true,
    manual_check: true,
    installer_choice_preserved: true,
    grant_visible_again: false,
  }

  mark('authenticated_health')
  peer.p.stdin.end('health\n')
  assert.equal(await peer.closed, 0)
  assert.equal(peer.output, 'enrolled\nverify\nhealth\n')
  await phase(panel, 'received')
  assert((await panel.locator('.fc-enrollment').innerText()).includes(id))
  assert.equal(await panel.locator('pre').count(), 0)
  assert.equal(await button(panel, 'Скачать файл регистрации').count(), 0)
  await panel.getByText(/Пауза, очередь и удаление/).click()
  const maintained = await panel.innerText()
  for (const command of ['pause', 'queue', 'resume', 'flush']) {
    assert(maintained.includes('./bluesoc-agent ' + command + ' -state ./device'))
  }
  assert(!/bluesoc-setup|\.\/tools\/| -grant | -dry-run/.test(maintained))
  assert(maintained.includes('pending_records = 0') && maintained.includes('approximate = false'))
  await button(panel, 'Открыть монитор').waitFor()
  const device = await checkRegistry(id, firstGroup, 2)
  assert(device.verified_at && device.status === 'online' && device.readings.length === 1)
  const state = await get('state')
  assert(state.profile === 'lite' && state.workspace === workspace && state.count === 2)
  for (const [i, kind] of proof.synthetic.telemetry.entries()) {
    const key = id + ':' + (i + 1)
    const { event } = await get('events/detail?id=' + encodeURIComponent(key))
    assert(event.id === key && event.workspace === workspace && event.kind === kind)
    assert(event.attrs.device_id === id && event.host === alias)
  }
  await button(panel, 'Готово').click()
  proof.real.mutual_tls = {
    accepted: device.events,
    health_samples: device.readings.length,
    verified: true,
    event_identities_checked: state.count,
  }
}

function auditCount() {
  return Number(
    db.prepare("SELECT count(*) AS n FROM audit WHERE w=? AND action='fleet/update'").get(workspace).n,
  )
}

async function edit({ page, grant }) {
  mark('group_only')
  const id = grant.expected_device_id
  const card = page.locator('[data-device="' + alias + '"]')
  await card.getByText('Сертификат и управление', { exact: true }).click()
  const group = field(card, 'Группа')
  const list = field(card, 'Метки через запятую')
  const update = async (name, status) => {
    assert.equal(await list.inputValue(), row)
    await group.fill(name)
    const [reply] = await Promise.all([
      page.waitForResponse(base + '/api/v1/fleet/update'),
      button(card, 'Сохранить').click(),
    ])
    assert.equal(reply.status(), status)
    assert.deepEqual(reply.request().postDataJSON(), { id, group: name, tags })
    const body = await reply.json()
    if (status === 503) {
      assert.deepEqual(Object.keys(body).sort(), ['code', 'error'])
      assert.equal(body.code, 'device_audit_unavailable')
      assert(!JSON.stringify(body).includes('fixture audit refusal'))
      await page.getByText(/Реестр уже изменён/).waitFor()
      assert(!(await page.locator('.fc-root').innerText()).includes('fixture audit refusal'))
    } else {
      assert(body.ok)
      await page.getByText('Изменения сохранены', { exact: true }).waitFor()
    }
    await checkRegistry(id, name, 2)
    await card.getByText([name, ...tags].join(' · '), { exact: true }).waitFor()
    assert.equal(await list.inputValue(), row)
  }
  assert.equal(auditCount(), 0)
  await update(withAudit, 200)
  assert.equal(auditCount(), 1)
  mark('committed_change_audit_refused')
  // Only the freshly created Lite database can be reached by this connection.
  db.exec(
    "CREATE TRIGGER synthetic_refusal BEFORE INSERT ON audit WHEN NEW.w='fleet-recovery' AND NEW.action='fleet/update' BEGIN SELECT RAISE(ABORT,'fixture audit refusal'); END;",
  )
  try {
    await update(withoutAudit, 503)
    assert.equal(auditCount(), 1)
  } finally {
    db.exec('DROP TRIGGER synthetic_refusal')
  }
  assert.equal(changes, 2)
  proof.real.labels = {
    tags: tags.length,
    embedded_comma: true,
    embedded_quotes: true,
    cyrillic: true,
    unchanged_across_group_edits: true,
  }
  proof.real.audit = {
    responses: [200, 503],
    code: 'device_audit_unavailable',
    updates_committed: changes,
    entries: auditCount(),
    registry_rechecked: true,
  }
}

function interrupt() {
  expired = true
  for (const child of [peer, server]) if (child && alive(child)) child.p.kill('SIGKILL')
  browser?.close().catch(() => {})
}
function failure(error) {
  proof.status = 'FAIL'
  proof.failure ??= {
    stage: proof.stage,
    category: ['AssertionError', 'TimeoutError'].includes(error?.name) ? error.name : 'execution',
    lines: [...String(error?.stack || '').matchAll(/fleet-recovery\.mjs:(\d+):\d+/g)]
      .slice(0, 5)
      .map((m) => Number(m[1])),
  }
}
const watchdog = setTimeout(interrupt, deadline)
for (const signal of ['SIGTERM', 'SIGINT', 'SIGHUP']) process.once(signal, interrupt)
try {
  assert.equal(process.argv.length, 4)
  const [, , lite, helper] = process.argv
  const browserPath = [
    process.env.BROWSER_PATH,
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find((file) => file && path.isAbsolute(file) && existsSync(file))
  assert(browserPath)
  // Chromium creates Unix sockets under this directory. Leave room for its
  // internal socket names on macOS, where the full pathname is limited.
  const scratch = process.platform === 'darwin' ? '/tmp' : tmpdir()
  lab = await realpath(await mkdtemp(path.join(scratch, 'soc-recovery-')))
  const application = await copyBinary(lite, 'bluesoc')
  const client = await copyBinary(helper, 'peer')
  proof.server_sha256 = application.sha256
  proof.peer_sha256 = client.sha256
  mark('start_disposable_lite')
  await start(application.executable, browserPath)
  mark('first_grant')
  const previous = await issue(false)
  mark('reissue_in_second_window')
  const current = await issue(true)
  await enrollment(client.executable, previous, current)
  await edit(current)
  assert.equal(blocked, 0)
  assert.equal(browserErrors, 0)
  assert.equal(grantPosts, 2)
  proof.status = 'PASS'
} catch (error) {
  failure(error)
} finally {
  mark('cleanup')
  try {
    db?.close()
  } catch (error) {
    failure(error)
  }
  try {
    await browser?.close()
  } catch (error) {
    failure(error)
  }
  try {
    const [peerExit, serverExit] = await Promise.all([shutdown(peer), shutdown(server)])
    proof.peer_exit = peerExit
    proof.server_exit = serverExit
    if (proof.status === 'PASS') {
      assert.equal(serverExit, 0)
      assert.equal(peerExit, 0)
      assert(!expired)
    }
  } catch (error) {
    failure(error)
  }
  if (lab) {
    try {
      await rm(lab, { recursive: true, force: true, maxRetries: 2 })
      proof.cleaned = !existsSync(lab)
      assert(proof.cleaned)
    } catch (error) {
      failure(error)
    }
  }
  clearTimeout(watchdog)
  mark('done')
  proof.blocked_requests = blocked
  proof.browser_errors = browserErrors
  proof.total_ms = elapsed()
  console.log(JSON.stringify(proof))
  if (proof.status !== 'PASS') process.exitCode = 1
}
