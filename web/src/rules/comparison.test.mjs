import test from 'node:test'
import assert from 'node:assert/strict'
import { compare, expectations, unmatched, unlabeledMatches } from './comparison.ts'

const hit = { match: true }
const miss = { match: false }
test('unlabeled hits are separate from both required and excluded matches', () => {
  const labels = { positive: ['first'], negative: ['second'] }
  assert.deepEqual(unlabeledMatches(['first', 'quiet', 'second', 'other'], labels), ['quiet', 'other'])
  assert.deepEqual(unlabeledMatches(['first'], labels), [])
})

const diff = {
  base: {
    snapshot: 'initial',
    traces: { first: hit, second: hit, third: hit, last: miss, quiet: miss, other: miss },
  },
  candidate: {
    snapshot: 'initial',
    traces: { first: hit, second: miss, third: miss, last: hit, quiet: miss, other: miss },
  },
  retained: ['first'],
  removed: ['second', 'third'],
  added: ['last'],
}

test('changed matches suggest explicit positives and negatives from the same snapshot', async () => {
  const result = await compare(async () => diff)
  assert.equal(result.status, 'ready')
  assert.equal(result.unchanged, false)
  assert.deepEqual(expectations(result.result, new Set()), {
    positive: ['first', 'last'],
    negative: ['second', 'third'],
    snapshot: 'initial',
  })
  assert.deepEqual(expectations(result.result, new Set(['first', 'third'])), {
    positive: ['last'],
    negative: ['second'],
    snapshot: 'initial',
  })
})

test('optional negatives only include reviewed events missed by both revisions', () => {
  assert.deepEqual(unmatched(diff), ['quiet', 'other'])
  const toggled = new Set(['quiet', 'first', 'second', 'outside'])
  assert.deepEqual(expectations(diff, toggled), {
    positive: ['last'],
    negative: ['third', 'quiet'],
    snapshot: 'initial',
  })
  toggled.delete('quiet')
  assert.deepEqual(expectations(diff, toggled).negative, ['third'])
})

test('an unchanged comparison can still protect against a new false positive', () => {
  const same = { ...diff, base: diff.candidate, retained: ['first', 'last'], removed: [], added: [] }
  assert.deepEqual(expectations(same, new Set()).negative, [])
  assert.deepEqual(expectations(same, new Set(['other'])).negative, ['other'])
})

test('same IDs show unchanged even after editing a rule', async () => {
  const output = await compare(async () => ({ ...diff, removed: [], added: [] }))
  assert.equal(output.status, 'ready')
  assert.equal(output.unchanged, true)
})

test('invalid input or a stale snapshot cannot produce reviewable results', async () => {
  const error = await compare(async () => {
    throw new Error('Unsupported modifier')
  })
  assert.deepEqual(error, { status: 'invalid', error: 'Unsupported modifier' })
  const stale = await compare(async () => ({ ...diff, candidate: { snapshot: 'outdated' } }))
  assert.equal(stale.status, 'invalid')
  assert.ok(!('result' in stale))
})
