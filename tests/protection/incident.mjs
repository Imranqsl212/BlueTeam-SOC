import assert from 'node:assert/strict'
import { api, shop, notices, configure } from './client.mjs'
import { until } from '../../ops/protection/processes.mjs'

// Invoke after closing every browser. Stop the receiver, enqueue an
// incident, then restart Blue SOC before the receiver returns.
export async function exerciseIncident(lab, report, acknowledge) {
  const admin = api(lab)
  await configure(lab)
  const control = await admin(shop + '/exercise', { set: 'control' })
  assert.equal(control.accepted, 40)
  const before = await admin(shop)
  assert.equal(before.cases.length, 0)
  assert.equal(before.traffic.denied, 0)
  assert.equal((await admin(notices)).deliveries.length, 0)
  await lab.stop('receiver')
  const incident = await admin(shop + '/exercise', { set: 'incident' })
  assert.equal(incident.accepted, 20)
  const result = await admin(shop)
  assert.equal(result.cases.length, 1)
  const issue = result.cases[0]
  assert.equal(issue.rule, 'auth_denials')
  assert.equal(issue.confidence, 'paired')
  assert.equal(issue.severity, 'high')
  assert.equal(issue.count, 8)
  assert.equal(issue.case.event_ids.length, 18)
  assert.equal(issue.example, true)
  assert.equal(result.traffic.denied, 6)
  assert.equal(result.traffic.paired - before.traffic.paired, 10)
  const again = await admin(shop + '/exercise', { set: 'incident' })
  assert.equal(again.accepted, 0)
  assert.equal(again.duplicates, 20)
  report('A03', {
    ordinaryRequests: 20,
    refused: 6,
    signIns: 8,
    claims: result.cases.length,
    evidence: issue.case.event_ids.length,
    duplicates: again.duplicates,
  })
  const backlogged = await until(async () => {
    const msg = await admin(notices)
    return msg.pending === 1 && msg.deliveries[0]?.attempts >= 1 && msg
  }, 'recorded retry')
  const id = backlogged.deliveries[0].id
  assert.equal(lab.receipts().length, 0)
  await lab.stop('panel')
  await lab.startPanel()
  assert.equal((await admin(shop)).cases[0].id, issue.id)
  assert.equal((await admin(notices)).pending, 1)
  await lab.startReceiver()
  const ack = await until(
    async () => {
      const q = await admin(notices)
      const match = q.deliveries.find((d) => d.id === id && d.case_id === issue.id)
      return q.pending + q.failed + q.dropped === 0 && match?.status === 'accepted' && match
    },
    'channel receipt',
    18000,
  )
  assert.ok(ack.attempts > 1)
  assert.equal(
    lab.receipts().filter((row) => row.delivery_id === id && row.case_id === issue.id).length,
    1,
  )
  assert.ok(!ack.acknowledged_at)
  const analyst = api(lab, 'analyst')
  if (acknowledge) await acknowledge(id)
  else await analyst(notices + '/acknowledge', { id })
  const read = await analyst(notices)
  const receipt = read.deliveries.find((d) => d.id === id && d.case_id === issue.id)
  assert.ok(receipt?.acknowledged_at)
  assert.equal(receipt.acknowledged_by, lab.team ? 'analyst' : 'local')
  report('A04', {
    closedBrowser: true,
    restarted: true,
    attempts: ack.attempts,
    accepted: 1,
    pending: read.pending,
    acknowledged: true,
  })
  return issue.id
}
