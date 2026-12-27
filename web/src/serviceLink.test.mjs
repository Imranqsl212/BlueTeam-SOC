import test from 'node:test'
import assert from 'node:assert/strict'
import { serviceWorkspace } from './serviceLink.ts'

test('service links accept a single workspace and optional read-only case reference', () => {
  const start = '#services?workspace=svc-lab'
  const shop = start + '&service=shop'
  const incident = '&case=case-' + '1'.repeat(24)
  for (const fragment of [start, shop, shop + incident])
    assert.equal(serviceWorkspace(fragment), 'svc-lab')
  for (const fragment of [
    start + '&workspace=svc-other',
    start + incident,
    shop + '&token=value',
    shop + '&apply=1',
    '#services?workspace=demo-third-export',
    shop + incident + incident,
  ])
    assert.equal(serviceWorkspace(fragment), undefined)
})

test('service event links require a complete authorized selection and a single canonical ID', () => {
  const id = '02'.repeat(16) + ':svc-' + '83'.repeat(32)
  const path = '#services?workspace=svc-lab&service=shop'
  const valid = path + '&event=' + encodeURIComponent(id)
  assert.equal(serviceWorkspace(valid), 'svc-lab')
  for (const fragment of [
    '#services?workspace=svc-lab&event=' + id,
    '#services?service=shop&event=' + id,
    path + '&event=',
    path + '&event=' + id.toUpperCase(),
    path + '&event=' + id.slice(1),
    valid + '&event=' + id,
    valid + '&case=case-' + 'a'.repeat(24),
    valid + '&token=ignored',
    valid + '&approve=1',
  ])
    assert.equal(serviceWorkspace(fragment), undefined)
})
