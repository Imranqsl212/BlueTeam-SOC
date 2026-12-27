// Run independently from timing and gateway acceptance. No synthetic
// health rows are imported. The two applications answer on real loopback
// listeners at the normal monitor interval, without an open console.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, renameSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { Lab } from '../../ops/protection/runtime.mjs'
import { until } from '../../ops/protection/processes.mjs'
import { api, createService, configure, shop, notices } from './client.mjs'
import { realRead } from './journey.mjs'
import { browse, singleConnection, withBrowser } from './browser.mjs'
import { revision } from './revision.mjs'

process.umask(0o077)
const lab = new Lab({ team: true })
const clock = performance.now()
const elapsed = () => Math.round(performance.now() - clock)
const result = {
  profile: 'private-readiness-v1',
  status: 'FAIL',
  source: { start: revision() },
  system: [process.platform, process.arch],
  sha256: Object.fromEntries(
    Object.entries(lab.commands).map(([name, path]) => [
      name,
      createHash('sha256').update(readFileSync(path)).digest('hex'),
    ]),
  ),
  interval_seconds: 30,
  samples: [],
  cleaned: false,
}
const send = api.bind(null, lab)
let phase = 'start'
const mark = (name) => {
  phase = name
  process.stderr.write(name + ' at ' + elapsed() + ' ms\n')
}
async function check(detail, outcome, code, failures) {
  const data = await until(
    async () => {
      const d = await detail(shop)
      if (d.service.availability?.status === outcome && d.service.availability.failures === failures)
        return d
      await delay(500)
    },
    'local readiness response',
    44000,
  )
  const v = data.service.availability
  assert.equal(v.http_status, code)
  assert.equal(v.interval_seconds, 30)
  assert.equal(v.source_id, 'readiness')
  assert.equal(v.reason, outcome === 'up' ? '' : 'http')
  assert.ok(
    outcome === 'up' ? v.checked_at === v.last_ok_at : v.last_ok_at && v.checked_at > v.last_ok_at,
  )
  assert.equal(data.service.sources.length, 1)
  assert.equal(data.service.sources[0].status, 'healthy')
  assert.equal(data.traffic.requests, 0)
  assert.notEqual(data.service.status, 'healthy')
  assert.equal(data.service.last_at, '')
  result.samples.push({
    at_ms: elapsed(),
    status: v.status,
    http: v.http_status,
    latency_ms: v.latency_ms,
    failures: v.failures,
    cases: data.cases.length,
    traffic: data.traffic.requests,
  })
  return data
}
// Exercise the real Team UI at the boundaries of the test. Close the
// last page before waiting for failures, restart, or channel receipts.
async function connectFromBrowser() {
  await browse(
    lab,
    'admin',
    async ({ button, label, page, service }) => {
      await button('Add local check').click()
      const mode = service.getByRole('radio', { name: /Local application check/ })
      assert.ok(await mode.isChecked())
      await button('Review connection').click()
      await service.getByText('X-Blue-SOC-Service: svc-lab/shop/production').waitFor()
      assert.equal(await label('Source ID').inputValue(), 'readiness')
      assert.equal(await label('Resource alias').inputValue(), 'app')
      const add = button('Connect sources')
      await service.getByLabel(/I have permission/).check()
      assert.ok(await add.isDisabled())
      assert.equal((await api(lab)(shop)).service.sources.length, 0)
      assert.equal(await service.locator('input[type="url"], input[type="file"]').count(), 0)
      await service.getByLabel(/I authorize the recurring/).check()
      await singleConnection(page, 'shop', async () => {
        await add.click()
        await service.getByRole('article', { name: 'readiness', exact: true }).waitFor()
      })
      assert.equal(await button('Send test request').count(), 0)
    },
    { id: 'shop' },
  )
}

async function inspectFromBrowser(browser, recovered) {
  await browse(
    lab,
    'viewer',
    async ({ button, service }) => {
      mark(recovered ? 'recovered status card' : 'failure status card')
      const card = service.getByRole('region', { name: 'Local availability' })
      await card
        .getByText(recovered ? 'Application ready' : 'Readiness check failed', { exact: true })
        .waitFor()
      await card.getByText(recovered ? /HTTP 200/ : /HTTP 503.*Consecutive failures 2/).waitFor()
      assert.deepEqual(await service.locator('.svc-metrics dd').allTextContents(), Array(5).fill('—'))
      assert.equal(await service.locator('.svc-chart').count(), 0)
      assert.equal(await button('Add local check').count(), 0)
      mark(recovered ? 'recovered observations' : 'failure observations')
      await button('Check results', card).click()
      const rows = service.locator('.svc-records li')
      const expected = recovered ? [200, 503, 503, 200] : [503, 503, 200]
      await rows.nth(expected.length - 1).waitFor()
      assert.equal(await rows.count(), expected.length)
      for (const [i, code] of expected.entries()) {
        assert.ok((await rows.nth(i).innerText()).includes('· ' + code))
      }
      await rows.first().getByRole('button').first().click()
      const context = service.locator('.svc-context .svc-values')
      await context.waitFor()
      assert.doesNotMatch(await context.innerText(), /healthz|127\.0\.0\.1/)
    },
    { id: 'shop', browser },
  )
}

const stop = () => {
  process.exitCode = 1
  void lab.close().catch(() => {})
}
process.once('SIGINT', stop)
process.once('SIGTERM', stop)

try {
  await lab.start()
  const admin = send()
  const observed = []
  let separate = 0
  for (const [id, server] of lab.apps) {
    server.prependListener('request', (req) => {
      if (req.url !== '/healthz') return
      if (id === 'shop') observed.push({ at: elapsed(), method: req.method })
      else separate++
    })
  }
  mark('register')
  await createService(lab, 'shop', [])
  await createService(lab, 'second', [])
  const source = shop + '/sources'
  const monitor = source + '/readiness'
  const selection = {
    id: 'readiness',
    resource: 'app',
    format: 'availability',
    mode: 'live',
    trusted_request_id: false,
    confirm_local_check: true,
  }
  await send('analyst')(source, selection, 403)
  await send('viewer')(source, selection, 403)
  await send('approver')(source, selection, 403)
  await send('other', 'svc-lab')(source, selection, 403)
  await admin(source, { ...selection, mode: 'import' }, 400)
  await admin(source, { ...selection, confirm_local_check: false }, 400)
  await admin(source, { ...selection, port: lab.ports.second }, 400)
  await configure(lab)
  const before = await realRead(lab, 'second', '/api/orders')
  assert.equal(before.status, 200)
  assert.equal(observed.length, 0)
  mark('explicit approval in browser')
  await connectFromBrowser()
  mark('first local response')
  const live = await check(admin, 'up', 200, 0)
  assert.equal(live.cases.length, 0)
  // This private application deliberately fails readiness if its own log
  // is unavailable. It has no registered log reader in this exercise.
  const log = join(lab.root, 'shop.jsonl')
  const saved = log + '.saved'
  renameSync(log, saved)
  mark('first 503')
  const one = await check(admin, 'down', 503, 1)
  assert.equal(one.cases.length, 0)
  assert.equal(lab.receipts().length, 0)
  mark('second 503')
  const outage = await check(admin, 'down', 503, 2)
  assert.equal(outage.cases.length, 1)
  const incident = outage.cases[0]
  assert.equal(incident.rule, 'availability_failed')
  assert.equal(incident.case.event_ids.length, 2)
  assert.equal(incident.status, 'open')
  assert.equal(incident.example, false)
  await until(() => lab.receipts().length === 1, 'incident delivery')
  const during = await realRead(lab, 'second', '/api/orders')
  assert.equal(during.status, 200)
  assert.equal(during.version, before.version)
  mark('viewer sees outage without traffic estimates')
  await withBrowser(async (browser) => {
    await inspectFromBrowser(browser, false)
    mark('restart with active case')
    await lab.stop('panel')
    renameSync(saved, log)
    await lab.startPanel()
    const resumed = await admin(shop)
    assert.equal(resumed.cases[0].id, incident.id)
    assert.equal(resumed.service.availability.failures, 2)
    mark('matching 200 after restart')
    const restored = await check(admin, 'up', 200, 0)
    assert.equal(restored.cases.length, 1)
    assert.equal(restored.cases[0].id, incident.id)
    assert.equal(restored.cases[0].status, 'recovered')
    assert.equal(restored.cases[0].case.disposition, 'open')
    assert.deepEqual(restored.cases[0].case.event_ids, incident.case.event_ids)
    await until(async () => {
      const q = await admin(notices)
      return (
        q.pending + q.failed + q.dropped === 0 &&
        q.deliveries.length === 2 &&
        q.deliveries.every((d) => d.status === 'accepted' && !d.acknowledged_at)
      )
    }, 'two receipts')
    const receipts = lab.receipts()
    assert.deepEqual(
      receipts.map((x) => x.kind),
      ['incident', 'recovery'],
    )
    assert.equal(new Set(receipts.map((x) => x.delivery_id)).size, 2)
    assert.ok(
      receipts.every((x) => x.case_id === incident.id && x.rule === 'availability_failed' && !x.route),
    )
    const history = await send('viewer')(shop + '/report?case=' + incident.id)
    assert.equal(history.availability.status, 'up')
    assert.deepEqual(
      history.history.map((x) => x.action),
      ['recovered', 'opened'],
    )
    assert.ok(
      history.limitation_codes.includes('local_check') && history.limitation_codes.includes('coverage'),
    )
    const records = await admin(shop + '/events?kind=availability')
    assert.deepEqual(
      records.events.map((e) => e.attrs.status),
      [200, 503, 503, 200],
    )
    assert.equal(new Set(records.events.map((e) => e.id)).size, 4)
    assert.deepEqual(
      records.events
        .slice(1, 3)
        .reverse()
        .map((e) => e.id),
      incident.case.event_ids,
    )
    assert.equal(separate, 0)
    assert.deepEqual(
      observed.map((r) => r.method),
      ['GET', 'GET', 'GET', 'GET'],
    )
    mark('viewer sees four readiness checks after restart')
    await inspectFromBrowser(browser, true)
  })
  mark('check peer and revoke')
  const after = await realRead(lab, 'second', '/api/orders')
  assert.equal(after.status, 200)
  assert.equal(after.version, before.version)
  await admin(monitor + '/revoke', {})
  assert.equal((await admin(shop)).service.availability.status, 'revoked')
  await admin(monitor + '/resume', {}, 400)
  Object.assign(result, {
    browser: { admin_consent: true, viewer_rows: [3, 4], traffic_measured: false },
    restart: true,
    incidents: 1,
    recovered: true,
    disposition: 'open',
    receipts: 2,
    observed_offsets_ms: observed.map((r) => r.at),
    second_http: [before.status, during.status, after.status],
    second_checks: separate,
    second_policy_unchanged: true,
    revoked: true,
  })
  result.status = 'PASS'
} catch (error) {
  result.failure = {
    phase,
    kind: ['TimeoutError', 'Error', 'TypeError', 'AssertionError'].includes(error?.name)
      ? error.name
      : 'failure',
    step: ['new-context', 'new-page', 'route', 'close-context', 'close-browser'].includes(
      error.browserStep,
    )
      ? error.browserStep
      : undefined,
    sites: (
      String(error.stack || '').match(/(?:browser(?:-step)?|readiness|client|runtime)\.mjs:\d+:\d+/g) ||
      []
    ).slice(0, 5),
  }
  process.exitCode = 1
} finally {
  try {
    await lab.close()
    result.cleaned = true
  } catch {
    process.exitCode = 1
  }
  process.off('SIGINT', stop)
  process.off('SIGTERM', stop)
  if (process.exitCode) result.status = 'FAIL'
  result.source.end = revision()
  result.elapsed_ms = elapsed()
  process.stdout.write(JSON.stringify(result, null, 2) + '\n')
}
