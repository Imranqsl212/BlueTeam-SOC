// Timings use the observing Node process only. Never subtract timestamps
// carried by events, application clocks or browser performance entries.
import { execFile } from 'node:child_process'
import { lstat } from 'node:fs/promises'
import { isAbsolute, join } from 'node:path'
import { promisify } from 'node:util'

const execute = promisify(execFile)
const now = () => performance.now()
const round = (n) => Math.round(n * 1000) / 1000

function distribution(values) {
  const data = [...values].sort((a, b) => a - b)
  const n = data.length
  const rank = (p) => (n ? round(data[Math.ceil((p * n) / 100) - 1]) : null)
  return { n, p50_ms: rank(50), p95_ms: rank(95), p99_ms: rank(99), max_ms: rank(100) }
}

export class Metrics {
  #groups = new Map()

  constructor(intervals) {
    for (const [name, limits] of Object.entries(intervals)) {
      if (
        !/^[a-z][a-z0-9_]{0,63}$/.test(name) ||
        !Array.isArray(limits) ||
        limits.length !== 2 ||
        !limits.every((s) => typeof s === 'string' && s.trim() && s.length <= 256)
      ) {
        throw new Error('Give every measurement a fixed name, start and end')
      }
      this.#groups.set(name, {
        start: limits[0],
        end: limits[1],
        values: [],
        errors: 0,
        timeouts: 0,
        mismatches: 0,
      })
    }
  }

  #group(name) {
    const group = this.#groups.get(name)
    if (!group) throw new Error('Unknown lab measurement')
    return group
  }

  now() {
    return now()
  }

  record(name, start, end = now()) {
    const group = this.#group(name)
    if (!Number.isFinite(start) || !Number.isFinite(end) || start < 0 || end < start) {
      throw new Error('Invalid monotonic measurement')
    }
    group.values.push(end - start)
  }

  failure(name, reason = 'error') {
    const g = this.#group(name)
    if (reason === 'timeout') g.timeouts++
    else if (reason === 'mismatch') g.mismatches++
    else if (reason === 'error') g.errors++
    else throw new Error('Unknown measurement outcome')
  }

  // The caller validates the observed ID and expected result inside action.
  // Propagate every failure. A timeout is never a successful duration.
  async time(name, action, start = now()) {
    this.#group(name)
    let value
    try {
      value = await action()
    } catch (error) {
      const timeout = error?.name === 'TimeoutError' || error?.code === 'ETIMEDOUT'
      this.failure(name, timeout ? 'timeout' : error?.code === 'ERR_ASSERTION' ? 'mismatch' : 'error')
      throw error
    }
    this.record(name, start)
    return value
  }

  report() {
    return {
      clock: 'driver performance.now()',
      percentiles: 'nearest rank over validated completions',
      intervals: Object.fromEntries(
        Array.from(this.#groups, ([name, { values, ...info }]) => [
          name,
          {
            ...info,
            attempts: values.length + info.errors + info.timeouts + info.mismatches,
            ...distribution(values),
          },
        ]),
      ),
    }
  }
}

// BSD ps reports M:SS.cc. Linux procps commonly reports [D-]HH:MM:SS.
// The cumulative CPU delta includes user and system time for one child.
export function parseProcessTime(value) {
  const m = /^(?:(\d+)-)?(?:(\d+):)?(\d+):([0-5]\d)(?:\.(\d{1,3}))?$/.exec(value)
  if (!m || (m[1] && !m[2]) || (m[2] && Number(m[3]) >= 60))
    throw new Error('Invalid process CPU reading')
  const seconds = ((Number(m[1] || 0) * 24 + Number(m[2] || 0)) * 60 + Number(m[3])) * 60 + Number(m[4])
  const cpuMs = seconds * 1000 + Number((m[5] || '').padEnd(3, '0'))
  if (!Number.isSafeInteger(cpuMs)) throw new Error('Invalid process CPU reading')
  return { cpuMs, resolutionMs: 10 ** (3 - (m[5]?.length || 0)) }
}

async function bytes(file, optional) {
  try {
    const info = await lstat(file)
    if (!info.isFile()) throw new Error('Expected a regular lab file')
    return info.size
  } catch (error) {
    if (optional && error.code === 'ENOENT') return 0
    throw new Error('Lab file unavailable')
  }
}

async function sample(child, pid, db, logs) {
  const start = now()
  if (child.pid !== pid || !child.running()) throw new Error('Lab child changed')
  const { stdout } = await execute('/bin/ps', ['-p', String(pid), '-o', 'pid=,time=,rss='], {
    env: { LC_ALL: 'C' },
    timeout: 3000,
    maxBuffer: 1024,
  })
  const at = (start + now()) / 2
  const [id, time, rss, ...rest] = stdout.trim().split(/\s+/)
  if (
    id !== String(pid) ||
    rest.length ||
    !/^[0-9]+$/.test(rss) ||
    !Number(rss) ||
    child.pid !== pid ||
    !child.running()
  )
    throw new Error('Missing lab process reading')
  const [database, wal, shm, ...sizes] = await Promise.all([
    bytes(db, false),
    bytes(db + '-wal', true),
    bytes(db + '-shm', true),
    ...logs.map((file) => bytes(file, true)),
  ])
  return {
    at,
    ...parseProcessTime(time),
    rssBytes: Number(rss) * 1024,
    files: {
      database,
      wal,
      shm,
      sqlite_with_wal: database + wal,
      logs: sizes.reduce((a, b) => a + b, 0),
    },
  }
}

function summarize(samples, intervalMs, failed) {
  const first = samples[0],
    last = samples.at(-1)
  const elapsed = last.at - first.at
  const cpu = last.cpuMs - first.cpuMs
  const valid = !failed && elapsed > 0 && cpu >= 0
  let peak = 0,
    gap = 0
  for (const [i, s] of samples.entries()) {
    peak = Math.max(peak, s.rssBytes)
    if (i) gap = Math.max(gap, s.at - samples[i - 1].at)
  }
  const files = Object.fromEntries(
    Object.keys(first.files).map((key) => [
      key,
      {
        start_bytes: first.files[key],
        end_bytes: last.files[key],
        growth_bytes: last.files[key] - first.files[key],
      },
    ]),
  )
  return {
    complete: valid,
    failed_samples: failed,
    samples: samples.length,
    interval_ms: intervalMs,
    max_gap_ms: round(gap),
    span_ms: round(elapsed),
    scope: 'panel process only, user plus system, 100% equals one CPU',
    cpu_ms: valid ? cpu : null,
    cpu_resolution_ms: first.resolutionMs,
    mean_cpu_percent: valid ? round((100 * cpu) / elapsed) : null,
    peak_sampled_rss_bytes: peak,
    files,
  }
}

// Take endpoints even on short runs. One in-flight sample at most. Discard
// raw output, file names and PIDs. Stop before restarting the panel.
export async function monitorProcess({ child, db, logs = [], intervalMs = 1000 }) {
  const pid = child?.pid
  if (
    !Number.isSafeInteger(pid) ||
    pid <= 1 ||
    typeof child?.running !== 'function' ||
    !Number.isSafeInteger(intervalMs) ||
    intervalMs < 100 ||
    intervalMs > 60000 ||
    !Array.isArray(logs) ||
    logs.length > 64 ||
    ![db, ...logs].every((p) => typeof p === 'string' && isAbsolute(p)) ||
    new Set([db, db + '-wal', db + '-shm', ...logs]).size !== logs.length + 3
  ) {
    throw new Error('Invalid lab measurement inputs')
  }
  const files = [...logs]
  const samples = []
  let failed = 0,
    timer,
    pending,
    stopping
  async function read() {
    try {
      const next = await sample(child, pid, db, files)
      if (samples.length && next.cpuMs < samples.at(-1).cpuMs) throw new Error('Process clock changed')
      samples.push(next)
    } catch {
      failed++
      if (!samples.length) throw new Error('Cannot measure the running lab process and database')
    }
  }
  function schedule() {
    if (stopping || failed) return
    timer = setTimeout(() => {
      pending = read().then(schedule)
    }, intervalMs)
    timer.unref()
  }
  await read()
  schedule()
  return {
    stop() {
      return (stopping ??= (async () => {
        clearTimeout(timer)
        await pending
        if (!failed) await read()
        return summarize(samples, intervalMs, failed)
      })())
    },
  }
}

export function monitorLab(lab, { intervalMs = 1000 } = {}) {
  const logs = ['shop.jsonl', 'second.jsonl'].flatMap((name) => [
    join(lab.root, name),
    join(lab.gateway, name),
  ])
  if (lab.stream) logs.push(lab.stream.nginx, lab.stream.app, lab.stream.linux)
  else logs.push(lab.linux)
  logs.push(join(lab.sink, 'receipts.jsonl'))
  return monitorProcess({ child: lab.children.get('panel'), db: lab.db, logs, intervalMs })
}
