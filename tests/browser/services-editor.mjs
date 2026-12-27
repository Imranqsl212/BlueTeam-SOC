import assert from 'node:assert/strict'

// Keep the case projection separate from the shared pristine fixture.
// Record the exact write and serve the updated case to each read surface.
function decisions(model) {
  const read = model.data
  const file = structuredClone(model.state.cases[0])
  model.state.cases = [file]
  const path = '/services/shop/cases/' + file.id
  const write = '/cases/' + file.id
  const scenario = { file, path, write, writes: [], list: false }
  const incident = (initial) => ({
    ...initial,
    status: file.superseded
      ? 'superseded'
      : ['benign', 'closed'].includes(file.disposition)
        ? 'closed'
        : 'open',
    case: file,
  })
  model.data = (name, params, body, method) => {
    if (name === write) {
      assert.equal(method, 'PATCH')
      assert.equal(body.version, file.version)
      assert.ok(['admin', 'local', 'analyst'].includes(model.state.role))
      scenario.writes.push(body)
      file.version++
      if (body.owner !== undefined) file.owner = body.owner
      if (body.disposition !== undefined) file.disposition = body.disposition
      if (body.note) file.notes.push(body.note)
      return file
    }
    const result = read(name, params, body)
    if (name === path) return incident(result)
    if (name === '/services/shop') return { ...result, cases: result.cases.map(incident) }
    if (name === '/services/shop/cases') {
      const cases = result.cases.map(incident)
      if (!scenario.list || !cases.length) return { ...result, cases }
      const current = cases[0]
      const all = Array.from({ length: 25 }, (_, i) => {
        if (i === 12) return current
        const id = 'case-' + i.toString(16).padStart(24, '0')
        return { ...current, id, case: { ...file, id, owner: 'duty', notes: [] } }
      })
      return { cases: all, total: all.length }
    }
    if (name === '/services/shop/report' && params.get('case') === file.id) {
      const latest = incident(result.incident)
      const report = {
        ...result,
        delivery_total: result.deliveries.length,
        incident: {
          ...latest,
          case: undefined,
          version: file.version,
          disposition: file.disposition,
          evidence_ids: file.event_ids,
        },
        history: result.history.map((entry) => ({ ...entry, version: String(file.version) })),
      }
      return scenario.changeReport ? scenario.changeReport(report) : report
    }
    return result
  }
  return scenario
}

async function focused(page, target) {
  await target.waitFor()
  const node = await target.elementHandle()
  try {
    await page.waitForFunction((el) => el === document.activeElement, node)
  } finally {
    await node.dispose()
  }
}

const field = (form, name) =>
  ['Disposition', 'Статус дела'].includes(name)
    ? form.getByRole('combobox', { name, exact: true })
    : form.getByRole('textbox', { name, exact: true })
const editor = (dialog, name = 'Edit case') => dialog.getByRole('form', { name, exact: true })
const noteStorage = async (page) => page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))

export async function caseAssignment(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'admin', profile: 'team' })
  const scenario = decisions(model)
  scenario.list = true
  const { file } = scenario
  await page.locator('#main').evaluate((el) => {
    el.style.height = '100dvh'
    el.style.overflow = 'auto'
  })
  await page.getByRole('button', { name: /^Incidents\s*1$/ }).click()
  const filter = page.getByRole('combobox', { name: 'Case scope' })
  await filter.selectOption('training')
  const entry = page.locator('[data-case-entry="' + file.id + '"]')
  await entry.waitFor()
  await entry.evaluate((el) => el.scrollIntoView({ block: 'center' }))
  await entry.press('Enter')
  const dialog = page.getByRole('dialog')
  const edit = pick(dialog, 'Edit case')
  await edit.waitFor()
  const position = await page.locator('#main').evaluate((el) => el.scrollTop)
  assert.ok(position > 100)
  await edit.press('Enter')
  const form = editor(dialog)
  const owner = field(form, 'Owner')
  await focused(page, owner)
  assert.ok(await pick(form, 'Save case').isDisabled())
  await owner.fill('duty-west')
  await field(form, 'Disposition').selectOption('investigating')
  const note = 'Review paired responses with the service owner.'
  await field(form, 'Case note').fill(note)
  await layout(page, 'case-assign')
  await pick(form, 'Save case').press('Enter')
  await dialog.getByText(/Case saved · v2/).waitFor()
  await focused(page, edit)
  assert.equal(await dialog.getByText(note, { exact: true }).count(), 1)
  assert.deepEqual(scenario.writes, [
    { version: 1, owner: 'duty-west', disposition: 'investigating', note },
  ])
  assert.deepEqual(await page.evaluate(() => window.caseProjection), [
    model.state.workspace,
    file.id,
    2,
    'duty-west',
    'investigating',
    2,
  ])
  assert.ok(!(await noteStorage(page)).includes(note))
  assert.ok(!model.calls.some((c) => c.path.endsWith('/report')))
  const timeline = dialog.getByRole('region', { name: 'Case timeline' })
  await pick(dialog, 'Show timeline').press('Enter')
  await timeline.getByText('Analyst decision', { exact: true }).waitFor()
  assert.equal(await timeline.getByText('Accepted by channel', { exact: true }).count(), 2)
  assert.equal(await timeline.getByText('Acknowledged by a person', { exact: true }).count(), 1)
  assert.ok(!(await timeline.innerText()).includes(note))
  assert.ok(!(await timeline.innerText()).includes('duty-west'))
  const times = await timeline
    .locator('time')
    .evaluateAll((nodes) => nodes.map((n) => Date.parse(n.dateTime)))
  assert.deepEqual(
    times,
    [...times].sort((a, b) => b - a),
  )
  assert.ok(times.length >= 7)
  const requests = model.calls.filter((c) => c.path.endsWith('/report'))
  assert.deepEqual(
    requests.map((c) => c.params),
    [{ minutes: '15', case: file.id }],
  )
  await timeline.scrollIntoViewIfNeeded()
  await layout(page, 'case-timeline')
  scenario.changeReport = (report) => ({
    ...report,
    history: [
      { case_id: 'case-' + 'f'.repeat(24), action: 'analyst_edit', actor: 'unrelated-assignee' },
    ],
  })
  await pick(dialog, 'Refresh timeline').click()
  await timeline.getByRole('alert').waitFor()
  assert.ok(!(await timeline.textContent()).includes('unrelated-assignee'))
  assert.equal(await timeline.getByText('Analyst decision', { exact: true }).count(), 0)
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await focused(page, entry)
  assert.equal(await filter.inputValue(), 'training')
  assert.equal(await page.locator('#main').evaluate((el) => el.scrollTop), position)
  // Mirror switching to Cases in the shell and returning to Services with
  // the exact State object provided to the post-save callback.
  await page.evaluate(() => {
    document.querySelector('#main').scrollTop = 0
    window.remount()
  })
  await page.waitForFunction((pos) => document.querySelector('#main').scrollTop === pos, position)
  assert.equal(await filter.inputValue(), 'training')
  await entry.getByText(/duty-west/).waitFor()
  assert.equal(scenario.writes.length, 1)
  await page.close()
}

export async function caseReopening(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    role: 'analyst',
    profile: 'team',
    lang: 'ru',
    theme: 'light',
    width: 390,
  })
  const scenario = decisions(model)
  await pick(page, 'Открыть инцидент').press('Enter')
  const dialog = page.getByRole('dialog')
  const edit = pick(dialog, 'Изменить дело')
  await edit.press('Enter')
  const form = editor(dialog, 'Изменить дело')
  const owner = field(form, 'Ответственный')
  const status = field(form, 'Статус дела')
  const note = field(form, 'Заметка по делу')
  const save = pick(form, 'Сохранить дело')
  await focused(page, owner)
  await owner.fill('я'.repeat(65))
  assert.equal(await owner.getAttribute('aria-invalid'), 'true')
  assert.ok(await save.isDisabled())
  await owner.fill('дежурный')
  await note.fill('я'.repeat(2049))
  assert.equal(await note.getAttribute('aria-invalid'), 'true')
  assert.ok(await save.isDisabled())
  await note.press('Escape')
  await focused(page, edit)
  assert.equal(scenario.writes.length, 0)
  await edit.press('Enter')
  await focused(page, owner)
  assert.equal(await note.inputValue(), '')
  assert.equal(await owner.inputValue(), 'team-ops')
  await status.selectOption('closed')
  await note.fill('Подтверждено плановое обслуживание.')
  await layout(page, 'case-close-ru')
  await save.press('Enter')
  await dialog.getByText(/Дело сохранено · v2/).waitFor()
  await pick(dialog, 'Открыть снова').press('Enter')
  assert.equal(scenario.writes.length, 1)
  assert.equal(await status.inputValue(), 'open')
  await save.press('Enter')
  await dialog.getByText(/Дело сохранено · v3/).waitFor()
  assert.deepEqual(scenario.writes, [
    { version: 1, disposition: 'closed', note: 'Подтверждено плановое обслуживание.' },
    { version: 2, disposition: 'open' },
  ])
  assert.equal(await pick(dialog, 'Открыть снова').count(), 0)
  await pick(dialog, 'Показать хронологию').press('Enter')
  const timeline = dialog.getByRole('region', { name: 'Хронология дела' })
  await timeline.getByText('Решение аналитика', { exact: true }).waitFor()
  await timeline.getByText('Подтверждено человеком', { exact: true }).waitFor()
  await timeline.scrollIntoViewIfNeeded()
  await layout(page, 'case-timeline-ru')
  await page.close()
}

export async function caseConflict(ctx, { open, pick }) {
  const { page, model } = await open(ctx, { role: 'local' })
  const scenario = decisions(model)
  const { file } = scenario
  await pick(page, 'Open incident').click()
  const dialog = page.getByRole('dialog')
  await pick(dialog, 'Edit case').click()
  const form = editor(dialog)
  const owner = field(form, 'Owner')
  const note = field(form, 'Case note')
  const save = pick(form, 'Save case')
  const reload = pick(form, 'Review latest case')
  const text = 'Keep this draft for an explicit review.'
  await owner.fill('obsolete')
  await note.fill(text)
  let attempts = 0
  model.conflict = (path) => {
    if (path !== scenario.write) return false
    attempts++
    if (attempts !== 1) return false
    file.version++
    file.owner = 'day-duty'
    file.disposition = 'investigating'
    file.notes.push('Reviewed by the previous shift.')
    return true
  }
  await save.click()
  await reload.waitFor()
  assert.equal(await save.count(), 0)
  assert.equal(attempts, 1)
  assert.ok(await note.isDisabled())
  await reload.click()
  await form.getByText(/Review your draft note/).waitFor()
  assert.equal(await owner.inputValue(), 'day-duty')
  assert.equal(await field(form, 'Disposition').inputValue(), 'investigating')
  assert.equal(await note.inputValue(), text)
  assert.equal(attempts, 1)
  // The synthetic receiver commits once and then loses its response.
  model.interrupt = (path) => path === scenario.write
  await save.click()
  await form.getByText(/Save not confirmed/).waitFor()
  assert.equal(attempts, 2)
  assert.deepEqual(scenario.writes, [{ version: 2, note: text }])
  await reload.click()
  await form.getByText(/note was already added/).waitFor()
  assert.equal(await note.inputValue(), '')
  assert.ok(await save.isDisabled())
  assert.equal(await dialog.getByText(text, { exact: true }).count(), 1)
  assert.ok(!(await noteStorage(page)).includes(text))
  assert.equal(await dialog.getByText(/Case saved/).count(), 0)
  assert.equal(attempts, 2)
  await page.close()
}

export async function caseAuthority(ctx, { open, pick }) {
  for (const role of ['viewer', 'approver', 'analyst']) {
    const { page, model } = await open(ctx, { role, profile: 'team' })
    const scenario = decisions(model)
    if (role === 'analyst') {
      // A withdrawn case is not an open priority on Overview. Wait for
      // its new projection and find the same ID through all incidents.
      scenario.file.superseded = true
      const updated = page.waitForResponse((res) =>
        new URL(res.url()).pathname.endsWith('/services/shop'),
      )
      await pick(page, 'Refresh services').click()
      await updated
      await pick(page, 'Open incident').waitFor({ state: 'hidden' })
      await page.getByRole('button', { name: /^Incidents/ }).click()
      const row = page.locator('[data-case-entry="' + scenario.file.id + '"]')
      await row.getByText(/^Withdrawn ·/).waitFor()
      await row.click()
    } else await pick(page, 'Open incident').click()
    const dialog = page.getByRole('dialog')
    await dialog.getByText(scenario.file.notes[0], { exact: true }).waitFor()
    assert.equal(await pick(dialog, 'Edit case').count(), 0)
    assert.equal(await pick(dialog, 'Reopen case').count(), 0)
    assert.equal(await editor(dialog).count(), 0)
    assert.equal(scenario.writes.length, 0)
    await page.close()
  }
  const { page, model } = await open(ctx, { role: 'admin', profile: 'team' })
  const scenario = decisions(model)
  const note = 'Draft belongs to the first service.'
  const stored = scenario.file.notes[0]
  await pick(page, 'Open incident').click()
  const dialog = page.getByRole('dialog')
  await pick(dialog, 'Edit case').click()
  await field(editor(dialog), 'Case note').fill(note)
  const link = '#services?workspace=svc-lab&service=second&case=' + scenario.file.id
  await page.evaluate((hash) => {
    location.hash = hash
  }, link)
  await dialog.getByText(/incident is unavailable/).waitFor()
  assert.equal(await editor(dialog).count(), 0)
  assert.ok(!(await dialog.textContent()).includes(stored))
  await page.evaluate(
    (hash) => {
      location.hash = hash
    },
    link.replace('second', 'shop'),
  )
  await pick(dialog, 'Edit case').click()
  assert.equal(await field(editor(dialog), 'Case note').inputValue(), '')
  const old = scenario.file.notes[0]
  scenario.file.notes = ['A note from the newly authorized snapshot.']
  model.state.role = 'viewer'
  await page.evaluate((state) => window.changeSession(state), model.state)
  await dialog.getByText(scenario.file.notes[0], { exact: true }).waitFor()
  assert.ok(!(await dialog.textContent()).includes(old))
  assert.equal(await pick(dialog, 'Edit case').count(), 0)
  assert.equal(scenario.writes.length, 0)
  assert.ok(!(await noteStorage(page)).includes(note))
  await page.close()

  const changed = await open(ctx, { role: 'admin', profile: 'team' })
  const flow = decisions(changed.model)
  const current = changed.page.getByRole('dialog')
  await pick(changed.page, 'Open incident').click()
  await pick(current, 'Edit case').click()
  await field(editor(current), 'Case note').fill(note)
  const source = changed.model.data
  changed.model.data = (path, ...args) => {
    const result = source(path, ...args)
    if (path === '/state') return { ...result, workspace: 'svc-foreign' }
    return result
  }
  await pick(current, 'Save case').click()
  await changed.page.waitForFunction(() => window.revoked === true)
  await current.waitFor({ state: 'detached' })
  assert.equal(await changed.page.evaluate(() => window.caseProjection), undefined)
  assert.equal(flow.writes.length, 1)
  await changed.page.close()
}

// Milliseconds are presentation only. The backend and the UI must agree
// about the exact half-open duration before showing equal windows.
export async function effectIntervals(ctx, { open, pick, layout }) {
  for (const ru of [true, false]) {
    const { page, model } = await open(ctx, {
      role: 'viewer',
      lang: ru ? 'ru' : 'en',
      theme: ru ? 'light' : 'dark',
      width: ru ? 390 : 1366,
    })
    const a = '2026-02-18T17:16:20.700000007Z'
    const b = '2026-02-18T17:16:29.100000007Z'
    const c = '2026-02-18T17:16:37.500000007Z'
    const original = model.data
    const metric = {
      requests: 4,
      passed: 4,
      success: 3,
      errors: 1,
      limited: 0,
      p95_ms: 32,
      orders: 3,
      order_success: 3,
    }
    const effect = {
      comparable: true,
      before: { ...metric, from: a, to: b },
      after: { ...metric, from: b, to: c },
    }
    model.data = (path, params, body) => {
      const result = original(path, params, body)
      if (path !== '/services/shop/report') return result
      const deliveries = Array.from({ length: 100 }, (_, i) => result.deliveries[i % 2])
      return {
        ...result,
        effect,
        deliveries,
        delivery_total: 146,
        limitation_codes: [...result.limitation_codes, 'delivery_sample'],
        limitations: [
          ...result.limitations,
          'The report shows the latest 100 matching receipts. Use the delivery history for older entries.',
        ],
      }
    }
    if (ru) await page.locator('.svc-tools select').selectOption('reports')
    else await pick(page, 'Reports').click()
    const label = page.getByText(ru ? 'Равные интервалы · по 8,400 с' : 'Equal windows · 8.400 s each', {
      exact: true,
    })
    await label.waitFor()
    const intervals = page.locator('.svc-effect tbody tr').last().locator('td')
    assert.deepEqual(await intervals.allTextContents(), [
      '17:16:20.700 – 17:16:29.100',
      '17:16:29.100 – 17:16:37.500',
    ])
    assert.equal(await intervals.first().getAttribute('title'), '[' + a + ', ' + b + ')')
    await page.locator('.svc-effect-bounds summary').press('Enter')
    assert.deepEqual(await page.locator('.svc-effect-bounds code').allTextContents(), [
      '[' + a + ', ' + b + ')',
      '[' + b + ', ' + c + ')',
    ])
    await layout(page, ru ? 'effect-exact-mobile' : 'effect-exact')
    effect.after.to = '2026-02-18T17:16:37.500000008Z'
    await pick(page, ru ? 'Сформировать заново' : 'Regenerate').click()
    await page
      .getByText(ru ? /Недостаточно сопоставимых данных/ : /There is not enough comparable evidence/)
      .waitFor()
    assert.equal(await label.count(), 0)
    await page.getByText(ru ? /Подходящих квитанций.*146/ : /Matching receipts.*146/).waitFor()
    await pick(page, ru ? 'Открыть журнал доставки' : 'Open delivery history').click()
    await page
      .getByRole('heading', { name: ru ? 'Уведомления' : 'Notifications', exact: true })
      .waitFor()
    assert.ok(!model.calls.some((call) => call.body))
    await page.close()
  }
}
