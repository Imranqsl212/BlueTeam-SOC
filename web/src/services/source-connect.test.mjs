import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  slots,
  definition,
  sameService,
  sourceItems,
  connected,
  validFileLabel,
} from './source-connect.ts'

const site = {
  id: 'shop',
  name: 'Store',
  environment: 'production',
  owner: 'duty',
  domain: 'shop.test',
  routes: ['/orders', '/login'],
}
const first = {
  id: 'proxy',
  format: 'nginx',
  resource: 'proxy-1',
  mode: 'live',
  trusted_request_id: true,
}
const second = {
  id: 'ready',
  format: 'availability',
  resource: 'app-1',
  mode: 'live',
  trusted_request_id: false,
}
const inputs = [first, second]
const receipt = { ...site, sources: inputs.map((s) => ({ ...s, status: 'waiting' })) }

test('Count all 32 source slots, including paused and retired registrations', () => {
  assert.equal(slots(), 32)
  assert.equal(slots(receipt), 30)
  const rows = Array.from({ length: 31 }, (_, i) => ({
    id: 'old-' + i,
    status: i === 0 ? 'paused' : 'revoked',
  }))
  assert.equal(slots({ ...site, sources: rows }), 1)
  assert.equal(slots({ ...site, sources: [...rows, first] }), 0)
  assert.equal(slots({ ...site, sources: [...rows, ...inputs] }), 0)
})

test('Use the registered service definition without changing route order or forwarding statistics', () => {
  const copy = definition({ ...receipt, last_at: 'now', gateway: 'inactive', open_cases: 5 })
  assert.deepEqual(copy, site)
  assert.ok(sameService(copy, receipt))
  copy.routes.reverse()
  assert.ok(!sameService(copy, site))
  for (const field of ['owner', 'id', 'environment', 'name', 'domain']) {
    assert.ok(!sameService(site, { ...site, [field]: 'changed' }))
  }
})

test('Only the local check item carries explicit recurring consent', () => {
  assert.deepEqual(sourceItems(inputs), [first, { ...second, confirm_local_check: true }])
  assert.equal('confirm_local_check' in second, false)
})

test('Confirm exactly the selected source IDs and their expected binding on this service', () => {
  assert.ok(connected(site, inputs, receipt))
  assert.ok(connected(site, inputs, { ...receipt, sources: [...receipt.sources].reverse() }))
  for (const changed of [
    null,
    {},
    { ...receipt, owner: 'another' },
    { ...receipt, routes: [...site.routes].reverse() },
    { ...receipt, sources: receipt.sources.slice(1) },
    { ...receipt, sources: [...receipt.sources, receipt.sources[0]] },
    { ...receipt, sources: [receipt.sources[0], receipt.sources[0]] },
  ])
    assert.ok(!connected(site, inputs, changed))
  for (const change of [
    { id: 'other' },
    { status: 'revoked' },
    { status: 'other' },
    { status: 'healthy' },
    { resource: 'wrong-node' },
    { mode: 'import' },
    { format: 'app' },
    { trusted_request_id: false },
  ]) {
    assert.ok(
      !connected(site, inputs, {
        ...receipt,
        sources: [{ ...receipt.sources[0], ...change }, receipt.sources[1]],
      }),
    )
  }
  assert.ok(!connected(site, [first, first], receipt))
})

test('Only a reviewed live Linux reader can carry its exact file label', () => {
  const monitor = {
    id: 'linux',
    format: 'linux',
    mode: 'live',
    resource: 'node',
    trusted_request_id: false,
  }
  const labels = new Map([[monitor.id, 'orders-config']])
  const approved = sourceItems([first, monitor, second], labels)
  assert.deepEqual(approved, [
    first,
    { ...monitor, confirm_file_label: 'orders-config' },
    { ...second, confirm_local_check: true },
  ])
  assert.deepEqual(sourceItems([monitor]), [monitor])
  for (const other of [
    { ...monitor, mode: 'import' },
    { ...monitor, format: 'app' },
    { ...monitor, format: 'availability' },
  ])
    assert.throws(() => sourceItems([other], labels))
  for (const value of ['a', 'a_b-1', 'a'.repeat(40)]) assert.equal(validFileLabel(value), true)
  for (const value of [
    null,
    0,
    true,
    {},
    [],
    '',
    '1name',
    'Afile',
    'a/b',
    'a.b',
    'a b',
    'a'.repeat(41),
  ]) {
    assert.equal(validFileLabel(value), false)
    assert.throws(() => sourceItems([monitor], new Map([[monitor.id, value]])))
  }
  const waiting = { ...monitor, status: 'waiting' }
  const approvedReceipt = { ...site, sources: [{ ...waiting, file_label: 'orders-config' }] }
  assert.ok(connected(site, [approved[1]], approvedReceipt))
  for (const swap of [undefined, '', 'other', null]) {
    assert.equal(
      connected(site, [approved[1]], { ...site, sources: [{ ...waiting, file_label: swap }] }),
      false,
    )
  }
  assert.equal(connected(site, [monitor], approvedReceipt), false)
})
