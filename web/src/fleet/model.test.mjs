import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  artifactIssues,
  assessReachability,
  canRequestEnrollment,
  canVerifyConnection,
  draftIssues,
  formatExactBytes,
  isLoopbackHost,
  isValidServerLabel,
  normalizeStages,
} from './model.ts'

const draft = {
  workspaceID: 'team-a',
  label: 'server-01',
  os: 'macos',
  arch: 'arm64',
  profileID: 'transparent-local-v1',
  receiverMode: 'private_team',
}
const workspaces = [{ id: 'team-a', label: 'Team A' }]
const profiles = [{ id: 'transparent-local-v1', label: 'Local', summary: 'Exact local profile' }]
const targets = [{ os: 'macos', arch: 'arm64', state: 'verified_local' }]
const artifact = {
  state: 'ready',
  path: '/private/synthetic/collector',
  sha256: 'a'.repeat(64),
  signature: 'verified',
}
const enrollment = { grant: 'available', state: 'not_enrolled' }

test('validate labels and keep loopback scoped to the same machine', () => {
  for (const label of ['server-01', 'db.prod_2', 'A']) assert.equal(isValidServerLabel(label), true)
  for (const label of ['', '-server', 'server space', 'a'.repeat(64)]) {
    assert.equal(isValidServerLabel(label), false)
  }
  for (const host of ['localhost', '127.0.0.1', '127.42.1.9', '::1', '[::1]']) {
    assert.equal(isLoopbackHost(host), true)
  }
  assert.equal(isLoopbackHost('10.0.0.4'), false)
  assert.equal(isLoopbackHost('127.999.0.1'), false)
  assert.deepEqual(assessReachability('same_machine', 'http://127.0.0.1:8123'), {
    tone: 'warning',
    code: 'same_machine_loopback',
    host: '127.0.0.1',
  })
  assert.equal(assessReachability('private_team', 'http://127.0.0.1:8123').code, 'loopback_not_remote')
  assert.equal(assessReachability('private_team', 'http://team.internal:8123').code, 'tls_required')
  assert.equal(
    assessReachability('always_on_tls', 'https://receiver.team.example').code,
    'reachable_shape',
  )
})

test('derive preparation issues only from explicit workspace, target, profile and receiver facts', () => {
  assert.deepEqual(
    draftIssues(draft, workspaces, profiles, targets, 'https://receiver.team.example'),
    [],
  )
  assert.deepEqual(
    draftIssues(
      { ...draft, workspaceID: '', label: 'bad label', os: 'windows' },
      workspaces,
      profiles,
      targets,
      'http://127.0.0.1:8123',
    ),
    ['workspace_missing', 'label_invalid', 'target_missing', 'receiver_blocked'],
  )
  assert.deepEqual(
    draftIssues(
      draft,
      workspaces,
      profiles,
      [{ os: 'macos', arch: 'arm64', state: 'fixture_only' }],
      'https://receiver.team.example',
    ),
    ['target_fixture_only'],
  )
})

test('require a local path, exact digest, verified signature and backend grant for enrollment', () => {
  assert.deepEqual(artifactIssues(artifact), [])
  assert.equal(canRequestEnrollment(artifact, enrollment), true)
  const unsigned = { ...artifact, sha256: 'not-a-digest', signature: 'unsigned' }
  assert.deepEqual(artifactIssues(unsigned), [
    'artifact_digest_invalid',
    'artifact_signature_unverified',
  ])
  assert.equal(canRequestEnrollment(unsigned, enrollment), false)
  assert.equal(canRequestEnrollment(artifact, { grant: 'unavailable', state: 'not_enrolled' }), false)
})

test('separate a receiver check from enrollment and genuine event evidence', () => {
  const receiver = { url: 'https://receiver.team.example', state: 'configured', tls: 'verified' }
  assert.equal(canVerifyConnection(draft, receiver, { grant: 'available', state: 'enrolled' }), true)
  assert.equal(canVerifyConnection(draft, receiver, enrollment), false)

  const ladder = normalizeStages([
    { id: 'receiver', state: 'complete', evidence: 'receiver-check-1' },
    { id: 'first_event', state: 'complete' },
    { id: 'rule', state: 'complete' },
  ])
  assert.deepEqual(
    ladder.map(({ id, state }) => [id, state]),
    [
      ['receiver', 'complete'],
      ['enrollment', 'unavailable'],
      ['heartbeat', 'unavailable'],
      ['first_event', 'blocked'],
      ['rule', 'blocked'],
      ['ui_delivery', 'unavailable'],
    ],
  )
  assert.equal(ladder[3].correction, 'first_event_evidence')
  assert.equal(ladder[4].correction, 'stage_evidence')
})

test('format exact storage bytes without rounding or invented zeroes', () => {
  assert.equal(formatExactBytes(4096, 'en'), '4,096 bytes')
  assert.match(formatExactBytes(4096, 'ru'), /^4[\s\u00a0]096 байт$/)
  assert.equal(formatExactBytes(null, 'en'), null)
  assert.equal(formatExactBytes(-1, 'en'), null)
})
