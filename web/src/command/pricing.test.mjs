import test from 'node:test'
import assert from 'node:assert/strict'
import { modelCost, catalogAge } from './pricing.ts'

test('published token rates stay exact even at sub-cent and extreme values', () => {
  const rates = { input_usd_per_token: '0.000000125', output_usd_per_token: '0.0000075' }
  const bill = modelCost(rates, '8000', '1', false)
  assert.deepEqual(bill, {
    input: '0.125 USD',
    output: '7.5 USD',
    priced: true,
    valid: true,
    total: '0.0010075 USD',
  })
  assert.equal(modelCost(rates, '8000', '1', true).total, '0,0010075 USD')
  assert.equal(
    modelCost(
      { input_usd_per_token: '9999999999', output_usd_per_token: '0.000000000000000000000001' },
      '999999999',
      '1',
      false,
    ).total,
    '9999999989000000001.000000000000000000000001 USD',
  )
  assert.equal(
    modelCost({ input_usd_per_token: '0', output_usd_per_token: '0.000' }, '1', '1', true).total,
    '0 USD',
  )
})
test('unknown, malformed and dynamic prices never imply a zero estimate', () => {
  for (const price of [
    undefined,
    null,
    '1e-3',
    '',
    0.123,
    '-1',
    'NaN',
    '0.0000000000000000000000001',
    '0\n',
    '10000000000',
  ]) {
    const result = modelCost({ input_usd_per_token: price, output_usd_per_token: '0' }, '0', '0', false)
    assert.equal(result.total, undefined)
    assert.equal(result.priced, false)
    assert.equal(result.input, 'price unavailable')
  }
  for (const count of ['', '0.1', '-1', '1e6', '01', '1000000000']) {
    const result = modelCost({ input_usd_per_token: '1', output_usd_per_token: '0' }, count, '4', true)
    assert(!result.valid)
    assert.equal(result.total, undefined)
  }
})
test('catalog staleness uses retrieval time, zoned clocks and an inclusive day', () => {
  const stamp = '2026-01-01T07:00:00+06:00'
  const start = Date.parse('2026-01-01T01:00:00Z')
  assert.equal(catalogAge(stamp, start + 86399999), 'recent')
  assert.equal(catalogAge(stamp, start + 86400000), 'stale')
  assert.equal(catalogAge(stamp, start - 61000), 'unknown')
  assert.equal(catalogAge('bad', start), 'unknown')
})
