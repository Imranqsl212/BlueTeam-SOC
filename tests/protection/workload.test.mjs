import assert from 'node:assert/strict'
import test from 'node:test'
import {
  mkdirSync,
  chmodSync,
  existsSync,
  lstatSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { join } from 'node:path'
import { createWorkload, mixedProfile, mixPlan } from './workload.mjs'

const epochMs = 1770000000000
function fixture(t) {
  const root = mkdtempSync(join(realpathSync('/tmp'), 'bluelab-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, 'guest'), { mode: 0o700 })
  const stream = {}
  for (const source of ['nginx', 'app', 'linux']) {
    stream[source] = join(root, 'guest', 'stream-' + source + '.jsonl')
    writeFileSync(stream[source], '', { mode: 0o600, flag: 'wx' })
  }
  return { root, stream, mixed: true }
}

function rows(path) {
  const value = readFileSync(path, 'utf8')
  assert.ok(value.endsWith('\n'))
  return value
    .trimEnd()
    .split('\n')
    .map((line) => JSON.parse(line))
}

test('all thirty labels have a deterministic pair, an out-of-order receipt, and a recovery', () => {
  const stopIDs = new Set(),
    requestIDs = new Set()
  for (let i = 0; i < mixedProfile.groups; i++) {
    const p = mixPlan(i, epochMs)
    assert.deepEqual(p, mixPlan(i, epochMs))
    assert.equal(p.begin.nginx.length, 120)
    assert.equal(p.begin.nginx.filter((r) => r.route === '/api/orders').length, 96)
    assert.equal(p.begin.app.filter((r) => r.auth === 'success').length, 24)
    assert.equal(p.begin.app.length, 119)
    assert.deepEqual(
      p.begin.linux.map((row) => row.kind),
      ['heartbeat', 'process_observed', 'service_stop'],
    )
    assert.equal(p.begin.linux.at(-1).unit, p.unit)
    assert.equal(Date.parse(p.begin.linux.at(-1).ts), epochMs + i * 4500)
    assert.deepEqual(p.recover.nginx, [p.begin.nginx[1]])
    assert.deepEqual(p.recover.app[0], p.begin.app[0])
    assert.deepEqual(p.recover.linux[0], p.begin.linux[0])
    assert.equal(p.recover.linux[1].kind, 'service_start')
    assert.equal(p.recover.linux[1].unit, p.unit)
    assert.equal(p.recover.app[1].request_id, p.lateRequestID)
    assert.ok(Date.parse(p.recover.app[1].ts) < Date.parse(p.begin.app[0].ts))
    const both = [p.recover.app[1], ...p.begin.app]
    for (const [n, proxy] of p.begin.nginx.entries()) {
      const app = both[n]
      assert.match(proxy.request_id, /^[a-f0-9]{32}$/)
      for (const key of ['request_id', 'route', 'method', 'status']) assert.equal(proxy[key], app[key])
      assert.equal(proxy.status, 200)
      assert.equal(Date.parse(proxy.ts) - Date.parse(app.ts), 1)
      requestIDs.add(proxy.request_id)
    }
    stopIDs.add(p.stopID)
  }
  assert.equal(stopIDs.size, 30)
  assert.equal(requestIDs.size, 3600)
  // Golden IDs verified using serviceinput.Normalize with the lab bindings.
  const g = mixPlan(0, epochMs)
  assert.equal(
    g.stopID,
    '90afc3438379fc16cb6e0dd8254906ec:svc-65fead0ccfe0b5c0d9b69d358a9f7fe0bd183b42a4fc2d0acfb1e28b7bdb9092',
  )
  assert.equal(
    g.startID,
    '90afc3438379fc16cb6e0dd8254906ec:svc-6ab155fb2bd782df3c038ca2086701b4472c2a5b8dd9836a7ee7a897eb673802',
  )
  for (const i of [-1, 0.5, 30]) assert.throws(() => mixPlan(i, epochMs))
  assert.throws(() => mixPlan(0, NaN))
})

const supported = typeof process.getuid === 'function' && process.getuid() !== 0

test(
  'writer phases, physical rows and source totals agree through the final group',
  { skip: !supported },
  async (t) => {
    const lab = fixture(t)
    const writer = await createWorkload(lab, { epochMs })
    t.after(() => writer.close())
    await assert.rejects(writer.begin(1))
    await assert.rejects(writer.recover(0))
    let last
    for (let i = 0; i < mixedProfile.groups; i++) {
      const begin = await writer.begin(i)
      assert.ok(begin.writtenAt >= begin.writingAt)
      assert.equal(begin.phase.raw, 242)
      assert.equal(begin.phase.paired, 119)
      assert.equal(begin.totals.accepted, 244 * i + 242)
      assert.equal(begin.totals.duplicates, 3 * i)
      await assert.rejects(writer.begin(i))
      last = await writer.recover(i)
      assert.equal(last.phase.raw, 5)
      assert.equal(last.phase.duplicates, 3)
      assert.equal(last.phase.accepted, 2)
      assert.equal(last.phase.late, 1)
      assert.equal(last.totals.accepted, 244 * (i + 1))
      assert.equal(last.totals.paired, last.totals.requests)
    }
    assert.equal(last.totals.accepted, 7320)
    assert.equal(last.totals.duplicates, 90)
    assert.equal(last.totals.requests, 3600)
    assert.equal(last.totals.late, 30)
    let total = 0
    for (const [name, file] of Object.entries(lab.stream)) {
      const all = rows(file)
      const unique = new Set(all.map((row) => row.id))
      const stats = last.totals.bySource['stream-' + name]
      assert.equal(all.length, stats.raw)
      assert.equal(unique.size, stats.accepted)
      assert.equal(all.length - unique.size, stats.duplicates)
      total += all.length
    }
    assert.equal(total, 7410)
    assert.equal(total, last.totals.raw)
    await assert.rejects(writer.begin(30))
    await writer.close()
    await assert.rejects(writer.begin(0))
  },
)

test(
  'a failed visibility assertion restores the original file and checkpoint identity',
  { skip: !supported },
  async (t) => {
    const lab = fixture(t)
    const writer = await createWorkload(lab, { epochMs })
    t.after(() => writer.close())
    await writer.begin(0)
    await writer.recover(0)
    const linux = lab.stream.linux
    const previous = lstatSync(linux)
    await assert.rejects(
      writer.outage(async () => {
        assert.equal(existsSync(linux), false)
        await assert.rejects(writer.begin(1))
        throw new Error('synthetic observation error')
      }),
      /synthetic observation error/,
    )
    const restored = lstatSync(linux)
    assert.equal(previous.ino, restored.ino)
    assert.equal(previous.size, restored.size)
    await writer.begin(1)
    await writer.recover(1)
    assert.equal(rows(linux).length, 10)
  },
)

test(
  'refuse pre-existing data, shared names and replaced lab files',
  { skip: !supported },
  async (t) => {
    const lab = fixture(t)
    await assert.rejects(createWorkload({ ...lab, stream: { ...lab.stream, app: lab.stream.nginx } }))
    chmodSync(lab.stream.app, 0o644)
    await assert.rejects(createWorkload(lab))
    chmodSync(lab.stream.app, 0o600)
    const writer = await createWorkload(lab, { epochMs })
    t.after(() => writer.close())
    const app = lab.stream.app
    renameSync(app, app + '.original')
    writeFileSync(app, 'preserve this', { flag: 'wx', mode: 0o600 })
    await assert.rejects(writer.begin(0))
    assert.equal(readFileSync(app, 'utf8'), 'preserve this')
    assert.equal(lstatSync(lab.stream.nginx).size, 0)
    await writer.close()
    await assert.rejects(createWorkload(lab))
    renameSync(app, app + '.new')
    symlinkSync(app + '.original', app)
    await assert.rejects(createWorkload(lab))
    assert.equal(readFileSync(app + '.new', 'utf8'), 'preserve this')
  },
)
