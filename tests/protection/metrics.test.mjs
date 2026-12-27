import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { Metrics, monitorProcess, parseProcessTime } from './metrics.mjs'

test('nearest-rank percentiles use validated completions only', () => {
  const m = new Metrics({
    ui: ['group written', 'matching visible row'],
    empty: ['requested', 'received'],
  })
  for (let i = 100; i; i--) m.record('ui', 10, 10 + i)
  m.failure('ui', 'timeout')
  m.failure('ui', 'mismatch')
  const { ui, empty } = m.report().intervals
  assert.deepEqual(ui, {
    start: 'group written',
    end: 'matching visible row',
    errors: 0,
    timeouts: 1,
    mismatches: 1,
    attempts: 102,
    n: 100,
    p50_ms: 50,
    p95_ms: 95,
    p99_ms: 99,
    max_ms: 100,
  })
  assert.equal(empty.n, 0)
  assert.equal(empty.p99_ms, null)
  m.record('ui', 0, 0)
  assert.equal(ui.n, 100)
  assert.throws(() => m.record('other', 0, 10))
  assert.throws(() => m.record('ui', 10, 9))
  assert.throws(() => m.record('ui', NaN, 10))
  assert.throws(() => m.failure('ui', 'detail'))
  assert.throws(() => new Metrics({ missing: ['start'] }))
})

test('actions retain their return values and propagate sanitized failures', async () => {
  const m = new Metrics({ read: ['before call', 'ID verified'] })
  const start = m.now()
  const value = await m.time('read', async () => 7, start)
  assert.equal(value, 7)
  for (const err of [
    new Error('raw detail'),
    new DOMException('raw detail', 'TimeoutError'),
    new assert.AssertionError({ message: 'raw detail' }),
  ]) {
    await assert.rejects(
      m.time('read', async () => {
        throw err
      }),
      (e) => e === err,
    )
  }
  const out = m.report()
  const { read } = out.intervals
  assert.equal(read.n, 1)
  assert.equal(read.attempts, 4)
  assert.equal(read.timeouts, 1)
  assert.equal(read.mismatches, 1)
  assert.equal(read.errors, 1)
  assert.equal(read.p50_ms, read.max_ms)
  assert.ok(!JSON.stringify(out).includes('raw detail'))
})

test('BSD and procps elapsed CPU formats preserve units and resolution', () => {
  assert.deepEqual(parseProcessTime('0:01.25'), { cpuMs: 1250, resolutionMs: 10 })
  assert.deepEqual(parseProcessTime('121:01.00'), { cpuMs: 7261000, resolutionMs: 10 })
  assert.deepEqual(parseProcessTime('01:02:03'), { cpuMs: 3723000, resolutionMs: 1000 })
  assert.deepEqual(parseProcessTime('1-00:00:02'), { cpuMs: 86402000, resolutionMs: 1000 })
  for (const bad of ['', '1-00:00', '0:60.00', '1:62:01', '00:-12', 'invalid'])
    assert.throws(() => parseProcessTime(bad))
})

test('invalid process or duplicate file paths fail before sampling', async () => {
  const options = { child: { pid: 0, running: () => true }, db: '/tmp/db' }
  await assert.rejects(monitorProcess(options), /Invalid lab/)
  options.child.pid = process.pid
  await assert.rejects(monitorProcess({ ...options, logs: ['/tmp/db-wal'] }), /Invalid lab/)
  await assert.rejects(monitorProcess({ ...options, intervalMs: 5 }), /Invalid lab/)
})

test(
  'sample only an owned child and account for SQLite and log byte deltas',
  {
    skip: process.env.BLUE_TEST_PROCESS_METRICS !== '1',
  },
  async (t) => {
    const dir = await mkdtemp(join(tmpdir(), 'metrics-'))
    t.after(() => rm(dir, { recursive: true, force: true }))
    const db = join(dir, 'fixture.db')
    const log = join(dir, 'fixture.log')
    await writeFile(db, 'abcd')
    const proc = spawn(process.execPath, ['-e', 'setTimeout(()=>{},10000)'], {
      stdio: 'ignore',
      env: { LC_ALL: 'C' },
    })
    const closed = once(proc, 'close')
    t.after(async () => {
      proc.kill()
      await closed
    })
    await once(proc, 'spawn')
    const child = { pid: proc.pid, running: () => proc.exitCode === null && proc.signalCode === null }
    const monitor = await monitorProcess({ child, db, logs: [log], intervalMs: 100 })
    try {
      await writeFile(db + '-wal', '123')
      await writeFile(db + '-shm', '12')
      await writeFile(log, 'abcde')
      await delay(250)
    } finally {
      await monitor.stop()
    }
    const out = await monitor.stop()
    assert.ok(out.complete && out.samples >= 3 && out.peak_sampled_rss_bytes > 0)
    assert.ok(out.cpu_ms >= 0 && out.mean_cpu_percent >= 0)
    assert.equal(out.files.sqlite_with_wal.end_bytes, 7)
    assert.equal(out.files.sqlite_with_wal.growth_bytes, 3)
    assert.equal(out.files.shm.growth_bytes, 2)
    assert.equal(out.files.logs.growth_bytes, 5)
    assert.ok(!JSON.stringify(out).includes(dir))
    assert.ok(!Object.hasOwn(out, 'pid'))
    const interrupted = await monitorProcess({ child, db })
    proc.kill()
    await closed
    const partial = await interrupted.stop()
    assert.equal(partial.complete, false)
    assert.equal(partial.failed_samples, 1)
    assert.equal(partial.mean_cpu_percent, null)
  },
)
