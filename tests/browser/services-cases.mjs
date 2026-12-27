import assert from 'node:assert/strict'

// A compact example with a changed cursor between two adjacent reads.
export async function casePages(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer', width: 390 })
  const data = model.data,
    path = '/services/shop/cases',
    cursor = 'e'.repeat(64)
  model.data = (name, params, body) => {
    const response = data(name, params, body)
    if (name !== path) return response
    const item = response.cases[0]
    if (params.get('scope') !== 'training') return response
    assert.equal(params.get('scope'), 'training')
    const sample = (index, status = 'open') => {
      const id = 'case-' + index.toString(16).padStart(24, '0')
      return { ...item, id, route: '/api/page-' + index, status, case: { ...item.case, id } }
    }
    if (params.get('state') === 'open') return { cases: [sample(1)], total: 1 }
    if (params.has('cursor')) {
      assert.equal(params.get('cursor'), cursor)
      return { cases: [sample(2, 'recovered')], total: 2 }
    }
    return { cases: [sample(1)], total: 2, next: cursor }
  }
  const calls = () => model.calls.filter((c) => c.path === path).map((c) => c.params)
  const state = page.getByRole('combobox', { name: 'Incident state' })
  const scope = page.getByRole('combobox', { name: 'Case scope' })
  const older = pick(page, 'More incidents')
  const newer = pick(page, 'Previous incidents')
  await page.locator('.svc-tools select').selectOption('incidents')
  await page.getByText('Matching cases · 1 · Page 1').waitFor()
  assert.deepEqual(calls().at(-1), { state: 'all', scope: 'all' })
  await scope.selectOption('service')
  await page.getByText(/No incidents in this result/).waitFor()
  await scope.selectOption('training')
  await page.getByText('Matching cases · 2 · Page 1').waitFor()
  await layout(page, 'incidents-training-mobile')
  await older.click()
  await page.getByText('Matching cases · 2 · Page 2').waitFor()
  await page.getByText(/page-2/).waitFor()
  assert.deepEqual(calls().at(-1), { state: 'all', scope: 'training', cursor })
  await newer.click()
  await page.getByText(/page-1/).waitFor()
  model.expired = (name, params) => name === path && params.has('cursor')
  await older.click()
  await page.getByText(/case list changed/).waitFor()
  assert.equal(await page.getByText(/page-1/).count(), 0)
  await pick(page, 'Refresh incidents').click()
  await page.getByText(/page-1/).waitFor()
  assert.deepEqual(calls().at(-1), { state: 'all', scope: 'training' })
  await state.selectOption('open')
  await page.getByText('Matching cases · 1 · Page 1').waitFor()
  assert.equal(await older.count(), 0)
  assert.deepEqual(calls().at(-1), { state: 'open', scope: 'training' })
  assert.ok(!model.calls.some((c) => c.body))
  assert.ok(!page.url().includes(cursor))
  await page.close()
}
