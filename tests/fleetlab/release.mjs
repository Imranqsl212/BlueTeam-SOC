// Run only on the isolated Linux jobs after validating the RC2 archives.
// Keep browser diagnostics, identifiers, paths and child output off public logs.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, readFileSync } from 'node:fs'

const arch = process.argv[2]
assert.equal(process.env.GITHUB_ACTIONS, 'true')
assert.equal(process.env.BLUE_DOCKER_CONTEXT, 'default')
assert.equal(process.platform, 'linux')
assert.equal(arch, process.arch === 'x64' ? 'amd64' : 'arm64')
const archive = '.work/blue-soc-agent-linux-' + arch + '.tar.gz'
const digest = readFileSync(archive + '.sha256', 'ascii').split(' ')[0]
assert.match(digest, /^[a-f0-9]{64}$/)
const report = '.work/shots/team-live-setup-' + arch + '/timings.json'
assert(!existsSync(report))
const run = spawnSync(
  'python3',
  ['-I', '-B', 'ops/agent/verify_linux.py', archive, digest, '--exercise'],
  { encoding: 'utf8', timeout: 240000 },
)
if (run.status !== 0) {
  const stages = [
    'Verified Linux',
    'Private cluster ready',
    'Two UI servers and clean browser ready',
    'Opening Add server',
    'Queue validated',
    'Windows instructions checked',
    'First device reporting',
    'Both analysts verified one record and regression',
    'Second device verified in Add server',
    'Two live browsers',
    'Restart, replay, access and device revocation verified',
  ]
  const stage = stages.filter((s) => run.stdout?.includes(s)).at(-1) || 'initialization'
  const line = run.stderr?.match(/team-fleet\.mjs:(\d+):/)?.[1] || 'unknown'
  const kind =
    run.stderr?.match(/\b(TimeoutError|AssertionError|TypeError|ReferenceError|SyntaxError)\b/)?.[1] ||
    'nonzero exit'
  assert.fail('Team lab ' + kind + ' after ' + stage + ' at team-fleet.mjs line ' + line)
}
const data = JSON.parse(readFileSync(report))
assert.equal(data.status, 'PASS')
assert.equal(data.linux_arch, arch)
assert.equal(data.archive_sha256, digest)
assert.equal(data.server_sha256, createHash('sha256').update(readFileSync('bin/bluesoc')).digest('hex'))
const window = data.network_window
const metrics = {
  first_ms: data.trigger_to_both_ms,
  rows: window.events,
  displays: window.ingest_to_render_ms.samples,
  p95_ms: window.ingest_to_render_ms.p95,
  missing: window.missing,
  queue: data.queue,
  pending: data.drained,
  duplicates: data.duplicates,
  before: data.verified_before_restore,
  after: data.verified_after_restore,
  revoked: data.revoked_devices,
  removed: data.removed_installations,
}
assert(Object.values(metrics).every((n) => Number.isFinite(n) && n >= 0))
assert(metrics.rows > 0 && metrics.displays === 2 * metrics.rows && metrics.missing === 0)
assert(metrics.queue > 0 && metrics.pending === 0 && metrics.duplicates > 0)
assert(metrics.before > 0 && metrics.before === metrics.after)
assert(metrics.revoked === 2 && metrics.removed === 2 && data.process_vs_heartbeat === true)
assert(data.local_pause_verified && data.errors === 0)
console.log('PASS released server and two isolated devices', arch, JSON.stringify(metrics))
