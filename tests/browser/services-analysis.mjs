// No inference or network connection. The browser receives numbered facts
// from this synthetic fixture and never a real model response.
import assert from 'node:assert/strict'

function analysisFixture(model) {
  const base = model.state.cases[0]
  const path = '/services/shop/cases/' + base.id
  const endpoint = path + '/analysis'
  const enabled = 'fixture-selector'
  const ids = base.event_ids
  const data = model.data
  const plan = { enabled: true, version: base.version, scope: 'shop', invalid: false, hold: false }
  const readings = () => model.calls.filter((c) => c.path === endpoint)
  const writes = () => readings().filter((c) => c.body)
  const snapshot = (version) => String(version).padStart(64, '0')
  model.data = (name, params, body) => {
    const original = data(name, params, body)
    if (name === path) return { ...original, case: { ...base, version: plan.version } }
    if (name !== endpoint) return original
    const local = {
      workspace: base.workspace,
      service: plan.scope,
      case_id: base.id,
      version: plan.version,
      provider: 'built-in',
      snapshot: snapshot(plan.version),
      ...(plan.enabled ? { model: enabled } : {}),
      rule: 'auth_denials',
      status: 'open',
      training: true,
      facts: [
        { kind: 'records', count: ids.length, event_ids: ids },
        { kind: 'trigger', count: 1, event_ids: [ids[1]] },
        { kind: 'paired_denials', count: 1, event_ids: ids },
      ],
      unknowns: ['cause', 'impact', 'intent', 'example'],
      next: 'auth_denials',
    }
    if (!body) return local
    assert.ok(plan.enabled && model.state.role !== 'viewer')
    assert.ok(['lineage', 'contrast', 'gap', 'next'].includes(body.question))
    assert.deepEqual(body, { question: body.question, snapshot: local.snapshot, version: plan.version })
    const answer = {
      ...local,
      question: body.question,
      provider: 'ollama-local',
      usage: { model: enabled, input_tokens: 78, output_tokens: 3, elapsed_ms: 5, cost: null },
      focus: ['gap', 'next'].includes(body.question) ? 'limits' : 'evidence',
      answer: 'Unverified prose must never appear.',
    }
    if (plan.invalid)
      answer.facts = [...local.facts.slice(0, -1), { ...local.facts.at(-1), event_ids: ['other'] }]
    if (plan.change) Object.assign(answer, plan.change)
    if (!plan.hold) return answer
    return new Promise((done) => {
      plan.release = () => done(answer)
    })
  }
  return { plan, readings, writes, endpoint, base }
}

const disclosure = 'Case summary and evidence links'
const rowName = 'Sign-in refusals confirmed by the app and gateway'

async function insideDialog(page, locator) {
  const target = await locator.elementHandle()
  try {
    await page.waitForFunction((el) => {
      const dialog = el.closest('dialog')
      const bounds = el.getBoundingClientRect()
      return (
        bounds.top >= dialog.querySelector('header').getBoundingClientRect().bottom - 1 &&
        bounds.bottom <= dialog.getBoundingClientRect().bottom + 1
      )
    }, target)
  } finally {
    await target.dispose()
  }
}

export async function analysisEvidence(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer', width: 390, theme: 'light', lang: 'ru' })
  const { plan, readings, base } = analysisFixture(model)
  // A stale offer cannot give a viewer access to the model.
  plan.scope = 'sibling'
  await pick(page, 'Открыть инцидент').click()
  const panel = page.locator('.svc-analysis')
  const summary = panel.getByText('Сводка и ссылки на записи', { exact: true })
  await summary.waitFor()
  assert.equal(readings().length, 0)
  await summary.click()
  await panel.getByText(/Проверить сводку не удалось/).waitFor()
  assert.equal(await panel.getByRole('link').count(), 0)
  plan.scope = 'shop'
  await pick(panel, 'Обновить сводку').click()
  await panel.getByText('Факты по делу', { exact: true }).waitFor()
  assert.equal(await pick(panel, 'Спросить локальную модель').count(), 0)
  await panel.getByText(/Отказы входа на этом маршруте/).click()
  const link = panel.getByRole('link', { name: 'Открыть запись ' + base.event_ids[1] })
  await link.waitFor()
  assert.equal(
    await link.getAttribute('href'),
    '#services?workspace=svc-lab&service=shop&event=' + encodeURIComponent(base.event_ids[1]),
  )
  await insideDialog(page, link)
  await layout(page, 'analysis-ru-mobile')
  await link.press('Enter')
  await page.locator('.svc-context .svc-values').getByText(base.event_ids[1], { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await summary.waitFor()
  await link.waitFor()
  await insideDialog(page, link)
  assert.ok(await link.evaluate((el) => el === document.activeElement))
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

export async function modelChoice(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'analyst' })
  const { plan, writes, readings, endpoint } = analysisFixture(model)
  plan.enabled = false
  await pick(page, 'Open incident').click()
  const panel = page.locator('.svc-analysis')
  const summary = page.getByText(disclosure, { exact: true })
  const ask = pick(panel, 'Ask local model')
  const cancel = pick(panel, 'Cancel model request')
  const question = panel.getByRole('combobox', { name: 'Review question' })
  await summary.click()
  await panel.getByText(new RegExp(rowName)).waitFor()
  assert.equal(await ask.count(), 0)
  assert.equal(readings().length, 1)
  await summary.click()
  await panel.getByText(new RegExp(rowName)).waitFor({ state: 'detached' })
  plan.enabled = true
  await summary.click()
  await question.selectOption('gap')
  assert.equal(writes().length, 0)
  await ask.click()
  await panel.getByText('Verified selection · Limits of the evidence').waitFor()
  assert.equal(writes().length, 1)
  assert.equal(await page.getByText(/Unverified prose/).count(), 0)
  await insideDialog(page, panel.getByText('Verified selection · Limits of the evidence'))
  await layout(page, 'analysis-verified')
  await question.selectOption('contrast')
  assert.equal(await panel.getByText(/Verified selection/).count(), 0)
  assert.equal(writes().length, 1)
  await ask.click()
  await panel.getByText(/No contrasting records appear here/).waitFor()
  plan.invalid = true
  await ask.click()
  await panel.getByText(/selection could not be verified/).waitFor()
  assert.equal(await panel.getByText(/Verified selection/).count(), 0)
  assert.ok((await panel.locator('a').count()) > 0)
  plan.invalid = false
  model.fail = (path) => path === endpoint
  await ask.click()
  await panel.getByText(/local model is unavailable/).waitFor()
  await panel.getByText(new RegExp(rowName)).waitFor()
  model.fail = undefined
  model.conflict = (path) => path === endpoint
  await ask.click()
  await panel.getByText(/The case changed/).waitFor()
  assert.equal(await ask.count(), 0)
  assert.equal(await panel.locator('a').count(), 0)
  model.conflict = undefined
  const refresh = pick(panel, 'Refresh summary')
  await refresh.click()
  await ask.waitFor()
  // A 200 response for a different case or snapshot also invalidates the
  // entire summary. Refreshing only fetches a new built-in summary.
  for (const change of [{ snapshot: 'e'.repeat(64) }, { version: 2 }, { service: 'sibling' }]) {
    const initial = writes().length
    plan.change = change
    await panel.getByText(new RegExp(rowName)).click()
    await panel.getByRole('link').first().waitFor()
    await ask.press('Enter')
    await panel.getByText(/The case changed/).waitFor()
    assert.equal(await panel.locator('a').count(), 0)
    assert.equal(await panel.locator('[data-focus]').count(), 0)
    assert.equal(await ask.count(), 0)
    plan.change = undefined
    await refresh.press('Enter')
    await ask.waitFor()
    assert.equal(writes().length, initial + 1)
  }
  const before = writes().length
  const cancelled = () =>
    page.waitForEvent('requestfailed', {
      timeout: 9000,
      predicate: (r) => r.url().endsWith(endpoint) && r.method() === 'POST',
    })
  plan.hold = true
  const aborted = cancelled()
  await ask.click()
  await panel.getByText(/Checking the selection/).waitFor()
  await cancel.click()
  await aborted
  plan.release()
  await panel.getByText(/Request cancelled/).waitFor()
  assert.equal(writes().length, before + 1)
  const hidden = cancelled()
  await ask.click()
  await cancel.waitFor()
  await summary.click()
  await hidden
  plan.enabled = false
  await summary.click()
  await panel.getByText(new RegExp(rowName)).waitFor()
  plan.release()
  assert.equal(await ask.count(), 0)
  assert.equal(await panel.getByText(/Verified selection/).count(), 0)
  assert.ok((await panel.locator('a').count()) > 0)
  await summary.click()
  await panel.getByText(new RegExp(rowName)).waitFor({ state: 'detached' })
  plan.enabled = true
  await summary.click()
  await ask.waitFor()
  assert.equal(writes().length, before + 2)
  assert.equal(await panel.getByText(/Verified selection/).count(), 0)
  const changed = cancelled()
  await ask.click()
  await cancel.waitFor()
  plan.version++
  await panel.getByText(/Case revision 2/).waitFor({ timeout: 8000 })
  await changed
  plan.release()
  assert.equal(writes().length, before + 3)
  assert.equal(await panel.getByText(/Verified selection/).count(), 0)
  assert.ok(!page.url().includes('fixture-selector'))
  assert.ok(
    !JSON.stringify(await page.evaluate(() => Object.entries(localStorage))).includes(
      'fixture-selector',
    ),
  )
  model.deny = (path) => path === endpoint
  await ask.click()
  await page.waitForFunction(() => window.revoked === true)
  await page.close()
}
