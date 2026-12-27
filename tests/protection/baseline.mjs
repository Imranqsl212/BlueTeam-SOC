// Compare only Lite routes shared by both builds. Do not equate this
// comparison with log tailing, notification delivery or gateway checks.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { lstatSync, mkdtempSync, readFileSync, realpathSync, rmSync } from 'node:fs'
import { basename, isAbsolute, join, resolve } from 'node:path'
import { parseArgs } from 'node:util'
import { child, port, until } from '../../ops/protection/processes.mjs'
import { api } from './client.mjs'
import { Metrics, monitorProcess } from './metrics.mjs'
import { normalizedLine, eventID, mixPlan, mixedProfile } from './workload.mjs'

const {
  values: { smoke },
} = parseArgs({ options: { smoke: { type: 'boolean', default: false } } })
const groups = smoke ? 3 : mixedProfile.groups
const epoch = 1770000000000
const suite = {
  platform: process.platform,
  arch: process.arch,
  node: process.version,
  profile: 'shared-lite-jsonl-v1',
  trial: smoke ? 'smoke' : 'full',
  groups,
  status: 'FAIL',
  runs: [],
}
const digest = (bytes) => createHash('sha256').update(bytes).digest('hex')

function executable(path) {
  assert.ok(path && isAbsolute(path) && realpathSync(path) === path && basename(path) === 'bluesoc')
  const info = lstatSync(path)
  assert.ok(info.isFile() && info.mode & 0o100 && !(info.mode & 0o022))
  return path
}

function input(i) {
  const g = mixPlan(i, epoch)
  let data = ''
  for (const batch of [g.begin, g.recover])
    for (const [reader, rows] of Object.entries(batch)) {
      for (const row of rows) data += normalizedLine(reader, row) + '\n'
    }
  return { data, query: g.lateRequestID }
}

async function exercise(target, tool, batches) {
  const out = { target, sha256: digest(readFileSync(tool)), status: 'FAIL', completed: 0 }
  suite.runs.push(out)
  const m = new Metrics({
    imports: [
      'Lite imports request submitted',
      'response validated with 244 accepted and three duplicates',
    ],
    search: ['Lite events q submitted', 'two matching observations and both expected IDs verified'],
  })
  const root = mkdtempSync(join(realpathSync('/tmp'), 'blue-compare-'))
  const db = join(root, 'lite.db')
  const serverPort = await port(new Set())
  const origin = 'http://127.0.0.1:' + serverPort
  const proc = child('comparison', tool, ['serve', '-db', db, '-port', String(serverPort)])
  try {
    await until(() => proc.running() && proc.state.output.includes(origin), 'private Lite server', 20000)
    const lab = { origin }
    let send = api(lab, 'admin', 'demo-third-export')
    const initial = await send('/state')
    assert.equal(initial.profile, 'lite')
    const monitor = await monitorProcess({ child: proc, db, intervalMs: 250 })
    let workspace
    try {
      for (const [i, batch] of batches.entries()) {
        const id = await m.time('imports', async () => {
          const record = await send('/imports', {
            format: 'jsonl',
            source: 'mixed-local',
            append: i > 0,
            data: batch.data,
          })
          assert.match(record.workspace, /^local-[a-zA-Z0-9_-]+$/)
          if (i > 0) assert.equal(record.workspace, workspace)
          const { accepted, duplicates, conflicts, invalid } = record.summary
          assert.deepEqual([accepted, duplicates, conflicts, invalid], [244, 3, 0, 0])
          return record.workspace
        })
        if (!i) {
          workspace = id
          send = api(lab, 'admin', workspace)
        }
        await m.time('search', async () => {
          const page = await send('/events?q=' + batch.query)
          assert.equal(page.events.length, 2)
          assert.ok(!page.next)
          for (const reader of ['app', 'nginx']) {
            const item = page.events.find((e) => e.id === eventID(reader, batch.query))
            assert.equal(item?.attrs.request_id, batch.query)
            assert.equal(item?.attrs.source_id, 'stream-' + reader)
          }
        })
        out.completed++
      }
    } finally {
      out.resources = await monitor.stop()
    }
    assert.ok(out.resources.complete)
    assert.equal((await send('/state')).count, 244 * groups)
  } finally {
    out.timings = m.report()
    await proc.stop()
    rmSync(root, { recursive: true, force: true })
  }
  out.status = 'PASS'
}

try {
  assert.ok(typeof process.getuid === 'function' && process.getuid() !== 0)
  const tools = resolve(process.env.BLUE_PROTECTION_BIN || '.work/protection-tools')
  const baseline = executable(process.env.BLUE_PROTECTION_BASELINE)
  const candidate = executable(join(tools, 'bluesoc'))
  if (process.env.BLUE_PROTECTION_BASELINE_SHA256)
    assert.equal(digest(readFileSync(baseline)), process.env.BLUE_PROTECTION_BASELINE_SHA256)
  assert.notEqual(digest(readFileSync(baseline)), digest(readFileSync(candidate)))
  const batches = Array.from({ length: groups }, (_, i) => input(i))
  const data = batches.map((b) => b.data).join('')
  Object.assign(suite, {
    raw: groups * 247,
    accepted: groups * 244,
    duplicates: groups * 3,
    bytes: Buffer.byteLength(data),
    input_sha256: digest(data),
  })
  await exercise('baseline', baseline, batches)
  await exercise('candidate', candidate, batches)
  suite.status = 'PASS'
} catch (error) {
  suite.location = String(error?.stack || '').match(
    /(?:baseline|client|metrics|processes)\.mjs:\d+:\d+/,
  )?.[0]
  process.exitCode = 1
} finally {
  console.log(JSON.stringify(suite))
}
