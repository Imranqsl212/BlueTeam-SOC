// Owner-driven acceptance exercise. The separate Linux kit exercise is
// intentionally reported on its own so a guest build is never inferred.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { revision } from './revision.mjs'
import { Lab } from '../../ops/protection/runtime.mjs'
import { browse, register } from './browser.mjs'
import { exerciseIncident } from './incident.mjs'
import { verifyServiceRoles } from '../browser/services-lab.mjs'
import { manualJourney, revokeReview } from './journey.mjs'
import { verifyIsolation, verifyRuleReview } from './isolation.mjs'
import { verifyRegression } from './regression.mjs'
import { automaticRestore, preserveAdminChange, restoreSource, stopSource } from './recovery.mjs'

process.umask(0o077)
const args = process.argv.slice(2)
if (args.length > 1 || (args.length === 1 && args[0] !== '--full'))
  throw new Error('Usage: node tests/protection/verify.mjs [--full]')
const duration = args.length === 1 ? 600 : 35
const expected = Array.from({ length: 12 }, (_, i) => 'A' + String(i + 1).padStart(2, '0'))
const result = {
  profile: 'service-acceptance-v1',
  source: { start: revision() },
  status: 'FAIL',
  started: new Date().toISOString(),
  system: [process.platform, process.arch],
  controls: 'private Nginx and ordinary loopback GETs',
  evidence: 'synthetic files, two local applications and isolated Linux collector',
  reviewer: 'isolated Team with disposable PostgreSQL and SQLite',
  seconds: duration,
  checks: Object.fromEntries(expected.map((id) => [id, { status: 'NOT RUN' }])),
  separate: { A13: 'See docs/service-input-build.md and the isolated kit test result.' },
  detail: {},
  cleaned: false,
}
let phase = 'setup'
const t0 = performance.now()
const record = (name, details) => {
  const row = { at_ms: Math.round(performance.now() - t0), ...details }
  if (expected.includes(name)) {
    assert.equal(result.checks[name].status, 'NOT RUN')
    result.checks[name] = { status: 'PASS', ...row }
  } else result.detail[name] = row
  process.stderr.write(name + ' completed at ' + row.at_ms + ' ms\n')
}
const step = (s) => {
  phase = s
  process.stderr.write('Checking ' + s + '\n')
}
function fail(error) {
  const stack = String(error?.stack || '').split('\n')
  // Print only the check and locations in source. Even a failed assertion
  // must not dump a response body, temporary directory or access material.
  const sites = stack
    .map(
      (v) =>
        v.match(
          /(?:browser|incident|journey|isolation|regression|recovery|runtime|processes|postgres|services-lab|case-edit|client|verify)\.mjs:\d+:\d+/,
        )?.[0],
    )
    .filter(Boolean)
  const safe = ['Error', 'TimeoutError', 'TypeError', 'AssertionError', 'AbortError']
  const reason = {
    phase,
    kind: safe.includes(error?.name) ? error.name : 'failure',
    sites: sites.slice(0, 5),
    browserStep: ['new-context', 'new-page', 'route', 'close-context', 'close-browser'].includes(
      error?.browserStep,
    )
      ? error.browserStep
      : undefined,
  }
  if (result.checks[phase]?.status === 'NOT RUN') result.checks[phase] = { status: 'FAIL', ...reason }
  ;(result.failures ??= []).push(reason)
  result.status = 'FAIL'
  process.exitCode = 1
}

let lab
const interrupt = () => {
  process.exitCode = 1
  if (lab) void lab.close().catch(() => {})
}
process.once('SIGINT', interrupt)
process.once('SIGTERM', interrupt)
try {
  lab = new Lab({ team: true, duration })
  result.sha256 = Object.fromEntries(
    Object.entries(lab.commands).map(([name, path]) => [
      name,
      createHash('sha256').update(readFileSync(path)).digest('hex'),
    ]),
  )
  await lab.start()
  step('A01')
  await browse(lab, 'admin', async (ui) => {
    const shop = await register(ui, 'shop')
    record('A01', {
      sources: ['nginx', 'app', 'linux'],
      service: 'shop',
      model: false,
      registrationPosts: 1,
    })
    step('A02')
    const peer = await register(ui, 'second')
    assert.notEqual(shop, peer)
    record('A02', { applications: 2, perApplication: { requests: 1, records: 2, paired: 1 } })
  })
  step('A03')
  const id = await exerciseIncident(lab, (name, value) => {
    record(name, value)
    if (name === 'A03') step('A04')
  })
  step('A12')
  record('roles', await verifyServiceRoles(lab, id))
  const isolation = await verifyIsolation(lab, id)
  await revokeReview(lab, id)
  record('A12', isolation)
  step('rules')
  record('thresholdReview', await verifyRuleReview(lab))
  step('A05')
  const secondVersion = await manualJourney(lab, id, (name, details) => {
    record(name, details)
    if (name === 'A05') step('A06')
    if (name === 'A06') step('A07')
    if (name === 'A07') step('A08')
  })
  step('A10')
  const stopped = await stopSource(lab)
  step('A11')
  record('A11', await verifyRegression(lab, id))
  step('A10')
  record('A10', await restoreSource(lab, stopped))
  step('A08')
  const automatic = await automaticRestore(lab, id, secondVersion, (name, value) =>
    record(name + '_' + value.seconds, value),
  )
  assert.equal(automatic.activationCount, 1)
  record('A08', automatic)
  step('A09')
  const conflict = await preserveAdminChange(lab, id)
  record('A09', { ...conflict, repeatedApproval: true, repeatedRollback: true, commandsPerIntent: 1 })
  assert.ok(Object.values(result.checks).every((c) => c.status === 'PASS'))
  result.status = 'PASS'
} catch (error) {
  fail(error)
} finally {
  phase = 'cleanup'
  try {
    await lab?.close()
    result.cleaned = true
  } catch (error) {
    fail(error)
  }
  process.off('SIGINT', interrupt)
  process.off('SIGTERM', interrupt)
  if (process.exitCode) result.status = 'FAIL'
  result.elapsed_ms = Math.round(performance.now() - t0)
  result.finished = new Date().toISOString()
  result.source.end = revision()
  process.stdout.write(JSON.stringify(result, null, 2) + '\n')
}
