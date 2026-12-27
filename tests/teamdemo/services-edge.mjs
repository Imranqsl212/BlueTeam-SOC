// An operator prepares a local export before the panel sees any records.
// The authenticated browser talks only to the temporary Team installation.
import assert from 'node:assert/strict'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { gzipSync } from 'node:zlib'
import { until } from '../../ops/protection/processes.mjs'
import { browse } from '../protection/browser.mjs'
import { command, deployment } from './services-runner.mjs'
import { add, orders, register, rows, shop } from './services-scenario.mjs'

const id = 'cloudflare-file'
const source = shop + '/sources/' + id
const summary = { decisions: 3, by_action: { block: 2, log: 1 }, by_source: { waf: 2, ratelimit: 1 } }
const privateMarker = /0123456789abcdef|192\.0\.2\.17|omit\.invalid|OMIT|ClientIP|RayID/
const browserOptions = { workspace: 'svc-ops', id: 'shop', width: 390, height: 844 }
const tools = (page) => page.getByRole('combobox', { name: 'Service tools', exact: true })
const listed = (page) => page.locator('.svc-records li[data-event-id]')
const ids = async (page) => listed(page).evaluateAll((items) => items.map((el) => el.dataset.eventId))
const eventsFor = (response, key, value) => {
  const url = new URL(response.url())
  return url.pathname === '/api/v1' + shop + '/events' && url.searchParams.get(key) === value
}

function prepare(env, parent, label, ms) {
  const from = new Date(ms).toISOString().replace('.000Z', '.000000001Z')
  const to = from.replace('1Z', '2Z')
  const ticks = BigInt(ms) * 1000000n
  const row = (n, product, action, index) =>
    '{"Kind":"firewall","Source":"' +
    product +
    '","Action":"' +
    action +
    '","Datetime":' +
    String(ticks + n) +
    ',"MatchIndex":' +
    index +
    ',"RayID":"0123456789abcdef","ClientIP":"192.0.2.17","ClientRequestHost":"omit.invalid","Metadata":{"marker":"OMIT"}}'
  const original =
    [row(1n, 'waf', 'block', 0), row(2n, 'waf', 'block', 0), row(1n, 'ratelimit', 'log', 1)].join('\n') +
    '\n'
  const input = join(parent, label + '.jsonl.gz')
  const output = join(parent, label + '-approved.jsonl')
  writeFileSync(input, gzipSync(original), { flag: 'wx', mode: 0o600 })
  const flags = ['prepare-export', '-format', 'cloudflare', '-file', input]
  const review = JSON.parse(command(env, 'bin/bluesoc', flags))
  assert.equal(review.mode, 'review')
  assert.equal(review.gzip, true)
  assert.equal(review.rows, 3)
  assert.deepEqual(review.edge_actions, summary.by_action)
  assert.match(review.review_sha256, /^[a-f0-9]{64}$/)
  const report = JSON.parse(
    command(env, 'bin/bluesoc', [...flags, '-out', output, '-confirm', review.review_sha256]),
  )
  assert.equal(report.mode, 'written')
  const data = readFileSync(output, 'utf8')
  assert.doesNotMatch(data + JSON.stringify([review, report]), privateMarker)
  const values = data
    .trim()
    .split('\n')
    .map((line) => JSON.parse(line))
  assert.deepEqual(
    values.map((row) => row.ts),
    [from, to, from],
  )
  assert.equal(new Set(values.map((row) => row.id)).size, 3)
  assert.equal(Buffer.byteLength(data), review.jsonl_bytes)
  return { from, to, data }
}

async function history(site, prepared) {
  await browse(
    site,
    'admin',
    async ({ page, button }) => {
      await tools(page).selectOption('infrastructure')
      const sourceCard = page.getByRole('article', { name: id, exact: true })
      const file = sourceCard.getByLabel('Sanitized JSONL', { exact: true })
      await file.setInputFiles({
        name: 'reviewed.jsonl',
        mimeType: 'application/jsonl',
        buffer: Buffer.from(prepared.data),
      })
      const send = button('Import reviewed records', sourceCard)
      await send.waitFor()
      assert.ok(await send.isDisabled())
      await sourceCard.getByLabel(/removed secrets/).check()
      const sent = page.waitForResponse(
        (response) => new URL(response.url()).pathname === '/api/v1' + source + '/import',
      )
      await send.press('Enter')
      const result = await sent
      assert.equal(result.status(), 200)
      assert.equal((await result.json()).accepted, 3)
      await sourceCard.getByText(/Accepted 3.*duplicates 0.*invalid 0.*conflicts 0/).waitFor()
      const opened = page.waitForResponse((response) => eventsFor(response, 'source_id', id))
      const open = button('Open file interval', sourceCard)
      await until(
        () => open.evaluate((el) => el === document.activeElement),
        'keyboard focus moved to the reviewed file interval',
      )
      await page.keyboard.press('Enter')
      const response = await opened
      const query = new URL(response.url()).searchParams
      assert.equal(query.get('kind'), 'edge_decision')
      assert.equal(query.get('from'), prepared.from)
      assert.equal(query.get('to'), prepared.to)
      const rows = (await response.json()).events
      assert.equal(rows.length, 3)
      assert.equal(rows[0].ts, prepared.to)
      await listed(page).nth(2).waitFor()
      assert.deepEqual(
        await ids(page),
        rows.map((event) => event.id),
      )
      assert.doesNotMatch(JSON.stringify(rows), privateMarker)
    },
    browserOptions,
  )
}

async function viewerReport(site, expected) {
  await browse(
    site,
    'viewer',
    async ({ page, button }) => {
      const request = page.waitForResponse(
        (response) => new URL(response.url()).pathname === '/api/v1' + shop + '/report',
      )
      await tools(page).selectOption('reports')
      const frozen = await (await request).json()
      assert.deepEqual(frozen.edge, summary)
      assert.equal(frozen.traffic.paired, 1)
      assert.equal(frozen.traffic.requests, 1)
      assert.ok(frozen.limitation_codes.includes('edge_import'))
      const card = page.locator('.svc-edge')
      await card.locator('summary').press('Enter')
      const entry = card.locator('[data-report-entry="edge:edge_source:waf"]')
      const requestEvents = page.waitForResponse((response) => eventsFor(response, 'edge_source', 'waf'))
      await entry.press('Enter')
      const reply = await requestEvents
      const query = new URL(reply.url()).searchParams
      assert.equal(query.get('kind'), 'edge_decision')
      assert.equal(query.get('from'), frozen.from)
      assert.equal(query.get('to'), frozen.to)
      await listed(page).nth(1).waitFor()
      assert.deepEqual(await ids(page), expected)
      await button('Back to report').press('Enter')
      await entry.waitFor()
      await until(() => entry.evaluate((el) => el === document.activeElement), 'report focus restored')
      const pending = page.waitForEvent('download')
      await button('Download report JSON').press('Enter')
      const file = await pending
      try {
        let text = ''
        for await (const bytes of await file.createReadStream()) text += bytes
        assert.deepEqual(JSON.parse(text), frozen)
        assert.doesNotMatch(text, privateMarker)
      } finally {
        await file.delete()
      }
    },
    browserOptions,
  )
}

test(
  'A reviewed Cloudflare export preserves decisions and exact report windows through a Team restart',
  { timeout: 90000 },
  async (t) => {
    const { parent, launch, env } = await deployment(t)
    const stamp = Math.floor(Date.now() / 1000) * 1000
    const old = prepare(env, parent, 'past', stamp - 86400000)
    const site = await launch()
    await register(site)
    const manager = site.as('admin'),
      read = site.as('viewer')
    const { login, proxy } = rows()
    add(site.dir, 'shop-edge', [proxy[8]])
    add(site.dir, 'shop-api', [login[8]])
    await until(async () => (await read(shop)).traffic.paired === 1, 'one paired order')
    await manager(shop + '/sources', {
      id,
      format: 'cloudflare',
      mode: 'import',
      resource: 'zone-export',
      trusted_request_id: false,
    })
    await history(site, old)
    const detail = await read(shop)
    assert.equal(detail.edge.decisions, 0)
    assert.equal(detail.traffic.requests, 1)
    const now = prepare(env, parent, 'recent', stamp - 5000)
    const body = { data: now.data }
    await read(source + '/import', body, 403)
    assert.equal((await manager(source + '/import', body)).accepted, 3)
    assert.equal((await manager(source + '/import', body)).duplicates, 3)
    const all = await read(shop + '/events?kind=edge_decision')
    assert.equal(all.events.length, 6)
    assert.doesNotMatch(JSON.stringify(all), privateMarker)
    const expected = all.events
      .filter((e) => e.attrs.edge_source === 'waf' && (e.ts === now.from || e.ts === now.to))
      .map((e) => e.id)
    assert.equal(expected.length, 2)
    assert.equal((await read(orders + '/report')).edge, undefined)
    assert.equal((await read(shop + '/protection')).available, false)
    assert.equal((await read(shop)).cases?.length ?? 0, 0)
    assert.equal(site.list('shop').length, 0)
    await site.stop()
    const again = await launch()
    assert.deepEqual(await again.as('viewer')(shop + '/events?kind=edge_decision'), all)
    await viewerReport(again, expected)
    const revoke = again.as('admin')
    await revoke(source + '/revoke', {})
    await revoke(source + '/import', body, 400)
    assert.deepEqual((await again.as('viewer')(shop + '/report')).edge, summary)
    assert.equal(again.list('shop').length, 0)
    await again.stop()
  },
)
