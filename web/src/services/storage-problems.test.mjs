import assert from 'node:assert/strict'
import { test } from 'node:test'
import { translate } from './model.ts'
import { preserveSource, storageProblem } from './storage-problems.ts'

const stopped = { reason: 'storage_limit', mode: 'live', status: 'error' }

test('A storage interruption distinguishes capacity checks from loss of access', () => {
  const en = translate(false)
  const ru = translate(true)
  assert.match(storageProblem(stopped, en), /workspace record and byte limits/)
  assert.match(storageProblem(stopped, ru), /резерв диска/)
  assert.match(storageProblem({ ...stopped, reason: 'storage_unavailable' }, ru), /доступ к базе данных/)
  assert.equal(storageProblem({ ...stopped, reason: 'heartbeat_overdue' }, en), undefined)
  assert.equal(storageProblem({ ...stopped, status: 'paused' }, ru), undefined)
  assert.equal(storageProblem({ ...stopped, status: 'revoked' }, ru), undefined)
})

test('Storage recovery distinguishes automatic live retries from a new import review', () => {
  assert.match(preserveSource('live', translate(true)), /автоматически повторит/)
  assert.match(preserveSource('live', translate(false)), /Keep the original files/)
  assert.match(preserveSource('import', translate(false)), /new confirmation/)
  assert.doesNotMatch(preserveSource('import', translate(true)), /автоматичес/)
})
