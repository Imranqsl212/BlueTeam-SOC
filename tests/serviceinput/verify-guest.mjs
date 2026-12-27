// Opt-in integration check. The collector runs only in the dedicated guest.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtempSync, readFileSync, rmSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { isAbsolute, join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

const collector = process.argv[2]
assert(
  process.argv.length === 3 && isAbsolute(collector),
  'Supply one absolute path to the Linux ELF collector',
)
const dir = mkdtempSync(join(tmpdir(), 'blue-guest-check-'))
const output = join(dir, 'node.jsonl')

function read() {
  assert.equal(statSync(output).mode & 0o777, 0o600)
  const text = readFileSync(output, 'utf8')
  assert(text.endsWith('\n'))
  return text
    .trimEnd()
    .split('\n')
    .map((line) => JSON.parse(line))
}

async function exercise(onceOnly) {
  const child = spawn(
    process.execPath,
    [
      'ops/service-input/linux-guest.mjs',
      '--output',
      output,
      '--collector',
      collector,
      ...(onceOnly ? ['--once'] : []),
    ],
    { stdio: ['ignore', 'pipe', 'pipe'] },
  )
  let ready = false
  child.stdout.on('data', (b) => {
    if (b.includes('Linux guest ready.')) ready = true
  })
  child.stderr.pipe(process.stderr)
  const done = once(child, 'close')
  try {
    const stop = Date.now() + 60000
    while (
      Date.now() < stop &&
      child.exitCode === null &&
      (!ready || (!onceOnly && read().length < 4))
    ) {
      await delay(100)
    }
    assert(ready, 'No guest receipt')
    if (!onceOnly) {
      assert(read().length >= 4, 'Missing second heartbeat')
      child.kill('SIGTERM')
    }
    assert.deepEqual(await done, [0, null])
  } finally {
    if (child.exitCode === null && !child.signalCode) child.kill('SIGTERM')
    await done
  }
}

try {
  await exercise(false)
  const before = read()
  assert.deepEqual(
    before.slice(0, 4).map((e) => e.kind),
    ['heartbeat', 'service_start', 'process_observed', 'heartbeat'],
  )
  assert.equal(before[1].unit, 'fixture-api.service')
  assert.equal(before[2].process, 'sleep')
  const gap = Date.parse(before[3].ts) - Date.parse(before[0].ts)
  assert(gap > 0)
  await exercise(true)
  const after = read()
  assert.equal(after.length, before.length + 3)
  assert.deepEqual(after.slice(0, before.length), before)
  assert.equal(new Set(after.map((e) => e.id)).size, after.length)
  for (const row of after) {
    assert(Object.keys(row).every((key) => ['id', 'kind', 'ts', 'unit', 'process'].includes(key)))
    assert.match(row.id, /^lab-node-[a-f0-9-]{36}-[0-9]+$/)
    assert(Number.isFinite(Date.parse(row.ts)))
  }
  console.log(
    JSON.stringify({
      status: 'PASS',
      source: 'guest',
      process: 'sleep',
      unit: 'fixture',
      heartbeat_ms: gap,
      before: before.length,
      after: after.length,
      unique_ids: after.length,
      stopped: 2,
    }),
  )
} finally {
  rmSync(dir, { force: true, recursive: true })
}
