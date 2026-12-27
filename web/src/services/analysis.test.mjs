import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkedSelection, sameReview, selectionRequest, validAnalysis } from './analysis.ts'

const workspace = 'svc-workshop',
  service = 'workshop',
  id = 'case-' + 'f'.repeat(24)
const event = (n) => '4'.repeat(32) + ':svc-' + n.toString(16).padStart(64, '0')
const rows = [event(1), event(2), event(3)]
const issue = {
  id,
  service,
  rule: 'auth_denials',
  status: 'open',
  example: true,
  case: { id, workspace, host: service, version: 2, event_ids: rows, alerts: [{ event_id: rows[1] }] },
}
const facts = [
  { kind: 'records', count: 3, event_ids: rows },
  { kind: 'trigger', count: 1, event_ids: [rows[1]] },
  { kind: 'paired_denials', count: 1, event_ids: rows.slice(0, 2) },
  { kind: 'successful_sign_ins', count: 1, event_ids: [rows[2]] },
]
const data = {
  workspace,
  service,
  case_id: id,
  version: 2,
  training: true,
  rule: issue.rule,
  status: 'open',
  next: issue.rule,
  unknowns: ['intent', 'cause', 'impact', 'example'],
  facts,
  snapshot: 'a'.repeat(64),
  provider: 'built-in',
  model: 'synthetic-selector',
}
const usage = { model: data.model, input_tokens: 99, output_tokens: 3, elapsed_ms: 8, cost: null }
const reply = { ...data, provider: 'ollama-local', usage, focus: 'evidence', question: 'lineage' }

test('Service analysis requires a complete, scoped record set and the original trigger', () => {
  assert.ok(validAnalysis(data, workspace, issue))
  assert.ok(validAnalysis({ ...data, model: undefined }, workspace, issue))
  assert.ok(
    validAnalysis({ ...data, next: 'review_history', status: 'closed' }, workspace, {
      ...issue,
      status: 'closed',
    }),
  )
  for (const wrong of [
    { workspace: 'svc-other' },
    { service: 'another' },
    { case_id: 'other' },
    { version: 3 },
    { status: 'closed' },
    { training: false },
    { rule: 'foreign' },
    { next: 'free text' },
    { unknowns: ['unknown'] },
    { unknowns: null },
    { snapshot: 'not reviewed' },
    { provider: 'ollama-local' },
    { usage },
    { question: 'next' },
    { focus: 'limits' },
    { facts: [] },
    { facts: null },
    { facts: facts.slice(1) },
    { facts: [facts[0], facts[2]] },
    { facts: [...facts, facts[0]] },
  ])
    assert.equal(validAnalysis({ ...data, ...wrong }, workspace, issue), false)
  const malformed = [
    { kind: 'untrusted' },
    { count: 0 },
    { count: 1.2 },
    { count: 3 },
    { event_ids: [] },
    { event_ids: [event(99)] },
    { event_ids: [rows[0], rows[0]] },
    { event_ids: [rows[0]] },
  ]
  for (const change of malformed) {
    const altered = facts.map((f) => (f.kind === 'paired_denials' ? { ...f, ...change } : f))
    assert.equal(validAnalysis({ ...data, facts: altered }, workspace, issue), false)
  }
  for (const changed of [
    { ...facts[0], count: 2, event_ids: rows.slice(0, 2) },
    { ...facts[1], event_ids: [event(1)] },
  ]) {
    const altered = facts.map((f) => (f.kind === changed.kind ? changed : f))
    assert.equal(validAnalysis({ ...data, facts: altered }, workspace, issue), false)
  }
  assert.equal(
    validAnalysis(data, workspace, { ...issue, case: { ...issue.case, host: 'sibling' } }),
    false,
  )
})

test('A permitted explicit selection submits only a question key and the checked snapshot', () => {
  assert.deepEqual(selectionRequest(data, 'next', true), {
    version: data.version,
    snapshot: data.snapshot,
    question: 'next',
  })
  assert.equal(selectionRequest(data, 'lineage', false), undefined)
  assert.equal(selectionRequest({ ...data, model: '' }, 'lineage', true), undefined)
  assert.equal(selectionRequest(data, 'free text', true), undefined)
  assert.equal(selectionRequest(reply, 'lineage', true), undefined)
})

test('A stale review invalidates every summary link even on a successful model response', () => {
  for (const same of [reply, { ...reply, focus: 'limits' }, { ...reply, usage: null }]) {
    assert.equal(sameReview(data, same), true)
  }
  for (const change of [
    { workspace: 'svc-elsewhere' },
    { service: 'other' },
    { case_id: 'case-' + 'a'.repeat(24) },
    { version: 3 },
    { snapshot: 'b'.repeat(64) },
    { snapshot: undefined },
    { training: false },
    { status: 'closed' },
    { rule: 'other' },
  ]) {
    assert.equal(sameReview(data, { ...reply, ...change }), false)
  }
  assert.equal(sameReview(data, null), false)
})

test('Only a verified highlight is rendered, with no model wording, URLs or new links', () => {
  assert.deepEqual(
    checkedSelection(data, 'lineage', { ...reply, answer: 'unused', next_url: 'ignored' }),
    { focus: 'evidence', usage, question: 'lineage' },
  )
  for (const wrong of [
    { workspace: 'elsewhere' },
    { service: 'different' },
    { case_id: 'other' },
    { version: 1 },
    { status: 'closed' },
    { snapshot: 'b'.repeat(64) },
    { question: 'contrast' },
    { focus: 'limits' },
    { training: false },
    { provider: 'built-in' },
    { model: 'other' },
    { usage: { ...usage, cost: 0 } },
    { usage: { ...usage, output_tokens: -1 } },
    { usage: { ...usage, model: 'other' } },
    { usage: null },
    { unknowns: [] },
    { next: 'other' },
    { rule: 'other' },
    { facts: facts.slice(1) },
    { facts: [...facts.slice(0, 3), { ...facts[3], event_ids: [event(4)] }] },
    { facts: [...facts.slice(0, 3), { ...facts[3], count: 4 }] },
  ])
    assert.equal(checkedSelection(data, 'lineage', { ...reply, ...wrong }), undefined)
})

test('A contrast can highlight only reported alternative evidence, with limits for gap and next', () => {
  for (const [question, focus] of [
    ['lineage', 'evidence'],
    ['contrast', 'alternative'],
    ['gap', 'limits'],
    ['next', 'limits'],
  ]) {
    assert.equal(checkedSelection(data, question, { ...reply, question, focus }).focus, focus)
  }
  const without = facts.slice(0, 3)
  const base = { ...data, facts: without }
  const answer = { ...reply, facts: without, question: 'contrast' }
  assert.equal(checkedSelection(base, 'contrast', answer).focus, 'evidence')
  assert.equal(checkedSelection(base, 'contrast', { ...answer, focus: 'alternative' }), undefined)
})
