#!/usr/bin/env node

import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { constants as fsConstants } from 'node:fs'
import {
  access,
  chmod,
  lstat,
  mkdir,
  mkdtemp,
  readFile,
  rename,
  rm,
  stat,
  writeFile,
} from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'

const MAX_OUTPUT_BYTES = 4 * 1024 * 1024
const BENCHMARK_TIMEOUT_MS = 180_000
const DEFAULT_SCALES = [10_000, 100_000]
const SEED = 42_027

class UsageError extends Error {}

function usage() {
  return [
    'Usage:',
    '  node tests/release/performance.mjs --output .work/evidence/performance.json [--events N] [--replace]',
    '  node tests/release/performance.mjs --self-test',
  ].join('\n')
}

function parseArguments(argv) {
  const options = { output: '', events: null, replace: false, selfTest: false }
  for (let index = 0; index < argv.length; index++) {
    const argument = argv[index]
    if (argument === '--output') {
      if (options.output || index + 1 >= argv.length) throw new UsageError('--output requires one value')
      options.output = argv[++index]
    } else if (argument === '--events') {
      if (options.events !== null || index + 1 >= argv.length) {
        throw new UsageError('--events requires one value')
      }
      const value = Number(argv[++index])
      if (!Number.isSafeInteger(value) || value < 1 || value > 100_000) {
        throw new UsageError('--events must be an integer from 1 through 100000')
      }
      options.events = value
    } else if (argument === '--replace') {
      options.replace = true
    } else if (argument === '--self-test') {
      options.selfTest = true
    } else {
      throw new UsageError('unknown argument: ' + argument)
    }
  }
  if (options.selfTest) {
    if (options.output || options.events !== null || options.replace) {
      throw new UsageError('--self-test cannot be combined with other options')
    }
  } else if (!options.output) {
    throw new UsageError('--output is required')
  }
  return options
}

function within(parent, candidate) {
  const relative = path.relative(parent, candidate)
  return (
    relative !== '' &&
    relative !== '..' &&
    !relative.startsWith('..' + path.sep) &&
    !path.isAbsolute(relative)
  )
}

async function existingPathType(filename) {
  try {
    return await lstat(filename)
  } catch (error) {
    if (error?.code === 'ENOENT') return null
    throw error
  }
}

async function assertNoSymlinkComponents(root, target) {
  const relative = path.relative(root, target)
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) {
    throw new Error('output leaves the repository')
  }
  let current = root
  for (const component of relative.split(path.sep).filter(Boolean)) {
    current = path.join(current, component)
    const info = await existingPathType(current)
    if (!info) continue
    if (info.isSymbolicLink()) throw new Error('output path contains a symbolic link')
  }
}

async function prepareOutput(root, value, replace) {
  if (value.includes('\u0000')) throw new Error('output path contains a NUL byte')
  const work = path.resolve(root, '.work')
  const output = path.resolve(root, value)
  if (!within(work, output)) throw new Error('output must be a file below .work')
  if (path.extname(output) !== '.json') throw new Error('output must use a .json suffix')
  await assertNoSymlinkComponents(root, output)
  await mkdir(path.dirname(output), { recursive: true, mode: 0o700 })
  await assertNoSymlinkComponents(root, output)
  const existing = await existingPathType(output)
  if (existing) {
    if (!existing.isFile() || existing.nlink !== 1) {
      throw new Error('output must be one ordinary file')
    }
    if (existing.size > 0 && !replace) {
      throw new Error('refusing to overwrite a nonempty report without --replace')
    }
  }
  return output
}

function runProcess(executable, arguments_, options = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(executable, arguments_, {
      cwd: options.cwd,
      env: options.env,
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    const chunks = { stdout: [], stderr: [] }
    const sizes = { stdout: 0, stderr: 0 }
    let settled = false
    let timer
    const finish = (error, result) => {
      if (settled) return
      settled = true
      if (timer) clearTimeout(timer)
      if (error) reject(error)
      else resolve(result)
    }
    const capture = (name) => (chunk) => {
      sizes[name] += chunk.length
      if (sizes[name] > (options.maxBytes ?? MAX_OUTPUT_BYTES)) {
        child.kill('SIGKILL')
        finish(new Error(name + ' exceeded the bounded capture limit'))
        return
      }
      chunks[name].push(chunk)
    }
    child.stdout.on('data', capture('stdout'))
    child.stderr.on('data', capture('stderr'))
    child.once('error', (error) => finish(error))
    child.once('exit', (code, signal) =>
      finish(null, {
        code: Number.isInteger(code) ? code : 1,
        signal: signal ?? null,
        stdout: Buffer.concat(chunks.stdout).toString('utf8'),
        stderr: Buffer.concat(chunks.stderr).toString('utf8'),
      }),
    )
    timer = setTimeout(() => {
      child.kill('SIGKILL')
      finish(new Error('benchmark exceeded the time limit'))
    }, options.timeoutMs ?? BENCHMARK_TIMEOUT_MS)
  })
}

function finiteNumber(value, name, { integer = false, minimum = 0 } = {}) {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < minimum) {
    throw new Error('benchmark returned invalid ' + name)
  }
  if (integer && !Number.isSafeInteger(value)) throw new Error('benchmark returned non-integer ' + name)
  return value
}

function parseBenchmark(stdout, expectedScales) {
  const lines = stdout
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
  if (lines.length < 3) throw new Error('benchmark output is incomplete')
  const environmentMatch = lines[0].match(
    /^Lite ([a-z0-9]+)\/([a-z0-9_]+) (go\S+) cpu=("(?:[^"\\]|\\.)*") logical_cpus=(\d+) gomaxprocs=(\d+) ram_bytes=(-?\d+)$/,
  )
  if (!environmentMatch) throw new Error('benchmark environment line is malformed')
  const engineMatch = lines[1].match(/^buildmode=(\S+) sqlite=(\S+) engine=(\S+) mapping=(\S+)$/)
  if (!engineMatch) throw new Error('benchmark engine line is malformed')
  const workloadMatch = lines[2].match(
    /^seed=(\d+) runs=1 per scale, serial, in-process HTTP, fresh SQLite per scale, <=(\d+) rows per workspace, one warm-up query per workspace, RSS is process high-water, -1 means unavailable$/,
  )
  if (!workloadMatch || Number(workloadMatch[1]) !== SEED) {
    throw new Error('benchmark workload declaration is malformed')
  }
  const resultLines = lines.slice(3)
  if (resultLines.length !== expectedScales.length) {
    throw new Error('benchmark returned the wrong number of scale results')
  }
  const results = resultLines.map((line, index) => {
    let raw
    try {
      raw = JSON.parse(line)
    } catch {
      throw new Error('benchmark result is not JSON')
    }
    const events = finiteNumber(raw.Events, 'Events', { integer: true, minimum: 1 })
    if (events !== expectedScales[index]) throw new Error('benchmark scale order changed')
    if (typeof raw.Failure !== 'string') throw new Error('benchmark Failure field is invalid')
    return {
      events,
      workspaces: finiteNumber(raw.Workspaces, 'Workspaces', { integer: true, minimum: 1 }),
      accepted: finiteNumber(raw.Accepted, 'Accepted', { integer: true }),
      duplicates: finiteNumber(raw.Duplicates, 'Duplicates', { integer: true }),
      alerts_rule_a: finiteNumber(raw.AlertsA, 'AlertsA', { integer: true }),
      matches_rule_b: finiteNumber(raw.MatchesB, 'MatchesB', { integer: true }),
      startup_ms: finiteNumber(raw.StartupMS, 'StartupMS'),
      import_ms: finiteNumber(raw.ImportMS, 'ImportMS'),
      rows_per_second: finiteNumber(raw.RowsPerSecond, 'RowsPerSecond'),
      retry_ms: finiteNumber(raw.RetryMS, 'RetryMS'),
      rule_b_evaluation_ms: finiteNumber(raw.EvalBMS, 'EvalBMS'),
      measured_search_pages: finiteNumber(raw.Queries, 'Queries', { integer: true, minimum: 1 }),
      search_page_p50_ms: finiteNumber(raw.P50MS, 'P50MS'),
      search_page_p95_ms: finiteNumber(raw.P95MS, 'P95MS'),
      database_bytes: finiteNumber(raw.DatabaseBytes, 'DatabaseBytes', {
        integer: true,
        minimum: 1,
      }),
      process_peak_rss_bytes:
        raw.ProcessPeakRSSBytes === -1
          ? null
          : finiteNumber(raw.ProcessPeakRSSBytes, 'ProcessPeakRSSBytes', {
              integer: true,
              minimum: 1,
            }),
      failure: raw.Failure || null,
    }
  })
  return {
    environment: {
      os: environmentMatch[1],
      architecture: environmentMatch[2],
      go_version: environmentMatch[3],
      cpu: JSON.parse(environmentMatch[4]),
      logical_cpus: Number(environmentMatch[5]),
      gomaxprocs: Number(environmentMatch[6]),
      ram_bytes: Number(environmentMatch[7]) < 0 ? null : Number(environmentMatch[7]),
      node_version: process.version,
      build_mode: engineMatch[1],
      sqlite_version: engineMatch[2],
      detection_engine: engineMatch[3],
      field_mapping: engineMatch[4],
    },
    workload: {
      seed: SEED,
      runs_per_scale: 1,
      execution: 'serial_in_process_http',
      storage_state: 'cold_fresh_sqlite_per_scale',
      search_state: 'warm_after_one_query_per_workspace',
      maximum_rows_per_workspace: Number(workloadMatch[2]),
      requested_scales: expectedScales,
    },
    results,
  }
}

async function sourceRevision(root) {
  const revision = await runProcess('git', ['rev-parse', 'HEAD'], {
    cwd: root,
    maxBytes: 64 * 1024,
    timeoutMs: 10_000,
    env: process.env,
  }).catch(() => null)
  const status = await runProcess('git', ['status', '--porcelain=v1', '--untracked-files=all'], {
    cwd: root,
    maxBytes: MAX_OUTPUT_BYTES,
    timeoutMs: 10_000,
    env: process.env,
  }).catch(() => null)
  const hash = revision?.code === 0 ? revision.stdout.trim() : ''
  const validHash = /^[0-9a-f]{40}$/.test(hash) ? hash : null
  return {
    source_revision:
      status?.code === 0 && status.stdout.length === 0 && validHash ? validHash : 'WORKTREE',
    baseline_revision: validHash,
  }
}

async function atomicReport(filename, report) {
  const temporary = filename + '.tmp-' + process.pid + '-' + Date.now()
  const contents = JSON.stringify(report, null, 2) + '\n'
  await writeFile(temporary, contents, { encoding: 'utf8', mode: 0o600, flag: 'wx' })
  await chmod(temporary, 0o600)
  await rename(temporary, filename)
}

async function runSelfTest(root) {
  const sample = [
    'Lite darwin/arm64 go1.26.4 cpu="Test CPU" logical_cpus=8 gomaxprocs=8 ram_bytes=8589934592',
    'buildmode=exe sqlite=3.50.4 engine=sigma-lite/1 mapping=event-attrs/1',
    'seed=42027 runs=1 per scale, serial, in-process HTTP, fresh SQLite per scale, <=10000 rows per workspace, one warm-up query per workspace, RSS is process high-water, -1 means unavailable',
    '{"Events":10000,"Workspaces":1,"Accepted":10000,"Duplicates":10000,"AlertsA":1000,"MatchesB":500,"StartupMS":1,"ImportMS":2,"RowsPerSecond":5000,"RetryMS":1,"EvalBMS":1,"Queries":100,"P50MS":1,"P95MS":2,"DatabaseBytes":3,"ProcessPeakRSSBytes":4,"Failure":""}',
  ].join('\n')
  const parsed = parseBenchmark(sample, [10_000])
  assert.equal(parsed.results[0].search_page_p95_ms, 2)
  assert.equal(parsed.workload.search_state, 'warm_after_one_query_per_workspace')
  assert.throws(() => parseBenchmark(sample.replace('seed=42027', 'seed=9'), [10_000]))
  assert.throws(() => parseBenchmark(sample, [100_000]))
  assert.throws(() => parseArguments(['--events', '100001', '--output', '.work/x.json']))
  await assert.rejects(() => prepareOutput(root, 'outside.json', false))

  const parent = await mkdtemp(path.join(path.resolve(root, '.work'), 'performance-self-test-'))
  try {
    const existing = path.join(parent, 'existing.json')
    await writeFile(existing, '{}\n', { mode: 0o600 })
    const relativeExisting = path.relative(root, existing)
    await assert.rejects(() => prepareOutput(root, relativeExisting, false))
    assert.equal(await prepareOutput(root, relativeExisting, true), existing)
    const linked = path.join(parent, 'linked')
    await import('node:fs/promises').then(({ symlink }) => symlink(parent, linked))
    await assert.rejects(() =>
      prepareOutput(root, path.join(path.relative(root, linked), 'x.json'), false),
    )
  } finally {
    await rm(parent, { recursive: true, force: true })
  }
  console.log(JSON.stringify({ schema_version: 1, status: 'PASS', checks: 9, network: false }, null, 2))
}

async function main() {
  const options = parseArguments(process.argv.slice(2))
  const root = process.cwd()
  await access(path.join(root, 'go.mod'), fsConstants.R_OK)
  await access(path.join(root, 'tests', 'perf', 'main.go'), fsConstants.R_OK)
  await mkdir(path.join(root, '.work'), { recursive: true, mode: 0o700 })
  if (options.selfTest) {
    await runSelfTest(root)
    return
  }

  const output = await prepareOutput(root, options.output, options.replace)
  const temporaryRoot = await mkdtemp(path.join(root, '.work', 'performance-run-'))
  const arguments_ = ['run', './tests/perf']
  const expectedScales = options.events === null ? DEFAULT_SCALES : [options.events]
  if (options.events !== null) arguments_.push('-events', String(options.events))
  const startedAt = new Date()
  const monotonicStart = performance.now()
  let execution
  try {
    execution = await runProcess('go', arguments_, {
      cwd: root,
      timeoutMs: BENCHMARK_TIMEOUT_MS,
      env: {
        ...process.env,
        GOCACHE: path.join(root, '.work', 'go-cache'),
        GOPROXY: 'off',
        GOSUMDB: 'off',
        TMPDIR: temporaryRoot,
      },
    })
  } finally {
    await rm(temporaryRoot, { recursive: true, force: true })
  }
  const elapsedMs = performance.now() - monotonicStart
  const revision = await sourceRevision(root)
  let parsed = null
  let parseFailure = null
  try {
    parsed = parseBenchmark(execution.stdout, expectedScales)
  } catch (error) {
    parseFailure = error instanceof Error ? error.message : 'benchmark output could not be parsed'
  }
  const successful = execution.code === 0 && execution.signal === null && parsed !== null
  const report = {
    schema_version: 1,
    status: successful ? 'PASS' : 'FAIL',
    checked_at_utc: startedAt.toISOString(),
    ...revision,
    command: ['go', ...arguments_].join(' '),
    exit_status: execution.code,
    signal: execution.signal,
    wrapper_elapsed_ms: elapsedMs,
    timeout_ms: BENCHMARK_TIMEOUT_MS,
    environment: parsed?.environment ?? {
      os: os.platform(),
      architecture: os.arch(),
      go_version: null,
      cpu: null,
      logical_cpus: os.cpus().length,
      gomaxprocs: null,
      ram_bytes: os.totalmem(),
      node_version: process.version,
      build_mode: null,
      sqlite_version: null,
      detection_engine: null,
      field_mapping: null,
    },
    workload: parsed?.workload ?? {
      seed: SEED,
      runs_per_scale: 1,
      execution: 'serial_in_process_http',
      storage_state: 'cold_fresh_sqlite_per_scale',
      search_state: 'warm_after_one_query_per_workspace',
      maximum_rows_per_workspace: 10_000,
      requested_scales: expectedScales,
    },
    results: parsed?.results ?? [],
    unavailable_metrics: [
      'event_to_screen_p50_ms',
      'event_to_screen_p95_ms',
      'event_to_screen_p99_ms',
      'query_p99_ms',
      'cpu_utilization',
      'dropped_records_after_restart',
      'memory_growth_over_time',
    ],
    limitations: [
      'One serial run per scale is bounded evidence, not a capacity claim.',
      'The harness uses in-process HTTP and does not measure a listener, SSE delivery, browser rendering, or event-to-screen latency.',
      'Each scale uses fresh temporary SQLite storage; search pages are measured after one warm-up query per workspace.',
      'Import excludes synthetic event generation and includes JSON handling, production ingestion, SQLite writes, rule A evaluation, correlation, and response decoding.',
      'Process peak RSS is a high-water mark for this process; a null value means the platform did not expose it.',
    ],
    diagnostic: successful
      ? null
      : (parseFailure ?? 'benchmark exited without a complete successful report'),
  }
  await atomicReport(output, report)
  console.log(
    JSON.stringify(
      {
        status: report.status,
        scales: expectedScales,
        output: path.relative(root, output).split(path.sep).join('/'),
        wrapper_elapsed_ms: report.wrapper_elapsed_ms,
        unavailable_metrics: report.unavailable_metrics,
      },
      null,
      2,
    ),
  )
  if (!successful) process.exitCode = 1
}

try {
  await main()
} catch (error) {
  const message = error instanceof Error ? error.message : 'unknown performance wrapper error'
  if (error instanceof UsageError) {
    console.error(message + '\n' + usage())
  } else {
    console.error(message.replace(/\/Users\/[^/\s]+/g, '<home>'))
  }
  process.exitCode = 2
}
