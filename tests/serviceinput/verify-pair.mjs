// Exercise the standalone or unpacked native CLI with the exact example
// from both owner guides. No service, account or database is required.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import {
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

assert.equal(process.argv.length, 3, 'Supply the standalone or unpacked Blue SOC CLI')
assert(['darwin', 'linux'].includes(process.platform), 'The example uses POSIX private files')
const cli = resolve(process.argv[2])
assert(statSync(cli).isFile())

function guide(name) {
  return readFileSync(new URL('../../docs/' + name, import.meta.url), 'utf8')
}

function examples(name) {
  return [...guide(name).matchAll(/^```sh\n([\s\S]*?)\n```$/gm)].map((match) => match[1])
}

const steps = examples('service-input-pair.md')
assert.deepEqual(examples('service-input-pair.ru.md'), steps)
const base =
  './bluesoc-lite check-pair -nginx "$sample/nginx.jsonl" -app "$sample/app.jsonl" -route /api/orders'
assert.deepEqual(steps.slice(1), [base, base + ' -trust-gateway'])
function bundled(name) {
  assert.deepEqual(
    examples(name).filter((item) => item.includes(' check-pair ')),
    ['sample="$HOME/blue-pair-sample" &&\n' + base, base + ' -trust-gateway'],
  )
  const rows = guide(name)
    .match(/^```jsonl\n([\s\S]*?)\n```$/m)[1]
    .split('\n')
  return rows.slice(0, 2).map((row) => JSON.parse(row))
}
const bundledSamples = bundled('service-vps.md')
assert.deepEqual(bundled('service-vps.ru.md'), bundledSamples)
const setup = steps[0].split('\n')
assert.deepEqual(setup.slice(0, 3), [
  'umask 077 &&',
  'sample="$HOME/blue-pair-sample" &&',
  'mkdir -m 700 "$sample" &&',
])
assert.equal(setup.length, 5)

// Interpret the two literal synthetic records. Never execute Markdown as
// shell code, even if the documentation has changed.
function sample(row, name) {
  const match = /^printf '%s\\n' '(\{[^']*\})' > "\$sample\/(nginx|app)\.jsonl"( &&)?$/.exec(row)
  assert.equal(match?.[2], name)
  assert.equal(Boolean(match[3]), name === 'nginx')
  return JSON.parse(match[1])
}
const nginx = sample(setup[3], 'nginx')
const app = sample(setup[4], 'app')
assert.match(nginx.request_id, /^[0-9a-f]{32}$/)
assert.equal(nginx.request_id, app.request_id)
const home = mkdtempSync(join(resolve(tmpdir()), 'blue-pair-'))
const dir = join(home, 'blue-pair-sample')
const edge = join(dir, 'nginx.jsonl')
const backend = join(dir, 'app.jsonl')
const args = ['-nginx', edge, '-app', backend, '-route', '/api/orders']

function review(options, status = 0) {
  const before = [edge, backend].map((file) => readFileSync(file))
  const result = spawnSync(cli, ['check-pair', ...options], {
    cwd: home,
    env: { HOME: home, TMPDIR: home, LC_ALL: 'C', GOMAXPROCS: '1' },
    encoding: 'utf8',
    timeout: 10000,
    maxBuffer: 16384,
  })
  assert.ifError(result.error)
  assert.equal(result.status, status)
  const text = result.stdout + result.stderr
  for (const hidden of [
    home,
    nginx.id,
    app.id,
    app.request_id,
    app.route,
    app.ts,
    bundledSamples[0].request_id,
    'OMIT',
  ]) {
    assert(!text.includes(hidden), 'a path or sample value appeared in CLI output')
  }
  assert.deepEqual(readdirSync(home), ['blue-pair-sample'])
  assert.deepEqual(readdirSync(dir).sort(), ['app.jsonl', 'nginx.jsonl'])
  assert.deepEqual(
    [edge, backend].map((file) => readFileSync(file)),
    before,
  )
  if (status) {
    assert.equal(result.stdout, '')
    assert(result.stderr.trim())
    return
  }
  assert.equal(result.stderr, '')
  const report = JSON.parse(result.stdout)
  assert(report.next_check.guidance.length > 0)
  return report
}

try {
  mkdirSync(dir, { mode: 0o700 })
  writeFileSync(edge, JSON.stringify(nginx) + '\n', { flag: 'wx', mode: 0o600 })
  writeFileSync(backend, JSON.stringify(app) + '\n', { flag: 'wx', mode: 0o600 })
  const untrusted = review(args)
  assert.equal(untrusted.paired_requests, 0)
  assert.equal(untrusted.nginx.ignored_request_id, 1)
  assert.equal(untrusted.app.ignored_request_id, 1)
  assert.equal(untrusted.next_check.code, 'verify_gateway')
  const trusted = [...args, '-trust-gateway']
  const paired = review(trusted)
  assert.equal(paired.paired_requests, 1)
  assert.equal(paired.counted_requests, 1)
  assert.equal(paired.next_check.code, 'review_registration')
  const mismatch = { ...app, method: 'POST', route: '/other', extra: 'OMIT' }
  writeFileSync(backend, JSON.stringify(mismatch) + '\n')
  assert.equal(review(trusted).next_check.code, 'review_routes')
  const ambiguous = review([...trusted, '-route', '/other'])
  assert.equal(ambiguous.paired_requests, 0)
  assert.equal(ambiguous.different_request_pairs, 1)
  assert.equal(ambiguous.different_method_pairs, 1)
  assert.equal(ambiguous.different_route_pairs, 1)
  writeFileSync(backend, JSON.stringify({ ...app, request_id: undefined }) + '\n')
  assert.equal(review(trusted).next_check.code, 'export_request_id')
  review([...args, '-apply', '-db', join(home, 'OMIT')], 2)
  writeFileSync(backend, JSON.stringify(app))
  review(trusted, 2)
  writeFileSync(edge, JSON.stringify(bundledSamples[0]) + '\n')
  writeFileSync(backend, JSON.stringify(bundledSamples[1]) + '\n')
  assert.equal(review(args).next_check.code, 'verify_gateway')
  assert.equal(review(trusted).paired_requests, 1)
  console.log(
    'Offline pair review passed both guides, trust, scoped routes, missing IDs, mismatches and incomplete inputs.',
  )
} finally {
  rmSync(home, { recursive: true, force: true })
}
