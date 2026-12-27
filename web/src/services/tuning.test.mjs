import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  applied,
  applyRequest,
  compareRows,
  defaults,
  parseMinimums,
  previewRequest,
  profileDraft,
  validComparison,
  validProfile,
} from './tuning.ts'

const current = { ...defaults, revision: 'base', can_change: true }
const candidate = { revision: 'base', min_denied: 7, min_errors: 5 }
const draft = profileDraft(candidate)
const match = {
  rule: 'auth_denials',
  route: '/api/login',
  training: false,
  requests: 8,
  before: true,
  after: false,
  reason: 'raised_minimum',
}
const training = { ...match, training: true, before: true, after: true, reason: 'training' }
const steady = { ...match, route: '/api/orders', before: false, after: false, reason: 'unchanged' }
const preview = {
  ...candidate,
  preview_id: 'review-one',
  observations: 16,
  truncated: false,
  rows: [match, training, steady],
  expires_at: '2026-01-01T13:15:30Z',
}
const expiry = Date.parse(preview.expires_at)

test('Service minimums are bounded integers and preserve the two independent controls', () => {
  assert.deepEqual(defaults, { min_denied: 4, min_errors: 3 })
  for (let denied = 0; denied <= 21; denied++) {
    for (let errors = 0; errors <= 21; errors++) {
      const values = { min_denied: denied, min_errors: errors }
      const valid = denied >= 4 && denied <= 20 && errors >= 3 && errors <= 20
      assert.equal(validProfile({ ...current, ...values }), valid)
      assert.deepEqual(
        parseMinimums(profileDraft({ ...current, ...values })),
        valid ? values : undefined,
      )
    }
  }
  for (const value of ['', '4.2', '1e1', '007', '0x10', '+12', ' 9', '-6']) {
    assert.equal(parseMinimums({ ...draft, denied: value }), undefined)
    assert.equal(parseMinimums({ ...draft, errors: value }), undefined)
  }
})

test('Only managers with a server grant can preview a changed, current profile', () => {
  assert.deepEqual(previewRequest(current, draft, true), candidate)
  assert.equal(previewRequest(current, draft, false), undefined)
  assert.equal(previewRequest({ ...current, can_change: false }, draft, true), undefined)
  assert.equal(previewRequest(current, profileDraft(current), true), undefined)
  assert.equal(previewRequest(current, { ...draft, revision: 'other' }, true), undefined)
  assert.equal(previewRequest(current, { ...draft, errors: '21' }, true), undefined)
  assert.equal(previewRequest({ ...current, revision: '' }, { ...draft, revision: '' }, true), undefined)
})

test('Comparison separates service route outcomes from unchanged training windows', () => {
  assert.ok(validComparison(candidate, preview))
  assert.ok(validComparison(candidate, { ...preview, observations: 0, truncated: true, rows: [] }))
  assert.deepEqual(compareRows(preview.rows, false), {
    matchingBefore: 1,
    matchingAfter: 0,
    changed: [match],
    steady: [steady],
  })
  assert.deepEqual(compareRows(preview.rows, true), {
    matchingBefore: 1,
    matchingAfter: 1,
    changed: [],
    steady: [training],
  })
  for (const row of [
    { ...training, after: false },
    { ...match, requests: -1 },
    { ...steady, training: undefined },
    { ...match, before: 1 },
  ]) {
    assert.equal(validComparison(candidate, { ...preview, rows: [row] }), false)
  }
})

test('Applying a comparison requires explicit consent before expiry and the exact reviewed fields', () => {
  assert.deepEqual(applyRequest(candidate, preview, true, expiry - 1), {
    ...candidate,
    preview_id: preview.preview_id,
    confirm: true,
  })
  assert.equal(applyRequest(candidate, preview, false, expiry - 1), undefined)
  for (const now of [expiry, expiry + 1, NaN])
    assert.equal(applyRequest(candidate, preview, true, now), undefined)
  for (const patch of [
    { preview_id: '' },
    { expires_at: '' },
    { revision: 'new' },
    { min_errors: 6 },
    { min_denied: 8 },
    { rows: null },
    { truncated: 0 },
    { observations: -1 },
  ]) {
    assert.equal(applyRequest(candidate, { ...preview, ...patch }, true, expiry - 1), undefined)
  }
  assert.equal(applyRequest(undefined, preview, true, expiry - 1), undefined)
})

test('Restoring defaults requires a new comparison and a fresh service revision', () => {
  const raised = { ...candidate, revision: 'revised', can_change: true }
  assert.ok(applied(candidate, raised))
  assert.equal(applied(candidate, { ...raised, revision: candidate.revision }), false)
  assert.equal(applied(candidate, { ...raised, min_denied: 9 }), false)
  const reset = previewRequest(raised, profileDraft({ ...raised, ...defaults }), true)
  assert.deepEqual(reset, { ...defaults, revision: 'revised' })
  assert.equal(applyRequest(reset, preview, true, expiry - 1), undefined)
  const returned = { ...current, revision: 'defaults-again' }
  assert.ok(applied(reset, returned))
  assert.equal(previewRequest(returned, draft, true), undefined)
})
