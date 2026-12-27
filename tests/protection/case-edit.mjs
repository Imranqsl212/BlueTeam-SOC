// Exercise the same underlying case through both desks. No artificial
// session changes, browser mocks or duplicate writes on refresh.
import assert from 'node:assert/strict'
import { browse } from './browser.mjs'
import { api, shop } from './client.mjs'

export async function editFromServices(lab, browser, caseID) {
  const options = { id: 'shop', caseID, browser }
  const path = shop + '/cases/' + caseID
  const viewer = api(lab, 'viewer')
  const original = (await viewer(path)).case
  const owner = 'shop-duty'
  const note = 'Compare the application refusals with the order probes.'
  const writes = []
  await browse(
    lab,
    'admin',
    async ({ page, button, service }) => {
      const dialog = page.getByRole('dialog')
      page.on('request', (r) => {
        if (r.method() !== 'GET') writes.push(r.method())
      })
      await button('Edit case', dialog).click()
      const form = dialog.getByRole('form', { name: 'Edit case' })
      await form.getByLabel('Owner', { exact: true }).fill(owner)
      await form
        .getByRole('combobox', { name: 'Disposition', exact: true })
        .selectOption('investigating')
      await form.getByLabel('Case note', { exact: true }).fill(note)
      await button('Save case', form).click()
      await dialog.getByText(/Case saved/).waitFor()
      assert.equal(await dialog.getByText(note, { exact: true }).count(), 1)
      await page.keyboard.press('Escape')
      await dialog.waitFor({ state: 'detached' })
      await button('Cases', page).click()
      await service.waitFor({ state: 'hidden' })
      const desk = page.getByRole('region', { name: 'Investigation' })
      await button('Notes', desk).click()
      assert.equal(await desk.getByLabel('Owner', { exact: true }).inputValue(), owner)
      await desk.getByText(note, { exact: true }).first().waitFor()
      assert.deepEqual(writes, ['PATCH'])
    },
    options,
  )
  const saved = (await viewer(path)).case
  assert.equal(saved.version, original.version + 1)
  assert.deepEqual(saved.notes, [...(original.notes || []), note])
  assert.deepEqual(saved.event_ids, original.event_ids)
  assert.equal(saved.owner, owner)
  assert.equal(saved.disposition, 'investigating')
  await browse(
    lab,
    'viewer',
    async ({ page, button }) => {
      const dialog = page.getByRole('dialog')
      await dialog.getByText(note, { exact: true }).waitFor()
      assert.equal(await button('Edit case', dialog).count(), 0)
      await button('Show timeline', dialog).click()
      const timeline = dialog.getByRole('region', { name: 'Case timeline' })
      await timeline
        .getByText(/Analyst decision/)
        .first()
        .waitFor()
      assert.ok((await timeline.innerText()).includes('admin'))
      assert.ok(!(await timeline.innerText()).includes(note))
    },
    options,
  )
  const report = await viewer(shop + '/report?case=' + caseID)
  assert.equal(report.incident.owner, 'assigned')
  assert.equal(report.incident.version, saved.version)
  assert.ok(!JSON.stringify(report).includes(note))
  assert.ok(!JSON.stringify(report).includes(owner))
  const shift = await viewer('/services/workspaces/current/shift')
  const row = shift.services.find((r) => r.service === 'shop')
  assert.equal(row.training.unassigned, 0)
  assert.equal(row.training.first_case_id, caseID)
  return {
    editor: 'admin',
    reader: 'viewer',
    patches: writes.length,
    sameEvidence: true,
    version: saved.version,
    redacted: true,
  }
}
