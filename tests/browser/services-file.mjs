import assert from 'node:assert/strict'
import { timed } from './services-availability.mjs'
import { transaction } from './services-sources.mjs'

const first = {
  service: 'shop',
  environment: 'production',
  source: 'file-one',
  resource: 'node-one',
  format: 'linux',
  via: 'fleet',
  lab: false,
  file_label: 'release',
}
const second = { ...first, source: 'file-two', resource: 'node-two', file_label: 'orders-config' }
const options = (ru) => ({
  width: 390,
  lang: ru ? 'ru' : 'en',
  theme: ru ? 'light' : 'dark',
  profile: 'team',
  role: 'admin',
  fleet: true,
})
const local = (ru) => (en, other) => (ru ? other : en)
const article = (page, id) => page.getByRole('article', { name: id, exact: true })
const view = (page) => page.locator('label.svc-tools select')
const writes = (model) => model.calls.filter((c) => c.body)
const root = '/services/shop'
const at = '2026-01-14T11:54:00.123456789Z'
const setup = (page) => page.locator('section.svc-setup')
const permission = (page, ru) =>
  setup(page).getByLabel(ru ? /есть разрешение на сбор/ : /I have permission to collect/)
const consent = (page, ru) =>
  setup(page).getByRole('checkbox', {
    name: ru ? /Разрешаю проверки файлов/ : /I authorize file checks/,
  })

async function selectPrimary(page, pick, ru = false) {
  const t = local(ru)
  await pick(page, t('Add Infrastructure', 'Добавить инфраструктуру')).press('Enter')
  await setup(page)
    .getByRole('radio', { name: ru ? /Сервер Linux/ : /Linux server/ })
    .check()
  const chooser = setup(page).getByRole('combobox', {
    name: t('Service and source', 'Сервис и источник'),
  })
  await chooser.selectOption({ label: 'shop · production · file-one · Fleet' })
  await setup(page).getByText('release', { exact: true }).waitFor()
  await pick(page, t('Review connection', 'Проверить подключение')).press('Enter')
  return pick(page, t('Connect sources', 'Подключить источники'))
}

export async function fileConsent(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const t = local(ru)
    const { page, model } = await open(ctx, {
      ...options(ru),
      empty: true,
      checks: [first, second],
      beforeOpen: transaction,
    })
    const submit = await selectPrimary(page, pick, ru)
    const grant = permission(page, ru)
    const files = consent(page, ru)
    await grant.check()
    assert.ok(await submit.isDisabled())
    await files.press('Space')
    assert.ok(await submit.isEnabled())
    const additional = setup(page).getByRole('checkbox', { name: /file-two · node-two/ })
    await setup(page)
      .getByRole('checkbox', { name: ru ? /Метка файла · orders-config/ : /File label · orders-config/ })
      .waitFor()
    await additional.check()
    assert.ok(!(await files.isChecked()) && !(await grant.isChecked()))
    await setup(page).getByText('orders-config', { exact: true }).waitFor()
    await files.check()
    await grant.check()
    await setup(page)
      .getByRole('checkbox', { name: /linux · linux-1/ })
      .check()
    assert.ok(!(await files.isChecked()) && !(await grant.isChecked()))
    await files.check()
    await grant.check()
    await additional.uncheck()
    assert.equal(await setup(page).getByText('orders-config', { exact: true }).count(), 0)
    assert.ok(await submit.isDisabled())
    await additional.check()
    await files.check()
    await grant.check()
    await layout(page, ru ? 'file-consent-ru' : 'file-consent')
    await submit.press('Enter')
    const row = article(page, first.source)
    await row
      .getByText(t('Waiting for the first file check', 'Ждём первую проверку файла'), { exact: true })
      .waitFor()
    assert.deepEqual(
      writes(model).map((c) => c.path),
      [root + '/connect'],
    )
    const sent = writes(model)[0].body
    assert.ok(sent.create)
    assert.deepEqual(sent.sources, [
      {
        id: first.source,
        format: 'linux',
        mode: 'live',
        resource: first.resource,
        trusted_request_id: false,
        confirm_file_label: 'release',
      },
      { id: 'linux', format: 'linux', mode: 'live', resource: 'linux-1', trusted_request_id: false },
      {
        id: second.source,
        format: 'linux',
        mode: 'live',
        resource: second.resource,
        trusted_request_id: false,
        confirm_file_label: 'orders-config',
      },
    ])
    assert.equal(
      await pick(article(page, 'linux'), t('File check results', 'Результаты проверки файла')).count(),
      0,
    )
    await article(page, second.source).getByText('orders-config', { exact: true }).waitFor()
    await page.close()
  }
}

export async function fileScope(ctx, { open, pick }) {
  await timed(ctx, async (isolated) => {
    const changing = { ...first }
    const { page, model } = await open(isolated, {
      ...options(false),
      empty: true,
      checks: [changing],
      beforeOpen: transaction,
    })
    const submit = await selectPrimary(page, pick)
    await consent(page).check()
    await permission(page).check()
    changing.file_label = 'replacement'
    await page.clock.fastForward(13000)
    await page.getByText(/reader list changed/).waitFor()
    assert.ok(await submit.isDisabled())
    assert.ok(!(await consent(page).isChecked()))
    await pick(page, 'Back').press('Enter')
    await setup(page)
      .getByRole('combobox', { name: 'Service and source' })
      .selectOption({ label: 'shop · production · file-one · Fleet' })
    await pick(page, 'Review connection').press('Enter')
    await setup(page).getByText('replacement', { exact: true }).waitFor()
    assert.ok(!(await consent(page).isChecked()))
    assert.equal(writes(model).length, 0)
  })
  // Missing, malformed or misplaced bindings cannot reach the consent step.
  for (const atomic of [true, false]) {
    const { page, model } = await open(ctx, {
      ...options(false),
      empty: true,
      checks: [atomic ? { ...first, file_label: '../other' } : first],
      beforeOpen: atomic ? transaction : undefined,
    })
    await pick(page, 'Add Infrastructure').press('Enter')
    await pick(page, 'Review connection').press('Enter')
    assert.equal(
      await setup(page)
        .getByText(/file-one|other\//)
        .count(),
      0,
    )
    assert.ok(!(await setup(page).textContent()).includes('../other'))
    assert.equal(await consent(page).count(), 0)
    assert.equal(writes(model).length, 0)
    await page.close()
  }
  // If permission changes before registration, remove the whole review.
  const revoked = await open(ctx, {
    ...options(true),
    empty: true,
    checks: [first, second],
    beforeOpen: transaction,
  })
  const confirm = await selectPrimary(revoked.page, pick, true)
  await setup(revoked.page)
    .getByRole('checkbox', { name: /file-two · node-two/ })
    .check()
  await consent(revoked.page, true).check()
  await permission(revoked.page, true).check()
  let denied = 0
  revoked.model.deny = (path) => {
    if (path !== root + '/connect') return false
    denied++
    return true
  }
  await confirm.press('Enter')
  await revoked.page.waitForFunction(() => window.revoked === true)
  await setup(revoked.page).waitFor({ state: 'detached' })
  assert.ok(!(await revoked.page.locator('body').innerText()).includes(second.file_label))
  const retained = await revoked.page.evaluate(() =>
    JSON.stringify([location.hash, Object.entries(localStorage), Object.entries(sessionStorage)]),
  )
  assert.ok(!retained.includes(second.file_label))
  assert.equal(writes(revoked.model).length, 0)
  assert.equal(denied, 1)
  await revoked.page.close()

  const { page, model } = await open(ctx, {
    ...options(false),
    empty: true,
    checks: [first],
    beforeOpen: transaction,
  })
  const read = model.data
  model.data = (path, ...args) => {
    const value = read(path, ...args)
    return path === root + '/connect'
      ? { ...value, sources: value.sources.map((r) => ({ ...r, file_label: 'unexpected' })) }
      : value
  }
  const submit = await selectPrimary(page, pick)
  await consent(page).check()
  await permission(page).check()
  await submit.press('Enter')
  await page.getByText(/Registration unconfirmed/).waitFor()
  assert.ok(await submit.isDisabled())
  assert.deepEqual(
    writes(model).map((c) => c.path),
    [root + '/connect'],
  )
  await page.close()
}

function enrolled(model) {
  transaction(model)
  const [service] = model.services
  const source = {
    ...service.sources[2],
    id: first.source,
    resource: first.resource,
    file_label: first.file_label,
  }
  service.sources.push(source)
  return source
}

export async function fileStatus(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const t = local(ru)
    const { page, model } = await open(ctx, { ...options(ru), checks: [first], beforeOpen: enrolled })
    await view(page).selectOption('infrastructure')
    const source = model.services[0].sources.at(-1)
    const row = article(page, first.source)
    await row
      .getByText(t('Waiting for the first file check', 'Ждём первую проверку файла'), { exact: true })
      .waitFor()
    assert.equal(await pick(row, t('Review rotation', 'Проверить ротацию')).count(), 0)
    const observation = row.locator('time[datetime="' + at + '"]')
    assert.equal(await observation.count(), 0)
    // A newer general receipt must not replace the last file observation.
    Object.assign(source, { file_observed_at: at, file_integrity: 'match' })
    await pick(page, t('Refresh services', 'Обновить сервисы')).press('Enter')
    const match = row.getByText(t('Matches approved value', 'Совпадает с эталоном'), { exact: true })
    const historical = row.getByText(ru ? /Прошлая проверка файла/ : /Historical file check/)
    await match.waitFor()
    await observation.waitFor()
    assert.equal(await historical.count(), 0)
    await pick(row, t('Pause reader', 'Приостановить чтение')).press('Enter')
    await historical.waitFor()
    await match.waitFor()
    await observation.waitFor()
    await pick(row, t('File check results', 'Результаты проверки файла')).waitFor()
    await layout(page, ru ? 'file-paused-ru' : 'file-paused')
    await pick(row, t('Resume', 'Возобновить')).press('Enter')
    await pick(row, t('Pause reader', 'Приостановить чтение')).waitFor()
    assert.equal(await historical.count(), 0)
    await pick(row, t('Revoke source', 'Отозвать источник')).press('Enter')
    await pick(row, t('Confirm revocation', 'Подтвердить отзыв')).press('Enter')
    const retained = article(page.locator('details.svc-retired'), first.source)
    await retained
      .getByRole('status', { name: first.source + ' · ' + t('Revoked', 'Доступ отозван'), exact: true })
      .waitFor()
    await historical.waitFor()
    await match.waitFor()
    await observation.waitFor()
    assert.equal(await retained.getByRole('button').count(), 1)
    await pick(retained, t('View logs', 'К записям')).waitFor()
    assert.deepEqual(
      writes(model).map((c) => [c.path, c.body]),
      ['pause', 'resume', 'revoke'].map((a) => [root + '/sources/' + first.source + '/' + a, {}]),
    )
    await page.close()
  }
}

const fileRule = {
  id: 'file_review',
  severity: 'medium',
  revision: 'service-v1',
  required: ['linux', 'fleet', 'file_check'],
  group_by: 'source and approved file label',
  condition: 'A monitored file differs from its approved digest or could not be checked.',
  reason:
    'The approved version could not be confirmed. An update or a permissions change may explain the result.',
  next: 'Check the approved release, deployment time and file access with the service owner.',
  positive:
    'The latest sample differs from the approved release, or the collector reports a read error.',
  negative: 'The file still matches the approved digest after a metadata change.',
  late: 'Recovery needs a later matching observation of this file. At equal times, a difference takes precedence over a read error, then a match.',
}

function reviewEvidence(model) {
  const source = enrolled(model)
  Object.assign(source, { file_observed_at: at, file_integrity: 'unavailable', accepted: 3 })
  const records = ['match', 'different', 'unavailable'].map((integrity, n) => {
    const ts = at.replace('11:54', '11:' + (52 + n))
    return {
      id: 'a'.repeat(32) + ':svc-' + (20 + n).toString(16).padStart(64, '0'),
      host: 'shop',
      workspace: 'svc-lab',
      ts,
      ingested: ts,
      source: 'service-journal',
      product: 'bluesoc-service',
      kind: 'file_check',
      attrs: {
        service: 'shop',
        environment: 'production',
        source_id: source.id,
        resource: source.resource,
        reader: 'linux/1',
        file_label: source.file_label,
        integrity,
        reason: 'discard-extra',
        request_id: 'discard-extra',
        container_ref: 'discard-extra',
      },
    }
  })
  model.activity.push(...records)
  const trigger = records.at(-1).id
  function issue(original) {
    return {
      ...original,
      example: false,
      rule: fileRule.id,
      route: '',
      severity: fileRule.severity,
      confidence: 'direct',
      reason: 'The approved file could not be checked.',
      next: fileRule.next,
      case: { ...original.case, event_ids: [trigger], alerts: [{ event_id: trigger }], notes: [] },
    }
  }
  const read = model.data
  model.data = (path, ...args) => {
    const value = read(path, ...args)
    if (path === root || path === root + '/cases') return { ...value, cases: value.cases.map(issue) }
    if (/^\/services\/shop\/cases\/case-[0-9a-f]{24}$/.test(path)) return issue(value)
    if (path === root + '/rules') return { ...value, rules: [fileRule] }
    return value
  }
}

export async function fileEvidence(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const t = local(ru)
    const { page, model } = await open(ctx, {
      ...options(ru),
      role: 'viewer',
      beforeOpen: reviewEvidence,
    })
    const event = model.activity.at(-1)
    await view(page).selectOption('infrastructure')
    const row = article(page, first.source)
    const result = t('File check unavailable', 'Проверить файл не удалось')
    await row.locator('[data-tone="warn"]').filter({ hasText: result }).waitFor()
    assert.equal(await pick(row, t('Pause reader', 'Приостановить чтение')).count(), 0)
    await pick(row, t('File check results', 'Результаты проверки файла')).press('Enter')
    const records = page.locator('.svc-records')
    const last = records.locator('li[data-event-id="' + event.id + '"] button')
    await last.waitFor()
    assert.equal(await records.locator('li').count(), 3)
    const query = model.calls.filter((c) => c.path === root + '/events').at(-1).params
    assert.equal(query.kind, 'file_check')
    assert.equal(query.source_id, first.source)
    for (const label of [
      t('Matches approved value', 'Совпадает с эталоном'),
      t('Differs from approved value', 'Отличается от эталона'),
      result,
    ]) {
      await records.getByText(first.file_label + ' · ' + label, { exact: true }).waitFor()
    }
    assert.ok(!(await records.textContent()).includes('discard-extra'))
    await last.press('Enter')
    const context = page.locator('.svc-context')
    const values = context.locator('.svc-values')
    await values.getByText(first.file_label, { exact: true }).waitFor()
    await values.getByText(result, { exact: true }).waitFor()
    assert.ok(!(await context.textContent()).includes('discard-extra'))
    assert.equal(await context.locator('pre').count(), 0)
    assert.equal(await pick(context, t('Follow request', 'Проследить запрос')).count(), 0)
    await layout(page, ru ? 'file-evidence-ru' : 'file-evidence')
    await pick(context, t('Open incident', 'Открыть инцидент')).press('Enter')
    const incident = page.getByRole('dialog')
    const summary = incident.locator('.svc-case-summary')
    await summary.getByRole('heading', { name: ru ? /Сверка файла/ : /File review/ }).waitFor()
    await summary
      .getByText(
        ru ? /Проверить согласованный файл не удалось/ : /The approved file could not be checked/,
      )
      .waitFor()
    await summary
      .getByText(ru ? /не доказывает изменение файла/ : /cannot establish that the file changed/)
      .waitFor()
    await pick(summary, t('Inspect trigger record', 'Проверить запись срабатывания')).press('Enter')
    await values.getByText(event.id, { exact: true }).waitFor()
    await pick(context, t('Back to incident', 'К инциденту')).press('Enter')
    await pick(incident, t('Close', 'Закрыть')).press('Enter')
    await view(page).selectOption('incidents')
    await page.getByText(t('Detection rules', 'Правила обнаружения'), { exact: true }).press('Enter')
    const rule = page.locator('.svc-rule')
    await rule.locator(':scope > summary').press('Enter')
    await rule
      .getByText(ru ? /Только более позднее совпадение/ : /a later matching observation/)
      .waitFor()
    await layout(page, ru ? 'file-rule-ru' : 'file-rule')
    assert.equal(writes(model).length, 0)
    await page.close()
  }
}
