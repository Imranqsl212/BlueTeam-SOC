import assert from 'node:assert/strict'
import { test } from 'node:test'
import { appendFileSync, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { createServer } from 'node:net'
import { createServer as localModel } from 'node:http'
import { once } from 'node:events'
import { deployment, command } from './services-runner.mjs'
import {
  add,
  rows,
  register,
  traffic,
  shift,
  shop,
  orders,
  notifications,
} from './services-scenario.mjs'
import { until } from '../../ops/protection/processes.mjs'

async function revoke(site) {
  const admin = site.as('backup-admin')
  const current = (await admin('/team/grants')).find((a) => a.actor === 'viewer')
  await admin('/team/grants', {
    actor: 'viewer',
    role: 'revoked',
    revision: current.revision,
    reason: 'Shift changed',
  })
  await site.as('viewer')(shift, undefined, 403)
}

async function checkRestart(site, expected) {
  const admin = site.as('admin')
  await site.as('viewer')(shift, undefined, 403)
  const view = await admin(shop)
  assert.equal(view.traffic.paired, 9)
  assert.equal(view.cases[0].id, expected.id)
  assert.deepEqual(view.cases[0].case.notes, [expected.note])
  assert.deepEqual(
    site.list('shop').map((v) => v.delivery_id),
    [expected.delivery],
  )
  assert.deepEqual(site.list('orders'), [])
  assert.equal((await admin(orders)).traffic.requests, 2)
}

test(
  'Team Services refuses other profiles and busy first-start ports before touching data',
  { timeout: 60000 },
  async (t) => {
    const { root, env } = await deployment(t)
    mkdirSync(root, { mode: 0o700 })
    const other = join(root, 'evidence.db')
    writeFileSync(other, 'prior installation', { mode: 0o600 })
    command(env, process.execPath, ['ops/team/demo.mjs', '--services'], false)
    assert.equal(readFileSync(other, 'utf8'), 'prior installation')
    assert.ok(!existsSync(join(root, 'pgdata')))
    const clean = root + '-fresh'
    const holder = createServer().listen(0, '127.0.0.1')
    await once(holder, 'listening')
    try {
      command(
        { ...env, BLUE_TEAM_SERVICES_ROOT: clean, TEAM_PORT: String(holder.address().port) },
        process.execPath,
        ['ops/team/demo.mjs', '--services'],
        false,
      )
      assert.ok(!existsSync(join(clean, 'pgdata')))
      assert.ok(!existsSync(join(clean, 'credentials')))
    } finally {
      await new Promise((resolve) => holder.close(resolve))
    }
  },
)

test(
  'seven identities on private Team Services preserve two services, one inbox and a revocation after restart',
  { timeout: 120000 },
  async (t) => {
    const { launch, env, root } = await deployment(t)
    const first = await launch()
    await register(first)
    const expected = await traffic(first)
    command(env, process.execPath, ['ops/team/demo.mjs', '--services'], false)
    command(env, process.execPath, ['ops/team/demo.mjs', '--services-checkpoint'], false)
    await revoke(first)
    await first.stop()
    const checkpoint = command(env, 'make', ['-s', 'team-services-checkpoint'])
    assert.ok(/^[0-9a-f]{64}$/.test(checkpoint))
    const next = await launch()
    await checkRestart(next, expected)
    await next.stop()
    assert.equal(command(env, 'make', ['-s', 'team-services-checkpoint']), checkpoint)
    const original = join(root, 'receiver', 'registry.db')
    renameSync(original, original + '.kept')
    command(env, process.execPath, ['ops/team/demo.mjs', '--services'], false)
    assert.ok(!existsSync(original))
    renameSync(original + '.kept', original)
  },
)

test(
  'cold Team Services restore needs a current independent checkpoint and file review',
  { timeout: 150000 },
  async (t) => {
    const { launch, env, root, parent, stopped } = await deployment(t)
    const copy = join(parent, 'copy')
    const dst = join(parent, 'recovered')
    const script = 'ops/team/services-copy.mjs'
    const backup = [script, 'backup', copy]
    const first = await launch()
    await register(first)
    const expected = await traffic(first)
    command(env, process.execPath, backup, false)
    assert.ok(!existsSync(copy))
    await first.stop()
    const prior = command(env, 'make', ['-s', 'team-services-checkpoint'])
    const second = await launch()
    await revoke(second)
    await second.stop()
    const current = command(env, 'make', ['-s', 'team-services-checkpoint'])
    assert.ok(prior !== current)
    const sourceBytes = readFileSync(join(root, 'evidence.db'))
    const summary = JSON.parse(command(env, process.execPath, backup))
    assert.ok(summary.entries > 25 && summary.bytes > 1024 ** 2)
    command(env, process.execPath, backup, false)
    command(env, process.execPath, [script, 'restore', copy, dst, '0'.repeat(64)], false)
    assert.ok(!existsSync(dst))
    const damaged = join(copy, 'data', 'exports', 'orders-api.jsonl')
    const stored = readFileSync(damaged)
    appendFileSync(damaged, '\n')
    const restore = [script, 'restore', copy, dst, summary.manifest_sha256]
    command(env, process.execPath, restore, false)
    assert.ok(!existsSync(dst))
    writeFileSync(damaged, stored)
    const done = JSON.parse(command(env, process.execPath, restore))
    assert.deepEqual(done, {
      mode: 'restore',
      entries: summary.entries,
      review_required: true,
      started: false,
    })
    assert.ok(stopped(dst))
    command(env, process.execPath, restore, false)
    const approve = join(parent, 'approval')
    writeFileSync(approve, prior + '\n', { flag: 'wx', mode: 0o600 })
    const recovered = { ...env, BLUE_TEAM_SERVICES_ROOT: dst }
    const serve = ['ops/team/demo.mjs', '--services']
    command(recovered, process.execPath, serve, false)
    command(recovered, process.execPath, ['ops/team/demo.mjs', '--services-checkpoint'], false)
    const checked = { ...recovered, BLUE_TEAM_SERVICES_APPROVAL: approve }
    command(checked, process.execPath, serve, false)
    assert.ok(stopped(dst) && existsSync(join(dst, 'evidence.db.review-required')))
    writeFileSync(approve, current + '\n')
    const working = await launch(checked)
    await working.as('viewer')(shift, undefined, 403)
    assert.ok(existsSync(join(dst, 'evidence.db.reviewed')))
    const admin = working.as('admin')
    const originalCase = await admin(shop + '/cases/' + expected.id)
    assert.deepEqual(originalCase.case.notes, [expected.note])
    assert.equal((await admin(shop)).traffic.paired, 9)
    assert.equal((await admin(orders)).traffic.requests, 2)
    await verifyFileReceipts(working, expected, false)
    for (const [url, name] of [
      [shop, 'edge'],
      [shop, 'api'],
      [orders, 'api'],
    ]) {
      await until(async () => {
        const result = await admin(url)
        return result.service.sources.some((s) => s.id === name && s.reason === 'file_changed')
      }, 'explicit file rotation')
      await admin(url + '/sources/' + name + '/restart-file', {})
    }
    const app = rows().login[8]
    const path = join(root, 'exports', 'orders-api.jsonl')
    const old = readFileSync(path)
    add(dst, 'orders-api', [{ ...app, id: 'after-review' }])
    await until(async () => {
      const view = await admin(orders)
      return view.traffic.requests === 3 && view.service.sources[0].duplicates === 2
    }, 'resumed reviewed export')
    await verifyFileReceipts(working, expected, true)
    const stream = await admin(shop)
    assert.equal(stream.traffic.paired, 9)
    assert.deepEqual(
      stream.service.sources.map((s) => s.duplicates),
      [9, 9],
    )
    assert.ok(readFileSync(path).equals(old))
    await working.stop()
    assert.ok(readFileSync(join(root, 'evidence.db')).equals(sourceBytes))
    const again = await launch(recovered)
    assert.equal((await again.as('backup-admin')(orders)).traffic.requests, 3)
    await again.as('viewer')(shift, undefined, 403)
    await verifyFileReceipts(again, expected, true)
    await again.stop()
    assert.equal(command(recovered, 'make', ['-s', 'team-services-checkpoint']), current)
    const next = JSON.parse(
      command(recovered, process.execPath, [script, 'backup', join(parent, 'new-copy')]),
    )
    assert.equal(next.mode, 'backup')
  },
)

// A restored export has a different path and file identity. Its exact
// visibility gap deserves its own case, a separate recovery and two
// receipts, without replaying the existing sign-in incident.
async function verifyFileReceipts(site, expected, recovered) {
  const admin = site.as('admin')
  for (const [url, names] of [
    [shop, ['edge', 'api']],
    [orders, ['api']],
  ]) {
    const original = url === shop ? [expected.delivery] : []
    const count = original.length + names.length * (recovered ? 2 : 1)
    const state = await until(async () => {
      const messages = await admin(url + notifications)
      return messages.accepted >= count && messages.pending === 0 && messages
    }, 'accepted visibility messages')
    assert.equal(state.failed, 0)
    assert.equal(state.accepted, count)
    const detail = await admin(url)
    const issues = detail.cases.filter((c) => c.rule === 'visibility_lost')
    assert.deepEqual(issues.map((c) => c.subject).sort(), names.slice().sort())
    const rows = state.deliveries
    assert.equal(rows.length, count)
    assert.deepEqual(
      rows.filter((r) => r.rule === 'auth_denials').map((r) => r.id),
      original,
    )
    for (const issue of issues) {
      const messages = rows.filter((r) => r.case_id === issue.id)
      assert.deepEqual(
        messages.map((r) => r.kind).sort(),
        recovered ? ['incident', 'recovery'] : ['incident'],
      )
      assert.equal(issue.status, recovered ? 'recovered' : 'open')
    }
    const ids = site.list(detail.service.id).map((r) => r.delivery_id)
    assert.equal(new Set(ids).size, count)
    assert.deepEqual(ids.sort(), rows.map((r) => r.id).sort())
  }
}
test('Team Services rejects incomplete or non-loopback inference settings before provisioning', async (t) => {
  const { env, root } = await deployment(t)
  for (const origin of [
    undefined,
    'localhost',
    'http://127.0.0.1:0',
    'http://127.0.0.1:65536',
    'http://127.0.0.1:1234/',
  ]) {
    command(
      { ...env, OLLAMA_ORIGIN: origin },
      process.execPath,
      ['ops/team/demo.mjs', '--services-model'],
      false,
    )
    assert.equal(existsSync(root), false)
  }
})

test(
  'the model is opt-in and a local outage preserves the manual review',
  { timeout: 60000 },
  async (t) => {
    const { launch } = await deployment(t)
    const requests = []
    const server = localModel((req, res) => {
      let payload = ''
      req.setEncoding('utf8')
      req.on('data', (part) => {
        payload += part
      })
      req.on('end', () => {
        requests.push({ path: req.url, credential: !!req.headers.authorization, payload })
        res.writeHead(503).end()
      })
    })
    t.after(() => new Promise((resolve) => server.close(resolve)))
    server.listen(0, '127.0.0.1')
    await once(server, 'listening')
    const site = await launch({ OLLAMA_ORIGIN: 'http://127.0.0.1:' + server.address().port }, true)
    await register(site)
    const issue = await traffic(site)
    const read = site.as('analyst')
    const path = shop + '/cases/' + issue.id
    const endpoint = path + '/analysis'
    const manual = await read(endpoint)
    assert.equal(manual.model, 'qwen2.5-coder:1.5b')
    const selection = { version: manual.version, snapshot: manual.snapshot, question: 'gap' }
    await site.as('viewer')(endpoint, selection, 403)
    await read(endpoint, { ...selection, snapshot: '0'.repeat(64) }, 409)
    assert.equal(requests.length, 0)
    await read(endpoint, selection, 503)
    assert.deepEqual(await read(endpoint), manual)
    assert.equal(requests.length, 1)
    const [request] = requests
    assert.equal(request.path, '/api/generate')
    assert.equal(request.credential, false)
    assert.ok(request.payload.length < 2048)
    const message = JSON.parse(request.payload)
    assert.deepEqual(Object.keys(message).sort(), [
      'format',
      'model',
      'options',
      'prompt',
      'stream',
      'think',
    ])
    assert.ok(message.prompt.includes('Question: gap'))
    const current = (await read(path)).case
    for (const value of [
      issue.note,
      issue.id,
      manual.snapshot,
      'svc-ops',
      'shop',
      '/api/login',
      ...current.event_ids,
    ]) {
      assert.ok(!request.payload.includes(value), 'unexpected case content in selection request')
    }
    const note = 'Manual review continues without a selection.'
    const changed = await read(
      '/cases/' + issue.id,
      { version: current.version, note, disposition: 'investigating' },
      200,
      'PATCH',
    )
    assert.equal(changed.version, current.version + 1)
    assert.deepEqual(changed.notes, [issue.note, note])
    assert.deepEqual((await read(endpoint)).facts, manual.facts)
    assert.equal(requests.length, 1)
    await site.stop()
  },
)
