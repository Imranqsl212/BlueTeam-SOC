import assert from 'node:assert/strict'

export async function storageProblems(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer', lang: 'ru', width: 390, theme: 'light' })
  const [nginx, app] = model.services[0].sources
  Object.assign(nginx, { status: 'error', reason: 'storage_limit' })
  Object.assign(app, { status: 'error', reason: 'storage_unavailable' })
  await pick(page, 'Обновить сервисы').click()
  await page.getByText(/Не удалось подтвердить запас места/).waitFor()
  await pick(page, 'Проверить источник').click()
  const first = page.getByRole('article', { name: 'nginx', exact: true })
  const second = page.getByRole('article', { name: 'app', exact: true })
  await first.getByText(/лимиты записей/).waitFor()
  await second.getByText(/доступ к базе данных/).waitFor()
  await first.getByText(/автоматически повторит/).waitFor()
  await second.getByText(/Сохраните исходные файлы/).waitFor()
  await layout(page, 'storage-diagnosis-ru')
  Object.assign(nginx, { status: 'healthy', reason: '' })
  Object.assign(app, { status: 'healthy', reason: '' })
  await pick(page, 'Обновить сервисы').click()
  await first.getByText(/лимиты записей/).waitFor({ state: 'hidden' })
  await second.getByText(/доступ к базе данных/).waitFor({ state: 'hidden' })
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

const path = '/services/shop/storage'

function storageFixture(model) {
  const usage = {
    workspace: model.state.workspace,
    service: 'shop',
    profile: model.state.profile,
    manage: true,
    records: 2250,
    bytes: 2250 * 1024,
    workspace_records: 2500,
    workspace_bytes: 2500 * 1024,
    max_records: 100000,
    max_bytes: 128 * 1024 * 1024,
    disk: 'ok',
    reserve_bytes: 512 * 1024 * 1024,
    hours: 0,
    protected: 42,
    eligible: 0,
    oldest_at: '2026-01-05T13:15:55.000000002Z',
    last_sweep_at: '',
    expired: 0,
    workspace_expired: 200,
    max_expired: 500000,
    paused: model.state.profile === 'team' ? 'profile' : '',
  }
  const controls = { usage, changes: [], reviews: [], reads: 0 }
  const base = model.data
  model.data = (name, params, body) => {
    if (name !== path && !name.startsWith(path + '/')) return base(name, params, body)
    assert.equal(params.size, 0)
    model.calls.push({ path: name, params: {}, body })
    if (name === path) {
      assert.ok(!body)
      controls.reads++
      return { ...usage, ...controls.fromRead }
    }
    if (name === path + '/preview') {
      const { hours } = body
      assert.deepEqual(body, { hours })
      assert.notEqual(hours, usage.hours)
      assert.ok([0, 1, 24, 168, 720, 2160].includes(hours))
      if (hours) assert.equal(usage.paused, '')
      const n = controls.reviews.length + 1
      const eligible = hours ? (controls.eligible ?? 1500) : 0
      const plan = {
        workspace: usage.workspace,
        service: usage.service,
        hours,
        preview_id: n.toString(16).padStart(64, '0'),
        expires_at: new Date(Date.now() + (controls.ttl ?? 60000)).toISOString(),
        cutoff: hours ? '2026-01-14T12:00:00.123456789Z' : '',
        eligible,
        eligible_bytes: eligible * 1024,
        protected: usage.protected,
        batch_limit: 1000,
        ...controls.fromReview,
      }
      controls.reviews.push(plan)
      return plan
    }
    assert.equal(name, path + '/apply')
    const { hours, preview_id } = controls.reviews.at(-1)
    assert.deepEqual(body, { hours, preview_id, confirm: true })
    controls.changes.push(body)
    usage.hours = hours
    return { ...usage, ...controls.fromApply }
  }
  return controls
}

async function showStorage(page, pick, compact = false) {
  if (compact) await page.locator('.svc-tools select').selectOption('infrastructure')
  else await pick(page, 'Infrastructure').click()
  const panel = page.locator('.svc-storage')
  await panel.locator('summary').waitFor()
  return panel
}

export async function storagePolicy(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx)
  const store = storageFixture(model)
  const panel = await showStorage(page, pick)
  assert.equal(store.reads, 0)
  await panel.locator('summary').focus()
  await page.keyboard.press('Enter')
  await panel.getByText(/Automatic deletion · Off/).waitFor()
  assert.equal(store.reads, 1)
  await panel.getByText('Reserve met', { exact: true }).waitFor()
  await panel.getByText('2,250', { exact: true }).waitFor()
  assert.doesNotMatch(await panel.innerText(), /536870912|512 MiB/)
  const period = panel.getByRole('combobox', { name: 'Retention period' })
  const preview = pick(panel, 'Preview retention')
  assert.ok(await preview.isDisabled())
  await period.selectOption('24')
  await preview.click()
  const heading = panel.getByRole('heading', { name: '2. Review consequences' })
  await heading.waitFor()
  assert.ok(await heading.evaluate((el) => el === document.activeElement))
  await panel.getByText(/2026-01-14 12:00:00\.123456789 UTC/).waitFor()
  await panel.getByText(/up to 1,000/).waitFor()
  const apply = pick(panel, 'Enable automatic deletion')
  const checkbox = panel.getByRole('checkbox')
  assert.equal(store.changes.length, 0)
  assert.ok(await apply.isDisabled())
  await checkbox.check()
  assert.ok(await apply.isEnabled())
  await page.keyboard.press('Escape')
  await apply.waitFor({ state: 'detached' })
  assert.ok(await period.evaluate((el) => el === document.activeElement))
  assert.equal(await period.inputValue(), '0')
  await period.selectOption('168')
  await preview.click()
  await checkbox.check()
  await period.selectOption('24')
  await checkbox.waitFor({ state: 'detached' })
  assert.equal(store.changes.length, 0)
  await preview.click()
  await checkbox.waitFor()
  assert.ok(!(await checkbox.isChecked()))
  assert.ok(await apply.isDisabled())
  await layout(page, 'storage-preview')
  await checkbox.check()
  await apply.click()
  await panel.getByText(/Retention setting verified · 1 day/).waitFor()
  assert.ok(await panel.getByRole('status').evaluate((el) => el === document.activeElement))
  assert.equal(store.reads, 2)
  assert.equal(store.reviews.length, 3)
  assert.deepEqual(store.changes, [
    { hours: 24, preview_id: store.reviews[2].preview_id, confirm: true },
  ])
  assert.ok(
    !JSON.stringify(
      await page.evaluate(() => [
        Object.entries(localStorage),
        Object.entries(sessionStorage),
        location.href,
      ]),
    ).includes(store.changes[0].preview_id),
  )
  assert.doesNotMatch(await panel.innerText(), /[a-f0-9]{64}/)
  Object.assign(store.usage, { paused: 'receipts_full', workspace_expired: store.usage.max_expired })
  await pick(panel, 'Refresh storage').click()
  await panel.getByText(/further automatic deletion is paused/i).waitFor()
  assert.ok(await period.locator('option[value="1"]').evaluate((option) => option.disabled))
  await period.selectOption('0')
  await preview.click()
  await panel.getByText(/cannot restore previously expired/).waitFor()
  const stop = pick(panel, 'Turn off automatic deletion')
  assert.ok(await stop.isDisabled())
  await checkbox.check()
  await stop.click()
  await panel.getByText(/Retention setting verified · Off/).waitFor()
  assert.equal(store.changes.length, 2)
  assert.equal(store.changes[1].hours, 0)
  assert.ok(await period.isDisabled())
  await panel.getByText(/Automatic deletion is off\. The workspace reached/).waitFor()
  assert.doesNotMatch(await panel.innerText(), /deletion is paused/)
  await page.close()
}

export async function storageConflicts(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { width: 390, role: 'admin', lang: 'ru', theme: 'light' })
  const store = storageFixture(model)
  const panel = await showStorage(page, pick, true)
  await panel.locator('summary').click()
  const period = panel.getByRole('combobox', { name: 'Срок хранения' })
  const preview = pick(panel, 'Проверить последствия')
  const apply = pick(panel, 'Включить автоудаление')
  const checkbox = panel.getByRole('checkbox')
  const refresh = pick(panel, 'Сверить настройку')
  await period.selectOption('1')
  store.ttl = -1000
  await preview.click()
  await panel.getByText(/Срок подтверждения истёк/).waitFor()
  assert.equal(await checkbox.count(), 0)
  store.ttl = 60000
  store.fromReview = { service: 'second' }
  await preview.click()
  await panel.getByText(/Не удалось проверить выборку/).waitFor()
  assert.equal(await checkbox.count(), 0)
  await refresh.click()
  store.fromReview = undefined
  store.eligible = 0
  await period.selectOption('1')
  await preview.click()
  await panel.getByText(/Сейчас подходящих записей нет/).waitFor()
  await layout(page, 'storage-preview-ru')
  let attempts = 0
  model.conflict = (name) => {
    if (name !== path + '/apply') return false
    attempts++
    return attempts === 1
  }
  await checkbox.check()
  await apply.click()
  await panel.getByText(/Настройка или выборка изменились/).waitFor()
  assert.equal(store.changes.length, 0)
  assert.equal(await apply.count(), 0)
  await refresh.click()
  await period.selectOption('1')
  await preview.click()
  await checkbox.check()
  model.interrupt = (name) => name === path + '/apply'
  await apply.click()
  await panel.getByText(/Результат не подтверждён/).waitFor()
  assert.equal(attempts, 2)
  assert.equal(store.changes.length, 1)
  assert.equal(await apply.count(), 0)
  model.interrupt = undefined
  await refresh.click()
  await panel.getByText(/Автоудаление · 1 час/).waitFor()
  assert.equal(await period.inputValue(), '1')
  assert.equal(attempts, 2)
  assert.equal(store.changes.length, 1)
  assert.equal(await panel.getByText(/Срок хранения подтверждён/).count(), 0)
  store.fromRead = { workspace: 'svc-other' }
  await pick(panel, 'Обновить сведения о хранилище').click()
  await panel.getByText(/Сведения о хранилище недоступны/).waitFor()
  assert.equal(await period.count(), 0)
  assert.doesNotMatch(await panel.innerText(), /svc-other/)
  await page.close()
}

export async function storageReadOnly(ctx, { open, pick, layout }) {
  for (const [profile, role] of [
    ['lite', 'viewer'],
    ['lite', 'analyst'],
    ['team', 'admin'],
  ]) {
    const { page, model } = await open(ctx, { profile, role })
    const store = storageFixture(model)
    const panel = await showStorage(page, pick)
    await panel.locator('summary').click()
    await panel.getByText('Reserve met', { exact: true }).waitFor()
    assert.equal(await panel.getByRole('combobox').count(), 0)
    assert.equal(await panel.getByRole('checkbox').count(), 0)
    assert.equal(await pick(panel, 'Preview retention').count(), 0)
    if (profile === 'team') {
      await panel.getByText(/history cleanup applies to decision revisions only/).waitFor()
      await layout(page, 'storage-team-read-only')
    }
    await pick(panel, 'Refresh storage').click()
    await panel.getByText('Reserve met', { exact: true }).waitFor()
    assert.equal(store.reads, 2)
    assert.deepEqual(
      model.calls.filter((c) => c.body),
      [],
    )
    await page.close()
  }
}
