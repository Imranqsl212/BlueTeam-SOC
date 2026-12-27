// Real viewer downloads in a private browser. A separate analyst continues
// work while the viewer decides which exact handoff to share.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { browse } from '../protection/browser.mjs'
import { deployment } from './services-runner.mjs'
import { register, traffic, shop, shift, notifications } from './services-scenario.mjs'

const workspace = 'svc-ops'
const path = '/api/v1' + shift

async function snapshot(page, action) {
  const [response] = await Promise.all([
    page.waitForResponse((reply) => new URL(reply.url()).pathname === path),
    action.press('Enter'),
  ])
  assert.equal(response.status(), 200)
  const data = await response.json()
  assert.equal(data.workspace, workspace)
  assert.deepEqual(
    data.services.map((row) => row.service),
    ['orders', 'shop'],
  )
  const [orders, current] = data.services
  assert.equal(orders.cases.open, 0)
  assert.equal(orders.cases.unacknowledged, 0)
  assert.equal(current.training.open, 0)
  assert.equal(current.cases.opened, 1)
  assert.equal(current.cases.recovered, 0)
  await page.locator('.svc-handoff time[datetime="' + data.generated_at + '"]').waitFor()
  return data
}

async function compareDownload(page, button, expected, issue) {
  const [file] = await Promise.all([page.waitForEvent('download'), button.press('Enter')])
  try {
    assert.equal(file.suggestedFilename(), 'blue-soc-svc-ops-handoff.json')
    let data = ''
    for await (const part of await file.createReadStream()) {
      data += part.toString('utf8')
      assert.ok(data.length < 32768)
    }
    for (const value of [
      issue.note,
      issue.delivery,
      'retail',
      'shop.test',
      'orders.test',
      'duty',
      'analyst',
    ]) {
      assert.ok(!data.includes(value), 'private detail in handoff')
    }
    assert.deepEqual(JSON.parse(data), expected)
  } finally {
    await file.delete()
  }
}

test(
  'a viewer can share the reviewed handoff while another operator acknowledges and closes a case',
  { timeout: 90000 },
  async (t) => {
    const { launch } = await deployment(t)
    const site = await launch()
    await register(site)
    const issue = await traffic(site)
    const analyst = site.as('analyst')
    const read = site.as('viewer')
    const href = shop + '/cases/' + issue.id
    const { case: current } = await read(href)
    assert.ok(current.event_ids.includes(current.alerts[0].event_id))
    const change = (version, disposition) =>
      analyst('/cases/' + issue.id, { version, disposition }, 200, 'PATCH')
    await browse(
      site,
      'viewer',
      async ({ page, button, service }) => {
        let reads = 0
        const writes = []
        page.on('request', (request) => {
          if (new URL(request.url()).pathname === path) reads++
          if (request.method() !== 'GET') writes.push(request.method())
        })
        const first = await snapshot(page, button('Workspace handoff'))
        const review = first.services[1].cases
        assert.equal(review.open, 1)
        assert.equal(review.first_case_id, issue.id)
        assert.equal(review.unassigned, 0)
        assert.equal(review.unacknowledged, 1)
        const panel = service.locator('.svc-handoff')
        const incident = button('Open first incident · shop', panel)
        await incident.press('Enter')
        const dialog = page.getByRole('dialog')
        await dialog.getByText(issue.note, { exact: true }).waitFor()
        assert.equal(await button('Edit case', dialog).count(), 0)
        await button('Inspect trigger record', dialog).press('Enter')
        await page
          .locator('.svc-context .svc-values')
          .getByText(current.alerts[0].event_id, { exact: true })
          .waitFor()
        await button('Back to incident').press('Enter')
        await dialog.getByText(issue.note, { exact: true }).waitFor()
        await page.keyboard.press('Escape')
        await dialog.waitFor({ state: 'detached' })
        await incident.waitFor()
        assert.ok(await incident.evaluate((el) => document.activeElement === el))
        await analyst(shop + notifications + '/acknowledge', { id: issue.delivery })
        const closed = await change(current.version, 'closed')
        assert.equal(closed.version, current.version + 1)
        const changed = (await read(shift)).services[1].cases
        assert.equal(changed.open, 0)
        assert.equal(changed.unacknowledged, 0)
        const download = button('Download handoff JSON', panel)
        await compareDownload(page, download, first, issue)
        assert.equal(reads, 1)
        const second = await snapshot(page, button('Regenerate', panel))
        assert.notEqual(second.generated_at, first.generated_at)
        assert.deepEqual(second.services[1].cases, changed)
        assert.equal(await incident.count(), 0)
        await compareDownload(page, download, second, issue)
        const reopened = await change(closed.version, 'investigating')
        assert.equal(reopened.version, closed.version + 1)
        const third = await snapshot(page, button('Regenerate', panel))
        assert.equal(third.services[1].cases.first_case_id, issue.id)
        assert.equal(third.services[1].cases.unacknowledged, 0)
        await incident.waitFor()
        assert.equal(reads, 3)
        assert.deepEqual(writes, [])
      },
      { id: 'orders', workspace, width: 1280, height: 720 },
    )
    assert.deepEqual((await read(href)).case.event_ids, current.event_ids)
    assert.equal(site.list('shop').length, 1)
    await site.stop()
  },
)
